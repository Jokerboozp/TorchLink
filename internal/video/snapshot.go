package video

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

// CapturedSnapshot is a single still image fetched via ZLMediaKit when an
// alarm occurs on a device bound to a camera.
type CapturedSnapshot struct {
	CameraID    string
	CameraName  string
	Data        []byte
	ContentType string
}

const (
	defaultAlarmSnapTimeout = 8 * time.Second
	defaultAlarmSnapCameras = 2
)

// CaptureCameraSnapshot asks ZLMediaKit to grab one still frame from cameraID's
// validated live source. It returns an error when the live module is disabled,
// unhealthy, or the camera has no RTSP/ONVIF stream URL configured.
func (s *Service) CaptureCameraSnapshot(ctx context.Context, tenant, cameraID string) ([]byte, string, error) {
	if s == nil || !s.active() {
		return nil, "", ErrNotDeployed
	}
	if err := s.ready(ctx); err != nil {
		return nil, "", err
	}
	cfg, err := s.store.GetCameraLiveConfig(ctx, tenant, cameraID)
	if err != nil {
		return nil, "", err
	}
	if !liveConfigured(cfg) || cfg.AccessMode == accessGB {
		return nil, "", ErrNotConfigured
	}
	// Prefer sub-stream for faster frame capture; source() falls back to main
	// stream and re-validates CIDR/port allowlists before handing to ZLM.
	spec, _, err := s.source(ctx, tenant, cameraID, cfg, "sub")
	if err != nil {
		return nil, "", err
	}
	if spec.URL == "" {
		return nil, "", ErrNotConfigured
	}
	snapCtx, cancel := context.WithTimeout(ctx, defaultAlarmSnapTimeout)
	defer cancel()
	return s.media.GetSnap(snapCtx, spec.URL, spec.Cred, defaultAlarmSnapTimeout)
}

// CaptureDeviceSnapshots grabs up to maxCount snapshots from cameras associated
// with an alarming device. Failures on individual cameras are logged and skipped.
func (s *Service) CaptureDeviceSnapshots(ctx context.Context, tenant string, cameras []model.VideoCameraMapping, maxCount int) []CapturedSnapshot {
	if s == nil || !s.active() || len(cameras) == 0 {
		return nil
	}
	if err := s.ready(ctx); err != nil {
		return nil
	}
	if maxCount <= 0 {
		maxCount = defaultAlarmSnapCameras
	}
	var out []CapturedSnapshot
	for _, cam := range cameras {
		if len(out) >= maxCount {
			break
		}
		if ctx.Err() != nil {
			break
		}
		data, contentType, err := s.CaptureCameraSnapshot(ctx, tenant, cam.CameraID)
		if err != nil {
			if !errors.Is(err, ErrNotConfigured) && !errors.Is(err, ErrModuleDisabled) && !errors.Is(err, ErrNotDeployed) && s.log != nil {
				s.log.Warn("alarm camera snapshot failed", "tenant", tenant, "cameraId", cam.CameraID, "error", err)
			}
			continue
		}
		name := strings.TrimSpace(cam.CameraName)
		if name == "" {
			name = cam.CameraID
		}
		out = append(out, CapturedSnapshot{
			CameraID:    cam.CameraID,
			CameraName:  name,
			Data:        data,
			ContentType: contentType,
		})
	}
	return out
}

// SnapshotAttachmentName builds a stable, safe filename for an alarm snapshot.
func SnapshotAttachmentName(cameraID, cameraName, contentType string) string {
	ext := ".jpg"
	if contentType == "image/png" {
		ext = ".png"
	}
	base := strings.TrimSpace(cameraName)
	if base == "" {
		base = cameraID
	}
	base = strings.NewReplacer("/", "_", "\\", "_", ":", "_", "\r", "", "\n", "").Replace(base)
	return fmt.Sprintf("告警抓拍_%s_%s%s", base, cameraID, ext)
}

// AlarmSnapshotHandler subscribes to TopicAlarmReported and best-effort captures
// snapshots from cameras bound to the alarming device. It always returns nil so
// camera or media-server issues never block or dead-letter alarm events.
func AlarmSnapshotHandler(
	videoSvc func() *Service,
	listCameras func(ctx context.Context, tenant, deviceID string) ([]model.VideoCameraMapping, error),
	attach func(ctx context.Context, alarm model.Alarm, snap CapturedSnapshot) error,
	log *slog.Logger,
) ports.Handler {
	return func(ctx context.Context, payload []byte) error {
		svc := videoSvc()
		if svc == nil || !svc.active() {
			return nil
		}
		var alarm model.Alarm
		if err := json.Unmarshal(payload, &alarm); err != nil || alarm.TenantID == "" || alarm.ID == "" || alarm.DeviceID == "" {
			return nil
		}
		cameras, err := listCameras(ctx, alarm.TenantID, alarm.DeviceID)
		if err != nil || len(cameras) == 0 {
			return nil
		}
		snaps := svc.CaptureDeviceSnapshots(ctx, alarm.TenantID, cameras, defaultAlarmSnapCameras)
		for _, snap := range snaps {
			if err := attach(ctx, alarm, snap); err != nil && log != nil {
				log.Warn("attach alarm snapshot failed", "tenant", alarm.TenantID, "alarmId", alarm.ID, "cameraId", snap.CameraID, "error", err)
			}
		}
		return nil
	}
}
