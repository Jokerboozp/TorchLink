package video

import (
	"context"
	"encoding/json"
	"testing"

	"iot-platform/internal/model"
)

func TestAlarmSnapshotHandlerCapturesAndDegradesSafely(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if err := f.svc.SetModule(ctx, true, "admin"); err != nil {
		t.Fatal(err)
	}
	f.svc.checkHealth(ctx)

	cam := model.VideoCameraMapping{CameraID: "cam-1", TenantID: "t1", DeviceID: "dev-1", CameraName: "一楼消控室"}
	f.cameras["t1/cam-1"] = cam
	if _, err := f.svc.SaveConfig(ctx, "t1", cam.CameraID, LiveConfigInput{
		Enabled:       true,
		AccessMode:    "rtsp",
		MainStreamURL: "rtsp://10.0.10.20:554/main",
		SubStreamURL:  "rtsp://10.0.10.20:554/sub",
	}); err != nil {
		t.Fatal(err)
	}

	var captured []CapturedSnapshot
	handler := AlarmSnapshotHandler(
		func() *Service { return f.svc },
		func(_ context.Context, tenant, deviceID string) ([]model.VideoCameraMapping, error) {
			if tenant == "t1" && deviceID == "dev-1" {
				return []model.VideoCameraMapping{cam}, nil
			}
			return nil, nil
		},
		func(_ context.Context, alarm model.Alarm, snap CapturedSnapshot) error {
			captured = append(captured, snap)
			return nil
		},
		nil,
	)

	alarmBody, _ := json.Marshal(model.Alarm{ID: "al-1", TenantID: "t1", DeviceID: "dev-1", Status: "ACTIVE"})
	if err := handler(ctx, alarmBody); err != nil {
		t.Fatalf("handler returned error: %v", err)
	}
	if len(captured) != 1 || captured[0].CameraID != "cam-1" || captured[0].ContentType != "image/jpeg" || len(captured[0].Data) == 0 {
		t.Fatalf("unexpected captured snapshots: %+v", captured)
	}
	if f.media.Count("getSnap") != 1 {
		t.Fatalf("expected 1 getSnap call, got %d", f.media.Count("getSnap"))
	}

	// Media server outage must degrade cleanly without failing the event bus handler.
	f.media.SetDown(true)
	captured = nil
	if err := handler(ctx, alarmBody); err != nil {
		t.Fatalf("handler failed during media outage: %v", err)
	}
	if len(captured) != 0 {
		t.Fatalf("expected no snapshots while media server is down, got %d", len(captured))
	}

	// Disabled module must not call media server at all.
	f.media.SetDown(false)
	if err := f.svc.SetModule(ctx, false, "admin"); err != nil {
		t.Fatal(err)
	}
	beforeCalls := f.media.Count("getSnap")
	if err := handler(ctx, alarmBody); err != nil {
		t.Fatalf("handler failed while disabled: %v", err)
	}
	if f.media.Count("getSnap") != beforeCalls {
		t.Fatalf("disabled video module should not invoke getSnap")
	}
}
