package kafkaadapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/protocol/listoffsets"
	"github.com/segmentio/kafka-go/protocol/metadata"
	"github.com/segmentio/kafka-go/protocol/offsetfetch"

	"iot-platform/internal/adapters/buscommon"
	"iot-platform/internal/model"
	"iot-platform/internal/notify"
)

func TestDeadLetterPayloadIsDecodableForMalformedSource(t *testing.T) {
	for _, payload := range [][]byte{[]byte(`{"device":`), {0xff, 0x00, 0x7d}} {
		body := buscommon.EncodeDeadLetter("iot.raw", "archive", errors.New("decode failed"), payload)
		if !json.Valid(body) {
			t.Fatalf("dead letter is not JSON for source %x: %q", payload, body)
		}
		var event map[string]any
		if err := json.Unmarshal(body, &event); err != nil {
			t.Fatal(err)
		}
		if event["sourceTopic"] != "iot.raw" || event["consumerGroup"] != "archive" || event["error"] != "decode failed" {
			t.Fatalf("dead letter metadata was lost: %#v", event)
		}
		encoded, ok := event["payload"].(string)
		if !ok || event["payloadEncoding"] != "base64" {
			t.Fatalf("malformed source must be recoverable as base64: %#v", event)
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || !bytes.Equal(decoded, payload) {
			t.Fatalf("dead letter source changed: %x, %v", decoded, err)
		}
	}
}

func TestDeadLetterPayloadPreservesStructuredSource(t *testing.T) {
	body := buscommon.EncodeDeadLetter("iot.raw", "archive", errors.New("decode failed"), []byte(`{"device":"sensor-1"}`))
	var event struct {
		Payload struct {
			Device string `json:"device"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &event); err != nil || event.Payload.Device != "sensor-1" {
		t.Fatalf("structured source changed: %q, %v", body, err)
	}
}

func TestDeadLetterPayloadEscapesMetadata(t *testing.T) {
	body := buscommon.EncodeDeadLetter("iot.raw", "archive", errors.New("decode\x00failed"), []byte(`{}`))
	if !json.Valid(body) {
		t.Fatalf("dead letter metadata is not JSON: %q", body)
	}
}

func TestDeadLetterPublishRetriesBeforeAdvancing(t *testing.T) {
	attempts := 0
	err := buscommon.RetryUntilSuccess(context.Background(), time.Millisecond, func() error {
		attempts++
		if attempts == 1 {
			return errors.New("broker temporarily unavailable")
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("dead letter must publish before next source message: attempts=%d, err=%v", attempts, err)
	}
}

func TestDeadLetterRetryStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	err := buscommon.RetryUntilSuccess(ctx, time.Hour, func() error {
		attempts++
		cancel()
		return errors.New("broker unavailable")
	})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("retry should stop after cancellation: attempts=%d, err=%v", attempts, err)
	}
}

type fakeSource struct {
	mu        sync.Mutex
	messages  []kafka.Message
	next      int
	commits   []kafka.Message
	exhausted chan struct{}
}

func (f *fakeSource) FetchMessage(ctx context.Context) (kafka.Message, error) {
	f.mu.Lock()
	if f.next < len(f.messages) {
		m := f.messages[f.next]
		f.next++
		f.mu.Unlock()
		return m, nil
	}
	f.mu.Unlock()
	select {
	case f.exhausted <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return kafka.Message{}, ctx.Err()
}

func (f *fakeSource) CommitMessages(_ context.Context, messages ...kafka.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commits = append(f.commits, messages...)
	return nil
}

func (f *fakeSource) Close() error { return nil }

func (f *fakeSource) lastCommit(partition int) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	last := int64(-1)
	for _, m := range f.commits {
		if m.Partition == partition {
			if m.Offset < last {
				panic(fmt.Sprintf("commit went backwards: %d after %d", m.Offset, last))
			}
			last = m.Offset
		}
	}
	return last
}

func messages(keys []string) []kafka.Message {
	out := make([]kafka.Message, 0, len(keys))
	for i, key := range keys {
		out = append(out, kafka.Message{Topic: "t", Partition: 0, Offset: int64(i), Key: []byte(key), Value: fmt.Appendf(nil, "%s:%d", key, i)})
	}
	return out
}

// Messages of one key keep their order while different keys run in parallel,
// and every offset is committed once all earlier ones finished.
func TestConsumerKeepsPerKeyOrderAndRunsKeysInParallel(t *testing.T) {
	keys := []string{}
	for i := 0; i < 200; i++ {
		keys = append(keys, fmt.Sprintf("device-%d", i%10))
	}
	source := &fakeSource{messages: messages(keys), exhausted: make(chan struct{}, 1)}
	var mu sync.Mutex
	seen := map[string][]string{}
	var active, peak int32
	handler := func(_ context.Context, payload []byte) error {
		now := atomic.AddInt32(&active, 1)
		for {
			old := atomic.LoadInt32(&peak)
			if now <= old || atomic.CompareAndSwapInt32(&peak, old, now) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		atomic.AddInt32(&active, -1)
		key, _, _ := strings.Cut(string(payload), ":")
		mu.Lock()
		seen[key] = append(seen[key], string(payload))
		mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	bus := New(nil)
	go func() { bus.consume(ctx, source, "t", "g", 4, handler); close(done) }()
	<-source.exhausted
	deadline := time.Now().Add(3 * time.Second)
	for source.lastCommit(0) != 199 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if got := source.lastCommit(0); got != 199 {
		t.Fatalf("all offsets must be committed, last=%d", got)
	}
	if atomic.LoadInt32(&peak) < 2 {
		t.Fatalf("different keys must run in parallel, peak=%d", peak)
	}
	for key, payloads := range seen {
		for i := 1; i < len(payloads); i++ {
			_, previous, _ := strings.Cut(payloads[i-1], ":")
			_, current, _ := strings.Cut(payloads[i], ":")
			p, _ := strconv.Atoi(previous)
			c, _ := strconv.Atoi(current)
			if c <= p {
				t.Fatalf("key %s processed out of order: %v", key, payloads)
			}
		}
	}
}

// A slow message holds back the commit of later offsets in its partition even
// when those later messages finished first.
func TestConsumerCommitsOnlyContiguousFinishedOffsets(t *testing.T) {
	// Virtual time: the commit ticks pass without real waiting.
	synctest.Test(t, func(t *testing.T) {
		source := &fakeSource{messages: messages([]string{"slow", "a", "b", "c"}), exhausted: make(chan struct{}, 1)}
		release := make(chan struct{})
		handler := func(_ context.Context, payload []byte) error {
			if strings.HasPrefix(string(payload), "slow") {
				<-release
			}
			return nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		bus := New(nil)
		go func() { bus.consume(ctx, source, "t", "g", 4, handler); close(done) }()
		<-source.exhausted
		time.Sleep(3 * commitInterval)
		synctest.Wait()
		if got := source.lastCommit(0); got != -1 {
			t.Fatalf("offsets after an unfinished message must not be committed, got %d", got)
		}
		close(release)
		time.Sleep(2 * commitInterval)
		synctest.Wait()
		cancel()
		<-done
		if got := source.lastCommit(0); got != 3 {
			t.Fatalf("finished prefix must be committed, got %d", got)
		}
	})
}

func TestOffsetTrackerTracksPartitionsIndependently(t *testing.T) {
	tracker := newOffsetTracker()
	a0 := kafka.Message{Topic: "t", Partition: 0, Offset: 5}
	a1 := kafka.Message{Topic: "t", Partition: 0, Offset: 6}
	b0 := kafka.Message{Topic: "t", Partition: 1, Offset: 9}
	for _, m := range []kafka.Message{a0, a1, b0} {
		tracker.start(m)
	}
	tracker.finish(a1)
	tracker.finish(b0)
	ready := tracker.ready()
	if len(ready) != 1 || ready[0].Partition != 1 || ready[0].Offset != 9 {
		t.Fatalf("only partition 1 is contiguous: %v", ready)
	}
	tracker.committed(ready)
	tracker.finish(a0)
	ready = tracker.ready()
	if len(ready) != 1 || ready[0].Offset != 6 {
		t.Fatalf("partition 0 must advance to offset 6: %v", ready)
	}
}

// brokenSource fails its first fetch as a lost broker connection would.
type brokenSource struct{ fakeSource }

func (b *brokenSource) FetchMessage(context.Context) (kafka.Message, error) {
	return kafka.Message{}, errors.New("dial tcp: connect: cannot assign requested address")
}

// A reader whose fetch fails is replaced instead of leaving the topic
// unconsumed; Health reports the failure until the new reader fetches.
func TestSupervisorReplacesFailedReader(t *testing.T) {
	healthy := &fakeSource{messages: messages([]string{"a", "b"}), exhausted: make(chan struct{}, 1)}
	var created atomic.Int32
	bus := New([]string{"unused:9092"})
	bus.newSource = func(string, string) messageSource {
		if created.Add(1) == 1 {
			return &brokenSource{}
		}
		return healthy
	}
	var handled atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		bus.supervise(ctx, "t", "g", 2, func(context.Context, []byte) error { handled.Add(1); return nil })
		close(done)
	}()
	failure := func() error {
		return bus.state.Error("g")
	}
	deadline := time.Now().Add(time.Second / 2)
	for failure() == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if failure() == nil {
		t.Fatal("a failed reader must be reported")
	}
	select {
	case <-healthy.exhausted:
	case <-time.After(5 * time.Second):
		t.Fatal("the failed reader was not replaced")
	}
	deadline = time.Now().Add(5 * time.Second)
	for handled.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if handled.Load() != 2 || failure() != nil {
		t.Fatalf("replacement must consume and clear the failure: handled=%d failure=%v", handled.Load(), failure())
	}
	cancel()
	<-done
	if created.Load() != 2 {
		t.Fatalf("readers created: %d", created.Load())
	}
}

// A consumer whose handler stops finishing messages is reported by Health,
// while an idle consumer is not.
func TestHealthReportsStalledConsumer(t *testing.T) {
	now := time.Unix(1000, 0)
	bus := New([]string{"unused:9092"})
	bus.now = func() time.Time { return now }
	bus.state.Started("g", now)
	now = now.Add(buscommon.ConsumerStallAfter + time.Second)
	p, ok := bus.state.Progress("g")
	stalled := ok && p.InFlight > 0 && now.Sub(p.LastDone) > buscommon.ConsumerStallAfter
	if !stalled {
		t.Fatal("pending work without progress must count as stalled")
	}
	if err := bus.Health(context.Background()); err == nil || !strings.Contains(err.Error(), "without progress") {
		t.Fatalf("Health must report the stall, got %v", err)
	}
	bus.state.Finished("g", now)
	now = now.Add(time.Hour)
	p, ok = bus.state.Progress("g")
	if !ok || p.InFlight != 0 {
		t.Fatal("finished work must leave the group idle")
	}
}

func TestLagDuringCoordinatorStartup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		first   kafka.Error
		cancel  bool
		wantErr error
	}{
		{"starting", kafka.NotCoordinatorForGroup, false, nil},
		{"denied", kafka.GroupAuthorizationFailed, false, kafka.GroupAuthorizationFailed},
		{"canceled", kafka.GroupLoadInProgress, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				fetches := 0
				client := &kafka.Client{Addr: kafka.TCP("broker:9092"), Transport: consumerRoundTripFunc(func(_ context.Context, _ net.Addr, req kafka.Request) (kafka.Response, error) {
					switch req.(type) {
					case *metadata.Request:
						return &metadata.Response{Topics: []metadata.ResponseTopic{{Name: "events", Partitions: []metadata.ResponsePartition{{}}}}}, nil
					case *listoffsets.Request:
						return &listoffsets.Response{Topics: []listoffsets.ResponseTopic{{Topic: "events", Partitions: []listoffsets.ResponsePartition{
							{Timestamp: kafka.FirstOffset, Offset: 8}, {Timestamp: kafka.LastOffset, Offset: 13},
						}}}}, nil
					case *offsetfetch.Request:
						fetches++
						if fetches == 1 {
							if tc.cancel {
								cancel()
							}
							return &offsetfetch.Response{ErrorCode: int16(tc.first)}, nil
						}
						return &offsetfetch.Response{Topics: []offsetfetch.ResponseTopic{{Name: "events", Partitions: []offsetfetch.ResponsePartition{{CommittedOffset: 10}}}}}, nil
					default:
						return nil, fmt.Errorf("unexpected request %T", req)
					}
				})}
				lag, err := topicLag(ctx, client, buscommon.Subscription{Topic: "events", Group: "cold"})
				if !errors.Is(err, tc.wantErr) || (err != nil && fetches != 1) || (err == nil && lag != 3) {
					t.Fatalf("lag=%d fetches=%d err=%v", lag, fetches, err)
				}
			})
		})
	}
}

// Uses a throwaway topic on the broker in IOT_TEST_DISPOSABLE_KAFKA.
func TestConsumerLagCountsUncommittedMessages(t *testing.T) {
	broker := os.Getenv("IOT_TEST_DISPOSABLE_KAFKA")
	if broker == "" {
		t.Skip("IOT_TEST_DISPOSABLE_KAFKA is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	topic := fmt.Sprintf("lag-test-%d", time.Now().UnixNano())
	brokers := strings.Split(broker, ",")
	conn, err := kafka.DialContext(ctx, "tcp", brokers[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = conn.CreateTopics(kafka.TopicConfig{Topic: topic, NumPartitions: 3, ReplicationFactor: 1}); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	defer func() {
		if c, err := kafka.Dial("tcp", brokers[0]); err == nil {
			_ = c.DeleteTopics(topic)
			_ = c.Close()
		}
	}()

	b := New(brokers)
	defer b.Close()
	for i := range 5 {
		if err = b.Publish(ctx, topic, fmt.Sprintf("key-%d", i), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	// A group that has not consumed yet owes every published message.
	b.state.AddSubscription(topic, "iot-platform-lag-idle")
	lags, err := b.ConsumerLag(ctx)
	if err != nil || lags["iot-platform-lag-idle"] != 5 {
		t.Fatalf("idle group lag = %v, %v; want 5", lags, err)
	}

	// After the bus consumes and commits, the group has no backlog.
	handled := make(chan struct{}, 5)
	if err = b.Subscribe(ctx, topic, "lag-busy", func(context.Context, []byte) error { handled <- struct{}{}; return nil }); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		select {
		case <-handled:
		case <-ctx.Done():
			t.Fatal("messages were not consumed")
		}
	}
	for {
		lags, err = b.ConsumerLag(ctx)
		if err == nil && lags["iot-platform-lag-busy"] == 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("busy group lag = %v, %v; want 0", lags, err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

type recordedMetrics struct {
	mu     sync.Mutex
	values map[string]float64
}

func (r *recordedMetrics) Inc(name string) { r.mu.Lock(); r.values[name]++; r.mu.Unlock() }
func (r *recordedMetrics) Set(name string, v float64) {
	r.mu.Lock()
	r.values[name] = v
	r.mu.Unlock()
}
func (r *recordedMetrics) get(name string) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[name]
}

func retryTestBus() (*Bus, *recordedMetrics, *[]string) {
	bus := New(nil)
	metrics := &recordedMetrics{values: map[string]float64{}}
	bus.SetMetrics(metrics)
	bus.retryDelay = func(int) time.Duration { return time.Millisecond }
	var mu sync.Mutex
	dead := []string{}
	bus.publishDLQ = func(_ context.Context, topic, key string, _ []byte) error {
		mu.Lock()
		dead = append(dead, topic+"/"+key)
		mu.Unlock()
		return nil
	}
	return bus, metrics, &dead
}

func TestPermanentErrorIsDeadLetteredWithoutRetry(t *testing.T) {
	bus, metrics, dead := retryTestBus()
	calls := 0
	settled := bus.handle(context.Background(), "t", "processor", func(context.Context, []byte) error {
		calls++
		return model.Permanent(errors.New("malformed"))
	}, kafka.Message{Key: []byte("d1")})
	if !settled || calls != 1 || len(*dead) != 1 || (*dead)[0] != "iot.dlq.processor/d1" {
		t.Fatalf("settled=%v calls=%d dead=%v", settled, calls, *dead)
	}
	if metrics.get("dlq_published_total") != 1 || metrics.get("dlq_published_processor_total") != 1 {
		t.Fatalf("metrics=%v", metrics.values)
	}
}

func TestFailingMessageIsDeadLetteredWhileOthersSucceed(t *testing.T) {
	bus, _, dead := retryTestBus()
	calls := 0
	settled := bus.handle(context.Background(), "t", "processor", func(context.Context, []byte) error {
		calls++
		if calls == 2 {
			// Another lane completes a message: dependencies are healthy.
			bus.tracker.Succeeded("processor", bus.now())
		}
		return errors.New("bad content")
	}, kafka.Message{Key: []byte("poison")})
	if !settled || len(*dead) != 1 || calls != buscommon.InitialAttempts {
		t.Fatalf("settled=%v calls=%d dead=%v", settled, calls, *dead)
	}
}

func TestOutageHoldsMessageUntilRecovery(t *testing.T) {
	bus, metrics, dead := retryTestBus()
	calls := 0
	settled := bus.handle(context.Background(), "t", "processor", func(context.Context, []byte) error {
		calls++
		if calls < 20 {
			return errors.New("database unavailable")
		}
		return nil
	}, kafka.Message{Key: []byte("fire-alarm")})
	if !settled || calls != 20 || len(*dead) != 0 {
		t.Fatalf("an outage must not dead-letter: settled=%v calls=%d dead=%v", settled, calls, *dead)
	}
	if metrics.get("consumer_retry_total") == 0 || metrics.get("consumer_blocked_seconds_processor") != 0 {
		t.Fatalf("blocked gauge must reset after recovery: %v", metrics.values)
	}
}

func TestOutageDeadLettersAfterMaxBlock(t *testing.T) {
	bus, _, dead := retryTestBus()
	now := time.Unix(1000, 0)
	bus.now = func() time.Time { return now }
	bus.SetMaxBlock(time.Minute)
	settled := bus.handle(context.Background(), "t", "processor", func(context.Context, []byte) error {
		now = now.Add(10 * time.Second)
		return errors.New("database unavailable")
	}, kafka.Message{Key: []byte("d")})
	if !settled || len(*dead) != 1 {
		t.Fatalf("settled=%v dead=%v", settled, *dead)
	}
}

func TestBlockedMessageStopsOnCancellation(t *testing.T) {
	bus, _, dead := retryTestBus()
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	settled := bus.handle(ctx, "t", "processor", func(context.Context, []byte) error {
		calls++
		if calls == 5 {
			cancel()
		}
		return errors.New("database unavailable")
	}, kafka.Message{Key: []byte("d")})
	if settled || len(*dead) != 0 {
		t.Fatalf("a stopping consumer must leave the message for redelivery: settled=%v dead=%v", settled, *dead)
	}
}

func TestAlarmNotificationGroupsDeadLetterPermanentFailureWithoutBlockingNextMessage(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name        string
		group       string
		sourceTopic string
		wantDLQ     string
		wantMetric  string
		wantKind    string
		validAlarm  model.Alarm
		handler     func(*notify.Service) func(context.Context, []byte) error
	}{
		{
			name:        "alarm-notifications",
			group:       model.GroupAlarmNotifications,
			sourceTopic: model.TopicAlarmReported,
			wantDLQ:     model.DLQTopic(model.GroupAlarmNotifications),
			wantMetric:  "dlq_published_alarm_notifications_total",
			wantKind:    notify.KindTrigger,
			validAlarm: model.Alarm{
				ID:           "alarm-trigger-1",
				TenantID:     "t1",
				DeviceID:     "dev-1",
				AlarmType:    "FIRE",
				AlarmLevel:   "CRITICAL",
				Status:       "ACTIVE",
				TriggerCount: 1,
			},
			handler: func(s *notify.Service) func(context.Context, []byte) error { return s.HandleReported },
		},
		{
			name:        "alarm-recovery-notifications",
			group:       model.GroupAlarmRecoveryNotifications,
			sourceTopic: model.TopicAlarmRecovered,
			wantDLQ:     model.DLQTopic(model.GroupAlarmRecoveryNotifications),
			wantMetric:  "dlq_published_alarm_recovery_notifications_total",
			wantKind:    notify.KindRecovery,
			validAlarm: model.Alarm{
				ID:         "alarm-recover-1",
				TenantID:   "t1",
				DeviceID:   "dev-1",
				AlarmType:  "FIRE",
				AlarmLevel: "CRITICAL",
				Status:     "RECOVERED",
			},
			handler: func(s *notify.Service) func(context.Context, []byte) error { return s.HandleRecovered },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := notify.NewMemoryStore()
			if _, err := store.SavePolicy(ctx, notify.Policy{
				ID:             "pol-1",
				TenantID:       "t1",
				Name:           "火警通知",
				Enabled:        true,
				NotifyRecovery: true,
				Stages:         []notify.Stage{{ChannelIDs: []string{"ch-1"}}},
			}); err != nil {
				t.Fatal(err)
			}
			svc := &notify.Service{Store: store, Now: func() time.Time { return time.Unix(1000, 0) }}

			validBody, err := json.Marshal(tc.validAlarm)
			if err != nil {
				t.Fatal(err)
			}
			// Put both messages on the same partition and same key so they share
			// one consumer lane; the poison message must dead-letter without
			// blocking the subsequent valid alarm notification.
			source := &fakeSource{
				messages: []kafka.Message{
					{Topic: tc.sourceTopic, Partition: 0, Offset: 0, Key: []byte("same-key"), Value: []byte(`{"broken-json`)},
					{Topic: tc.sourceTopic, Partition: 0, Offset: 1, Key: []byte("same-key"), Value: validBody},
				},
				exhausted: make(chan struct{}, 1),
			}

			bus, metrics, _ := retryTestBus()
			var mu sync.Mutex
			type dlqRecord struct {
				topic, key string
				payload    []byte
			}
			var dlqs []dlqRecord
			bus.publishDLQ = func(_ context.Context, topic, key string, payload []byte) error {
				mu.Lock()
				dlqs = append(dlqs, dlqRecord{topic: topic, key: key, payload: append([]byte(nil), payload...)})
				mu.Unlock()
				return nil
			}

			consumeCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				bus.consume(consumeCtx, source, tc.sourceTopic, tc.group, 4, tc.handler(svc))
				close(done)
			}()
			<-source.exhausted
			deadline := time.Now().Add(3 * time.Second)
			for source.lastCommit(0) != 1 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			<-done

			if got := source.lastCommit(0); got != 1 {
				t.Fatalf("expected both offsets committed, lastCommit=%d", got)
			}
			mu.Lock()
			if len(dlqs) != 1 || dlqs[0].topic != tc.wantDLQ || dlqs[0].key != "same-key" {
				t.Fatalf("dlqs=%+v, want topic %q key same-key", dlqs, tc.wantDLQ)
			}
			var envelope map[string]any
			if err := json.Unmarshal(dlqs[0].payload, &envelope); err != nil {
				t.Fatalf("invalid DLQ payload: %v", err)
			}
			if envelope["sourceTopic"] != tc.sourceTopic || envelope["consumerGroup"] != tc.group || envelope["payloadEncoding"] != "base64" {
				t.Fatalf("unexpected DLQ envelope: %+v", envelope)
			}
			mu.Unlock()
			if metrics.get("dlq_published_total") != 1 || metrics.get(tc.wantMetric) != 1 {
				t.Fatalf("unexpected DLQ metrics: %+v", metrics.values)
			}

			tasks, err := store.ListAlarmTasks(ctx, "t1", tc.validAlarm.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(tasks) != 1 || tasks[0].AlarmID != tc.validAlarm.ID || tasks[0].Kind != tc.wantKind {
				t.Fatalf("next valid message in partition was not processed: tasks=%+v", tasks)
			}
		})
	}
}

func TestConsumerCancelDrainsInFlightAndCleansSubscriptions(t *testing.T) {
	now := time.Unix(1000, 0)
	bus := New([]string{"unused:9092"})
	bus.now = func() time.Time { return now }
	bus.retryDelay = func(int) time.Duration { return time.Millisecond }
	bus.SetConsumerConcurrency(1)
	defer bus.Close()

	entered := make(chan struct{})
	source := &fakeSource{messages: messages([]string{"k1", "k1", "k1", "k1"}), exhausted: make(chan struct{}, 1)}
	bus.newSource = func(string, string) messageSource { return source }

	subCtx, cancel := context.WithCancel(context.Background())
	if err := bus.Subscribe(subCtx, "t", "alarm-snapshots", func(ctx context.Context, _ []byte) error {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-ctx.Done()
		return context.Canceled
	}); err != nil {
		t.Fatal(err)
	}
	<-entered
	cancel()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p, ok := bus.state.Progress("alarm-snapshots")
		if ok && p.InFlight == 0 && len(bus.state.UniqueSubscriptions()) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if p, _ := bus.state.Progress("alarm-snapshots"); p.InFlight != 0 {
		t.Fatalf("leaked inFlight after cancel: %d", p.InFlight)
	}
	if len(bus.state.UniqueSubscriptions()) != 0 {
		t.Fatalf("subscription not cleaned up after cancel: %+v", bus.state.UniqueSubscriptions())
	}
	if bus.state.Error("alarm-snapshots") != nil {
		t.Fatalf("stale consumer error after cancel: %v", bus.state.Error("alarm-snapshots"))
	}
}
