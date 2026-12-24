package onboarding

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
)

func verificationFixture(t *testing.T, rules model.VerificationRules) (*Service, *memory.Repository, map[string]model.RawMessage) {
	t.Helper()
	ctx := context.Background()
	repo := memory.NewRepository()
	p := model.Product{ID: "p", TenantID: "t", Name: "烟感", Status: "ENABLED", Transport: "HTTP", ProtocolPackageID: StandardPackageID, VerificationRules: &rules, CreatedAt: time.Now().Add(-48 * time.Hour).UnixMilli()}
	if err := repo.SaveProduct(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{TenantID: "t", ID: "d", ProductID: "p", Name: "现场烟感", Status: "ENABLED", Connector: "HTTP", CreatedAt: p.CreatedAt}); err != nil {
		t.Fatal(err)
	}
	raws := map[string]model.RawMessage{}
	s := New(repo, nil, "", nil)
	s.LoadRaw = func(_ context.Context, idx model.RawArchiveIndex) (model.RawMessage, error) {
		raw, ok := raws[idx.MessageID]
		if !ok {
			return raw, model.ErrNotFound
		}
		return raw, nil
	}
	return s, repo, raws
}

func putVerificationEvidence(t *testing.T, repo *memory.Repository, raws map[string]model.RawMessage, id, source, version string, at int64, kind model.MessageType, event string, parsed bool) {
	t.Helper()
	raws[id] = model.RawMessage{TenantID: "t", ProductID: "p", DeviceID: "d", MessageID: id, Source: source, ProtocolID: parser.StandardProtocolID, ProtocolVersion: version}
	if _, err := repo.SaveRawIndex(context.Background(), model.RawArchiveIndex{TenantID: "t", ProductID: "p", DeviceID: "d", MessageID: id, ReceivedAt: at}); err != nil {
		t.Fatal(err)
	}
	if parsed {
		if err := repo.SaveStandardMessage(context.Background(), model.StandardMessage{TenantID: "t", ProductID: "p", DeviceID: "d", MessageID: "std-" + id, RawMessageID: id, MessageType: kind, Properties: map[string]any{"temperature": 25}, Event: map[string]any{"id": event}, Timestamp: at}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeviceVerificationUsesFieldVersionAndIndependentRules(t *testing.T) {
	rules := model.VerificationRules{Mode: "event", MinMessages: 1, WindowSeconds: 86400, RequiredEvents: []string{"self_test"}, RequiredProperties: []string{"temperature"}}
	s, repo, raws := verificationFixture(t, rules)
	now := time.Now().UnixMilli()
	ctx := context.Background()
	for _, row := range []struct{ id, source, version string }{{"sim", "managed-device", "1.0.0"}, {"replay", "replay", "1.0.0"}, {"old", "standard-http", "0.9.0"}, {"unknown-version", "standard-http", ""}} {
		putVerificationEvidence(t, repo, raws, row.id, row.source, row.version, now-1000, model.EventReport, "self_test", true)
	}
	result, err := s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status == "VERIFIED" || result.MessageCount != 0 {
		t.Fatalf("nonfield evidence accepted: %+v %v", result, err)
	}
	putVerificationEvidence(t, repo, raws, "field", "standard-http", "1.0.0", now-int64(time.Hour/time.Millisecond), model.EventReport, "self_test", true)
	result, err = s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status != "VERIFIED" || result.MessageCount != 1 {
		t.Fatalf("event device wrongly requires two reports/15 minutes: %+v %v", result, err)
	}
	putVerificationEvidence(t, repo, raws, "failed", "standard-http", "1.0.0", now, model.EventReport, "", false)
	result, err = s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status == "VERIFIED" {
		t.Fatalf("latest parse failure must block: %+v %v", result, err)
	}
	if _, err = s.VerifyDevice(ctx, "foreign", "d"); !errors.Is(err, model.ErrNotFound) {
		t.Fatal("cross tenant", err)
	}
}

func TestTemplateFingerprintPinsStandardPlanPublicAddress(t *testing.T) {
	for _, transport := range []string{"MQTT_HTTP", "", "MQTT", "HTTP"} {
		t.Run("transport-"+transport, func(t *testing.T) {
			s, repo, _ := verificationFixture(t, model.VerificationRules{Mode: "low_frequency", MinMessages: 1, WindowSeconds: 86400})
			ctx := context.Background()
			s.PublicHTTP, s.PublicMQTT = "https://first.example.test", "mqtts://first.example.test:8883"
			product, err := repo.GetProduct(ctx, "t", "p")
			if err != nil {
				t.Fatal(err)
			}
			product.Transport = transport
			if err = repo.SaveProduct(ctx, product); err != nil {
				t.Fatal(err)
			}
			plan, err := s.Plan(ctx, "t", product)
			if err != nil {
				t.Fatal(err)
			}
			first, err := s.TemplateFingerprint(ctx, "t", "p")
			if err != nil {
				t.Fatal(err)
			}
			// Changing the unused endpoint does not change the selected channel's fingerprint.
			if plan.Connector == "MQTT" {
				s.PublicHTTP = "https://unused-changed.example.test"
			} else {
				s.PublicMQTT = "mqtts://unused-changed.example.test:8883"
			}
			same, err := s.TemplateFingerprint(ctx, "t", "p")
			if err != nil || same != first {
				t.Fatal("fingerprint changed for unused endpoint", plan.Connector, err)
			}
			if plan.Connector == "MQTT" {
				s.PublicMQTT = "mqtts://selected-changed.example.test:8883"
			} else {
				s.PublicHTTP = "https://selected-changed.example.test"
			}
			changed, err := s.TemplateFingerprint(ctx, "t", "p")
			if err != nil || changed == first {
				t.Fatal("fingerprint ignored selected endpoint change", plan.Connector, err)
			}
		})
	}
}

func TestDeviceVerificationPeriodicGapAndRequiredTypes(t *testing.T) {
	s, repo, raws := verificationFixture(t, model.VerificationRules{Mode: "periodic", MinMessages: 2, WindowSeconds: 7200, MaxGapSeconds: 120, RequiredMessageTypes: []string{"PROPERTY_REPORT", "STATE_CHANGE"}})
	now := time.Now().UnixMilli()
	ctx := context.Background()
	putVerificationEvidence(t, repo, raws, "a", "standard-http", "1.0.0", now-600000, model.PropertyReport, "", true)
	putVerificationEvidence(t, repo, raws, "b", "standard-http", "1.0.0", now-1000, model.StateChange, "", true)
	result, err := s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status == "VERIFIED" {
		t.Fatal("long gap accepted", result, err)
	}
	putVerificationEvidence(t, repo, raws, "c", "standard-http", "1.0.0", now, model.PropertyReport, "", true)
	result, err = s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status != "VERIFIED" {
		t.Fatal(result, err)
	}
}

func TestDeviceVerificationRejectsLateFramesFromPreviousConnection(t *testing.T) {
	s, repo, raws := verificationFixture(t, model.VerificationRules{Mode: "low_frequency", MinMessages: 1, WindowSeconds: 86400})
	ctx := context.Background()
	now := time.Now().UnixMilli()
	profile := model.DeviceAccessProfile{TenantID: "t", ID: "dial-1", ProductID: "p", DeviceID: "d", Mode: "listener", ConnectionMode: "dial", Network: "tcp", Host: "old-device.local", Port: 9000, UpdatedAt: now - 1000}
	oldFingerprint := profile.ConfigurationFingerprint()
	profile.Host = "current-device.local"
	if err := repo.SaveDeviceAccessProfile(ctx, profile); err != nil {
		t.Fatal(err)
	}
	d, _ := repo.GetManagedDevice(ctx, "t", "d")
	d.ConnectorProfileID = profile.ID
	if err := repo.SaveManagedDevice(ctx, d); err != nil {
		t.Fatal(err)
	}
	putVerificationEvidence(t, repo, raws, "late", "go-protocol-tcp-listener", "1.0.0", now, model.PropertyReport, "", true)
	raw := raws["late"]
	raw.Metadata = map[string]any{"profileId": profile.ID, "profileFingerprint": oldFingerprint}
	raws["late"] = raw
	result, err := s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status == "VERIFIED" || result.MessageCount != 0 {
		t.Fatal("late old-connection data accepted", result, err)
	}
	raw.Metadata["profileFingerprint"] = profile.ConfigurationFingerprint()
	raws["late"] = raw
	result, err = s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status != "VERIFIED" || result.ProfileFingerprint != profile.ConfigurationFingerprint() {
		t.Fatal("current connection evidence rejected", result, err)
	}
}

func TestDeviceVerificationAcceptsStandardEventIdentifier(t *testing.T) {
	s, repo, raws := verificationFixture(t, model.VerificationRules{Mode: "event", MinMessages: 1, WindowSeconds: 86400, RequiredEvents: []string{"selfTest"}})
	ctx := context.Background()
	now := time.Now().UnixMilli()
	putVerificationEvidence(t, repo, raws, "event", "standard-http", "1.0.0", now, model.EventReport, "", false)
	raw := raws["event"]
	raw.ReceivedAt = now
	raw.Headers = map[string]string{"messageKind": "event"}
	raw.Payload = []byte(fmt.Sprintf(`{"id":"sample-event","timestamp":%d,"version":"1.0","event":"selfTest","data":{"result":"ok"}}`, now))
	message, err := (parser.StandardParser{}).Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.SaveStandardMessage(ctx, *message); err != nil {
		t.Fatal(err)
	}
	raws["event"] = raw
	result, err := s.VerifyDevice(ctx, "t", "d")
	if err != nil || result.Status != "VERIFIED" {
		t.Fatal("standard event identifier was not recognized", result, err)
	}
}
