package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/config"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

// TestPlanAProtocolSDKPackUploadInheritAndIngest proves the 3-step JetLinks-style
// flow end-to-end: proto-pack -> upload .zip -> product binds & inherits thing
// model/category/faultCodes -> live raw message decode via resident worker.
func TestPlanAProtocolSDKPackUploadInheritAndIngest(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "smoke-mqtt.zip")
	packCmd := exec.Command("go", "run", "./cmd/proto-pack", "-skip-test", "-dir", "./examples/protocols/smoke-mqtt", "-out", zipPath)
	packCmd.Dir = filepath.Join("..", "..")
	if out, err := packCmd.CombinedOutput(); err != nil {
		t.Fatalf("proto-pack failed: %v\n%s", err, string(out))
	}
	zipData, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}

	repo := memory.NewRepository()
	dataDir := t.TempDir()
	t.Cleanup(func() { parser.StopResidentWorkers(dataDir) })
	archive, err := local.NewArchive(filepath.Join(dataDir, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(dataDir), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := engine.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load()
	cfg.DevMode = true
	cfg.DataDir = dataDir
	cfg.JWTSecret = "plan-a-protocol-sdk-e2e-test-secret-0123456789"
	api := New(cfg, engine, metrics.New(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()

	adminToken, err := api.auth.IssueWithVersion("admin", "t1", "admin", api.adminSessionVersion(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Step 1: Upload precompiled Go SDK protocol package via one-step endpoint.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("package", "fire-smoke-mqtt-1.0.0.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(zipData)
	_ = mw.WriteField("publish", "true")
	_ = mw.Close()

	uploadReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v2/protocols/packages", &body)
	uploadReq.Header.Set("Authorization", "Bearer "+adminToken)
	uploadReq.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := srv.Client().Do(uploadReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload status=%d body=%s", resp.StatusCode, string(b))
	}
	var uploaded map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&uploaded)
	if uploaded["testCases"] != float64(2) {
		t.Fatalf("expected 2 passing SDK samples, got %v", uploaded["testCases"])
	}

	// Step 2: Create product and bind to uploaded protocol release; verify auto-inheritance.
	if err := repo.SaveProduct(context.Background(), model.Product{
		ID: "prod-smoke-1", TenantID: "t1", Name: "智慧烟感", Status: "ENABLED",
	}); err != nil {
		t.Fatal(err)
	}
	requestJSON(t, srv.Client(), http.MethodPost, srv.URL+"/api/v2/products/prod-smoke-1/protocol-binding", adminToken, map[string]any{
		"protocolId": "fire-smoke-mqtt",
		"version":    "1.0.0",
	}, http.StatusOK)

	product, err := repo.GetProduct(context.Background(), "t1", "prod-smoke-1")
	if err != nil {
		t.Fatal(err)
	}
	if product.Category != "smoke_detector" {
		t.Fatalf("product.Category=%q, want smoke_detector", product.Category)
	}
	if product.ThingModel == nil || len(product.ThingModel.Properties) < 3 {
		t.Fatalf("product.ThingModel not inherited: %+v", product.ThingModel)
	}
	if product.Metadata == nil || product.Metadata["faultCodes"] == nil {
		t.Fatalf("product.Metadata faultCodes not inherited: %+v", product.Metadata)
	}

	// Step 3: Register device and ingest raw alarm payload -> verify ALARM_REPORT & alarm created.
	if err := repo.SaveManagedDevice(context.Background(), model.ManagedDevice{
		ID: "smoke-dev-01", TenantID: "t1", ProductID: "prod-smoke-1", Name: "3楼走廊烟感", Status: "ENABLED", AccessKey: "smoke-dev-01",
	}); err != nil {
		t.Fatal(err)
	}
	raw := model.RawMessage{
		MessageID:     "raw_sdk_alarm_1",
		TenantID:      "t1",
		ProductID:     "prod-smoke-1",
		DeviceID:      "smoke-dev-01",
		Protocol:      "fire-smoke-mqtt",
		PayloadFormat: "json",
		ReceivedAt:    time.Now().UnixMilli(),
		Payload:       json.RawMessage(`{"smoke_ppm":480,"temperature":65.5,"battery_pct":94,"alarm":true,"fault_code":"E01"}`),
	}
	if _, _, err := engine.IngestRaw(context.Background(), raw); err != nil {
		t.Fatalf("IngestRaw failed: %v", err)
	}
	alarms, err := repo.ListAlarms(context.Background(), ports.AlarmFilter{TenantID: "t1", DeviceID: "smoke-dev-01"})
	if err != nil || len(alarms) != 1 || alarms[0].AlarmType != "SMOKE_DETECTED" {
		t.Fatalf("expected SMOKE_DETECTED alarm from Go SDK protocol package, got alarms=%+v err=%v", alarms, err)
	}
}
