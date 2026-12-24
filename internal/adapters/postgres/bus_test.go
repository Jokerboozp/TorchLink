package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iot-platform/internal/metrics"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"iot-platform/internal/model"
)

type memoryBusStore struct {
	mu      sync.Mutex
	nextID  int64
	records []busRecord
	offsets map[string]int64
}

func newMemoryBusStore() *memoryBusStore {
	return &memoryBusStore{offsets: map[string]int64{}}
}

func (m *memoryBusStore) offsetKey(group, topic string) string { return group + "\x00" + topic }

func (m *memoryBusStore) insertMessage(_ context.Context, topic, key string, payload []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	cp := append([]byte(nil), payload...)
	m.records = append(m.records, busRecord{ID: m.nextID, Topic: topic, Key: key, Payload: cp, CreatedAt: time.Now().UTC()})
	return nil
}

func (m *memoryBusStore) ensureOffset(_ context.Context, group, topic string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.offsetKey(group, topic)
	if _, ok := m.offsets[k]; !ok {
		m.offsets[k] = 0
	}
	return nil
}

func (m *memoryBusStore) loadOffset(_ context.Context, group, topic string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.offsets[m.offsetKey(group, topic)], nil
}

func (m *memoryBusStore) saveOffset(_ context.Context, group, topic string, committedID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.offsetKey(group, topic)
	if committedID > m.offsets[k] {
		m.offsets[k] = committedID
	}
	return nil
}

func (m *memoryBusStore) fetchBatch(_ context.Context, topic string, afterID int64, limit int) ([]busRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []busRecord
	for _, r := range m.records {
		if r.Topic == topic && r.ID > afterID {
			out = append(out, r)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memoryBusStore) countLag(_ context.Context, topic, group string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	committed := m.offsets[m.offsetKey(group, topic)]
	var count int64
	for _, r := range m.records {
		if r.Topic == topic && r.ID > committed {
			count++
		}
	}
	return count, nil
}

func (m *memoryBusStore) listDeadLetters(_ context.Context, topic string, limit int) (int64, []busRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var matching []busRecord
	for _, r := range m.records {
		if r.Topic == topic {
			matching = append(matching, r)
		}
	}
	total := int64(len(matching))
	var out []busRecord
	for i := len(matching) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, matching[i])
	}
	return total, out, nil
}

func (m *memoryBusStore) getDeadLetter(_ context.Context, topic string, id int64) (busRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.Topic == topic && r.ID == id {
			return r, nil
		}
	}
	return busRecord{}, model.ErrNotFound
}

func (m *memoryBusStore) compact(context.Context) (int64, error) { return 0, nil }
func (m *memoryBusStore) ping(context.Context) error             { return nil }

func TestPostgresBusPreservesPerKeyOrderCommitsContiguouslyAndHandlesDLQ(t *testing.T) {
	store := newMemoryBusStore()
	bus := newBusWithStore(store)
	bus.pollInterval = 10 * time.Millisecond
	bus.retryDelay = func(int) time.Duration { return time.Millisecond }
	bus.SetConsumerConcurrency(4)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu      sync.Mutex
		perKey  = map[string][]string{}
		handled atomic.Int32
	)
	if err := bus.Subscribe(ctx, model.TopicRaw, model.GroupParser, func(_ context.Context, payload []byte) error {
		text := string(payload)
		if text == `{"bad":true}` {
			return fmt.Errorf("malformed frame: %w", model.ErrPermanent)
		}
		var obj struct {
			Key string `json:"key"`
			Seq string `json:"seq"`
		}
		if text[0] == '{' {
			// quick split for test payload {"key":"d1","seq":"1"}
			fmt.Sscanf(text, `{"key":%q,"seq":%q}`, &obj.Key, &obj.Seq)
		}
		mu.Lock()
		perKey[obj.Key] = append(perKey[obj.Key], obj.Seq)
		mu.Unlock()
		handled.Add(1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 5; i++ {
		if err := bus.Publish(ctx, model.TopicRaw, "dev-a", []byte(fmt.Sprintf(`{"key":"dev-a","seq":"%d"}`, i))); err != nil {
			t.Fatal(err)
		}
		if err := bus.Publish(ctx, model.TopicRaw, "dev-b", []byte(fmt.Sprintf(`{"key":"dev-b","seq":"%d"}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := bus.Publish(ctx, model.TopicRaw, "dev-bad", []byte(`{"bad":true}`)); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		lag, err := bus.GroupLag(ctx, model.GroupParser, model.TopicRaw)
		if err != nil {
			t.Fatal(err)
		}
		totalDLQ, _, err := bus.DeadLetters(ctx, model.GroupParser, 10)
		if err != nil {
			t.Fatal(err)
		}
		if handled.Load() == 10 && lag == 0 && totalDLQ == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if handled.Load() != 10 {
		t.Fatalf("handled=%d, want 10", handled.Load())
	}

	mu.Lock()
	for _, k := range []string{"dev-a", "dev-b"} {
		got := perKey[k]
		if len(got) != 5 || got[0] != "1" || got[4] != "5" {
			t.Fatalf("per-key order broken for %s: %v", k, got)
		}
	}
	mu.Unlock()

	totalDLQ, items, err := bus.DeadLetters(ctx, model.GroupParser, 10)
	if err != nil || totalDLQ != 1 || len(items) != 1 {
		t.Fatalf("dlq total=%d items=%v err=%v", totalDLQ, items, err)
	}
	if items[0].Key != "dev-bad" || items[0].SourceTopic != model.TopicRaw {
		t.Fatalf("unexpected dlq item: %+v", items[0])
	}

	// ReplayDeadLetter republishes to TopicRaw (which fails permanently again -> 2nd DLQ entry).
	replayed, err := bus.ReplayDeadLetter(ctx, model.GroupParser, 0, items[0].Offset)
	if err != nil || replayed.Offset != items[0].Offset {
		t.Fatalf("replay=%+v err=%v", replayed, err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		totalDLQ, _, _ = bus.DeadLetters(ctx, model.GroupParser, 10)
		if totalDLQ == 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if totalDLQ != 2 {
		t.Fatalf("expected replayed bad message to produce 2nd DLQ, got %d", totalDLQ)
	}
}

func TestPostgresBusWakesAllConsumerGroupsOnSameTopicAndClosesCleanly(t *testing.T) {
	store := newMemoryBusStore()
	bus := newBusWithStore(store)
	// Use a very long poll interval so delivery can only succeed quickly if
	// Publish wakes every consumer group subscribed to the same topic.
	bus.pollInterval = 10 * time.Second
	bus.SetConsumerConcurrency(2)

	ctx := context.Background()
	gotA := make(chan string, 1)
	gotB := make(chan string, 1)
	if err := bus.Subscribe(ctx, model.TopicDeviceBusiness, model.GroupProcessor, func(_ context.Context, payload []byte) error {
		gotA <- string(payload)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := bus.Subscribe(ctx, model.TopicDeviceBusiness, "secondary-group", func(_ context.Context, payload []byte) error {
		gotB <- string(payload)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Give consumers a brief moment to enter the idle wait before publishing.
	time.Sleep(30 * time.Millisecond)
	if err := bus.Publish(ctx, model.TopicDeviceBusiness, "dev-1", []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}

	timeout := time.After(time.Second)
	for _, tc := range []struct {
		name string
		ch   <-chan string
	}{
		{"processor", gotA},
		{"secondary-group", gotB},
	} {
		select {
		case body := <-tc.ch:
			if body != `{"ok":true}` {
				t.Fatalf("%s got unexpected payload %q", tc.name, body)
			}
		case <-timeout:
			t.Fatalf("%s was not woken promptly on shared topic publish", tc.name)
		}
	}

	// Close must stop all subscribers cleanly even when their parent ctx is not cancelled,
	// and flush final offsets before returning.
	closed := make(chan error, 1)
	go func() { closed <- bus.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close hung waiting for idle subscribers")
	}
	for _, group := range []string{model.GroupProcessor, "secondary-group"} {
		lag, err := bus.GroupLag(ctx, group, model.TopicDeviceBusiness)
		if err != nil || lag != 0 {
			t.Fatalf("group %s lag=%d err=%v after Close", group, lag, err)
		}
	}
}

// Use the real database here: the in-memory store publishes atomically and
// cannot reproduce sequence allocation preceding transaction commit.
func TestPostgresBusPublicationCommitOrder(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	schema, err := migrationFiles.ReadFile("migrations/0024_event_bus.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `CREATE FUNCTION delay_publication() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN IF NEW.message_key = 'slow' THEN PERFORM pg_advisory_xact_lock(789123); END IF; RETURN NEW; END $$;
 CREATE TRIGGER delay_publication BEFORE INSERT ON event_bus_message FOR EACH ROW EXECUTE FUNCTION delay_publication();`)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, err = lock.Exec(ctx, `SELECT pg_advisory_lock(789123)`); err != nil {
		t.Fatal(err)
	}
	defer lock.Exec(context.Background(), `SELECT pg_advisory_unlock_all()`)
	store := &pgBusStore{pool: pool}
	slow := make(chan error, 1)
	go func() { slow <- store.insertMessage(ctx, "ordered", "slow", []byte("first")) }()
	for {
		var allocated bool
		if err = pool.QueryRow(ctx, `SELECT is_called FROM event_bus_message_id_seq`).Scan(&allocated); err != nil {
			t.Fatal(err)
		}
		if allocated {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// A different topic can still publish while the first one waits.
	if err = store.insertMessage(ctx, "other", "fast", []byte("independent")); err != nil {
		t.Fatal(err)
	}
	// A canceled publisher must not allocate a later ID and overtake the first.
	waitCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	err = store.insertMessage(waitCtx, "ordered", "fast", []byte("canceled"))
	stop()
	if err == nil {
		t.Fatal("same-topic publication overtook the uncommitted first message")
	}
	batch, err := store.fetchBatch(ctx, "ordered", 0, 256)
	if err != nil || len(batch) != 0 {
		t.Fatalf("uncommitted topic visible: %v %v", batch, err)
	}
	if _, err = lock.Exec(ctx, `SELECT pg_advisory_unlock(789123)`); err != nil {
		t.Fatal(err)
	}
	if err = <-slow; err != nil {
		t.Fatal(err)
	}
	if err = store.insertMessage(ctx, "ordered", "fast", []byte("second")); err != nil {
		t.Fatal(err)
	}
	batch, err = store.fetchBatch(ctx, "ordered", 0, 256)
	if err != nil || len(batch) != 2 || string(batch[0].Payload) != "first" || string(batch[1].Payload) != "second" {
		t.Fatalf("ordered committed publications: %v %v", batch, err)
	}
	if err = store.saveOffset(ctx, "review", "ordered", batch[0].ID); err != nil {
		t.Fatal(err)
	}
	if lag, err := store.countLag(ctx, "ordered", "review"); err != nil || lag != 1 {
		t.Fatalf("lag=%d err=%v", lag, err)
	}
	rest, err := store.fetchBatch(ctx, "ordered", batch[0].ID, 256)
	if err != nil || len(rest) != 1 || string(rest[0].Payload) != "second" {
		t.Fatalf("next batch=%v err=%v", rest, err)
	}
}

func TestPostgresBusCompactionDrainsMultipleBatchesAndPreservesUnread(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	schema, err := migrationFiles.ReadFile("migrations/0024_event_bus.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, string(schema)); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `
 INSERT INTO event_bus_message(topic, payload, created_at)
 SELECT topic, ''::bytea, now() - interval '2 hours'
 FROM unnest(ARRAY['subscribed','unsubscribed','test.dlq','unread']) topic, generate_series(1, 6001);
 INSERT INTO event_bus_offset VALUES ('fast','subscribed',100000,now()), ('slow','subscribed',100000,now()), ('slow','unread',0,now()), ('fast','unread',100000,now());
 INSERT INTO event_bus_message(topic,payload) VALUES ('subscribed',''), ('unsubscribed','');`)
	if err != nil {
		t.Fatal(err)
	}
	bus := newBusWithStore(&pgBusStore{pool: pool})
	registry := metrics.New()
	bus.SetMetrics(registry)
	if err = bus.compact(ctx); err != nil {
		t.Fatal(err)
	}
	for topic, want := range map[string]int{"subscribed": 1, "unsubscribed": 1, "test.dlq": 6001, "unread": 6001} {
		var count int
		if err = pool.QueryRow(ctx, `SELECT count(*) FROM event_bus_message WHERE topic=$1`, topic).Scan(&count); err != nil || count != want {
			t.Fatalf("topic %s remaining=%d want=%d err=%v", topic, count, want, err)
		}
	}
	if !strings.Contains(registry.Prometheus(), "postgres_bus_compaction_pending 0") {
		t.Fatal("missing compaction backlog metric")
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if err = bus.compact(canceled); err == nil {
		t.Fatal("canceled compaction succeeded")
	}
	if !strings.Contains(registry.Prometheus(), "postgres_bus_compaction_pending NaN") {
		t.Fatal("failed observation retained a stale backlog")
	}
}

func TestPostgresBusCancelSubscriptionDrainsInFlightAndDedupesLag(t *testing.T) {
	store := newMemoryBusStore()
	now := time.Unix(1000, 0)
	bus := newBusWithStore(store)
	bus.pollInterval = 10 * time.Millisecond
	bus.retryDelay = func(int) time.Duration { return time.Millisecond }
	bus.now = func() time.Time { return now }
	bus.SetConsumerConcurrency(1)
	defer bus.Close()

	ctx := context.Background()
	for i := 0; i < 6; i++ {
		if err := bus.Publish(ctx, "t.snap", "same-key", []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}

	entered := make(chan struct{})
	subCtx, cancel := context.WithCancel(ctx)
	if err := bus.Subscribe(subCtx, "t.snap", "alarm-snapshots", func(hctx context.Context, _ []byte) error {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-hctx.Done()
		return context.Canceled
	}); err != nil {
		t.Fatal(err)
	}
	<-entered
	cancel()

	// Wait for the cancelled subscription to finish draining its buffered lane.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := bus.state.Progress("alarm-snapshots"); ok && p.InFlight == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if p, _ := bus.state.Progress("alarm-snapshots"); p.InFlight != 0 {
		t.Fatalf("leaked inFlight after cancel: %d", p.InFlight)
	}
	now = now.Add(10 * time.Minute)
	if err := bus.Health(ctx); err != nil {
		t.Fatalf("Health reported false stall after cancel: %v", err)
	}

	// Re-subscribing multiple times for the same topic/group must not multiply ConsumerLag.
	for range 3 {
		sCtx, sCancel := context.WithCancel(ctx)
		if err := bus.Subscribe(sCtx, "t.snap", "alarm-snapshots", func(context.Context, []byte) error {
			<-sCtx.Done()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		defer sCancel()
	}
	lags, err := bus.ConsumerLag(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := lags["iot-platform-alarm-snapshots"]; got > 6 {
		t.Fatalf("ConsumerLag multiplied duplicate subscriptions: got=%d want<=6", got)
	}
}

func TestPostgresBusCompactionSQLProtectsAllDLQTopics(t *testing.T) {
	for name, sql := range map[string]string{
		"subscribed":   compactSubscribedSQL,
		"unsubscribed": compactUnsubscribedSQL,
		"remaining":    compactRemainingSQL,
	} {
		if !strings.Contains(sql, "NOT LIKE 'iot.dlq.%'") || !strings.Contains(sql, "NOT LIKE '%.dlq'") {
			t.Fatalf("%s compaction SQL missing DLQ guard: %s", name, sql)
		}
	}
}

func TestConsumerTrackerLifecycleAndDedup(t *testing.T) {
	tr := newConsumerTracker()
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
	if err := tr.Health("bus", now.Add(busConsumerStallAfter+time.Second)); err == nil || !strings.Contains(err.Error(), "without progress") {
		t.Fatalf("expected stall error, got %v", err)
	}
	tr.Finished("g1", now.Add(time.Second))
	if err := tr.Health("bus", now.Add(time.Hour)); err != nil {
		t.Fatalf("expected healthy after finish, got %v", err)
	}
}

func TestSuperviseClearsErrorOnCancellation(t *testing.T) {
	tr := newConsumerTracker()
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	busSupervise(ctx, "t", "g", time.Second, func() *slog.Logger {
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
	item := decodeDeadLetter("parser", 0, 1, time.Now(), "k", raw)
	if !item.Truncated || len(item.Payload) > busMaxDeadLetterPreview || !utf8.ValidString(item.Payload) {
		t.Fatalf("invalid truncated dead letter preview: truncated=%v len=%d valid=%v", item.Truncated, len(item.Payload), utf8.ValidString(item.Payload))
	}
}
