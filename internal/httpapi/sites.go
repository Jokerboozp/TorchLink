package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"iot-platform/internal/devicescope"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/core"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"iot-platform/internal/sites"
)

const (
	sitePlanBucket = "iot-site-plans"
	maxSitePlan    = 20 << 20
	maxSiteImport  = 10 << 20
)

// siteService shares the engine's site service, so alarm locations and
// requests use one cache. An engine built without one (in tests) gets a
// separate service; alarms then carry no location.
func siteService(engine *core.Engine) *sites.Service {
	if svc, ok := engine.Locator.(*sites.Service); ok {
		return svc
	}
	return sites.New(engine.Repo)
}

var siteRouteActions = map[string]string{
	"POST /api/v1/sites/units":           "新增单位",
	"PUT /api/v1/sites/units/:id":        "编辑单位",
	"DELETE /api/v1/sites/units/:id":     "删除单位",
	"POST /api/v1/sites/buildings":       "新增建筑",
	"PUT /api/v1/sites/buildings/:id":    "编辑建筑",
	"DELETE /api/v1/sites/buildings/:id": "删除建筑",
	"POST /api/v1/sites/floors":          "新增楼层",
	"PUT /api/v1/sites/floors/:id":       "编辑楼层",
	"DELETE /api/v1/sites/floors/:id":    "删除楼层",
	"POST /api/v1/sites/points":          "新增设备点位",
	"PUT /api/v1/sites/points/:id":       "编辑设备点位",
	"DELETE /api/v1/sites/points/:id":    "删除设备点位",
	"PUT /api/v1/sites/floors/:id/plan":  "上传楼层平面图",
	"POST /api/v1/sites/import":          "批量导入单位与点位",
}

func siteRouteAction(method, path string) string {
	return siteRouteActions[method+" "+path]
}

func (s *Server) siteRoutes() {
	s.router.GET("/api/v1/sites", s.authorize("viewer"), s.endpoint(s.listSites))
	s.router.GET("/api/v1/sites/import-template", s.authorize("viewer"), s.endpoint(s.siteImportTemplate))
	s.router.POST("/api/v1/sites/import", s.authorize("operator"), s.endpoint(s.importSites))
	for _, kind := range []string{"units", "buildings", "floors", "points"} {
		s.router.POST("/api/v1/sites/"+kind, s.authorize("operator"), s.endpoint(s.saveSite(kind)))
		s.router.PUT("/api/v1/sites/"+kind+"/:id", s.authorize("operator"), s.endpoint(s.saveSite(kind), "id"))
		s.router.DELETE("/api/v1/sites/"+kind+"/:id", s.authorize("operator"), s.endpoint(s.deleteSite(kind), "id"))
	}
	s.router.PUT("/api/v1/sites/floors/:id/plan", s.authorize("operator"), s.endpoint(s.uploadFloorPlan, "id"))
	s.router.GET("/api/v1/sites/floors/:id/plan", s.authorize("viewer"), s.endpoint(s.floorPlan, "id"))
	s.router.GET("/api/v1/sites/floors/:id/monitor", s.authorize("viewer"), s.endpoint(s.floorMonitor, "id"))
	s.router.GET("/api/v1/alarms/:id/location-plan", s.authorize("viewer"), s.endpoint(s.alarmLocationPlan, "id"))
}

func (s *Server) siteError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, devicescope.ErrDenied):
		scopeDenied(w, r, err.Error())
	case errors.Is(err, sites.ErrValidation):
		problem(w, 422, err.Error())
	case errors.Is(err, sites.ErrNotFound):
		problem(w, 404, err.Error())
	case errors.Is(err, sites.ErrConflict):
		problem(w, 409, err.Error())
	default:
		s.fail(w, r, err, "单位建筑数据读取或保存失败，请稍后重试")
	}
}

type sitePointView struct {
	model.SitePoint
	DeviceName string `json:"deviceName,omitempty"`
}

// listSites returns the tenant's units, buildings and floors, and the points
// of devices the caller may see.
func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	state, err := s.sites.Snapshot(r.Context(), tenant)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	state.Units, state.Buildings, state.Floors = append([]model.SiteUnit(nil), state.Units...), append([]model.SiteBuilding(nil), state.Buildings...), append([]model.SiteFloor(nil), state.Floors...)
	points := []model.SitePoint{}
	ids, seen := []string{}, map[string]bool{}
	for _, p := range state.Points {
		if devicescope.Allowed(r.Context(), tenant, p.DeviceID) {
			points = append(points, p)
			if !seen[p.DeviceID] {
				seen[p.DeviceID] = true
				ids = append(ids, p.DeviceID)
			}
		}
	}
	state.Points = points
	sites.SortState(&state)
	// The IDs are already limited to the caller's scope.
	devicesByID, err := loadDevicesByIDs(r.Context(), s.unscopedRepo(), tenant, ids)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	views := make([]sitePointView, len(state.Points))
	for i, p := range state.Points {
		views[i] = sitePointView{SitePoint: p, DeviceName: devicesByID[p.DeviceID].Name}
	}
	write(w, 200, map[string]any{"revision": state.Revision, "units": state.Units, "buildings": state.Buildings, "floors": state.Floors, "points": views})
}

// checkPointDevice requires an existing device within the caller's scope.
func (s *Server) checkPointDevice(r *http.Request, deviceID string) error {
	tenant := claims(r).TenantID
	if !devicescope.Allowed(r.Context(), tenant, deviceID) {
		return devicescope.ErrDenied
	}
	if _, err := s.engine.Repo.GetManagedDevice(r.Context(), tenant, deviceID); err != nil {
		return devicescope.ErrDenied
	}
	return nil
}

func (s *Server) saveSite(kind string) endpointHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		c := claims(r)
		id := r.PathValue("id")
		var result any
		var err error
		switch kind {
		case "units":
			var in model.SiteUnit
			if decode(w, r, &in) != nil {
				return
			}
			in.ID = id
			result, err = s.sites.SaveUnit(r.Context(), c.TenantID, c.Username, in)
		case "buildings":
			var in model.SiteBuilding
			if decode(w, r, &in) != nil {
				return
			}
			in.ID = id
			result, err = s.sites.SaveBuilding(r.Context(), c.TenantID, c.Username, in)
		case "floors":
			var in model.SiteFloor
			if decode(w, r, &in) != nil {
				return
			}
			in.ID = id
			result, err = s.sites.SaveFloor(r.Context(), c.TenantID, c.Username, in)
		case "points":
			var in model.SitePoint
			if decode(w, r, &in) != nil {
				return
			}
			in.ID = id
			in.DeviceID = strings.TrimSpace(in.DeviceID)
			if err = s.checkPointDevice(r, in.DeviceID); err == nil && id != "" {
				err = s.checkExistingPoint(r, id)
			}
			if err == nil {
				result, err = s.sites.SavePoint(r.Context(), c.TenantID, c.Username, in)
			}
		}
		if err != nil {
			s.siteError(w, r, err)
			return
		}
		targetID := id
		if targetID == "" {
			targetID = siteRecordID(result)
		}
		s.audit(r, "site.save", strings.TrimSuffix(kind, "s"), targetID, nil)
		status := http.StatusOK
		if id == "" {
			status = http.StatusCreated
		}
		write(w, status, result)
	}
}

func siteRecordID(v any) string {
	switch record := v.(type) {
	case model.SiteUnit:
		return record.ID
	case model.SiteBuilding:
		return record.ID
	case model.SiteFloor:
		return record.ID
	case model.SitePoint:
		return record.ID
	}
	return ""
}

// checkExistingPoint keeps a limited user from moving or deleting the point
// of a device outside their scope.
func (s *Server) checkExistingPoint(r *http.Request, id string) error {
	state, err := s.sites.Snapshot(r.Context(), claims(r).TenantID)
	if err != nil {
		return err
	}
	for _, p := range state.Points {
		if p.ID == id && !devicescope.Allowed(r.Context(), claims(r).TenantID, p.DeviceID) {
			return devicescope.ErrDenied
		}
	}
	return nil
}

func (s *Server) deleteSite(kind string) endpointHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		c := claims(r)
		id := r.PathValue("id")
		version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if err != nil || version < 1 {
			problem(w, http.StatusUnprocessableEntity, "请提供当前记录版本后重试")
			return
		}
		switch kind {
		case "units":
			err = s.sites.DeleteUnit(r.Context(), c.TenantID, id, version)
		case "buildings":
			err = s.sites.DeleteBuilding(r.Context(), c.TenantID, id, version)
		case "floors":
			var plan *model.FloorPlan
			if plan, err = s.sites.DeleteFloor(r.Context(), c.TenantID, id, version); err == nil && plan != nil {
				s.removeFloorPlan(r, id, plan)
			}
		case "points":
			if err = s.checkExistingPoint(r, id); err == nil {
				_, err = s.sites.DeletePoint(r.Context(), c.TenantID, id, version)
			}
		}
		if err != nil {
			s.siteError(w, r, err)
			return
		}
		s.audit(r, "site.delete", strings.TrimSuffix(kind, "s"), id, nil)
		write(w, 200, map[string]bool{"success": true})
	}
}

func floorPlanKey(tenant, floorID string, plan model.FloorPlan) string {
	ext := ".png"
	if plan.ContentType == "image/jpeg" {
		ext = ".jpg"
	}
	return fmt.Sprintf("%s/floors/%s/%s%s", tenant, floorID, plan.SHA256, ext)
}

func (s *Server) removeFloorPlan(r *http.Request, floorID string, plan *model.FloorPlan) {
	if deleter, ok := s.engine.Archive.(ports.ObjectDeleter); ok {
		_ = deleter.DeleteObject(r.Context(), sitePlanBucket, floorPlanKey(claims(r).TenantID, floorID, *plan))
	}
}

// uploadFloorPlan accepts a PNG or JPEG floor plan of up to 20 MiB.
func (s *Server) uploadFloorPlan(w http.ResponseWriter, r *http.Request) {
	if s.engine.Archive == nil {
		problem(w, 503, "对象存储未配置，无法保存平面图")
		return
	}
	version, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if err != nil || version < 1 {
		problem(w, http.StatusUnprocessableEntity, "请提供当前楼层版本后重试")
		return
	}
	data, _, ok := readUpload(w, r, maxSitePlan, "平面图不能超过 20 MiB")
	if !ok {
		return
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		problem(w, 422, "平面图须为 PNG 或 JPEG 图片")
		return
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 16000 || config.Height > 16000 {
		problem(w, 422, "平面图尺寸须在 16000×16000 像素以内")
		return
	}
	digest := sha256.Sum256(data)
	plan := model.FloorPlan{ContentType: "image/" + format, SHA256: hex.EncodeToString(digest[:]), Size: int64(len(data)), Width: config.Width, Height: config.Height}
	c := claims(r)
	id := r.PathValue("id")
	if _, err = s.engine.Archive.PutObject(r.Context(), sitePlanBucket, floorPlanKey(c.TenantID, id, plan), bytes.NewReader(data), int64(len(data)), plan.ContentType); err != nil {
		s.log.ErrorContext(r.Context(), "store floor plan failed", "floorId", id, "error", err)
		problem(w, 502, "平面图保存失败，请检查对象存储")
		return
	}
	floor, previous, err := s.sites.SetFloorPlan(r.Context(), c.TenantID, c.Username, id, version, plan)
	if err != nil {
		s.engine.DeleteObjectLater(r.Context(), sitePlanBucket, floorPlanKey(c.TenantID, id, plan))
		s.siteError(w, r, err)
		return
	}
	if previous != nil && previous.SHA256 != plan.SHA256 {
		s.removeFloorPlan(r, id, previous)
	}
	s.audit(r, "site.floor-plan", "floor", id, map[string]any{"sha256": plan.SHA256, "size": plan.Size})
	write(w, 200, floor)
}

// readUpload reads the multipart "file" field of at most limit bytes.
func readUpload(w http.ResponseWriter, r *http.Request, limit int64, tooLarge string) ([]byte, string, bool) {
	extendReadDeadline(w, 2*time.Minute)
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			problem(w, http.StatusRequestEntityTooLarge, tooLarge)
		} else {
			problem(w, 400, "请以 multipart 表单上传文件")
		}
		return nil, "", false
	}
	defer r.MultipartForm.RemoveAll()
	f, h, err := r.FormFile("file")
	if err != nil {
		problem(w, http.StatusUnprocessableEntity, "请选择文件")
		return nil, "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		problem(w, http.StatusRequestEntityTooLarge, tooLarge)
		return nil, "", false
	}
	return data, h.Filename, true
}

func (s *Server) writeFloorPlan(w http.ResponseWriter, r *http.Request, tenant string, floor model.SiteFloor) {
	if floor.Plan == nil || s.engine.Archive == nil {
		problem(w, 404, "该楼层没有平面图")
		return
	}
	reader, err := s.engine.Archive.GetObject(r.Context(), sitePlanBucket, floorPlanKey(tenant, floor.ID, *floor.Plan))
	if err != nil {
		problem(w, 404, "平面图文件不存在")
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", floor.Plan.ContentType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("ETag", `"`+floor.Plan.SHA256+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = io.Copy(w, io.LimitReader(reader, maxSitePlan))
}

func (s *Server) floorPlan(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	state, err := s.sites.Snapshot(r.Context(), tenant)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	for _, floor := range state.Floors {
		if floor.ID == r.PathValue("id") {
			s.writeFloorPlan(w, r, tenant, floor)
			return
		}
	}
	problem(w, 404, "楼层不存在")
}

// alarmLocationPlan serves the floor plan of an alarm's location to anyone
// who may read the alarm, without the sites menu.
func (s *Server) alarmLocationPlan(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	alarm, err := s.engine.Repo.GetAlarm(r.Context(), tenant, r.PathValue("id"))
	if err != nil {
		problem(w, 404, "告警不存在")
		return
	}
	state, err := s.sites.Snapshot(r.Context(), tenant)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	location := alarm.Location
	if location == nil {
		location = sites.Locate(state, alarm.DeviceID, alarm.ComponentID)
	}
	if location == nil || location.FloorID == "" {
		problem(w, 404, "告警没有楼层位置")
		return
	}
	for _, floor := range state.Floors {
		if floor.ID == location.FloorID {
			s.writeFloorPlan(w, r, tenant, floor)
			return
		}
	}
	problem(w, 404, "楼层已删除")
}

func (s *Server) siteImportTemplate(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="site-import-template.csv"`)
	_, _ = io.WriteString(w, "\ufeff"+strings.Join(sites.ImportColumns, ",")+"\n"+"示例大厦物业,DW-001,示例路 1 号,1 号楼,3F,3,smoke-0301,,三层东侧走廊\n")
}

func (s *Server) importSites(w http.ResponseWriter, r *http.Request) {
	data, filename, ok := readUpload(w, r, maxSiteImport, "导入文件不能超过 10 MiB")
	if !ok {
		return
	}
	rows, err := sites.ParseImport(filename, data)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	c := claims(r)
	deviceIDs := make([]string, 0, len(rows))
	seenDevices := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(row.DeviceID)
		if id == "" || !devicescope.Allowed(r.Context(), c.TenantID, id) {
			continue
		}
		if _, dup := seenDevices[id]; dup {
			continue
		}
		seenDevices[id] = struct{}{}
		deviceIDs = append(deviceIDs, id)
	}
	allowedDevices, err := loadDevicesByIDs(r.Context(), s.engine.Repo, c.TenantID, deviceIDs)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	result, err := s.sites.Import(r.Context(), c.TenantID, c.Username, rows, func(deviceID string) bool {
		_, ok := allowedDevices[deviceID]
		return ok
	})
	if err != nil {
		if errors.Is(err, sites.ErrValidation) && len(result.Errors) > 0 {
			write(w, 422, map[string]any{"detail": err.Error(), "status": 422, "title": "Unprocessable Entity", "result": result})
			return
		}
		s.siteError(w, r, err)
		return
	}
	s.audit(r, "site.import", "site", "", map[string]any{"rows": result.Rows, "pointsCreated": result.PointsCreated, "pointsUpdated": result.PointsUpdated})
	write(w, 200, result)
}

func (s *Server) floorMonitor(w http.ResponseWriter, r *http.Request) {
	tenant := claims(r).TenantID
	floorID := strings.TrimSpace(r.PathValue("id"))
	state, err := s.sites.Snapshot(r.Context(), tenant)
	if err != nil {
		s.siteError(w, r, err)
		return
	}
	var floor *model.SiteFloor
	for i := range state.Floors {
		if state.Floors[i].ID == floorID {
			f := state.Floors[i]
			floor = &f
			break
		}
	}
	if floor == nil {
		problem(w, http.StatusNotFound, "楼层不存在")
		return
	}
	var buildingName, unitName string
	for _, b := range state.Buildings {
		if b.ID == floor.BuildingID {
			buildingName = b.Name
			for _, u := range state.Units {
				if u.ID == b.UnitID {
					unitName = u.Name
					break
				}
			}
			break
		}
	}
	points := make([]model.SitePoint, 0)
	ids, seen := []string{}, map[string]bool{}
	placed := map[floorPointKey]string{}
	var allIDs []string
	seenAll := map[string]bool{}
	for _, p := range state.Points {
		if !devicescope.Allowed(r.Context(), tenant, p.DeviceID) {
			continue
		}
		placed[floorPointKey{p.DeviceID, p.ComponentID}] = p.FloorID
		if !seenAll[p.DeviceID] {
			seenAll[p.DeviceID] = true
			allIDs = append(allIDs, p.DeviceID)
		}
		if p.FloorID != floorID {
			continue
		}
		points = append(points, p)
		if !seen[p.DeviceID] {
			seen[p.DeviceID] = true
			ids = append(ids, p.DeviceID)
		}
	}

	deviceInfo := map[string]model.ManagedDevice{}
	deviceStates := map[string]model.DeviceState{}
	var (
		devErr, stErr, alarmErr error
		groups                  []ports.PointAlarms
		wg                      sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		var err error
		deviceInfo, err = loadDevicesByIDs(r.Context(), s.unscopedRepo(), tenant, ids)
		if err != nil {
			devErr = err
		}
	}()
	go func() {
		defer wg.Done()
		for start := 0; start < len(ids); start += 500 {
			end := min(start+500, len(ids))
			batch := ids[start:end]
			stMap, err := s.unscopedRepo().GetDeviceStatesByIDs(r.Context(), tenant, batch)
			if err != nil {
				stErr = err
				return
			}
			for k, v := range stMap {
				deviceStates[k] = v
			}
		}
	}()
	go func() {
		defer wg.Done()
		groups, alarmErr = s.engine.Repo.OpenPointAlarms(r.Context(), tenant, allIDs)
	}()
	wg.Wait()
	if err := errors.Join(devErr, stErr, alarmErr); err != nil {
		for _, first := range []error{devErr, stErr, alarmErr} {
			if first != nil {
				s.siteError(w, r, first)
				return
			}
		}
	}
	// Batch-load any parent gateways referenced by floor devices so disabled
	// gateway checks run in O(1) without per-point DB round trips.
	var missingGateways []string
	seenGW := map[string]bool{}
	for _, d := range deviceInfo {
		if d.GatewayID == "" || seenGW[d.GatewayID] {
			continue
		}
		if _, ok := deviceInfo[d.GatewayID]; ok {
			continue
		}
		seenGW[d.GatewayID] = true
		missingGateways = append(missingGateways, d.GatewayID)
	}
	if len(missingGateways) > 0 {
		gws, gwErr := loadDevicesByIDs(r.Context(), s.unscopedRepo(), tenant, missingGateways)
		if gwErr != nil {
			s.siteError(w, r, gwErr)
			return
		}
		for id, gw := range gws {
			deviceInfo[id] = gw
		}
	}
	floorCounts := map[string]int{}
	byPoint := map[floorPointKey]ports.PointAlarms{}
	for _, g := range groups {
		key := floorPointKey{g.Top.DeviceID, g.Top.ComponentID}
		if _, ok := placed[key]; !ok {
			key.component = ""
		}
		id := placed[key]
		if id == "" {
			continue
		}
		floorCounts[id] += g.Count
		if id != floorID {
			continue
		}
		cur := byPoint[key]
		if cur.Count == 0 || g.Top.HigherPriorityThan(cur.Top) {
			cur.Top = g.Top
		}
		cur.Count += g.Count
		byPoint[key] = cur
	}
	out, summary := buildFloorMonitorPoints(points, deviceInfo, deviceStates, byPoint, floorCounts[floorID])
	write(w, 200, map[string]any{
		"floor": map[string]any{
			"id":           floor.ID,
			"name":         floor.Name,
			"buildingId":   floor.BuildingID,
			"buildingName": buildingName,
			"unitName":     unitName,
			"hasPlan":      floor.Plan != nil,
			"version":      floor.Version,
		},
		"floorCounts": floorCounts, "summary": summary,
		"points": out,
	})
}

type floorPointKey struct{ device, component string }

type floorAlarmSummary struct {
	AlarmID         string `json:"alarmId"`
	AlarmType       string `json:"alarmType"`
	AlarmLevel      string `json:"alarmLevel"`
	Status          string `json:"status"`
	Content         string `json:"content"`
	LastTriggeredAt int64  `json:"lastTriggeredAt"`
}

type floorMonitorPoint struct {
	model.SitePoint
	DeviceName       string             `json:"deviceName,omitempty"`
	ProductID        string             `json:"productId,omitempty"`
	BusinessStatus   string             `json:"businessStatus"`
	LastSeenAt       int64              `json:"lastSeenAt,omitempty"`
	ActiveAlarmCount int                `json:"activeAlarmCount"`
	TopAlarm         *floorAlarmSummary `json:"topAlarm,omitempty"`
}

func buildFloorMonitorPoints(points []model.SitePoint, deviceInfo map[string]model.ManagedDevice, deviceStates map[string]model.DeviceState, byPoint map[floorPointKey]ports.PointAlarms, activeAlarms int) ([]floorMonitorPoint, map[string]int) {
	summary := map[string]int{"total": len(points), "online": 0, "offline": 0, "alarm": 0, "unknown": 0, "activeAlarms": activeAlarms}
	out := make([]floorMonitorPoint, len(points))
	for i, p := range points {
		key := floorPointKey{p.DeviceID, p.ComponentID}
		dev := deviceInfo[p.DeviceID]
		st := deviceStates[p.DeviceID]
		status := strings.ToUpper(strings.TrimSpace(st.BusinessStatus))
		gatewayDisabled := dev.GatewayID != "" && strings.EqualFold(deviceInfo[dev.GatewayID].Status, "DISABLED")
		if strings.EqualFold(dev.Status, "DISABLED") || gatewayDisabled {
			status = "OFFLINE"
		} else {
			if status == "ALARM" && byPoint[key].Count == 0 {
				status = "ONLINE"
				if st.DataStatus == "SILENT" {
					status = st.OfflineStatus()
				}
			}
			if byPoint[key].Count > 0 {
				status = "ALARM"
			}
		}
		switch status {
		case "ALARM":
			summary["alarm"]++
		case "ONLINE":
			summary["online"]++
		case "OFFLINE", "SUSPECTED_OFFLINE":
			summary["offline"]++
			status = "OFFLINE"
		default:
			status = "UNKNOWN"
			summary["unknown"]++
		}
		var top *floorAlarmSummary
		if g := byPoint[key]; g.Count > 0 {
			a := g.Top
			top = &floorAlarmSummary{AlarmID: a.ID, AlarmType: a.AlarmType, AlarmLevel: a.AlarmLevel, Status: a.Status, Content: a.Content, LastTriggeredAt: a.LastTriggeredAt}
		}
		out[i] = floorMonitorPoint{
			SitePoint:        p,
			DeviceName:       dev.Name,
			ProductID:        dev.ProductID,
			BusinessStatus:   status,
			LastSeenAt:       st.LastSeenAt,
			ActiveAlarmCount: byPoint[key].Count,
			TopAlarm:         top,
		}
	}
	return out, summary
}

// validUnitGrants keeps unit grants only for the selected scope and checks each unit.
func (s *Server) validUnitGrants(w http.ResponseWriter, r *http.Request, scope string, units []string) ([]string, bool) {
	if scope != "selected" || len(units) == 0 {
		return nil, true
	}
	state, err := s.sites.Snapshot(r.Context(), claims(r).TenantID)
	if err != nil {
		s.fail(w, r, err, "读取单位失败")
		return nil, false
	}
	known := map[string]bool{}
	for _, u := range state.Units {
		known[u.ID] = true
	}
	out := []string{}
	for _, id := range units {
		if !known[id] {
			problem(w, 422, "授权单位不存在")
			return nil, false
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, true
}
