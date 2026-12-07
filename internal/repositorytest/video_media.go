package repositorytest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

type videoMediaRepository interface {
	SaveVideoEvent(context.Context, model.VideoAlarmEvent) (bool, error)
	GetVideoEvent(context.Context, string, string) (model.VideoAlarmEvent, error)
	ListPendingVideoEvents(context.Context, int) ([]model.VideoAlarmEvent, error)
}

func VideoMediaRetries(t *testing.T, repo videoMediaRepository) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	for i := 0; i < 110; i++ {
		v := model.VideoAlarmEvent{TenantID: "media-retry", EventID: fmt.Sprintf("delayed-%d", i), EventTime: int64(i), Raw: map[string]any{"mediaTransferStatus": "FAILED", "mediaRetryAt": now + 60000, "mediaLastAttemptAt": now}}
		if _, err := repo.SaveVideoEvent(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []model.VideoAlarmEvent{
		{TenantID: "media-retry", EventID: "ready-new", EventTime: 1000, Raw: map[string]any{"mediaTransferStatus": "PENDING"}},
		{TenantID: "media-retry", EventID: "ready-old", EventTime: 1, Raw: map[string]any{"mediaTransferStatus": "FAILED", "mediaRetryAt": now - 1, "mediaLastAttemptAt": now - 60000}},
	} {
		if _, err := repo.SaveVideoEvent(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	items, err := repo.ListPendingVideoEvents(ctx, 100)
	if err != nil || len(items) != 2 || items[0].EventID != "ready-new" || items[1].EventID != "ready-old" {
		t.Fatalf("delayed failures starved ready media: %+v %v", items, err)
	}
	got, err := repo.GetVideoEvent(ctx, "media-retry", "delayed-1")
	if err != nil || got.EventID != "delayed-1" {
		t.Fatalf("durable event: %+v %v", got, err)
	}
	if _, err = repo.GetVideoEvent(ctx, "other-tenant", "delayed-1"); err == nil {
		t.Fatal("cross-tenant video event returned")
	}
}

// VideoEventFilter checks that AlarmFilter.VideoEventID matches any attached
// video slot in PG and Memory without matching unrelated alarms.
func VideoEventFilter(t *testing.T, repo ports.Repository) {
	t.Helper()
	ctx := context.Background()
	target := model.VideoAlarmEvent{TenantID: "vf-t", EventID: "evt-target"}
	other := model.VideoAlarmEvent{TenantID: "vf-t", EventID: "evt-other"}
	for _, tc := range []struct {
		id, dev, status string
		details         map[string]any
	}{
		{"a-videoEvent", "d1", "CLOSED", map[string]any{"videoEvent": target}},
		{"a-latest", "d2", "RECOVERED", map[string]any{"latestVideoEvent": target}},
		{"a-confirm", "d3", "ACTIVE", map[string]any{"videoConfirmation": target}},
		{"a-other", "d4", "ACTIVE", map[string]any{"videoEvent": other}},
		{"a-nil", "d5", "ACTIVE", map[string]any{"videoEvent": nil}},
	} {
		if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{
			TenantID: "vf-t", ID: tc.id, DeviceID: tc.dev, RuleID: tc.id,
			Status: tc.status, Details: tc.details, LastTriggeredAt: 100,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := repo.UpsertAlarm(ctx, model.Alarm{
		TenantID: "vf-other-tenant", ID: "a-cross", DeviceID: "d1", RuleID: "a-cross",
		Status: "ACTIVE", Details: map[string]any{"videoEvent": target}, LastTriggeredAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "vf-t", VideoEventID: "evt-target"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d matching alarms, want 3: %+v", len(got), got)
	}
}

// RecentDeviceMessages verifies batched per-device recent standard message reads
// preserve descending timestamp/ID ordering and per-device caps cleanly.
func RecentDeviceMessages(t *testing.T, repo ports.Repository) {
	t.Helper()
	ctx := context.Background()
	for i := 1; i <= 4; i++ {
		for _, dev := range []string{"d1", "d2"} {
			if err := repo.SaveStandardMessage(ctx, model.StandardMessage{
				TenantID: "rdm-t", DeviceID: dev,
				MessageID:    fmt.Sprintf("%s-m%d", dev, i),
				RawMessageID: fmt.Sprintf("raw-%s-%d", dev, i),
				MessageType:  model.PropertyReport,
				Timestamp:    int64(i * 100),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := repo.SaveStandardMessage(ctx, model.StandardMessage{
		TenantID: "rdm-other", DeviceID: "d1", MessageID: "cross", RawMessageID: "cross", Timestamp: 9999,
	}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListRecentDeviceMessages(ctx, "rdm-t", []string{"d1", "d2", "missing"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["d1"]) != 2 || got["d1"][0].MessageID != "d1-m4" || got["d1"][1].MessageID != "d1-m3" {
		t.Fatalf("unexpected d1 messages: %+v", got["d1"])
	}
	if len(got["d2"]) != 2 || got["d2"][0].MessageID != "d2-m4" || got["d2"][1].MessageID != "d2-m3" {
		t.Fatalf("unexpected d2 messages: %+v", got["d2"])
	}
	if len(got["missing"]) != 0 {
		t.Fatalf("unexpected missing device messages: %+v", got["missing"])
	}
}
