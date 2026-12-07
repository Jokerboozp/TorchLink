package buscommon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestConsumerTrackerLifecycleAndDedup(t *testing.T) {
	tr := NewConsumerTracker()
	id1 := tr.AddSubscription("topic-a", "g1")
	id2 := tr.AddSubscription("topic-a", "g1")
	id3 := tr.AddSubscription("topic-b", "g2")

	unique := tr.UniqueSubscriptions()
	if len(unique) != 2 {
		t.Fatalf("expected 2 unique subscriptions, got %+v", unique)
	}
	if _, _, still := tr.RemoveSubscription(id1); !still {
		t.Fatal("expected duplicate subscription to still be active")
	}
	if _, _, still := tr.RemoveSubscription(id2); still {
		t.Fatal("expected last subscription for pair to report inactive")
	}
	if _, _, still := tr.RemoveSubscription(id3); still {
		t.Fatal("expected removed id3 to report inactive")
	}
	if len(tr.UniqueSubscriptions()) != 0 {
		t.Fatalf("expected empty subscriptions, got %+v", tr.UniqueSubscriptions())
	}

	now := time.Unix(1000, 0)
	tr.Started("g1", now)
	if err := tr.Health("bus", now.Add(ConsumerStallAfter+time.Second)); err == nil || !strings.Contains(err.Error(), "without progress") {
		t.Fatalf("expected stall error, got %v", err)
	}
	tr.Finished("g1", now.Add(time.Second))
	if err := tr.Health("bus", now.Add(time.Hour)); err != nil {
		t.Fatalf("expected healthy after finish, got %v", err)
	}
}

func TestSuperviseClearsErrorOnCancellation(t *testing.T) {
	tr := NewConsumerTracker()
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	Supervise(ctx, "t", "g", time.Second, func() *slog.Logger {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}, "test", func() bool { return false }, tr, func() error {
		attempts++
		cancel()
		return errors.New("boom")
	})
	if attempts != 1 {
		t.Fatalf("attempts=%d, want 1", attempts)
	}
	if err := tr.Error("g"); err != nil {
		t.Fatalf("expected error cleared after supervise exit, got %v", err)
	}
}

func TestDecodeDeadLetterTruncatesUTF8Safely(t *testing.T) {
	long := strings.Repeat("消防告警日志", 1000)
	raw, _ := json.Marshal(map[string]any{
		"sourceTopic": "iot.raw",
		"error":       "bad",
		"retryCount":  3,
		"payload":     map[string]any{"msg": long},
	})
	item := DecodeDeadLetter("parser", 0, 1, time.Now(), "k", raw)
	if !item.Truncated || len(item.Payload) > MaxDeadLetterPreview || !utf8.ValidString(item.Payload) {
		t.Fatalf("invalid truncated dead letter preview: truncated=%v len=%d valid=%v", item.Truncated, len(item.Payload), utf8.ValidString(item.Payload))
	}
}
