package httpapi

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"testing"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/cameras"
	"iot-platform/internal/config"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

func minimalTestJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCamerasPluginDisabledReturns404(t *testing.T) {
	a := newTestAPI(t, memory.NewRepository(), func(cfg *config.Config) {
		cfg.EnabledPlugins = []string{"-cameras"}
	})
	tok := a.adminToken(t, "tenant_a")

	a.request(t, http.MethodGet, "/api/v1/cameras", tok, nil, http.StatusNotFound)
	caps := a.request(t, http.MethodGet, "/api/v1/capabilities", tok, nil, http.StatusOK)
	menus, _ := caps["enabledMenus"].([]any)
	for _, m := range menus {
		if m == "cameras" {
			t.Fatalf("cameras menu should be hidden when plugin disabled: %v", menus)
		}
	}
}

func TestCamerasAlarmLinkageSnapshotAndTenantIsolation(t *testing.T) {
	jpegBytes := minimalTestJPEG(t)
	zlm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index/api/getMediaList":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":[{"app":"live","stream":"active"}]}`))
		case "/index/api/addStreamProxy":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"key":"__defaultVhost__/live/test"}}`))
		case "/index/api/getSnap":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpegBytes)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0}`))
		}
	}))
	defer zlm.Close()

	repo := memory.NewRepository()
	a := newTestAPI(t, repo, func(cfg *config.Config) {
		cfg.AdminTenants = []string{"tenant_a", "tenant_b"}
		cfg.Cameras.ZLMURL = zlm.URL
		cfg.Cameras.ZLMSecret = "zlm-test-secret"
	})
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.engine.Archive = archive
	a.engine.Clock = ports.RealClock{}

	tokA := a.adminToken(t, "tenant_a")
	tokB := a.adminToken(t, "tenant_b")

	alarm := model.Alarm{
		ID:               "alm-cam-1",
		TenantID:         "tenant_a",
		RuleID:           "rule-cam-1",
		DeviceID:         "dev-smoke-1",
		AlarmType:        "SMOKE",
		AlarmLevel:       "HIGH",
		Status:           "ACTIVE",
		Source:           "DEVICE",
		FirstTriggeredAt: 1,
		LastTriggeredAt:  1,
		TriggerCount:     1,
	}
	if _, _, err := repo.UpsertAlarm(context.Background(), alarm); err != nil {
		t.Fatal(err)
	}

	created := a.request(t, http.MethodPost, "/api/v1/cameras", tokA, map[string]any{
		"name":       "烟感联动摄像机",
		"accessType": cameras.AccessTypeRTSP,
		"streamUrl":  "rtsp://admin:pass123@192.168.1.88:554/stream1",
	}, http.StatusCreated)
	camID := created["id"].(string)

	a.request(t, http.MethodPut, "/api/v1/cameras/"+camID+"/bindings", tokA, map[string]any{
		"bindings": []map[string]any{{"targetType": "device", "targetId": "dev-smoke-1", "priority": 10, "autoPopup": true}},
	}, http.StatusOK)

	// Cross-tenant isolation
	a.request(t, http.MethodGet, "/api/v1/cameras/"+camID, tokB, nil, http.StatusNotFound)

	// Alarm linkage returns the bound camera
	linked := a.request(t, http.MethodGet, "/api/v1/alarms/alm-cam-1/cameras", tokA, nil, http.StatusOK)
	items, _ := linked["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 linked camera, got %+v", linked)
	}

	// Play session issues signed token and URLs
	session := a.request(t, http.MethodPost, "/api/v1/cameras/"+camID+"/play-session", tokA, map[string]any{"alarmId": "alm-cam-1"}, http.StatusOK)
	if session["token"] == "" || session["webrtcUrl"] == "" || session["flvUrl"] == "" {
		t.Fatalf("incomplete play session: %+v", session)
	}

	// Snapshot saves directly as an alarm attachment
	updated := a.request(t, http.MethodPost, "/api/v1/alarms/alm-cam-1/cameras/"+camID+"/snapshot", tokA, nil, http.StatusOK)
	atts, _ := updated["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("expected 1 snapshot attachment, got %+v", updated)
	}

	// Closed alarm rejects snapshot attachment with 422
	closedAlarm := alarm
	closedAlarm.ID = "alm-cam-closed"
	closedAlarm.RuleID = "rule-cam-closed"
	closedAlarm.Status = "CLOSED"
	if _, _, err := repo.UpsertAlarm(context.Background(), closedAlarm); err != nil {
		t.Fatal(err)
	}
	a.request(t, http.MethodPost, "/api/v1/alarms/alm-cam-closed/cameras/"+camID+"/snapshot", tokA, nil, http.StatusUnprocessableEntity)

	// Managed user with narrowed devicescope: blocked on out-of-scope camera and mutations,
	// allowed on in-scope alarm linked camera.
	_ = repo.SaveManagedDevice(context.Background(), model.ManagedDevice{TenantID: "tenant_a", ID: "dev-smoke-1", AccessKey: "dev-smoke-1", ProductID: "p"})
	_ = repo.SaveManagedDevice(context.Background(), model.ManagedDevice{TenantID: "tenant_a", ID: "dev-other-2", AccessKey: "dev-other-2", ProductID: "p"})
	otherCam := a.request(t, http.MethodPost, "/api/v1/cameras", tokA, map[string]any{
		"name":       "其他区域球机",
		"accessType": cameras.AccessTypeRTSP,
		"streamUrl":  "rtsp://192.168.1.89:554/stream1",
	}, http.StatusCreated)["id"].(string)

	a.request(t, http.MethodPost, "/api/v1/access/users", tokA, map[string]any{
		"username":    "scoped-op",
		"password":    "scoped-op-password",
		"enabled":     true,
		"deviceScope": "selected",
		"deviceIds":   []string{"dev-smoke-1"},
		"permissions": []string{"menu:devices", "menu:alarms", "menu:cameras", "POST /api/v1/alarms/:id/attachments"},
	}, http.StatusOK)
	scopedTok := a.login(t, "scoped-op", "scoped-op-password", "tenant_a")

	// Out-of-scope camera hidden (404), mutation forbidden (403)
	a.request(t, http.MethodGet, "/api/v1/cameras/"+otherCam, scopedTok, nil, http.StatusNotFound)
	a.request(t, http.MethodPost, "/api/v1/cameras", scopedTok, map[string]any{
		"name": "越权新增", "accessType": cameras.AccessTypeRTSP, "streamUrl": "rtsp://192.168.1.90:554/s",
	}, http.StatusForbidden)
	// In-scope camera visible & playable via alarm linkage
	a.request(t, http.MethodGet, "/api/v1/alarms/alm-cam-1/cameras", scopedTok, nil, http.StatusOK)
	a.request(t, http.MethodPost, "/api/v1/cameras/"+camID+"/play-session", scopedTok, map[string]any{"alarmId": "alm-cam-1"}, http.StatusOK)

	// ZLM webhook rejects wrong secret and accepts valid secret
	a.request(t, http.MethodPost, "/internal/zlm/hooks/on_stream_none_reader?secret=wrong", "", map[string]any{"app": "live", "stream": "x"}, http.StatusUnauthorized)
	a.request(t, http.MethodPost, "/internal/zlm/hooks/on_stream_none_reader?secret=zlm-test-secret", "", map[string]any{"app": "live", "stream": "x"}, http.StatusOK)
}
