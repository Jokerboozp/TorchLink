package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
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
	"iot-platform/internal/devicescope"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
	"iot-platform/internal/protocolruntime"
)

// TestPlanAProtocolSDKPackUploadInheritAndIngest proves the 3-step JetLinks-style
// flow end-to-end: proto-pack -> upload .zip -> product binds & inherits thing
// model/category/faultCodes -> live raw message decode via resident worker.
func TestPlanAProtocolSDKPackUploadInheritAndIngest(t *testing.T) {
	pack := func(example string) []byte {
		t.Helper()
		tmpDir := t.TempDir()
		zipPath := filepath.Join(tmpDir, example+".zip")
		packCmd := exec.Command("go", "run", "./cmd/proto-pack", "-skip-test", "-dir", "./examples/protocols/"+example, "-out", zipPath)
		packCmd.Dir = filepath.Join("..", "..")
		if out, err := packCmd.CombinedOutput(); err != nil {
			t.Fatalf("proto-pack failed: %v\n%s", err, string(out))
		}
		zipData, err := os.ReadFile(zipPath)
		if err != nil {
			t.Fatal(err)
		}

		return zipData
	}
	smoke, water, gb26875, modbus := pack("smoke-mqtt"), pack("water-pressure-tcp"), pack("gb26875-tcp"), pack("fire-modbus-tcp")
	forEachStore(t, func(t *testing.T, repo ports.Repository) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		dataDir := t.TempDir()
		t.Cleanup(func() { parser.StopResidentWorkers(dataDir) })
		archive, err := local.NewArchive(filepath.Join(dataDir, "objects"))
		if err != nil {
			t.Fatal(err)
		}
		engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(dataDir), slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err := engine.Start(ctx); err != nil {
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
		upload := func(zipData []byte) map[string]any {
			t.Helper()
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, err := mw.CreateFormFile("package", "protocol.zip")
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
			return uploaded
		}
		uploaded := upload(smoke)
		if uploaded["testCases"] != float64(2) {
			t.Fatalf("expected 2 passing SDK samples, got %v", uploaded["testCases"])
		}

		// Step 2: Create product and bind to uploaded protocol release; verify auto-inheritance.
		requestJSON(t, srv.Client(), http.MethodPost, srv.URL+"/api/v1/products", adminToken, map[string]any{"id": "prod-smoke-1", "name": "智慧烟感", "protocolPackageId": "fire-smoke-mqtt@1.0.0"}, 201)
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
		requestJSON(t, srv.Client(), http.MethodPost, srv.URL+"/api/v1/device-registry", adminToken, map[string]any{"id": "smoke-dev-01", "productId": "prod-smoke-1", "name": "3楼走廊烟感"}, 201)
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

		freePort := func() (string, int) {
			t.Helper()
			sock, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			addr := sock.Addr().String()
			p := sock.Addr().(*net.TCPAddr).Port
			sock.Close()
			return addr, p
		}
		dialReady := func(addr string) net.Conn {
			t.Helper()
			var c net.Conn
			var e error
			for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
				c, e = net.DialTimeout("tcp", addr, 300*time.Millisecond)
				if e == nil {
					return c
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Fatalf("listener %s not ready: %v", addr, e)
			return nil
		}

		upload(water)
		upload(gb26875)
		upload(modbus)
		waterAddr, waterPort := freePort()
		gbAddr, gbPort := freePort()
		mbAddr, mbPort := freePort()

		input := map[string]any{"id": "pressure", "name": "水压", "protocolPackageId": "fire-water-pressure-tcp@1.0.0", "listener": model.ProductListenerConfig{Enabled: true, Network: "tcp", Host: "127.0.0.1", Port: waterPort}}
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/products", adminToken, input, 201)
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/products", adminToken, map[string]any{"id": "gb-host", "name": "国标消防主机", "protocolPackageId": "fire-gb26875-tcp@1.0.1", "listener": model.ProductListenerConfig{Enabled: true, Network: "tcp", Host: "127.0.0.1", Port: gbPort}}, 201)
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/products", adminToken, map[string]any{"id": "mb-elec", "name": "消防水电Modbus", "protocolPackageId": "fire-modbus-tcp@1.0.1", "listener": model.ProductListenerConfig{Enabled: true, Network: "tcp", Host: "127.0.0.1", Port: mbPort}}, 201)
		listing := requestJSON(t, srv.Client(), "GET", srv.URL+"/api/v1/products", adminToken, nil, 200)
		for _, item := range listing["items"].([]any) {
			if item.(map[string]any)["reusable"] != true {
				t.Fatal("published template not ready")
			}
		}
		input["id"] = "conflict"
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/products", adminToken, input, 409)
		if _, err := repo.GetProduct(ctx, "t1", "conflict"); err == nil {
			t.Fatal("conflicting product persisted")
		}
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/device-registry", adminToken, map[string]any{"id": "hydrant-42", "productId": "pressure", "name": "消防栓"}, 201)
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/device-registry", adminToken, map[string]any{"id": "gb26875-010203040506", "productId": "gb-host", "name": "1号传输装置"}, 201)
		requestJSON(t, srv.Client(), "POST", srv.URL+"/api/v1/device-registry", adminToken, map[string]any{"id": "modbus-unit-2", "productId": "mb-elec", "name": "配电室电气火灾终端"}, 201)

		listeners := protocolruntime.NewListeners(repo, dataDir, func(ctx context.Context, raw model.RawMessage) error {
			_, _, err := engine.IngestRaw(ctx, raw)
			return err
		}, api.log)
		listeners.Start(ctx)

		// 1) water-pressure-tcp
		conn := dialReady(waterAddr)
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(6 * time.Second))
		if _, err = conn.Write([]byte{0xaa, 0x55, 0, 0, 0, 42, 0, 100, 90, 2}); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 3)
		if _, err = io.ReadFull(conn, reply); err != nil || !bytes.Equal(reply, []byte{0xaa, 0x55, 6}) {
			t.Fatalf("water TCP reply %x: %v", reply, err)
		}
		alarms, err = repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "hydrant-42"})
		if err != nil || len(alarms) != 1 || alarms[0].AlarmType != "LOW_WATER_PRESSURE" {
			t.Fatalf("water alarm %v: %v", alarms, err)
		}

		// 2) gb26875-tcp: split-packet write -> 30-byte 0x03 ACK reply -> FIRE alarm
		gbConn := dialReady(gbAddr)
		defer gbConn.Close()
		gbConn.SetDeadline(time.Now().Add(6 * time.Second))
		gbApp := []byte{2, 1, 1, 1, 43, 0x01, 0x02, 0x00, 0x00, 0x02, 0x00}
		gbFrame := make([]byte, 30+len(gbApp))
		gbFrame[0], gbFrame[1] = 0x40, 0x40
		gbFrame[2], gbFrame[3] = 2, 0
		gbFrame[4], gbFrame[5] = 1, 0
		copy(gbFrame[12:18], []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
		copy(gbFrame[18:24], []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x01})
		gbFrame[24], gbFrame[25] = byte(len(gbApp)), 0
		gbFrame[26] = 0x02
		copy(gbFrame[27:27+len(gbApp)], gbApp)
		var sum byte
		for _, b := range gbFrame[2 : 27+len(gbApp)] {
			sum += b
		}
		gbFrame[27+len(gbApp)] = sum
		gbFrame[28+len(gbApp)], gbFrame[29+len(gbApp)] = 0x23, 0x23
		if _, err = gbConn.Write(gbFrame[:14]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		if _, err = gbConn.Write(gbFrame[14:]); err != nil {
			t.Fatal(err)
		}
		gbAck := make([]byte, 30)
		if _, err = io.ReadFull(gbConn, gbAck); err != nil || gbAck[0] != 0x40 || gbAck[26] != 0x03 || gbAck[29] != 0x23 {
			t.Fatalf("gb26875 TCP ACK reply %x: %v", gbAck, err)
		}
		alarms, err = repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "gb26875-010203040506"})
		if err != nil || len(alarms) != 1 || alarms[0].AlarmType != "FIRE" {
			t.Fatalf("gb26875 alarm %+v: %v", alarms, err)
		}

		for i, step := range []struct {
			addr, status byte
			active       int
		}{{3, 2, 2}, {1, 0, 1}, {3, 0, 0}} {
			time.Sleep(2 * time.Millisecond)
			gbFrame[2], gbFrame[32], gbFrame[36] = byte(i+3), step.addr, step.status
			sum = 0
			for _, b := range gbFrame[2 : len(gbFrame)-3] {
				sum += b
			}
			gbFrame[len(gbFrame)-3] = sum
			if _, err = gbConn.Write(gbFrame); err != nil {
				t.Fatal(err)
			}
			if _, err = io.ReadFull(gbConn, gbAck); err != nil || gbAck[26] != 3 {
				t.Fatalf("ack %d: %v", i, err)
			}
			active, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "gb26875-010203040506", Status: "ACTIVE"})
			if err != nil || len(active) != step.active {
				t.Fatalf("step %d: %d active alarms: %v", i, len(active), err)
			}
		}
		// 3) fire-modbus-tcp: MBAP leakage alarm frame -> ELECTRICAL_FIRE alarm
		mbConn := dialReady(mbAddr)
		defer mbConn.Close()
		mbConn.SetDeadline(time.Now().Add(6 * time.Second))
		mbFrame := []byte{0x00, 0x03, 0x00, 0x00, 0x00, 0x0d, 0x02, 0x03, 0x0a, 0x0d, 0x48, 0x01, 0x18, 0x02, 0x6c, 0x02, 0xa8, 0x00, 0x04}
		if _, err = mbConn.Write(mbFrame); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
			alarms, err = repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "modbus-unit-2"})
			if err == nil && len(alarms) == 1 && alarms[0].AlarmType == "ELECTRICAL_FIRE" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil || len(alarms) != 1 || alarms[0].AlarmType != "ELECTRICAL_FIRE" {
			t.Fatalf("modbus TCP alarm %+v: %v", alarms, err)
		}
		time.Sleep(2 * time.Millisecond)
		mbFrame[1], mbFrame[13], mbFrame[14], mbFrame[18] = 4, 0, 45, 0
		if _, err = mbConn.Write(mbFrame); err != nil {
			t.Fatal(err)
		}
		for until := time.Now().Add(4 * time.Second); ; {
			a, err := repo.GetAlarm(ctx, "t1", alarms[0].ID)
			if err == nil && a.Status == "RECOVERED" {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("modbus recovery: %s %v", a.Status, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

func TestProtocolUpgradeImpactRegressionAndFloorplanEvents(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(t.TempDir()), log)
	cfg := config.Load()
	cfg.JWTSecret = "protocol-impact-regression-test-key"
	srv := New(cfg, engine, metrics.New(), log)
	adminToken, err := srv.auth.Issue("tester", "t1", "admin", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	_ = repo.CreateProtocolRelease(ctx, model.ProtocolRelease{
		TenantID: "t1", ProtocolID: "demo-proto", Version: "1.0.0", Transport: "HTTP", PayloadFormat: "json",
		ParserType: parser.StandardParserName, Status: "PUBLISHED", CreatedAt: now, PublishedAt: now,
		Artifact: map[string]any{"properties": []map[string]any{{"code": "temperature", "name": "温度", "type": "number"}, {"code": "legacy_flag", "name": "旧字段", "type": "boolean"}}},
	})
	_ = repo.CreateProtocolRelease(ctx, model.ProtocolRelease{
		TenantID: "t1", ProtocolID: "demo-proto", Version: "2.0.0", Transport: "HTTP", PayloadFormat: "json",
		ParserType: parser.StandardParserName, Status: "PUBLISHED", CreatedAt: now, PublishedAt: now,
		Artifact: map[string]any{"properties": []map[string]any{{"code": "temperature", "name": "温度", "type": "number"}, {"code": "pressure", "name": "水压", "type": "number"}}},
	})
	_ = repo.SaveProduct(ctx, model.Product{
		TenantID: "t1", ID: "prod-1", Name: "烟感产品", Transport: "HTTP", PayloadFormat: "json", Status: "ENABLED",
		ProtocolPackageID: "demo-proto@1.0.0",
		ThingModel:        &model.ThingModel{Properties: []model.ThingField{{Identifier: "temperature", DataType: "number"}, {Identifier: "legacy_flag", DataType: "boolean"}}},
	})
	_ = repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "t1", ProductID: "prod-1", ProtocolID: "demo-proto", Version: "1.0.0"})
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{TenantID: "t1", ID: "dev-1", ProductID: "prod-1", Name: "1号烟感", Status: "ENABLED"})
	_ = repo.UpsertDeviceState(ctx, model.DeviceState{TenantID: "t1", ProductID: "prod-1", DeviceID: "dev-1", BusinessStatus: "ONLINE", LastSeenAt: now})
	_ = repo.SaveRule(ctx, model.AlarmRule{
		ID: "rule-legacy", TenantID: "t1", ProductID: "prod-1", Name: "旧字段告警", AlarmType: "DEVICE_FAULT", Level: "HIGH", Enabled: true,
		Conditions: []model.RuleCondition{{Field: "legacy_flag", Operator: "eq", Value: true}},
	})
	_, _, _ = repo.UpsertAlarm(ctx, model.Alarm{ID: "alarm-1", TenantID: "t1", DeviceID: "dev-1", AlarmType: "SMOKE_DETECTED", AlarmLevel: "HIGH", Status: "ACTIVE", LastTriggeredAt: now})

	// 1. Upgrade impact preview reports affected devices, property diff, and broken rule.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/products/prod-1/protocol-binding/impact?protocolId=demo-proto&version=2.0.0", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("impact status=%d body=%s", rec.Code, rec.Body.String())
	}
	var impact map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &impact); err != nil {
		t.Fatal(err)
	}
	if impact["riskLevel"] != "high" || impact["totalDevices"].(float64) != 1 || impact["onlineDevices"].(float64) != 1 {
		t.Fatalf("unexpected impact summary: %#v", impact)
	}
	if len(impact["affectedRules"].([]any)) != 1 {
		t.Fatalf("expected 1 affected rule, got %#v", impact["affectedRules"])
	}

	// 2. Historical raw regression runs against archived messages.
	raw := model.RawMessage{
		MessageID: "raw-hist-1", TenantID: "t1", ProductID: "prod-1", DeviceID: "dev-1",
		Protocol: "iot-standard", PayloadFormat: "json", ReceivedAt: now,
		Headers: map[string]string{"messageKind": "property"},
		Payload: json.RawMessage(`{"id":"m1","timestamp":` + fmt.Sprint(now) + `,"data":{"temperature":36.5}}`),
	}
	idx, err := engine.RawStore.PutRaw(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = repo.SaveRawIndex(ctx, idx)
	regReq := httptest.NewRequest(http.MethodPost, "/api/v2/protocols/demo-proto/releases/2.0.0/regress", strings.NewReader(`{"productId":"prod-1","limit":5}`))
	regReq.Header.Set("Authorization", "Bearer "+adminToken)
	regReq.Header.Set("Content-Type", "application/json")
	regRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(regRec, regReq)
	if regRec.Code != 200 {
		t.Fatalf("regress status=%d body=%s", regRec.Code, regRec.Body.String())
	}
	var regOut map[string]any
	if err := json.Unmarshal(regRec.Body.Bytes(), &regOut); err != nil {
		t.Fatal(err)
	}
	if regOut["total"].(float64) != 1 || regOut["passed"].(float64) != 1 || regOut["failed"].(float64) != 0 {
		t.Fatalf("unexpected regress result: %#v", regOut)
	}

	// 3. A user with only menu:floorplan receives alarms and device states from /api/v1/events.
	roleReq := httptest.NewRequest(http.MethodPost, "/api/v1/access/roles", strings.NewReader(`{"id":"floor-only","name":"平面值班","permissions":["menu:floorplan"]}`))
	roleReq.Header.Set("Authorization", "Bearer "+adminToken)
	roleReq.Header.Set("Content-Type", "application/json")
	roleRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(roleRec, roleReq)
	if roleRec.Code != 200 {
		t.Fatalf("create role status=%d body=%s", roleRec.Code, roleRec.Body.String())
	}
	userReq := httptest.NewRequest(http.MethodPost, "/api/v1/access/users", strings.NewReader(`{"username":"floor-user","password":"floor-user-pass-123","enabled":true,"roleIds":["floor-only"],"deviceScope":"all"}`))
	userReq.Header.Set("Authorization", "Bearer "+adminToken)
	userReq.Header.Set("Content-Type", "application/json")
	userRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(userRec, userReq)
	if userRec.Code != 200 {
		t.Fatalf("create user status=%d body=%s", userRec.Code, userRec.Body.String())
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"tenantId":"t1","username":"floor-user","password":"floor-user-pass-123"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(loginRec, loginReq)
	if loginRec.Code != 200 {
		t.Fatalf("floor-user login status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	var loginOut struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginOut); err != nil || loginOut.AccessToken == "" {
		t.Fatalf("decode login: %v %s", err, loginRec.Body.String())
	}
	floorToken := loginOut.AccessToken
	evReq := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
	evReq.Header.Set("Authorization", "Bearer "+floorToken)
	evRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(evRec, evReq)
	if evRec.Code != 200 {
		t.Fatalf("floorplan events status=%d body=%s", evRec.Code, evRec.Body.String())
	}
	var evOut map[string]any
	if err := json.Unmarshal(evRec.Body.Bytes(), &evOut); err != nil {
		t.Fatal(err)
	}
	if len(evOut["alarms"].([]any)) != 1 || len(evOut["devices"].([]any)) != 1 {
		t.Fatalf("floorplan-only user missed realtime events: %#v", evOut)
	}
}
