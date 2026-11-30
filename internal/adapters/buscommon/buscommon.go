// Package buscommon holds retry, outage-blocking, metrics, and dead-letter
// helpers shared by the Kafka and PostgreSQL event bus adapters.
package buscommon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	// InitialAttempts run before a failure is judged as message-specific or as
	// a dependency outage.
	InitialAttempts = 3
	// DefaultMaxBlock bounds how long a dependency outage may hold a message
	// before it is moved to the dead-letter topic.
	DefaultMaxBlock = 30 * time.Minute
	// ConsumerStallAfter reports an unhealthy consumer when in-flight messages
	// make no progress for longer than this duration.
	ConsumerStallAfter = 2 * time.Minute
	// MaxDeadLetterPreview bounds the payload text returned by DeadLetters.
	MaxDeadLetterPreview = 4096
)

// Metrics receives consumer counters and gauges; *metrics.Registry implements it.
type Metrics interface {
	Inc(string)
	Set(string, float64)
}

// Tracker records per-group handler successes, outage holds, and metrics.
type Tracker struct {
	mu          sync.Mutex
	metrics     Metrics
	maxBlock    time.Duration
	lastSuccess map[string]time.Time
	blocked     map[string]map[uint64]time.Time
	blockSeq    uint64
}

func NewTracker() *Tracker {
	return &Tracker{
		lastSuccess: map[string]time.Time{},
		blocked:     map[string]map[uint64]time.Time{},
	}
}

func (t *Tracker) SetMetrics(m Metrics) {
	t.mu.Lock()
	t.metrics = m
	t.mu.Unlock()
}

func (t *Tracker) SetMaxBlock(d time.Duration) {
	t.mu.Lock()
	t.maxBlock = d
	t.mu.Unlock()
}

func (t *Tracker) MaxBlockDuration() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.maxBlock <= 0 {
		return DefaultMaxBlock
	}
	return t.maxBlock
}

func (t *Tracker) Succeeded(group string, now time.Time) {
	t.mu.Lock()
	t.lastSuccess[group] = now
	t.mu.Unlock()
}

func (t *Tracker) SucceededSince(group string, since time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastSuccess[group].After(since)
}

// Block records a message held by a transient failure; the gauge
// consumer_blocked_seconds_<group> reports the longest current hold.
func (t *Tracker) Block(group string, since, now time.Time) uint64 {
	t.mu.Lock()
	t.blockSeq++
	id := t.blockSeq
	if t.blocked[group] == nil {
		t.blocked[group] = map[uint64]time.Time{}
	}
	t.blocked[group][id] = since
	t.mu.Unlock()
	t.UpdateBlockedGauge(group, now)
	return id
}

func (t *Tracker) Unblock(group string, id uint64, now time.Time) {
	t.mu.Lock()
	delete(t.blocked[group], id)
	t.mu.Unlock()
	t.UpdateBlockedGauge(group, now)
}

func (t *Tracker) UpdateBlockedGauge(group string, now time.Time) {
	t.mu.Lock()
	m := t.metrics
	oldest := time.Time{}
	for _, since := range t.blocked[group] {
		if oldest.IsZero() || since.Before(oldest) {
			oldest = since
		}
	}
	t.mu.Unlock()
	if m == nil {
		return
	}
	seconds := 0.0
	if !oldest.IsZero() {
		seconds = now.Sub(oldest).Seconds()
	}
	m.Set("consumer_blocked_seconds_"+MetricGroup(group), seconds)
}

func (t *Tracker) Count(names ...string) {
	t.mu.Lock()
	m := t.metrics
	t.mu.Unlock()
	if m != nil {
		for _, name := range names {
			m.Inc(name)
		}
	}
}

// HandleOptions supplies adapter-specific callbacks for HandleMessage.
type HandleOptions struct {
	Now        func() time.Time
	RetryDelay func(attempt int) time.Duration
	PublishDLQ func(ctx context.Context, topic, key string, payload []byte) error
	Logger     func() *slog.Logger
}

// HandleMessage runs h until the message is settled or ctx ends:
//   - success settles it;
//   - model.ErrPermanent dead-letters it at once;
//   - other errors retry with backoff; if other messages in the same group
//     succeed meanwhile or maxBlock elapses, the message is dead-lettered.
func (t *Tracker) HandleMessage(ctx context.Context, opts HandleOptions, topic, group, key string, payload []byte, h ports.Handler) bool {
	var handleErr error
	firstFailure := time.Time{}
	blockID := uint64(0)
	defer func() {
		if blockID != 0 {
			t.Unblock(group, blockID, opts.Now())
		}
	}()
	for attempt := 1; ; attempt++ {
		handleErr = h(ctx, payload)
		if handleErr == nil {
			t.Succeeded(group, opts.Now())
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if errors.Is(handleErr, model.ErrPermanent) {
			break
		}
		now := opts.Now()
		if firstFailure.IsZero() {
			firstFailure = now
		}
		if attempt >= InitialAttempts {
			if t.SucceededSince(group, firstFailure) || now.Sub(firstFailure) >= t.MaxBlockDuration() {
				break
			}
			if blockID == 0 {
				blockID = t.Block(group, firstFailure, now)
				opts.Logger().Warn("message processing blocked by a transient failure; retrying until dependencies recover", "topic", topic, "group", group, "error", handleErr)
			}
			t.Count("consumer_retry_total")
			t.UpdateBlockedGauge(group, now)
		}
		timer := time.NewTimer(opts.RetryDelay(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	dlq := EncodeDeadLetter(topic, group, handleErr, payload)
	if RetryUntilSuccess(ctx, 250*time.Millisecond, func() error {
		return opts.PublishDLQ(ctx, model.DLQTopic(group), key, dlq)
	}) != nil {
		return false
	}
	t.Count("dlq_published_total", "dlq_published_"+MetricGroup(group)+"_total")
	opts.Logger().Error("message moved to dead-letter topic", "topic", topic, "group", group, "error", handleErr)
	return true
}

// MetricGroup turns a consumer group into a metric name segment, matching
// kafka_lag_<group> gauges.
func MetricGroup(group string) string {
	return strings.NewReplacer("iot-platform-", "", "-", "_", ".", "_").Replace(group)
}

// Backoff grows quadratically from 250ms and is capped at 30s.
func Backoff(attempt int) time.Duration {
	return min(time.Duration(attempt*attempt)*250*time.Millisecond, 30*time.Second)
}

// RetryUntilSuccess retries op after delay until it succeeds or ctx ends.
func RetryUntilSuccess(ctx context.Context, delay time.Duration, op func() error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := op(); err == nil {
			return nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// EncodeDeadLetter wraps a failed message payload and error metadata into JSON.
func EncodeDeadLetter(topic, group string, cause error, payload []byte) []byte {
	message := struct {
		SourceTopic     string          `json:"sourceTopic"`
		ConsumerGroup   string          `json:"consumerGroup"`
		RetryCount      int             `json:"retryCount"`
		Error           string          `json:"error"`
		Payload         json.RawMessage `json:"payload"`
		PayloadEncoding string          `json:"payloadEncoding,omitempty"`
	}{SourceTopic: topic, ConsumerGroup: group, RetryCount: InitialAttempts, Error: cause.Error()}
	if json.Valid(payload) {
		message.Payload = json.RawMessage(payload)
	} else {
		message.Payload, _ = json.Marshal(base64.StdEncoding.EncodeToString(payload))
		message.PayloadEncoding = "base64"
	}
	body, _ := json.Marshal(message)
	return body
}

// DecodeDeadLetter parses a stored dead-letter envelope into model.DeadLetter.
func DecodeDeadLetter(group string, partition int, offset int64, ts time.Time, key string, raw []byte) model.DeadLetter {
	var body struct {
		SourceTopic     string          `json:"sourceTopic"`
		Error           string          `json:"error"`
		RetryCount      int             `json:"retryCount"`
		Payload         json.RawMessage `json:"payload"`
		PayloadEncoding string          `json:"payloadEncoding"`
	}
	item := model.DeadLetter{Group: group, Partition: partition, Offset: offset, Time: ts, Key: key}
	if json.Unmarshal(raw, &body) != nil {
		item.Error = "死信内容无法解析"
		return item
	}
	item.SourceTopic, item.Error, item.RetryCount, item.PayloadEncoding = body.SourceTopic, body.Error, body.RetryCount, body.PayloadEncoding
	payload := string(body.Payload)
	if body.PayloadEncoding == "base64" {
		_ = json.Unmarshal(body.Payload, &payload)
	}
	if len(payload) > MaxDeadLetterPreview {
		payload, item.Truncated = payload[:MaxDeadLetterPreview], true
	}
	item.Payload = payload
	return item
}

// ExtractReplayPayload validates a dead-letter envelope belongs to target and
// decodes its original payload bytes for republishing.
func ExtractReplayPayload(raw []byte, target string, partition int, offset int64) ([]byte, error) {
	var body struct {
		SourceTopic     string          `json:"sourceTopic"`
		Payload         json.RawMessage `json:"payload"`
		PayloadEncoding string          `json:"payloadEncoding"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.SourceTopic != target {
		return nil, fmt.Errorf("dead letter %d/%d does not belong to %s", partition, offset, target)
	}
	payload := []byte(body.Payload)
	if body.PayloadEncoding == "base64" {
		var encoded string
		if err := json.Unmarshal(body.Payload, &encoded); err != nil {
			return nil, err
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, err
		}
		payload = decoded
	}
	return payload, nil
}
