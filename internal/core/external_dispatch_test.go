package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/messagetopics"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

type groupBusMessage struct {
	topic   string
	key     string
	payload []byte
}

type groupBusSubscription struct {
	topic   string
	group   string
	handler ports.Handler
	ch      chan groupBusMessage
}

// asyncGroupBus models Kafka's independent consumer groups: publishing appends
// to the topic without running downstream consumers inline, each consumer group
// drains its own ordered queue independently, transient errors retry the head
// message in-order without affecting other groups, and permanent errors route
// to model.DLQTopic(group) so subsequent messages keep flowing.
type asyncGroupBus struct {
	mu           sync.Mutex
	subs         []*groupBusSubscription
	published    map[string][]groupBusMessage
	dlq          map[string][]groupBusMessage
	handled      map[string]int
	failed       map[string]int
	failTopics   map[string]error
	closed       bool
	notifyChange chan struct{}
}

func newAsyncGroupBus() *asyncGroupBus {
	return &asyncGroupBus{
		published:    map[string][]groupBusMessage{},
		dlq:          map[string][]groupBusMessage{},
		handled:      map[string]int{},
		failed:       map[string]int{},
		failTopics:   map[string]error{},
		notifyChange: make(chan struct{}, 1),
	}
}

func (b *asyncGroupBus) signal() {
	select {
	case b.notifyChange <- struct{}{}:
	default:
	}
}

func (b *asyncGroupBus) SetTopicError(topic string, err error) {
	b.mu.Lock()
	if err == nil {
		delete(b.failTopics, topic)
	} else {
		b.failTopics[topic] = err
	}
	b.mu.Unlock()
}

func (b *asyncGroupBus) Publish(_ context.Context, topic, key string, payload []byte) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("bus closed")
	}
	if err := b.failTopics[topic]; err != nil {
		b.mu.Unlock()
		return err
	}
	msg := groupBusMessage{topic: topic, key: key, payload: append([]byte(nil), payload...)}
	b.published[topic] = append(b.published[topic], msg)
	targets := make([]*groupBusSubscription, 0, len(b.subs))
	for _, sub := range b.subs {
		if sub.topic == topic {
			targets = append(targets, sub)
		}
	}
	b.mu.Unlock()
	for _, sub := range targets {
		sub.ch <- groupBusMessage{topic: msg.topic, key: msg.key, payload: append([]byte(nil), msg.payload...)}
	}
	b.signal()
	return nil
}

func (b *asyncGroupBus) Subscribe(ctx context.Context, topic, group string, h ports.Handler) error {
	sub := &groupBusSubscription{
		topic:   topic,
		group:   group,
		handler: h,
		ch:      make(chan groupBusMessage, 256),
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("bus closed")
	}
	b.subs = append(b.subs, sub)
	b.mu.Unlock()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-sub.ch:
				for {
					err := sub.handler(ctx, append([]byte(nil), msg.payload...))
					if err == nil {
						b.mu.Lock()
						b.handled[sub.group]++
						b.mu.Unlock()
						b.signal()
						break
					}
					if ctx.Err() != nil {
						return
					}
					b.mu.Lock()
					b.failed[sub.group]++
					b.mu.Unlock()
					b.signal()
					if errors.Is(err, model.ErrPermanent) {
						dlqTopic := model.DLQTopic(sub.group)
						b.mu.Lock()
						b.dlq[dlqTopic] = append(b.dlq[dlqTopic], msg)
						b.mu.Unlock()
						b.signal()
						break
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(5 * time.Millisecond):
					}
				}
			}
		}
	}()
	return nil
}

func (b *asyncGroupBus) Health(context.Context) error { return nil }
func (b *asyncGroupBus) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	return nil
}

func (b *asyncGroupBus) waitFor(t *testing.T, desc string, timeout time.Duration, pred func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		b.mu.Lock()
		ok := pred()
		b.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-b.notifyChange:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func (b *asyncGroupBus) publishedOn(topic string) []groupBusMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]groupBusMessage(nil), b.published[topic]...)
}

func (b *asyncGroupBus) dlqOn(topic string) []groupBusMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]groupBusMessage(nil), b.dlq[topic]...)
}

type faultInjectRealtime struct {
	*local.Realtime
	mu  sync.Mutex
	err error
}

func (r *faultInjectRealtime) SetError(err error) {
	r.mu.Lock()
	r.err = err
	r.mu.Unlock()
}

func (r *faultInjectRealtime) Publish(ctx context.Context, topic string, payload []byte, qos byte, retained bool) error {
	r.mu.Lock()
	err := r.err
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return r.Realtime.Publish(ctx, topic, payload, qos, retained)
}

type countingJSONParser struct {
	parser.JSONParser
	mu    sync.Mutex
	calls map[string]int
}

func (p *countingJSONParser) Parse(raw model.RawMessage) (*model.StandardMessage, error) {
	p.mu.Lock()
	p.calls[raw.MessageID]++
	p.mu.Unlock()
	return p.JSONParser.Parse(raw)
}

func (p *countingJSONParser) count(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[id]
}

func TestExternalDispatchDecoupledFromParsingDuringMQTTOutageAndRevocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := newAsyncGroupBus()
	realtime := &faultInjectRealtime{Realtime: local.NewRealtime()}
	countingParser := &countingJSONParser{calls: map[string]int{}}
	reg := metrics.New()

	e := New(repo, archive, bus, realtime, parser.NewRegistry(countingParser), slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Metrics = reg

	// Configure a rule so we can verify alarms trigger even while MQTT outbound is down.
	if err := repo.SaveRule(ctx, model.AlarmRule{
		ID:         "rule-high-temp",
		TenantID:   "t1",
		ProductID:  "p1",
		Name:       "高温告警",
		AlarmType:  "FIRE_RISK",
		Level:      "HIGH",
		Match:      "all",
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
		Enabled:    true,
	}); err != nil {
		t.Fatal(err)
	}

	// Configure two realtime MQTT custom topics:
	// - activeTopic: key-active stays authorized throughout outage and recovery
	// - revokedTopic: key-revoked is revoked DURING the MQTT outage
	query, err := messagetopics.CompileQuerySQL("SELECT deviceId, properties.seq AS seq, properties.temperature AS temperature FROM device_reports")
	if err != nil {
		t.Fatal(err)
	}
	query.DeviceScope, query.DeviceIDs = "selected", []string{"d1"}
	activeTopicAddr := messagetopics.MQTTPrefix("t1") + "active-sub"
	revokedTopicAddr := messagetopics.MQTTPrefix("t1") + "revoked-sub"
	topicCfg := model.MessageTopicConfig{
		Topics: []model.MessageTopicRoute{
			{ID: "route-active", Name: "有效订阅", Protocol: "mqtt", Topic: activeTopicAddr, Enabled: true, Query: &query, KeyIDs: []string{"key-active"}},
			{ID: "route-revoked", Name: "撤销订阅", Protocol: "mqtt", Topic: revokedTopicAddr, Enabled: true, Query: &query, KeyIDs: []string{"key-revoked"}},
		},
		Credentials: []model.MessageTopicCredential{
			{ID: "cred-active", KeyID: "key-active", Protocol: "mqtt", Username: "u-active", Topics: []string{activeTopicAddr}, Status: "active", AccessVersion: "v1", CreatedAt: 1, ExpiresAt: time.Now().Add(time.Hour).Unix()},
			{ID: "cred-revoked", KeyID: "key-revoked", Protocol: "mqtt", Username: "u-revoked", Topics: []string{revokedTopicAddr}, Status: "active", AccessVersion: "v1", CreatedAt: 1, ExpiresAt: time.Now().Add(time.Hour).Unix()},
		},
	}
	for i := range topicCfg.Topics {
		if err := messagetopics.AccumulateQueryExposure(&topicCfg, topicCfg.Topics[i].ID, query); err != nil {
			t.Fatal(err)
		}
	}
	if saved, err := e.MessageTopics.Save(ctx, "t1", topicCfg); err != nil || !saved {
		t.Fatalf("save message topics: saved=%v err=%v", saved, err)
	}

	var accessMu sync.Mutex
	keyRevoked := false
	e.MessageTopics.SetAccessResolver(func(_ context.Context, tenant, keyID string) (messagetopics.MessageTopicIdentity, error) {
		accessMu.Lock()
		revoked := keyRevoked
		accessMu.Unlock()
		if tenant != "t1" {
			return messagetopics.MessageTopicIdentity{}, errors.New("unknown tenant")
		}
		if keyID == "key-revoked" && revoked {
			return messagetopics.MessageTopicIdentity{}, errors.New("key revoked")
		}
		return messagetopics.MessageTopicIdentity{
			Permissions: map[string]bool{"menu:devices": true, "menu:messageTopics": true},
			DeviceScope: "selected",
			DeviceIDs:   []string{"d1"},
			Version:     "v1",
		}, nil
	})

	if err := e.StartWith(ctx, Components{Parser: true, Processor: true}); err != nil {
		t.Fatal(err)
	}

	// Phase 1: Pause/fail MQTT outbound before ingesting consecutive HTTP and TCP reports.
	realtime.SetError(errors.New("mqtt broker unavailable"))

	reports := []struct {
		id        string
		transport string
		seq       int
		temp      int
		at        int64
	}{
		{id: "raw-seq-1", transport: "HTTP", seq: 1, temp: 30, at: 1001},
		{id: "raw-seq-2", transport: "TCP", seq: 2, temp: 90, at: 1002},
		{id: "raw-seq-3", transport: "HTTP", seq: 3, temp: 95, at: 1003},
	}
	for _, r := range reports {
		raw := model.RawMessage{
			MessageID:     r.id,
			TenantID:      "t1",
			ProductID:     "p1",
			DeviceID:      "d1",
			Protocol:      "json",
			Transport:     r.transport,
			PayloadFormat: "json",
			ReceivedAt:    r.at,
			Payload:       json.RawMessage(fmt.Sprintf(`{"properties":{"seq":%d,"temperature":%d}}`, r.seq, r.temp)),
		}
		if _, created, err := e.IngestRaw(ctx, raw); err != nil || !created {
			t.Fatalf("ingest %s failed: created=%v err=%v", r.id, created, err)
		}
	}

	// Wait until parser and processor finish all 3 reports and external-dispatch has attempted & failed.
	bus.waitFor(t, "parser and processor finish all 3 reports while external-dispatch retries", 3*time.Second, func() bool {
		return bus.handled[GroupParser] == 3 &&
			bus.handled[GroupProcessor] == 3 &&
			bus.failed[GroupExternalDispatch] >= 1 &&
			bus.handled[GroupExternalDispatch] == 0
	})

	// Parsing must succeed once per message with zero retries despite MQTT failure.
	for _, r := range reports {
		if got := countingParser.count(r.id); got != 1 {
			t.Fatalf("raw message %s parsed %d times, want 1 (parsing must not retry on MQTT failure)", r.id, got)
		}
		idx, err := repo.GetRawIndex(ctx, "t1", r.id)
		if err != nil || idx.ParseError != "" || idx.ParseAttemptedAt == 0 {
			t.Fatalf("raw index %s not marked parsed cleanly: idx=%+v err=%v", r.id, idx, err)
		}
	}
	// Device state and alarms must already reflect all 3 reports.
	state, err := repo.GetDeviceState(ctx, "t1", "d1")
	if err != nil || state.BusinessStatus != "ALARM" || state.LastSeenAt != 1003 {
		t.Fatalf("device state not updated during MQTT outage: state=%+v err=%v", state, err)
	}
	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "d1"})
	if err != nil || len(alarms) != 1 || alarms[0].AlarmType != "FIRE_RISK" || alarms[0].TriggerCount != 2 {
		t.Fatalf("rule alarm not triggered during MQTT outage: alarms=%+v err=%v", alarms, err)
	}
	if got := len(realtime.Snapshot()); got != 0 {
		t.Fatalf("expected 0 MQTT deliveries during outage, got %d", got)
	}

	// Phase 2: Revoke key-revoked DURING the outage before outbound recovers.
	accessMu.Lock()
	keyRevoked = true
	accessMu.Unlock()

	// Phase 3: Recover MQTT outbound and wait for buffered external dispatches to drain.
	realtime.SetError(nil)
	bus.waitFor(t, "external-dispatch drains all 3 buffered messages after MQTT recovery", 3*time.Second, func() bool {
		return bus.handled[GroupExternalDispatch] == 3
	})

	// Verify parsing was STILL never retried.
	for _, r := range reports {
		if got := countingParser.count(r.id); got != 1 {
			t.Fatalf("after recovery raw message %s parsed %d times, want 1", r.id, got)
		}
	}

	// Verify per-device order on built-in parsed MQTT topic, active custom topic,
	// and ZERO backfilled deliveries to the revoked custom topic.
	var builtinSeqs, activeSeqs []int
	revokedDeliveries := 0
	for _, m := range realtime.Snapshot() {
		switch m.Topic {
		case "/iot/parsed/t1/p1/d1/PROPERTY_REPORT":
			var std model.StandardMessage
			if err := json.Unmarshal(m.Payload, &std); err != nil {
				t.Fatalf("decode builtin MQTT payload: %v", err)
			}
			builtinSeqs = append(builtinSeqs, int(std.Properties["seq"].(float64)))
		case activeTopicAddr:
			var projected struct {
				DeviceID string  `json:"deviceId"`
				Seq      float64 `json:"seq"`
			}
			if err := json.Unmarshal(m.Payload, &projected); err != nil {
				t.Fatalf("decode active custom topic payload: %v", err)
			}
			activeSeqs = append(activeSeqs, int(projected.Seq))
		case revokedTopicAddr:
			revokedDeliveries++
		}
	}
	wantOrder := []int{1, 2, 3}
	if !slices.Equal(builtinSeqs, wantOrder) {
		t.Fatalf("builtin MQTT per-device order=%v, want %v", builtinSeqs, wantOrder)
	}
	if !slices.Equal(activeSeqs, wantOrder) {
		t.Fatalf("active subscription per-device order=%v, want %v", activeSeqs, wantOrder)
	}
	if revokedDeliveries != 0 {
		t.Fatalf("revoked subscription received %d backfilled messages after MQTT recovery, want 0", revokedDeliveries)
	}

	// Verify external Kafka topic received the reports too (and handleRaw itself
	// only wrote to TopicDeviceBusiness).
	if len(bus.publishedOn(model.TopicPropertyReport)) < 3 {
		t.Fatalf("expected external Kafka property reports, got %d", len(bus.publishedOn(model.TopicPropertyReport)))
	}
	if len(bus.dlqOn(model.DLQTopic(GroupExternalDispatch))) != 0 {
		t.Fatalf("transient MQTT outage must not dead-letter messages: %+v", bus.dlqOn(model.DLQTopic(GroupExternalDispatch)))
	}
}

func TestExternalDispatchDeadLettersPermanentPayloadWithoutBlockingNextMessage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := newAsyncGroupBus()
	realtime := local.NewRealtime()
	e := New(repo, archive, bus, realtime, parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Direct handler checks for permanent errors.
	if err := e.handleExternalDispatch(ctx, []byte(`{"not-json`)); !errors.Is(err, model.ErrPermanent) {
		t.Fatalf("invalid JSON must return permanent error, got %v", err)
	}
	if err := e.handleExternalDispatch(ctx, []byte(`{}`)); !errors.Is(err, model.ErrPermanent) {
		t.Fatalf("missing tenantId/deviceId must return permanent error, got %v", err)
	}

	if err := e.StartWith(ctx, Components{Processor: true}); err != nil {
		t.Fatal(err)
	}

	key := model.DeviceKey("t1", "d1")
	validMsg := model.StandardMessage{
		MessageID:   "std-ok-1",
		TenantID:    "t1",
		ProductID:   "p1",
		DeviceID:    "d1",
		MessageType: model.PropertyReport,
		Timestamp:   2000,
		Properties:  map[string]any{"temperature": 25},
	}
	validBytes, err := json.Marshal(validMsg)
	if err != nil {
		t.Fatal(err)
	}

	// Publish a malformed message followed by a valid message on the same key.
	if err := bus.Publish(ctx, model.TopicDeviceBusiness, key, []byte(`{"corrupt`)); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(ctx, model.TopicDeviceBusiness, key, validBytes); err != nil {
		t.Fatal(err)
	}

	dlqTopic := model.DLQTopic(GroupExternalDispatch)
	bus.waitFor(t, "external-dispatch dead-letters corrupt payload and dispatches valid message", 3*time.Second, func() bool {
		return len(bus.dlq[dlqTopic]) == 1 && bus.handled[GroupExternalDispatch] == 1
	})

	dlqs := bus.dlqOn(dlqTopic)
	if len(dlqs) != 1 || dlqs[0].key != key || string(dlqs[0].payload) != `{"corrupt` {
		t.Fatalf("unexpected external-dispatch DLQ messages: %+v", dlqs)
	}
	if got := bus.publishedOn(model.TopicPropertyReport); len(got) != 1 {
		t.Fatalf("expected 1 external Kafka property report after DLQ, got %d", len(got))
	}
	foundMQTT := false
	for _, m := range realtime.Snapshot() {
		if m.Topic == "/iot/parsed/t1/p1/d1/PROPERTY_REPORT" {
			foundMQTT = true
			break
		}
	}
	if !foundMQTT {
		t.Fatalf("valid message after permanent failure did not reach MQTT: %+v", realtime.Snapshot())
	}
}

func TestHandleRawPublishesOnlyBusinessStreamAndExternalDispatchRespectsFlag(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := newAsyncGroupBus()
	realtime := local.NewRealtime()
	e := New(repo, archive, bus, realtime, parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Even with a failing realtime publisher and failing external Kafka topic,
	// handleRaw must succeed and publish ONLY to TopicDeviceBusiness.
	bus.SetTopicError(model.TopicPropertyReport, errors.New("external kafka down"))
	raw := model.RawMessage{
		MessageID:     "raw-only-business",
		TenantID:      "t1",
		ProductID:     "p1",
		DeviceID:      "d1",
		Protocol:      "json",
		PayloadFormat: "json",
		ReceivedAt:    1000,
		Payload:       json.RawMessage(`{"properties":{"temperature":24}}`),
	}
	rawBytes, _ := json.Marshal(raw)
	if err := e.handleRaw(ctx, rawBytes); err != nil {
		t.Fatalf("handleRaw must not fail on external outbound errors: %v", err)
	}
	businessMsgs := bus.publishedOn(model.TopicDeviceBusiness)
	if len(businessMsgs) != 1 || businessMsgs[0].key != model.DeviceKey("t1", "d1") {
		t.Fatalf("expected 1 TopicDeviceBusiness message, got %+v", businessMsgs)
	}
	if len(bus.publishedOn(model.TopicPropertyReport)) != 0 || len(realtime.Snapshot()) != 0 {
		t.Fatalf("handleRaw must not publish directly to external Kafka or MQTT")
	}

	// With PublishExternalTopics=false, external-dispatch still publishes MQTT
	// and skips built-in/custom external Kafka topics.
	e.PublishExternalTopics = false
	if err := e.handleExternalDispatch(ctx, businessMsgs[0].payload); err != nil {
		t.Fatalf("external dispatch with PublishExternalTopics=false failed: %v", err)
	}
	if len(bus.publishedOn(model.TopicPropertyReport)) != 0 {
		t.Fatalf("PublishExternalTopics=false must not publish to external Kafka")
	}
	if got := realtime.Snapshot(); len(got) != 1 || got[0].Topic != "/iot/parsed/t1/p1/d1/PROPERTY_REPORT" {
		t.Fatalf("expected MQTT publication when PublishExternalTopics=false, got %+v", got)
	}
}
