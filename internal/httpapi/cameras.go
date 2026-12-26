package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"iot-platform/internal/cameras"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
)

func (s *Server) SetCameras(svc *cameras.Service) {
	if s.cameras != nil && s.cameras != svc {
		s.cameras.Close()
	}
	s.cameras = svc
}

func (s *Server) cameraRoutes() {
	// GB/T 28181 device management
	s.router.GET("/api/v1/cameras/gb-devices", s.authorize("viewer"), s.endpoint(s.listGBDevices))
	s.router.POST("/api/v1/cameras/gb-devices", s.authorize("operator"), s.endpoint(s.saveGBDevice))
	s.router.PUT("/api/v1/cameras/gb-devices/:id", s.authorize("operator"), s.endpoint(s.saveGBDevice, "id"))
	s.router.DELETE("/api/v1/cameras/gb-devices/:id", s.authorize("operator"), s.endpoint(s.deleteGBDevice, "id"))
	s.router.POST("/api/v1/cameras/gb-devices/:id/sync-catalog", s.authorize("operator"), s.endpoint(s.syncGBCatalog, "id"))

	// Media proxy endpoints authenticated by short-lived signed PlayToken (must register before /:id)
	s.router.POST("/api/v1/cameras/stream/webrtc", s.endpoint(s.cameraStreamWebRTC))
	s.router.GET("/api/v1/cameras/stream/flv", s.endpoint(s.cameraStreamFLV))

	// Camera inventory & alarm bindings
	s.router.GET("/api/v1/cameras", s.authorize("viewer"), s.endpoint(s.listCameras))
	s.router.POST("/api/v1/cameras", s.authorize("operator"), s.endpoint(s.saveCamera))
	s.router.GET("/api/v1/cameras/:id", s.authorize("viewer"), s.endpoint(s.getCamera, "id"))
	s.router.PUT("/api/v1/cameras/:id", s.authorize("operator"), s.endpoint(s.saveCamera, "id"))
	s.router.DELETE("/api/v1/cameras/:id", s.authorize("operator"), s.endpoint(s.deleteCamera, "id"))
	s.router.POST("/api/v1/cameras/:id/test", s.authorize("operator"), s.endpoint(s.testCamera, "id"))
	s.router.GET("/api/v1/cameras/:id/bindings", s.authorize("viewer"), s.endpoint(s.listCameraBindings, "id"))
	s.router.PUT("/api/v1/cameras/:id/bindings", s.authorize("operator"), s.endpoint(s.replaceCameraBindings, "id"))
	s.router.POST("/api/v1/cameras/:id/play-session", s.authorize("viewer"), s.endpoint(s.startCameraPlaySession, "id"))
	s.router.POST("/api/v1/cameras/:id/ptz", s.authorize("operator"), s.endpoint(s.controlCameraPTZ, "id"))
	s.router.GET("/api/v1/cameras/:id/recordings", s.authorize("viewer"), s.endpoint(s.listCameraRecordings, "id"))
	s.router.POST("/api/v1/cameras/:id/playback-session", s.authorize("viewer"), s.endpoint(s.startCameraPlaybackSession, "id"))

	// Alarm linkage & snapshot-to-attachment
	s.router.GET("/api/v1/alarms/:id/cameras", s.authorize("viewer"), s.endpoint(s.alarmLinkedCameras, "id"))
	s.router.POST("/api/v1/alarms/:id/cameras/:cameraId/snapshot", s.authorize("operator"), s.endpoint(s.captureAlarmCameraSnapshot, "id", "cameraId"))
	s.router.POST("/api/v1/alarms/:id/cameras/:cameraId/record-clip", s.authorize("operator"), s.endpoint(s.recordAlarmCameraClip, "id", "cameraId"))

	// Internal ZLMediaKit webhook callbacks (authenticated via IOT_ZLM_SECRET)
	s.router.POST("/internal/zlm/hooks/:event", s.endpoint(s.zlmHook, "event"))
}

func (s *Server) cameraProblem(w http.ResponseWriter, r *http.Request, err error, fallback string) {
	var ve cameras.ValidationError
	switch {
	case errors.As(err, &ve):
		problem(w, 422, ve.Error())
	case errors.Is(err, cameras.ErrNotFound):
		problem(w, 404, "摄像头或国标设备不存在")
	case errors.Is(err, cameras.ErrConflict):
		problem(w, 409, "国标设备编号或通道已存在")
	case errors.Is(err, cameras.ErrMediaUnavailable), errors.Is(err, cameras.ErrGBUnavailable):
		problem(w, 503, err.Error())
	case errors.Is(err, cameras.ErrDeviceOffline):
		problem(w, 422, err.Error())
	default:
		s.fail(w, r, err, fallback)
	}
}

func (s *Server) requireCameras(w http.ResponseWriter) bool {
	if s.cameras == nil {
		problem(w, 503, "摄像头模块未初始化")
		return false
	}
	return true
}

func cameraBindingsMatchScope(scope devicescope.Scope, bindings []cameras.CameraBinding) bool {
	for _, b := range bindings {
		switch b.TargetType {
		case cameras.BindDevice:
			if scope.Has(b.TargetID) {
				return true
			}
		case cameras.BindUnit:
			if scope.Units[b.TargetID] {
				return true
			}
		}
	}
	return false
}

// cameraAccessible checks whether the caller's devicescope permits accessing cam.
func (s *Server) cameraAccessible(ctx context.Context, tenantID string, cam cameras.Camera) bool {
	scope, ok := devicescope.FromContext(ctx)
	if !ok || scope.All {
		return true
	}
	if scope.Tenant != tenantID {
		return false
	}
	if cam.SiteID != "" && scope.Units[cam.SiteID] {
		return true
	}
	bindings, err := s.cameras.ListBindings(ctx, tenantID, cam.ID)
	if err != nil {
		return false
	}
	return cameraBindingsMatchScope(scope, bindings)
}

func (s *Server) cameraMatchesAlarm(ctx context.Context, tenantID, cameraID string, alarm model.Alarm) bool {
	floorID, buildingID, unitID := s.resolveAlarmLocation(ctx, alarm)
	linked, err := s.cameras.MatchAlarmCameras(ctx, tenantID, alarm.DeviceID, floorID, buildingID, unitID)
	if err != nil {
		return false
	}
	for _, item := range linked {
		if item.ID == cameraID {
			return true
		}
	}
	return false
}

func (s *Server) loadAccessibleCamera(w http.ResponseWriter, r *http.Request) (cameras.Camera, bool) {
	if !s.requireCameras(w) {
		return cameras.Camera{}, false
	}
	tenant := claims(r).TenantID
	cam, err := s.cameras.GetCamera(r.Context(), tenant, r.PathValue("id"))
	if err != nil {
		s.cameraProblem(w, r, err, "读取摄像头失败")
		return cameras.Camera{}, false
	}
	if !s.cameraAccessible(r.Context(), tenant, cam) {
		problem(w, 404, "摄像头不存在")
		return cameras.Camera{}, false
	}
	return cam, true
}

func (s *Server) authenticatePlayToken(w http.ResponseWriter, r *http.Request) (cameras.PlayTokenClaims, bool) {
	if !s.requireCameras(w) {
		return cameras.PlayTokenClaims{}, false
	}
	if !s.cameras.MediaConfigured() {
		problem(w, 503, cameras.ErrMediaUnavailable.Error())
		return cameras.PlayTokenClaims{}, false
	}
	tk, err := s.cameras.VerifyPlayToken(strings.TrimSpace(r.URL.Query().Get("token")))
	if err != nil {
		problem(w, 401, err.Error())
		return cameras.PlayTokenClaims{}, false
	}
	return tk, true
}

func requireAllDeviceScope(w http.ResponseWriter, r *http.Request) bool {
	if scope, ok := devicescope.FromContext(r.Context()); ok && !scope.All {
		problemCode(w, http.StatusForbidden, codeDeviceScopeDenied, "该操作需要可访问全部设备的账户")
		return false
	}
	return true
}

// --- GB/T 28181 Devices ---

func (s *Server) listGBDevices(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) {
		return
	}
	tenant := claims(r).TenantID
	items, err := s.cameras.ListGBDevices(r.Context(), tenant)
	if err != nil {
		s.cameraProblem(w, r, err, "读取国标设备列表失败")
		return
	}
	if scope, ok := devicescope.FromContext(r.Context()); ok && !scope.All {
		filtered := make([]cameras.GBDevice, 0, len(items))
		for _, item := range items {
			if item.SiteID != "" && scope.Units[item.SiteID] {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	cfg := s.cameras.Config()
	write(w, 200, map[string]any{
		"items": items,
		"sipInfo": map[string]any{
			"enabled":   s.cameras.GB28181Configured(),
			"sipId":     cfg.SIPID,
			"sipDomain": cfg.SIPDomain,
			"sipHost":   cfg.SIPHost,
			"sipPort":   cfg.SIPPort,
		},
	})
}

func (s *Server) saveGBDevice(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	var in cameras.SaveGBDeviceInput
	if decode(w, r, &in) != nil {
		return
	}
	if id := r.PathValue("id"); id != "" {
		in.ID = id
	}
	saved, err := s.cameras.SaveGBDevice(r.Context(), claims(r).TenantID, in)
	if err != nil {
		s.cameraProblem(w, r, err, "保存国标设备失败")
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	write(w, status, saved)
}

func (s *Server) deleteGBDevice(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	if err := s.cameras.DeleteGBDevice(r.Context(), claims(r).TenantID, r.PathValue("id")); err != nil {
		s.cameraProblem(w, r, err, "删除国标设备失败")
		return
	}
	write(w, 200, map[string]bool{"deleted": true})
}

func (s *Server) syncGBCatalog(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	if err := s.cameras.SyncGBCatalog(r.Context(), claims(r).TenantID, r.PathValue("id")); err != nil {
		s.cameraProblem(w, r, err, "同步国标通道目录失败")
		return
	}
	write(w, 200, map[string]any{"status": "sent", "message": "已下发目录查询指令，通道将自动同步"})
}

// --- Cameras ---

func (s *Server) listCameras(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) {
		return
	}
	q := r.URL.Query()
	tenant := claims(r).TenantID
	items, err := s.cameras.ListCameras(r.Context(), cameras.CameraFilter{
		TenantID:   tenant,
		SiteID:     strings.TrimSpace(q.Get("siteId")),
		BuildingID: strings.TrimSpace(q.Get("buildingId")),
		FloorID:    strings.TrimSpace(q.Get("floorId")),
		AccessType: strings.TrimSpace(q.Get("accessType")),
		GBDeviceID: strings.TrimSpace(q.Get("gbDeviceId")),
		Keyword:    strings.TrimSpace(q.Get("q")),
	})
	if err != nil {
		s.cameraProblem(w, r, err, "读取摄像头列表失败")
		return
	}
	if scope, ok := devicescope.FromContext(r.Context()); ok && !scope.All {
		// Batch-load tenant bindings once instead of querying per camera (avoids N+1).
		allBindings, err := s.cameras.ListTenantBindings(r.Context(), tenant)
		if err != nil {
			s.cameraProblem(w, r, err, "读取摄像头联动绑定失败")
			return
		}
		byCam := make(map[string][]cameras.CameraBinding, len(allBindings))
		for _, b := range allBindings {
			byCam[b.CameraID] = append(byCam[b.CameraID], b)
		}
		filtered := make([]cameras.Camera, 0, len(items))
		for _, cam := range items {
			if scope.Tenant == tenant && ((cam.SiteID != "" && scope.Units[cam.SiteID]) || cameraBindingsMatchScope(scope, byCam[cam.ID])) {
				filtered = append(filtered, cam)
			}
		}
		items = filtered
	}
	write(w, 200, map[string]any{
		"items":           items,
		"mediaConfigured": s.cameras.MediaConfigured(),
		"gb28181Enabled":  s.cameras.GB28181Configured(),
	})
}

func (s *Server) getCamera(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.loadAccessibleCamera(w, r)
	if !ok {
		return
	}
	write(w, 200, cam)
}

func (s *Server) saveCamera(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	var in cameras.SaveCameraInput
	if decode(w, r, &in) != nil {
		return
	}
	if id := r.PathValue("id"); id != "" {
		in.ID = id
	}
	saved, err := s.cameras.SaveCamera(r.Context(), claims(r).TenantID, in)
	if err != nil {
		s.cameraProblem(w, r, err, "保存摄像头失败")
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	write(w, status, saved)
}

func (s *Server) deleteCamera(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	if err := s.cameras.DeleteCamera(r.Context(), claims(r).TenantID, r.PathValue("id")); err != nil {
		s.cameraProblem(w, r, err, "删除摄像头失败")
		return
	}
	write(w, 200, map[string]bool{"deleted": true})
}

func (s *Server) testCamera(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	cam, err := s.cameras.TestCamera(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		s.cameraProblem(w, r, err, "测试摄像头连通性失败")
		return
	}
	write(w, 200, cam)
}

// --- Camera Bindings ---

func (s *Server) listCameraBindings(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.loadAccessibleCamera(w, r)
	if !ok {
		return
	}
	items, err := s.cameras.ListBindings(r.Context(), claims(r).TenantID, cam.ID)
	if err != nil {
		s.cameraProblem(w, r, err, "读取摄像头联动绑定失败")
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) replaceCameraBindings(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) || !requireAllDeviceScope(w, r) {
		return
	}
	var in struct {
		Bindings []cameras.BindingInput `json:"bindings"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	items, err := s.cameras.ReplaceBindings(r.Context(), claims(r).TenantID, r.PathValue("id"), in.Bindings)
	if err != nil {
		s.cameraProblem(w, r, err, "保存摄像头联动绑定失败")
		return
	}
	write(w, 200, map[string]any{"items": items})
}

// --- Alarm Linkage & Play Session ---

func (s *Server) resolveAlarmLocation(ctx context.Context, alarm model.Alarm) (floorID, buildingID, unitID string) {
	if alarm.Location != nil {
		return alarm.Location.FloorID, alarm.Location.BuildingID, alarm.Location.UnitID
	}
	if s.sites == nil {
		return "", "", ""
	}
	if loc := s.sites.AlarmLocation(ctx, alarm.TenantID, alarm.DeviceID, alarm.ComponentID); loc != nil {
		return loc.FloorID, loc.BuildingID, loc.UnitID
	}
	return "", "", ""
}

func (s *Server) alarmLinkedCameras(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) {
		return
	}
	tenant := claims(r).TenantID
	alarm, err := s.engine.Repo.GetAlarm(r.Context(), tenant, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, devicescope.ErrDenied) {
			scopeDenied(w, r, "无权访问该设备的告警")
			return
		}
		problem(w, 404, "告警不存在")
		return
	}
	floorID, buildingID, unitID := s.resolveAlarmLocation(r.Context(), alarm)
	linked, err := s.cameras.MatchAlarmCameras(r.Context(), tenant, alarm.DeviceID, floorID, buildingID, unitID)
	if err != nil {
		s.cameraProblem(w, r, err, "查询告警联动摄像头失败")
		return
	}
	write(w, 200, map[string]any{
		"alarmId":         alarm.ID,
		"deviceId":        alarm.DeviceID,
		"items":           linked,
		"mediaConfigured": s.cameras.MediaConfigured(),
	})
}

func (s *Server) startCameraPlaySession(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) {
		return
	}
	c := claims(r)
	camID := r.PathValue("id")
	var in struct {
		Profile string `json:"profile"`
		AlarmID string `json:"alarmId"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in)
	}
	cam, err := s.cameras.GetCamera(r.Context(), c.TenantID, camID)
	if err != nil {
		s.cameraProblem(w, r, err, "读取摄像头失败")
		return
	}
	allowed := s.cameraAccessible(r.Context(), c.TenantID, cam)
	if !allowed && strings.TrimSpace(in.AlarmID) != "" {
		if alarm, err := s.engine.Repo.GetAlarm(r.Context(), c.TenantID, strings.TrimSpace(in.AlarmID)); err == nil {
			allowed = s.cameraMatchesAlarm(r.Context(), c.TenantID, cam.ID, alarm)
		}
	}
	if !allowed {
		problem(w, 404, "摄像头不存在")
		return
	}
	session, err := s.cameras.StartPlaySession(r.Context(), c.TenantID, c.Username, cam.ID, in.Profile)
	if err != nil {
		s.cameraProblem(w, r, err, "发起实时视频播放失败")
		return
	}
	write(w, 200, session)
}

func (s *Server) controlCameraPTZ(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.loadAccessibleCamera(w, r)
	if !ok {
		return
	}
	var in struct {
		Command string `json:"command"`
		Speed   int    `json:"speed"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if err := s.cameras.ControlPTZ(r.Context(), claims(r).TenantID, cam.ID, in.Command, in.Speed); err != nil {
		s.cameraProblem(w, r, err, "云台控制失败")
		return
	}
	write(w, 200, map[string]any{"status": "sent", "command": in.Command})
}

func parseTimeParam(raw string, fallback time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, raw, model.ReportZone); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("时间格式无效，请使用 RFC3339 或 YYYY-MM-DD HH:MM:SS")
}

func (s *Server) listCameraRecordings(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.loadAccessibleCamera(w, r)
	if !ok {
		return
	}
	now := time.Now().In(model.ReportZone)
	start, err := parseTimeParam(r.URL.Query().Get("start"), now.Add(-24*time.Hour))
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	end, err := parseTimeParam(r.URL.Query().Get("end"), now)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	items, err := s.cameras.QueryRecordings(r.Context(), claims(r).TenantID, cam.ID, start, end)
	if err != nil {
		s.cameraProblem(w, r, err, "查询历史录像列表失败")
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) startCameraPlaybackSession(w http.ResponseWriter, r *http.Request) {
	cam, ok := s.loadAccessibleCamera(w, r)
	if !ok {
		return
	}
	var in struct {
		Start string `json:"start"`
		End   string `json:"end"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	now := time.Now().In(model.ReportZone)
	start, err := parseTimeParam(in.Start, now.Add(-1*time.Hour))
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	end, err := parseTimeParam(in.End, now)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	c := claims(r)
	session, err := s.cameras.StartPlaybackSession(r.Context(), c.TenantID, c.Username, cam.ID, start, end)
	if err != nil {
		s.cameraProblem(w, r, err, "发起录像回放失败")
		return
	}
	write(w, 200, session)
}

func (s *Server) loadAlarmCamera(w http.ResponseWriter, r *http.Request, tenantID, cameraID string, alarm model.Alarm) (cameras.Camera, bool) {
	cam, err := s.cameras.GetCamera(r.Context(), tenantID, cameraID)
	if err != nil {
		s.cameraProblem(w, r, err, "读取摄像头失败")
		return cameras.Camera{}, false
	}
	if !s.cameraAccessible(r.Context(), tenantID, cam) && !s.cameraMatchesAlarm(r.Context(), tenantID, cam.ID, alarm) {
		problem(w, 404, "摄像头不存在")
		return cameras.Camera{}, false
	}
	return cam, true
}

func (s *Server) recordAlarmCameraClip(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) {
		return
	}
	if s.engine.Archive == nil {
		problem(w, 503, "对象存储未配置，无法保存录像附件")
		return
	}
	c := claims(r)
	alarmID := r.PathValue("id")
	cameraID := r.PathValue("cameraId")
	alarm, err := s.engine.Repo.GetAlarm(r.Context(), c.TenantID, alarmID)
	if err == nil && alarm.Status == "CLOSED" {
		err = model.ErrAlarmClosed
	} else if err == nil && len(alarm.Attachments) >= model.MaxAlarmAttachments {
		err = model.ErrTooManyAttachments
	}
	if err != nil {
		s.attachmentProblem(w, r, err)
		return
	}
	cam, ok := s.loadAlarmCamera(w, r, c.TenantID, cameraID, alarm)
	if !ok {
		return
	}
	var in struct {
		Seconds int `json:"seconds"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in)
	}
	if in.Seconds <= 0 {
		in.Seconds = 30
	}
	if in.Seconds > 60 {
		in.Seconds = 60
	}
	tenantID, username := c.TenantID, c.Username
	onComplete := func(camMeta cameras.Camera, data []byte, clipErr error) {
		if clipErr != nil {
			s.log.Warn("alarm clip record finalize failed", "alarmId", alarmID, "cameraId", cameraID, "error", clipErr)
			return
		}
		contentType, ext, valid := attachmentType(data)
		if !valid {
			s.log.Warn("alarm clip record produced invalid mp4", "alarmId", alarmID, "cameraId", cameraID, "size", len(data))
			return
		}
		digest := sha256.Sum256(data)
		fileLabel := fmt.Sprintf("录像_%s_%s", camMeta.Name, time.Now().Format("20060102_150405"))
		att := model.AlarmAttachment{
			ID:          core.NewAlarmAttachmentID(),
			Name:        attachmentName(fileLabel, ext),
			ContentType: contentType,
			Size:        int64(len(data)),
			SHA256:      hex.EncodeToString(digest[:]),
		}
		saveCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		key := model.AlarmAttachmentKey(tenantID, alarmID, att.ID)
		if _, err := s.engine.Archive.PutObject(saveCtx, model.AlarmAttachmentBucket, key, bytes.NewReader(data), att.Size, contentType); err != nil {
			s.log.Error("store camera clip attachment failed", "alarmId", alarmID, "cameraId", cameraID, "error", err)
			return
		}
		if _, err := s.engine.AddAlarmAttachment(saveCtx, tenantID, alarmID, att, username); err != nil {
			s.engine.DeleteObjectLater(saveCtx, model.AlarmAttachmentBucket, key)
			s.log.Warn("add camera clip attachment failed", "alarmId", alarmID, "cameraId", cameraID, "error", err)
			return
		}
		s.log.Info("saved alarm clip attachment", "alarmId", alarmID, "cameraId", cameraID, "attachmentId", att.ID, "size", att.Size)
	}
	if err := s.cameras.StartAlarmClipRecord(r.Context(), tenantID, cam.ID, in.Seconds, model.MaxAlarmAttachmentSize, onComplete); err != nil {
		s.cameraProblem(w, r, err, "启动报警短录像失败")
		return
	}
	write(w, 200, map[string]any{"status": "recording", "seconds": in.Seconds})
}

// --- Media Proxies (WebRTC SDP & WS/HTTP-FLV) ---

func (s *Server) cameraStreamWebRTC(w http.ResponseWriter, r *http.Request) {
	tk, ok := s.authenticatePlayToken(w, r)
	if !ok {
		return
	}
	offerSDP, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
	if err != nil || len(bytes.TrimSpace(offerSDP)) == 0 {
		problem(w, 400, "缺少 WebRTC SDP Offer")
		return
	}
	body, statusCode, err := s.cameras.ZLM().WebRTCPlay(r.Context(), tk.App, tk.Stream, offerSDP)
	if err != nil {
		s.cameraProblem(w, r, err, "WebRTC 信令交互失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(statusCode)
	_, _ = w.Write(body)
}

var flvProxyClient = &http.Client{Timeout: 0}

func (s *Server) wsOriginAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	for _, allowed := range s.cfg.CORSAllowedOrigins {
		if strings.EqualFold(strings.TrimSpace(allowed), origin) {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if s.cfg.DevMode {
		host := strings.ToLower(u.Hostname())
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

func (s *Server) cameraStreamFLV(w http.ResponseWriter, r *http.Request) {
	tk, ok := s.authenticatePlayToken(w, r)
	if !ok {
		return
	}
	// Disable server write deadline for long-lived live streams.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	if websocket.IsWebSocketUpgrade(r) {
		upgrader := websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 32768,
			CheckOrigin:     s.wsOriginAllowed,
		}
		clientConn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer clientConn.Close()
		clientConn.SetReadLimit(4096)

		upstreamURL := s.cameras.ZLM().InternalWSFLVURL(tk.App, tk.Stream)
		dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
		upConn, _, err := dialer.DialContext(r.Context(), upstreamURL, nil)
		if err != nil {
			_ = clientConn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "upstream stream unavailable"), time.Now().Add(2*time.Second))
			return
		}
		defer upConn.Close()

		errCh := make(chan error, 2)
		go func() {
			for {
				mt, msg, err := upConn.ReadMessage()
				if err != nil {
					errCh <- err
					return
				}
				if err := clientConn.WriteMessage(mt, msg); err != nil {
					errCh <- err
					return
				}
			}
		}()
		go func() {
			for {
				if _, _, err := clientConn.ReadMessage(); err != nil {
					errCh <- err
					return
				}
			}
		}()
		<-errCh
		return
	}

	// Plain HTTP-FLV fallback proxy
	upstreamURL := s.cameras.ZLM().InternalFLVURL(tk.App, tk.Stream)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upstreamURL, nil)
	if err != nil {
		s.fail(w, r, err, "创建流代理请求失败")
		return
	}
	resp, err := flvProxyClient.Do(req)
	if err != nil {
		problem(w, 502, "拉取 FLV 实时流失败")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		problem(w, resp.StatusCode, "实时流尚未就绪")
		return
	}
	w.Header().Set("Content-Type", "video/x-flv")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	buf := make([]byte, 32*1024)
	flusher, _ := w.(http.Flusher)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}

// --- Snapshot directly into Alarm Attachments ---

func (s *Server) captureAlarmCameraSnapshot(w http.ResponseWriter, r *http.Request) {
	if !s.requireCameras(w) {
		return
	}
	if s.engine.Archive == nil {
		problem(w, 503, "对象存储未配置，无法保存抓拍附件")
		return
	}
	c := claims(r)
	alarmID := r.PathValue("id")
	cameraID := r.PathValue("cameraId")

	alarm, err := s.engine.Repo.GetAlarm(r.Context(), c.TenantID, alarmID)
	if err == nil && alarm.Status == "CLOSED" {
		err = model.ErrAlarmClosed
	} else if err == nil && len(alarm.Attachments) >= model.MaxAlarmAttachments {
		err = model.ErrTooManyAttachments
	}
	if err != nil {
		s.attachmentProblem(w, r, err)
		return
	}

	cam, ok := s.loadAlarmCamera(w, r, c.TenantID, cameraID, alarm)
	if !ok {
		return
	}

	data, camMeta, err := s.cameras.CaptureSnapshot(r.Context(), c.TenantID, cam.ID)
	if err != nil {
		s.cameraProblem(w, r, err, "摄像头抓拍失败")
		return
	}
	contentType, ext, ok := attachmentType(data)
	if !ok {
		problem(w, 502, "抓拍返回的数据不是有效图片")
		return
	}
	digest := sha256.Sum256(data)
	fileLabel := fmt.Sprintf("抓拍_%s_%s", camMeta.Name, time.Now().Format("20060102_150405"))
	att := model.AlarmAttachment{
		ID:          core.NewAlarmAttachmentID(),
		Name:        attachmentName(fileLabel, ext),
		ContentType: contentType,
		Size:        int64(len(data)),
		SHA256:      hex.EncodeToString(digest[:]),
	}
	key := model.AlarmAttachmentKey(c.TenantID, alarmID, att.ID)
	if _, err = s.engine.Archive.PutObject(r.Context(), model.AlarmAttachmentBucket, key, bytes.NewReader(data), att.Size, contentType); err != nil {
		s.log.ErrorContext(r.Context(), "store camera snapshot attachment failed", "alarmId", alarmID, "cameraId", cameraID, "error", err)
		problem(w, 502, "抓拍附件保存失败，请检查对象存储")
		return
	}
	alarm, err = s.engine.AddAlarmAttachment(r.Context(), c.TenantID, alarmID, att, c.Username)
	if err != nil {
		s.engine.DeleteObjectLater(r.Context(), model.AlarmAttachmentBucket, key)
		s.attachmentProblem(w, r, err)
		return
	}
	write(w, 200, alarm)
}

// --- ZLMediaKit Webhooks ---

func (s *Server) zlmHook(w http.ResponseWriter, r *http.Request) {
	if s.cameras == nil {
		write(w, 200, map[string]any{"code": 0, "msg": "ok"})
		return
	}
	if !s.cameras.VerifyWebhookSecret(r.URL.Query().Get("secret")) {
		problem(w, 401, "invalid webhook secret")
		return
	}
	var payload struct {
		App      string `json:"app"`
		Stream   string `json:"stream"`
		StreamID string `json:"stream_id"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&payload)

	switch r.PathValue("event") {
	case "on_stream_none_reader":
		shouldClose := s.cameras.HandleZLMStreamNoneReader(r.Context(), payload.App, payload.Stream)
		write(w, 200, map[string]any{"code": 0, "close": shouldClose})
	case "on_rtp_server_timeout":
		streamID := payload.StreamID
		if streamID == "" {
			streamID = payload.Stream
		}
		s.cameras.HandleZLMRTPTimeout(r.Context(), streamID)
		write(w, 200, map[string]any{"code": 0, "msg": "ok"})
	default:
		write(w, 200, map[string]any{"code": 0, "msg": "ok"})
	}
}
