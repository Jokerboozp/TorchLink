package rawstore

import (
	"context"
	"fmt"
	"testing"

	"iot-platform/internal/model"
)

type recordingDatabase struct {
	messages map[string]model.RawMessage
}

func newRecordingDatabase() *recordingDatabase {
	return &recordingDatabase{messages: map[string]model.RawMessage{}}
}

func (d *recordingDatabase) SaveRawMessage(_ context.Context, value model.RawMessage) error {
	d.messages[value.MessageID] = value
	return nil
}

func (d *recordingDatabase) GetRawMessage(_ context.Context, _, messageID string) (model.RawMessage, error) {
	value, ok := d.messages[messageID]
	if !ok {
		return model.RawMessage{}, fmt.Errorf("raw message not found")
	}
	return value, nil
}

type legacyReader struct {
	messages map[string]model.RawMessage
}

func (l *legacyReader) GetRaw(_ context.Context, idx model.RawArchiveIndex) (model.RawMessage, error) {
	v, ok := l.messages[idx.ObjectKey]
	if !ok {
		return model.RawMessage{}, fmt.Errorf("legacy raw not found")
	}
	return v, nil
}

func rawMessage(id, device string, receivedAt int64) model.RawMessage {
	return model.RawMessage{
		MessageID:     id,
		TenantID:      "tenant-1",
		ProductID:     "product-1",
		DeviceID:      device,
		ReceivedAt:    receivedAt,
		PayloadFormat: "json",
		Payload:       []byte(`{"value":1}`),
	}
}

func TestStoreWritesAndReadsPostgreSQLAndLegacy(t *testing.T) {
	pg := newRecordingDatabase()
	legacyMsg := rawMessage("legacy-1", "device-1", 1_000_000)
	store := New(Config{
		PostgreSQL: pg,
		Legacy:     &legacyReader{messages: map[string]model.RawMessage{"legacy-key": legacyMsg}},
	})

	idx, err := store.PutRaw(context.Background(), rawMessage("pg-1", "device-1", 2_000_000))
	if err != nil {
		t.Fatalf("store postgres message: %v", err)
	}
	if idx.ObjectBucket != PostgreSQLBucket {
		t.Fatalf("bucket = %q, want %q", idx.ObjectBucket, PostgreSQLBucket)
	}
	if got, err := store.GetRaw(context.Background(), idx); err != nil || got.MessageID != "pg-1" {
		t.Fatalf("read postgres raw: got=%v err=%v", got, err)
	}
	if got, err := store.GetRaw(context.Background(), model.RawArchiveIndex{ObjectBucket: "archive", ObjectKey: "legacy-key"}); err != nil || got.MessageID != "legacy-1" {
		t.Fatalf("read legacy raw: got=%v err=%v", got, err)
	}
}

func TestStoreRejectsMissingDatabase(t *testing.T) {
	store := New(Config{})
	if _, err := store.PutRaw(context.Background(), rawMessage("missing-1", "device-1", 4_000_000)); err == nil {
		t.Fatal("expected missing database error")
	}
}
