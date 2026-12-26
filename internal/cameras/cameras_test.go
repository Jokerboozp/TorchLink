package cameras

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"iot-platform/internal/cameras/gb28181"
	"iot-platform/internal/config"
)

func mustCIDR(t *testing.T, s string) *net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestGB28181DigestAndCatalogGB2312(t *testing.T) {
	user, realm, pass, nonce, uri := "34020000001320000001", "3402000000", "secret123", "nonce42", "sip:3402000000"
	h := func(v string) string {
		s := md5.Sum([]byte(v))
		return hex.EncodeToString(s[:])
	}
	ha1 := h(user + ":" + realm + ":" + pass)
	ha2 := h("REGISTER:" + uri)
	resp := h(ha1 + ":" + nonce + ":" + ha2)
	header := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s", algorithm=MD5`, user, realm, nonce, uri, resp)

	if !gb28181.VerifyDigestAuth("REGISTER", header, user, realm, pass, nonce) {
		t.Fatal("expected valid digest auth to pass")
	}
	if gb28181.VerifyDigestAuth("REGISTER", header, user, realm, "wrong", nonce) {
		t.Fatal("expected wrong password to fail")
	}
	if gb28181.VerifyDigestAuth("REGISTER", header, user, realm, pass, "other-nonce") {
		t.Fatal("expected mismatched nonce to fail")
	}

	// Verify GB2312 Chinese channel name decoding end-to-end.
	utf8XML := `<?xml version="1.0" encoding="GB2312"?><Response><CmdType>Catalog</CmdType><SN>1</SN><DeviceID>34020000001320000001</DeviceID><DeviceList Num="1"><Item><DeviceID>34020000001310000001</DeviceID><Name>消控室大厅球机</Name><Manufacturer>Hikvision</Manufacturer><Status>ON</Status></Item></DeviceList></Response>`
	gbBytes, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(utf8XML))
	if err != nil {
		t.Fatal(err)
	}
	env, err := gb28181.DecodeMANSCDP(gbBytes)
	if err != nil {
		t.Fatalf("DecodeMANSCDP GB2312 failed: %v", err)
	}
	if env.CmdType != "Catalog" || len(env.DeviceList) != 1 || env.DeviceList[0].Name != "消控室大厅球机" {
		t.Fatalf("unexpected decoded catalog: %+v", env)
	}

	sdp := string(gb28181.BuildPlaySDP("34020000001310000001", "192.168.10.20", 30002, true, gb28181.FormatSSRC("3402000000", 7)))
	if !strings.Contains(sdp, "TCP/RTP/AVP") || !strings.Contains(sdp, "a=setup:passive") || !strings.Contains(sdp, "y=0200000007") {
		t.Fatalf("unexpected SDP: %s", sdp)
	}
}

func TestSSRFSecretMaskingPlayTokenAlarmLinkageAndSecurity(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc, err := NewService(config.CameraConfig{
		AllowedCIDRs: []*net.IPNet{mustCIDR(t, "192.168.0.0/16")},
	}, "test-jwt-secret-32-chars-minimum-value", store, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Webhook secret fails closed when unset.
	if svc.VerifyWebhookSecret("") || svc.VerifyWebhookSecret("anything") {
		t.Fatal("expected VerifyWebhookSecret to fail closed when IOT_ZLM_SECRET is empty")
	}

	// SSRF checks (including fail-closed on unresolvable hostnames).
	if err := svc.ValidatePullURL(AccessTypeRTSP, "rtsp://admin:pass@192.168.1.50:554/stream1"); err != nil {
		t.Fatalf("expected allowed LAN RTSP URL to pass, got %v", err)
	}
	for _, blocked := range []string{
		"rtsp://127.0.0.1:554/stream",
		"rtsp://169.254.169.254:554/latest",
		"rtsp://nonexistent-host.invalid:554/stream",
		"http://192.168.1.50/live.flv",
	} {
		if err := svc.ValidatePullURL(AccessTypeRTSP, blocked); err == nil {
			t.Fatalf("expected %q to be rejected", blocked)
		}
	}

	// Spoofed SIP MESSAGE source IP must not inject catalog channels.
	gbDev, err := svc.SaveGBDevice(ctx, "t1", SaveGBDeviceInput{
		GBDeviceID: "34020000001320000001",
		Name:       "消控室 NVR",
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.onGBRegister(ctx, gbDev.GBDeviceID, "192.168.1.99", 5060, true)
	svc.onGBCatalog(ctx, gbDev.GBDeviceID, "192.168.1.250", []gb28181.CatalogChannel{
		{DeviceID: "34020000001310000099", Name: "伪造通道", Status: "ON"},
	})
	cams, _ := svc.ListCameras(ctx, CameraFilter{TenantID: "t1", AccessType: AccessTypeGB28181})
	if len(cams) != 0 {
		t.Fatalf("spoofed source IP should not inject channels, got %+v", cams)
	}
	svc.onGBCatalog(ctx, gbDev.GBDeviceID, "192.168.1.99", []gb28181.CatalogChannel{
		{DeviceID: "34020000001310000001", Name: "合法通道", Status: "ON"},
	})
	cams, _ = svc.ListCameras(ctx, CameraFilter{TenantID: "t1", AccessType: AccessTypeGB28181})
	if len(cams) != 1 || cams[0].Name != "合法通道" {
		t.Fatalf("expected authentic catalog channel to sync, got %+v", cams)
	}
	// Deleting parent GB device marks its channels offline.
	if err := svc.DeleteGBDevice(ctx, "t1", gbDev.ID); err != nil {
		t.Fatalf("DeleteGBDevice failed: %v", err)
	}
	cams, _ = svc.ListCameras(ctx, CameraFilter{TenantID: "t1", AccessType: AccessTypeGB28181})
	if len(cams) != 1 || cams[0].Status != StatusOffline {
		t.Fatalf("expected channel to become offline after deleting parent GB device, got %+v", cams)
	}

	// Secret encryption & masking
	camDev, err := svc.SaveCamera(ctx, "t1", SaveCameraInput{
		Name:       "烟感直连球机",
		AccessType: AccessTypeRTSP,
		StreamURL:  "rtsp://admin:SuperSecret@192.168.1.10:554/h264?token=abc",
		SiteID:     "u1",
		BuildingID: "b1",
		FloorID:    "f1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(camDev.StreamURL, "SuperSecret") || strings.Contains(camDev.StreamURL, "abc") {
		t.Fatalf("credentials leaked in masked URL: %s", camDev.StreamURL)
	}
	// Switching access type without supplying a new URL must re-validate the stored URL scheme.
	if _, err := svc.SaveCamera(ctx, "t1", SaveCameraInput{
		ID:         camDev.ID,
		Name:       camDev.Name,
		AccessType: AccessTypeHLS,
	}); err == nil {
		t.Fatal("expected switching rtsp camera to hls without new URL to fail validation")
	}

	camFloor, err := svc.SaveCamera(ctx, "t1", SaveCameraInput{
		Name:       "同楼层通道枪机",
		AccessType: AccessTypeRTSP,
		StreamURL:  "rtsp://192.168.1.11:554/h264",
		SiteID:     "u1",
		BuildingID: "b1",
		FloorID:    "f1",
	})
	if err != nil {
		t.Fatal(err)
	}
	camBldg, err := svc.SaveCamera(ctx, "t1", SaveCameraInput{
		Name:       "建筑大厅总览",
		AccessType: AccessTypeRTSP,
		StreamURL:  "rtsp://192.168.1.12:554/h264",
		SiteID:     "u1",
		BuildingID: "b1",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ReplaceBindings(ctx, "t1", camDev.ID, []BindingInput{{TargetType: BindDevice, TargetID: "dev-1", Priority: 10, AutoPopup: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplaceBindings(ctx, "t1", camBldg.ID, []BindingInput{
		{TargetType: BindBuilding, TargetID: "b1", Priority: 10},
		{TargetType: BindUnit, TargetID: "u1", Priority: 20},
	}); err != nil {
		t.Fatal(err)
	}

	matched, err := svc.MatchAlarmCameras(ctx, "t1", "dev-1", "f1", "b1", "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != 2 || matched[0].ID != camDev.ID || matched[0].MatchSource != "device" || matched[1].ID != camFloor.ID {
		t.Fatalf("unexpected tier 1+2 match result: %+v", matched)
	}

	fallback, err := svc.MatchAlarmCameras(ctx, "t1", "dev-other", "f-empty", "b1", "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(fallback) != 1 || fallback[0].ID != camBldg.ID || fallback[0].MatchSource != "building" {
		t.Fatalf("unexpected building fallback result: %+v", fallback)
	}

	unitFallback, err := svc.MatchAlarmCameras(ctx, "t1", "dev-other", "f-empty", "b-other", "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(unitFallback) != 1 || unitFallback[0].ID != camBldg.ID || unitFallback[0].MatchSource != "unit" {
		t.Fatalf("unexpected unit fallback result: %+v", unitFallback)
	}

	tok, _, err := svc.tokens.Issue("t1", "admin", camDev.ID, appProxy, camDev.ID+"_main", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	claims, err := svc.VerifyPlayToken(tok)
	if err != nil || claims.CameraID != camDev.ID || claims.TenantID != "t1" {
		t.Fatalf("verify play token failed: claims=%+v err=%v", claims, err)
	}
	if _, err := svc.VerifyPlayToken(tok + "tampered"); err == nil {
		t.Fatal("expected tampered token to be rejected")
	}
}

func TestEnsureStreamActiveSingleflightDeduplicatesConcurrentStarts(t *testing.T) {
	var proxyCalls atomic.Int32
	var syncedExternIP atomic.Value
	zlm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/index/api/setServerConfig":
			syncedExternIP.Store(r.URL.Query().Get("rtc.externIP"))
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/index/api/getMediaList":
			_, _ = w.Write([]byte(`{"code":0,"data":[]}`))
		case "/index/api/addStreamProxy":
			proxyCalls.Add(1)
			time.Sleep(80 * time.Millisecond)
			_, _ = w.Write([]byte(`{"code":0,"data":{"key":"__defaultVhost__/live/cam_1_main"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0}`))
		}
	}))
	defer zlm.Close()

	store := NewMemoryStore()
	svc, err := NewService(config.CameraConfig{
		ZLMURL:        zlm.URL,
		ZLMSecret:     "strong-test-secret-value-1234",
		ZLMWebRTCHost: "192.168.10.20",
		AllowedCIDRs:  []*net.IPNet{mustCIDR(t, "192.168.0.0/16")},
	}, "test-jwt-secret-32-chars-minimum-value", store, nil)
	if err != nil {
		t.Fatal(err)
	}
	cam, err := svc.SaveCamera(context.Background(), "t1", SaveCameraInput{
		Name:       "并发测试球机",
		AccessType: AccessTypeRTSP,
		StreamURL:  "rtsp://192.168.1.55:554/stream1",
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.StartPlaySession(context.Background(), "t1", "admin", cam.ID, "main")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("concurrent StartPlaySession failed: %v", e)
		}
	}
	if got := proxyCalls.Load(); got != 1 {
		t.Fatalf("expected singleflight to trigger addStreamProxy once, got %d", got)
	}
	if got, _ := syncedExternIP.Load().(string); got != "192.168.10.20" {
		t.Fatalf("expected rtc.externIP to sync to ZLM, got %q", got)
	}
}

func TestSaveCameraCoordinateValidation(t *testing.T) {
	store := NewMemoryStore()
	svc, err := NewService(config.CameraConfig{
		AllowedCIDRs: []*net.IPNet{mustCIDR(t, "192.168.0.0/16")},
	}, "test-jwt-secret-32-chars-minimum-value", store, nil)
	if err != nil {
		t.Fatal(err)
	}
	half, over := 0.5, 1.2
	if _, err := svc.SaveCamera(context.Background(), "t1", SaveCameraInput{
		Name: "单边坐标", AccessType: AccessTypeRTSP, StreamURL: "rtsp://192.168.1.50:554/s1", X: &half,
	}); err == nil {
		t.Fatal("expected error when only X is set")
	}
	if _, err := svc.SaveCamera(context.Background(), "t1", SaveCameraInput{
		Name: "越界坐标", AccessType: AccessTypeRTSP, StreamURL: "rtsp://192.168.1.50:554/s1", X: &over, Y: &half,
	}); err == nil {
		t.Fatal("expected error when X > 1")
	}
	saved, err := svc.SaveCamera(context.Background(), "t1", SaveCameraInput{
		Name: "合法坐标", AccessType: AccessTypeRTSP, StreamURL: "rtsp://192.168.1.50:554/s1", FloorID: "fl-1", X: &half, Y: &half,
	})
	if err != nil {
		t.Fatalf("unexpected error for valid coordinates: %v", err)
	}
	if saved.X == nil || saved.Y == nil || *saved.X != 0.5 || *saved.Y != 0.5 {
		t.Fatalf("expected coordinates (0.5, 0.5), got (%v, %v)", saved.X, saved.Y)
	}
}
