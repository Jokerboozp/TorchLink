package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	// busInitialAttempts run before a failure is judged as message-specific or as
	// a dependency outage.
	busInitialAttempts = 3
	// busDefaultMaxBlock bounds how long a dependency outage may hold a message
	// before it is moved to the dead-letter topic.
	busDefaultMaxBlock = 30 * time.Minute
	// busConsumerStallAfter reports an unhealthy consumer when in-flight messages
	// make no progress for longer than this duration.
	busConsumerStallAfter = 2 * time.Minute
	// busMaxDeadLetterPreview bounds the payload text returned by DeadLetters.
	busMaxDeadLetterPreview = 4096
)

// BusMetrics receives consumer counters and gauges; *metrics.Registry implements it.
type BusMetrics interface {
	Inc(string)
	Set(string, float64)
}

// busTracker records per-group handler successes, outage holds, and metrics.
type busTracker struct {
	mu          sync.Mutex
	metrics     BusMetrics
	maxBlock    time.Duration
	lastSuccess map[string]time.Time
	blocked     map[string]map[uint64]time.Time
	blockSeq    uint64
}

func newBusTracker() *busTracker {
	return &busTracker{
		lastSuccess: map[string]time.Time{},
		blocked:     map[string]map[uint64]time.Time{},
	}
}

func (t *busTracker) SetMetrics(m BusMetrics) {
	t.mu.Lock()
	t.metrics = m
	t.mu.Unlock()
}

func (t *busTracker) SetMaxBlock(d time.Duration) {
	t.mu.Lock()
	t.maxBlock = d
	t.mu.Unlock()
}

func (t *busTracker) MaxBlockDuration() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.maxBlock <= 0 {
		return busDefaultMaxBlock
	}
	return t.maxBlock
}

func (t *busTracker) Succeeded(group string, now time.Time) {
	t.mu.Lock()
	t.lastSuccess[group] = now
	t.mu.Unlock()
}

func (t *busTracker) SucceededSince(group string, since time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastSuccess[group].After(since)
}

// Block records a message held by a transient failure; the gauge
// consumer_blocked_seconds_<group> reports the longest current hold.
func (t *busTracker) Block(group string, since, now time.Time) uint64 {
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

func (t *busTracker) Unblock(group string, id uint64, now time.Time) {
	t.mu.Lock()
	delete(t.blocked[group], id)
	t.mu.Unlock()
	t.UpdateBlockedGauge(group, now)
}

func (t *busTracker) UpdateBlockedGauge(group string, now time.Time) {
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

func (t *busTracker) Count(names ...string) {
	t.mu.Lock()
	m := t.metrics
	t.mu.Unlock()
	if m != nil {
		for _, name := range names {
			m.Inc(name)
		}
	}
}

// busHandleOptions supplies adapter-specific callbacks for HandleMessage.
type busHandleOptions struct {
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
func (t *busTracker) HandleMessage(ctx context.Context, opts busHandleOptions, topic, group, key string, payload []byte, h ports.Handler) bool {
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
		if attempt >= busInitialAttempts {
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
	dlq := encodeDeadLetter(topic, group, handleErr, payload)
	if busRetryUntilSuccess(ctx, 250*time.Millisecond, func() error {
		return opts.PublishDLQ(ctx, model.DLQTopic(group), key, dlq)
	}) != nil {
		return false
	}
	t.Count("dlq_published_total", "dlq_published_"+MetricGroup(group)+"_total")
	opts.Logger().Error("message moved to dead-letter topic", "topic", topic, "group", group, "error", handleErr)
	return true
}

// MetricGroup turns a consumer group into a metric name segment.
func MetricGroup(group string) string {
	return strings.NewReplacer("iot-platform-", "", "-", "_", ".", "_").Replace(group)
}

// busBackoff grows quadratically from 250ms and is capped at 30s.
func busBackoff(attempt int) time.Duration {
	return min(time.Duration(attempt*attempt)*250*time.Millisecond, 30*time.Second)
}

// busRetryUntilSuccess retries op after delay until it succeeds or ctx ends.
func busRetryUntilSuccess(ctx context.Context, delay time.Duration, op func() error) error {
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

// encodeDeadLetter wraps a failed message payload and error metadata into JSON.
func encodeDeadLetter(topic, group string, cause error, payload []byte) []byte {
	message := struct {
		SourceTopic     string          `json:"sourceTopic"`
		ConsumerGroup   string          `json:"consumerGroup"`
		RetryCount      int             `json:"retryCount"`
		Error           string          `json:"error"`
		Payload         json.RawMessage `json:"payload"`
		PayloadEncoding string          `json:"payloadEncoding,omitempty"`
	}{SourceTopic: topic, ConsumerGroup: group, RetryCount: busInitialAttempts, Error: cause.Error()}
	if json.Valid(payload) {
		message.Payload = json.RawMessage(payload)
	} else {
		message.Payload, _ = json.Marshal(base64.StdEncoding.EncodeToString(payload))
		message.PayloadEncoding = "base64"
	}
	body, _ := json.Marshal(message)
	return body
}

// decodeDeadLetter parses a stored dead-letter envelope into model.DeadLetter.
func decodeDeadLetter(group string, partition int, offset int64, ts time.Time, key string, raw []byte) model.DeadLetter {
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
	payload, item.Truncated = model.TruncateUTF8Bytes(payload, busMaxDeadLetterPreview)
	item.Payload = payload
	return item
}

// extractReplayPayload validates a dead-letter envelope belongs to target and
// decodes its original payload bytes for republishing.
func extractReplayPayload(raw []byte, target string, partition int, offset int64) ([]byte, error) {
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

// busLaneFor maps a non-empty message key to a deterministic consumer lane via
// FNV-1a; messages with an empty key fall back to sequence modulo.
func busLaneFor(key string, fallback int64, lanes int) int {
	if lanes <= 1 {
		return 0
	}
	if key == "" {
		if fallback < 0 {
			fallback = -fallback
		}
		return int(fallback % int64(lanes))
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % uint32(lanes))
}

// busSubscription identifies one registered topic/group consumer subscription.
type busSubscription struct {
	ID    uint64
	Topic string
	Group string
}

// busGroupProgress reports a consumer group's current in-flight count and last progress time.
type busGroupProgress struct {
	InFlight int64
	LastDone time.Time
}

// consumerTracker centralizes active subscriptions, consumer errors, and
// per-group in-flight progress for the PostgreSQL event bus.
type consumerTracker struct {
	mu        sync.Mutex
	nextSubID uint64
	subs      map[uint64]busSubscription
	errors    map[string]error
	progress  map[string]*busGroupProgress
}

func newConsumerTracker() *consumerTracker {
	return &consumerTracker{
		subs:     map[uint64]busSubscription{},
		errors:   map[string]error{},
		progress: map[string]*busGroupProgress{},
	}
}

func (t *consumerTracker) AddSubscription(topic, group string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextSubID++
	id := t.nextSubID
	t.subs[id] = busSubscription{ID: id, Topic: topic, Group: group}
	return id
}

// RemoveSubscription deletes the subscription with id and reports its topic,
// group, and whether any other active subscription still uses the same pair.
func (t *consumerTracker) RemoveSubscription(id uint64) (topic, group string, stillActive bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sub, ok := t.subs[id]
	if !ok {
		return "", "", false
	}
	delete(t.subs, id)
	for _, other := range t.subs {
		if other.Topic == sub.Topic && other.Group == sub.Group {
			return sub.Topic, sub.Group, true
		}
	}
	return sub.Topic, sub.Group, false
}

// UniqueSubscriptions returns active subscriptions deduplicated by (topic, group).
func (t *consumerTracker) UniqueSubscriptions() []busSubscription {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := make(map[string]busSubscription, len(t.subs))
	for _, s := range t.subs {
		seen[s.Topic+"\x00"+s.Group] = s
	}
	out := make([]busSubscription, 0, len(seen))
	for _, s := range seen {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Topic != out[j].Topic {
			return out[i].Topic < out[j].Topic
		}
		return out[i].Group < out[j].Group
	})
	return out
}

func (t *consumerTracker) SetError(group string, err error, closed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		delete(t.errors, group)
		return
	}
	if !closed {
		t.errors[group] = err
	}
}

func (t *consumerTracker) ClearError(group string) {
	t.mu.Lock()
	delete(t.errors, group)
	t.mu.Unlock()
}

func (t *consumerTracker) Error(group string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.errors[group]
}

func (t *consumerTracker) Started(group string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.progress[group]
	if p == nil {
		p = &busGroupProgress{LastDone: now}
		t.progress[group] = p
	}
	if p.InFlight == 0 {
		p.LastDone = now
	}
	p.InFlight++
}

func (t *consumerTracker) Finished(group string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if p := t.progress[group]; p != nil {
		if p.InFlight > 0 {
			p.InFlight--
		}
		p.LastDone = now
	}
}

func (t *consumerTracker) Progress(group string) (busGroupProgress, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.progress[group]
	if p == nil {
		return busGroupProgress{}, false
	}
	return *p, true
}

func (t *consumerTracker) Health(prefix string, now time.Time) error {
	t.mu.Lock()
	failed := make([]string, 0, len(t.errors))
	for group, err := range t.errors {
		failed = append(failed, group+": "+err.Error())
	}
	for group, p := range t.progress {
		if p.InFlight > 0 && now.Sub(p.LastDone) > busConsumerStallAfter {
			failed = append(failed, fmt.Sprintf("%s: %d messages without progress for %s", group, p.InFlight, now.Sub(p.LastDone).Round(time.Second)))
		}
	}
	t.mu.Unlock()
	if len(failed) > 0 {
		sort.Strings(failed)
		return fmt.Errorf("%s: %s", prefix, strings.Join(failed, "; "))
	}
	return nil
}

// busSupervise restarts consume with exponential backoff until ctx ends or the bus
// closes, clearing any transient group error when the subscription exits.
func busSupervise(ctx context.Context, topic, group string, maxDelay time.Duration, logFn func() *slog.Logger, label string, isClosed func() bool, state *consumerTracker, consume func() error) {
	defer state.ClearError(group)
	delay := time.Second
	for ctx.Err() == nil && !isClosed() {
		err := consume()
		if err == nil || ctx.Err() != nil || isClosed() {
			return
		}
		state.SetError(group, err, isClosed())
		logFn().Error(label+" consumer stopped; restarting", "topic", topic, "group", group, "retryIn", delay.String(), "error", err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, maxDelay)
	}
}
