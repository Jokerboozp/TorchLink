package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"iot-platform/internal/model"
)

func TestRawMarksSanitizesUTF8AndDrainsQueue(t *testing.T) {
	repo := testRepository(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC).UnixMilli()
	if err := repo.EnsurePartitions(ctx, time.UnixMilli(now)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"raw-bad", "raw-ok"} {
		_, err := repo.SaveRawIndex(ctx, model.RawArchiveIndex{
			MessageID: id, TenantID: "t-marks", ProductID: "p", DeviceID: "d",
			Protocol: "json", PayloadFormat: "json", ObjectBucket: "b", ObjectKey: "k",
			ReceivedAt: now, ArchivedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	marks := newRawMarks(repo)
	defer marks.close()

	// Simulate an upstream message containing truncated invalid UTF-8 and a NUL byte alongside a normal row in the same month.
	badMsg := strings.Repeat("中文错误信息", 90)[:512] + "\x00tail"
	marks.addParsed("t-marks", "raw-bad", now, now+10, badMsg)
	marks.addParsed("t-marks", "raw-ok", now, now+20, "")
	marks.flush()

	marks.mu.Lock()
	pending := len(marks.parse)
	marks.mu.Unlock()
	if pending != 0 {
		t.Fatalf("expected pending parse marks to drain, got %d", pending)
	}
	badRow, err := repo.GetRawIndex(ctx, "t-marks", "raw-bad")
	if err != nil || badRow.ParseAttemptedAt != now+10 {
		t.Fatalf("badRow=%+v err=%v", badRow, err)
	}
	okRow, err := repo.GetRawIndex(ctx, "t-marks", "raw-ok")
	if err != nil || okRow.ParseAttemptedAt != now+20 {
		t.Fatalf("okRow=%+v err=%v", okRow, err)
	}
}

func TestRawMarksDropsPoisonEntryAfterMaxRetries(t *testing.T) {
	repo := testRepository(t)
	pool := repo.pool
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC).UnixMilli()
	if err := repo.EnsurePartitions(ctx, time.UnixMilli(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SaveRawIndex(ctx, model.RawArchiveIndex{
		MessageID: "raw-good", TenantID: "t-poison", ProductID: "p", DeviceID: "d",
		Protocol: "json", PayloadFormat: "json", ObjectBucket: "b", ObjectKey: "k",
		ReceivedAt: now, ArchivedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Add a trigger that raises an error only for 'raw-poison' so the batch fails
	// and we verify isolation + retry exhaustion without poisoning 'raw-good'.
	if _, err := pool.Exec(ctx, `
CREATE OR REPLACE FUNCTION reject_poison_raw_mark() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.message_id = 'raw-poison' THEN
    RAISE EXCEPTION 'simulated poison row';
  END IF;
  RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS raw_archive_index_poison_test ON raw_archive_index;
CREATE TRIGGER raw_archive_index_poison_test BEFORE UPDATE ON raw_archive_index
FOR EACH ROW EXECUTE FUNCTION reject_poison_raw_mark();`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS raw_archive_index_poison_test ON raw_archive_index; DROP FUNCTION IF EXISTS reject_poison_raw_mark();`)
	}()
	if _, err := repo.SaveRawIndex(ctx, model.RawArchiveIndex{
		MessageID: "raw-poison", TenantID: "t-poison", ProductID: "p", DeviceID: "d",
		Protocol: "json", PayloadFormat: "json", ObjectBucket: "b", ObjectKey: "k",
		ReceivedAt: now, ArchivedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	marks := &rawMarks{r: repo, publish: map[rawKey]publishMark{}, parse: map[rawKey]parseMark{}, wake: make(chan struct{}, 1), done: make(chan struct{}), stopped: make(chan struct{})}
	marks.addParsed("t-poison", "raw-poison", now, now+10, "bad")
	marks.addParsed("t-poison", "raw-good", now, now+20, "ok")

	for i := 0; i < rawMarkMaxRetries; i++ {
		marks.flush()
	}

	goodRow, err := repo.GetRawIndex(ctx, "t-poison", "raw-good")
	if err != nil || goodRow.ParseAttemptedAt != now+20 {
		t.Fatalf("poison row blocked good row in same month: goodRow=%+v err=%v", goodRow, err)
	}
	marks.mu.Lock()
	pending := len(marks.parse)
	marks.mu.Unlock()
	if pending != 0 {
		t.Fatalf("poison row stayed queued after %d retries: pending=%d", rawMarkMaxRetries, pending)
	}
}
