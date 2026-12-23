package rawstore

import (
	"context"
	"fmt"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const PostgreSQLBucket = "postgres"

type Config struct {
	PostgreSQL ports.RawMessageDatabase
	Legacy     ports.RawMessageReader
}

// Store persists raw messages directly to PostgreSQL and falls back to the
// optional legacy reader for historical archive indices stored outside
// PostgreSQL.
type Store struct {
	postgres ports.RawMessageDatabase
	legacy   ports.RawMessageReader
}

func New(cfg Config) *Store {
	return &Store{
		postgres: cfg.PostgreSQL,
		legacy:   cfg.Legacy,
	}
}

func (s *Store) PutRaw(ctx context.Context, value model.RawMessage) (model.RawArchiveIndex, error) {
	if s.postgres == nil {
		return model.RawArchiveIndex{}, fmt.Errorf("postgres raw message store is not configured")
	}
	if err := s.postgres.SaveRawMessage(ctx, value); err != nil {
		return model.RawArchiveIndex{}, err
	}
	return model.RawArchiveIndex{
		MessageID:     value.MessageID,
		TenantID:      value.TenantID,
		ProductID:     value.ProductID,
		DeviceID:      value.DeviceID,
		Protocol:      value.Protocol,
		PayloadFormat: value.PayloadFormat,
		ObjectBucket:  PostgreSQLBucket,
		ObjectKey:     value.MessageID,
		PayloadHash:   value.PayloadHash(),
		PayloadSize:   len(value.Payload),
		ReceivedAt:    value.ReceivedAt,
		ArchivedAt:    time.Now().UnixMilli(),
	}, nil
}

func (s *Store) GetRaw(ctx context.Context, index model.RawArchiveIndex) (model.RawMessage, error) {
	if index.ObjectBucket == "" || index.ObjectBucket == PostgreSQLBucket {
		if s.postgres == nil {
			return model.RawMessage{}, fmt.Errorf("postgres raw message store is not configured")
		}
		return s.postgres.GetRawMessage(ctx, index.TenantID, index.MessageID)
	}
	if s.legacy == nil {
		return model.RawMessage{}, fmt.Errorf("legacy raw message reader is not configured for bucket %q", index.ObjectBucket)
	}
	return s.legacy.GetRaw(ctx, index)
}
