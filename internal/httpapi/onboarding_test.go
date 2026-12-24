package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iot-platform/internal/devicescope"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/config"
	"iot-platform/internal/core"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/parser"
)

func TestStandardOnboardingHTTPChain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(t.TempDir()), log)
	if err = engine.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load()
	cfg.JWTSecret = "onboarding-test-signing-key-32-characters"
	cfg.AdminTenants = []string{"tenant"}
	cfg.DeviceHTTPPublicURL = "https://devices.example.test"
	cfg.MQTTPublicURL = "mqtts://devices.example.test:8883"
	srv := New(cfg, engine, metrics.New(), log)
	token, _ := srv.auth.Issue("tester", "tenant", "admin", nil, time.Hour)
	_ = repo.SaveProduct(ctx, model.Product{TenantID: "tenant", ID: "product", Status: "ENABLED", ProtocolPackageID: onboarding.StandardPackageID, Transport: "HTTP"})
	payload := json.RawMessage(`{"id":"a","timestamp":1788850000000,"data":{"temperature":26.5}}`)
	q := onboarding.EnrollRequest{Trial: true, RequestID: "req-1", ProductID: "product", Device: onboarding.EnrollDevice{ID: "device", Name: "传感器"}, Connection: onboarding.EnrollConnection{Mode: onboarding.ModeStandard}}
	call := func(method, path string, body []byte, credential model.DeviceCredential, admin bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Device-Key", credential.AccessKey)
		r.Header.Set("X-Device-Secret", credential.Secret)
		if admin {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		return w
	}
	w := call("GET", "/api/v1/onboarding/preflight?productId=product", nil, model.DeviceCredential{}, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"mode":"standard"`) || !strings.Contains(w.Body.String(), `"ready":true`) {
		t.Fatal("preflight", w.Code, w.Body.String())
	}
	data, _ := json.Marshal(q)
	w = call("POST", "/api/v1/onboarding", data, model.DeviceCredential{}, true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct {
		onboarding.EnrollResult
		AccessInfo map[string]any `json:"accessInfo"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.Credential.Secret == "" || created.AccessInfo["httpUrl"] != "https://devices.example.test/api/v1/device-ingest/standard/tenant/product/device/property" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("device access information", w.Body.String())
	}
	if guide := call("GET", "/api/v1/device-registry/device/connection-guide", nil, model.DeviceCredential{}, true); guide.Code != 404 {
		t.Fatalf("removed connection guide endpoint: %d", guide.Code)
	}
	connection := call("GET", "/api/v1/device-registry/device/connection", nil, model.DeviceCredential{}, true)
	if connection.Code != 200 || !strings.Contains(connection.Body.String(), "WAITING_FOR_DATA") || diagnosisStage(connection) != "WAITING" {
		t.Fatal("configuration falsely reported receipt", connection.Code)
	}
	if replay := call("POST", "/api/v1/onboarding", data, model.DeviceCredential{}, true); replay.Code != 200 || !strings.Contains(replay.Body.String(), `"reused":true`) || strings.Contains(replay.Body.String(), created.Credential.Secret) {
		t.Fatal("lost response retry failed or leaked secret", replay.Code)
	}
	if legacy := call("POST", "/api/v1/device-ingest/device", []byte(`{"protocolId":"untrusted","payload":{"properties":{"x":1}}}`), created.Credential, false); legacy.Code != 422 {
		t.Fatal("standard device bypassed standard ingress", legacy.Code)
	}
	path := "/api/v1/device-ingest/standard/tenant/product/device/property"
	if w = call("POST", path, payload, model.DeviceCredential{}, false); w.Code != 401 {
		t.Fatal("anonymous", w.Code)
	}
	if w = call("POST", strings.Replace(path, "/device/", "/other-device/", 1), payload, created.Credential, false); w.Code != 401 {
		t.Fatal("device boundary", w.Code)
	}
	if w = call("POST", strings.Replace(path, "/tenant/", "/other/", 1), payload, created.Credential, false); w.Code != 401 {
		t.Fatal("tenant boundary", w.Code)
	}
	if w = call("POST", path, []byte(strings.Repeat("x", 65537)), created.Credential, false); w.Code != 413 {
		t.Fatal("body limit", w.Code)
	}
	if w = call("POST", path, payload, created.Credential, false); w.Code != http.StatusAccepted {
		t.Fatal(w.Code, w.Body.String())
	}
	var accepted struct {
		MessageID string `json:"messageId"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &accepted)
	idx, err := repo.GetRawIndex(ctx, "tenant", accepted.MessageID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := engine.GetRaw(ctx, idx)
	if err != nil || !bytes.Equal(raw.Payload, payload) {
		t.Fatal("raw archive missing", err)
	}
	m, err := repo.GetStandardMessageByRaw(ctx, "tenant", idx.MessageID)
	if err != nil || m.Properties["temperature"] != 26.5 {
		t.Fatal("standard message missing", err, m)
	}
	if w = call("POST", path, payload, created.Credential, false); w.Code != 202 || !strings.Contains(w.Body.String(), `"created":false`) {
		t.Fatal("duplicate", w.Code, w.Body.String())
	}
	conflict := bytes.Replace(payload, []byte("26.5"), []byte("99.9"), 1)
	if w = call("POST", path, conflict, created.Credential, false); w.Code != 409 || !strings.Contains(w.Body.String(), "MESSAGE_CONFLICT") {
		t.Fatal("conflicting duplicate", w.Code, w.Body.String())
	}
	preserved, err := engine.GetRaw(ctx, idx)
	if err != nil || !bytes.Equal(preserved.Payload, payload) {
		t.Fatal("conflict overwrote archived raw", err)
	}
	connection = call("GET", "/api/v1/device-registry/device/connection", nil, model.DeviceCredential{}, true)
	if connection.Code != 200 || !strings.Contains(connection.Body.String(), `"stage":"PARSED"`) || diagnosisStage(connection) != "AWAITING_VERIFICATION" || !strings.Contains(connection.Body.String(), idx.MessageID) {
		t.Fatal("parsed receipt missing", connection.Code)
	}
	// State still traverses raw archival and parsing before updating connectivity.
	statePayload := []byte(`{"id":"state-1","timestamp":1788850000001,"data":{"connectionStatus":"CONNECTED"}}`)
	w = call("POST", strings.TrimSuffix(path, "property")+"state", statePayload, created.Credential, false)
	if w.Code != 202 {
		t.Fatal("state ingest", w.Code, w.Body.String())
	}
	state, e := repo.GetDeviceState(ctx, "tenant", "device")
	if e != nil || state.ConnectionStatus != "CONNECTED" || state.LastConnectAt != 1788850000001 {
		t.Fatal("state projection", state, e)
	}
	w = call("POST", "/api/v1/device-mqtt/token", nil, created.Credential, false)
	if w.Code != 200 {
		t.Fatal("MQTT credential exchange", w.Code, w.Body.String())
	}
	var mqttToken struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expiresIn"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &mqttToken)
	mqttClaims, e := srv.auth.Parse(mqttToken.Token)
	if e != nil || mqttToken.ExpiresIn != 300 {
		t.Fatal("invalid device MQTT token", e)
	}
	if strings.Contains(w.Body.String(), "shadow") {
		t.Fatal("device token response still advertises shadow topics")
	}
	claimsJSON, _ := json.Marshal(mqttClaims)
	if strings.Contains(string(claimsJSON), "shadow") {
		t.Fatal("device token still authorizes shadow topics")
	}
	if strings.Contains(string(claimsJSON), "/external/raw/") || !strings.Contains(string(claimsJSON), "/iot/up/tenant/product/device/property") {
		t.Fatal("standard device ACL includes raw bypass or misses topic")
	}
	product, err := repo.GetProduct(ctx, "tenant", "product")
	if err != nil {
		t.Fatal(err)
	}
	product.Status = "DISABLED"
	if err := repo.SaveProduct(ctx, product); err != nil {
		t.Fatal(err)
	}
	if w = call("POST", "/api/v1/device-mqtt/token", nil, created.Credential, false); w.Code != 401 || !strings.Contains(w.Body.String(), `"detail":"device product is disabled"`) {
		t.Fatal("disabled product token diagnostic", w.Code, w.Body.String())
	}
	if w = call("GET", "/api/v1/onboarding/preflight?productId=product", nil, model.DeviceCredential{}, true); w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":false`) {
		t.Fatal("disabled product preflight", w.Code, w.Body.String())
	}
	product.Status = "ENABLED"
	if err := repo.SaveProduct(ctx, product); err != nil {
		t.Fatal(err)
	}
	w = call("POST", "/api/v1/device-registry/device/credentials", []byte(`{}`), model.DeviceCredential{}, true)
	if w.Code != 200 {
		t.Fatal("rotate credential", w.Code, w.Body.String())
	}
	var rotated struct {
		Credential model.DeviceCredential `json:"credential"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &rotated)
	if w = call("POST", path, payload, created.Credential, false); w.Code != 401 {
		t.Fatal("rotated old credential accepted", w.Code)
	}
	if w = call("POST", "/api/v1/device-mqtt/token", nil, created.Credential, false); w.Code != 401 || !strings.Contains(w.Body.String(), `"detail":"invalid device credentials"`) {
		t.Fatal("stale credential token diagnostic", w.Code, w.Body.String())
	}
	if w = call("POST", path, payload, rotated.Credential, false); w.Code != 202 {
		t.Fatal("new credential rejected", w.Code, w.Body.String())
	}
	created.Credential = rotated.Credential
	w = call("DELETE", "/api/v1/device-registry/device/credentials", nil, model.DeviceCredential{}, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call("POST", path, payload, created.Credential, false); w.Code != 401 {
		t.Fatal("disabled", w.Code)
	}
}

func diagnosisStage(w *httptest.ResponseRecorder) string {
	var body struct {
		Diagnosis struct {
			Stage string `json:"stage"`
		} `json:"diagnosis"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Diagnosis.Stage
}

// readyTemplateFixture is a no-op retained until unowned access_control_test.go
// and workflow_test.go drop their legacy calls.
func readyTemplateFixture(*testing.T, *Server, string, string) {}

func TestDeviceOnboardingBrowser(t *testing.T) {
	if os.Getenv("IOT_TEST_BROWSER") == "" {
		t.Skip("set IOT_TEST_BROWSER to Chrome or Edge after frontend build")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(t.TempDir()), log)
	// Parsing runs so the wizard can confirm a real device report.
	if err = engine.Start(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := config.Load()
	cfg.JWTSecret = "browser-device-onboarding-test-key-32-characters"
	cfg.AdminTenants = []string{"tenant"}
	cfg.AdminUser = "browser-test"
	cfg.DeviceHTTPPublicURL = "https://devices.example.test"
	cfg.MQTTPublicURL = "mqtts://devices.example.test:8883"
	api := New(cfg, engine, metrics.New(), log)
	go api.RunOnboardingTasks(ctx)
	token, _ := api.auth.IssueWithVersion("browser-test", "tenant", "admin", api.adminSessionVersion(), time.Hour)
	assets := http.FileServer(http.Dir(filepath.Join("..", "..", "iot_front", "dist")))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			api.Handler().ServeHTTP(w, r)
		} else {
			assets.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	command := exec.CommandContext(ctx, "node", filepath.Join("..", "..", "iot_front", "tests", "browser", "device-onboarding-check.mjs"))
	command.Env = append(os.Environ(), "IOT_TEST_ORIGIN="+server.URL, "IOT_TEST_TOKEN="+token)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		t.Fatalf("browser: %v\n%s", err, output.String())
	}
	devices, err := repo.ListManagedDevices(ctx, "tenant")
	if err != nil || len(devices) != 4 {
		t.Fatalf("browser device count: %d %v", len(devices), err)
	}
	for _, device := range devices {
		if device.SecretHash == "" {
			t.Fatal("standard device has no credential")
		}
	}
	products, err := repo.ListProducts(ctx, "tenant")
	if err != nil || len(products) != 1 {
		t.Fatalf("browser template count: %d %v", len(products), err)
	}
}

func TestDeviceConnectionBrowser(t *testing.T) {
	if os.Getenv("IOT_TEST_BROWSER") == "" {
		t.Skip("set IOT_TEST_BROWSER after frontend build")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	repo := memory.NewRepository()
	root := t.TempDir()
	archive, err := local.NewArchive(root)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(root), log)
	cfg := config.Load()
	cfg.DataDir = root
	cfg.JWTSecret = "device-detail-isolated-test-key-32-characters"
	cfg.DeviceHTTPPublicURL = "https://devices.example.test"
	api := New(cfg, engine, metrics.New(), log)
	if err = repo.SaveProduct(ctx, model.Product{TenantID: "tenant", ID: "long-product-1788991005167", Name: "本地联调产品 1788991005167", Status: "ENABLED", Transport: "HTTP"}); err != nil {
		t.Fatal(err)
	}
	if err = repo.SaveManagedDevice(ctx, model.ManagedDevice{TenantID: "tenant", ID: "local-check-1788991005167", ProductID: "long-product-1788991005167", Name: "本地联调传感器", DeviceRole: "DIRECT", Status: "ENABLED", AccessKey: "fixture-key", SecretHash: "fixture-hash", Connector: "HTTP"}); err != nil {
		t.Fatal(err)
	}
	if err = repo.SaveStandardMessage(ctx, model.StandardMessage{MessageID: "msg_detail", RawMessageID: "raw_detail", TenantID: "tenant", ProductID: "long-product-1788991005167", DeviceID: "local-check-1788991005167", MessageType: model.PropertyReport, Timestamp: time.Now().UnixMilli(), Properties: map[string]any{"temperature": 42, "location": strings.Repeat("long-device-location/", 12)}}); err != nil {
		t.Fatal(err)
	}
	assets := http.FileServer(http.Dir(filepath.Join("..", "..", "iot_front", "dist")))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			api.Handler().ServeHTTP(w, r)
		} else {
			assets.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	token, _ := api.auth.Issue("browser-test", "tenant", "admin", nil, time.Minute)
	state := model.AccessState{Users: []model.PlatformUser{{Username: "reader", Enabled: true, SessionVersion: 1, Permissions: []string{"menu:devices"}, DeviceScope: "selected", DeviceIDs: []string{"local-check-1788991005167"}}}}
	if saved, err := repo.SaveAccessState(ctx, "tenant", state); err != nil || !saved {
		t.Fatalf("save viewer: %v", err)
	}
	viewer, _ := api.auth.IssueUser("reader", "tenant", 1, time.Minute)
	cmd := exec.CommandContext(ctx, "node", filepath.Join("..", "..", "iot_front", "tests", "browser", "device-connection-check.mjs"))
	cmd.Env = append(os.Environ(), "IOT_TEST_ORIGIN="+server.URL, "IOT_TEST_TOKEN="+token, "IOT_TEST_VIEWER_TOKEN="+viewer)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
}
