package postgres

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/adapters/buscommon"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	busPollInterval         = 200 * time.Millisecond
	busCommitInterval       = 100 * time.Millisecond
	busCompactInterval      = time.Minute
	busCompactBudget        = 10 * time.Second
	busPublishLockNamespace = 1414283859 // PostgreSQL advisory-lock namespace for topic publication.
	busMaxRestartDelay      = 30 * time.Second
)

// BusMetrics receives consumer counters and gauges; *metrics.Registry implements it.
type BusMetrics = buscommon.Metrics

type busRecord struct {
	ID        int64
	Topic     string
	Key       string
	Payload   []byte
	CreatedAt time.Time
}

type busStore interface {
	insertMessage(ctx context.Context, topic, key string, payload []byte) error
	ensureOffset(ctx context.Context, group, topic string) error
	loadOffset(ctx context.Context, group, topic string) (int64, error)
	saveOffset(ctx context.Context, group, topic string, committedID int64) error
	fetchBatch(ctx context.Context, topic string, afterID int64, limit int) ([]busRecord, error)
	countLag(ctx context.Context, topic, group string) (int64, error)
	listDeadLetters(ctx context.Context, topic string, limit int) (int64, []busRecord, error)
	getDeadLetter(ctx context.Context, topic string, id int64) (busRecord, error)
	compact(ctx context.Context) (int64, error)
	ping(ctx context.Context) error
}

type pgBusStore struct {
	pool *pgxpool.Pool
}

func (s *pgBusStore) insertMessage(ctx context.Context, topic, key string, payload []byte) error {
	// Acquire the topic lock before nextval allocates an ID, and hold it through
	// commit. Readers advance by ID, so a later ID must never become visible
	// before an earlier publication of the same topic. Hash collisions only
	// serialize unrelated topics; they cannot change correctness.
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, int32(busPublishLockNamespace), topic); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO event_bus_message(topic, message_key, payload) VALUES ($1, $2, $3)`, topic, key, payload)
		return err
	})
}

func (s *pgBusStore) ensureOffset(ctx context.Context, group, topic string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO event_bus_offset(consumer_group, topic, committed_id) VALUES ($1, $2, 0) ON CONFLICT (consumer_group, topic) DO NOTHING`, group, topic)
	return err
}

func (s *pgBusStore) loadOffset(ctx context.Context, group, topic string) (int64, error) {
	if err := s.ensureOffset(ctx, group, topic); err != nil {
		return 0, err
	}
	var committed int64
	err := s.pool.QueryRow(ctx, `SELECT committed_id FROM event_bus_offset WHERE consumer_group = $1 AND topic = $2`, group, topic).Scan(&committed)
	return committed, err
}

func (s *pgBusStore) saveOffset(ctx context.Context, group, topic string, committedID int64) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO event_bus_offset(consumer_group, topic, committed_id, updated_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (consumer_group, topic)
		DO UPDATE SET committed_id = GREATEST(event_bus_offset.committed_id, EXCLUDED.committed_id), updated_at = now()
	`, group, topic, committedID)
	return err
}

func (s *pgBusStore) fetchBatch(ctx context.Context, topic string, afterID int64, limit int) ([]busRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, message_key, payload, created_at
		FROM event_bus_message
		WHERE topic = $1 AND id > $2
		ORDER BY id ASC
		LIMIT $3
	`, topic, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]busRecord, 0, limit)
	for rows.Next() {
		var r busRecord
		r.Topic = topic
		if err := rows.Scan(&r.ID, &r.Key, &r.Payload, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *pgBusStore) countLag(ctx context.Context, topic, group string) (int64, error) {
	var lag int64
	err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM event_bus_message
		WHERE topic = $1
		  AND id > COALESCE((SELECT committed_id FROM event_bus_offset WHERE consumer_group = $2 AND topic = $1), 0)
	`, topic, group).Scan(&lag)
	return lag, err
}

func (s *pgBusStore) listDeadLetters(ctx context.Context, topic string, limit int) (int64, []busRecord, error) {
	var total int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM event_bus_message WHERE topic = $1`, topic).Scan(&total); err != nil {
		return 0, nil, err
	}
	if total == 0 {
		return 0, []busRecord{}, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, message_key, payload, created_at
		FROM event_bus_message
		WHERE topic = $1
		ORDER BY id DESC
		LIMIT $2
	`, topic, limit)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	items := make([]busRecord, 0, limit)
	for rows.Next() {
		var r busRecord
		r.Topic = topic
		if err := rows.Scan(&r.ID, &r.Key, &r.Payload, &r.CreatedAt); err != nil {
			return 0, nil, err
		}
		items = append(items, r)
	}
	return total, items, rows.Err()
}

func (s *pgBusStore) getDeadLetter(ctx context.Context, topic string, id int64) (busRecord, error) {
	var r busRecord
	r.Topic = topic
	err := s.pool.QueryRow(ctx, `
		SELECT id, message_key, payload, created_at
		FROM event_bus_message
		WHERE topic = $1 AND id = $2
	`, topic, id).Scan(&r.ID, &r.Key, &r.Payload, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, model.ErrNotFound
	}
	return r, err
}

// compact drains eligible rows in small transactions within a time budget.
// Both classes get a batch on every pass so busy subscribed topics cannot
// starve old notifications without subscribers. DLQs and unread rows remain.
func (s *pgBusStore) compact(ctx context.Context) (int64, error) {
	deadline := time.Now().Add(busCompactBudget)
	queries := []string{`
		WITH min_offsets AS (
			SELECT topic, MIN(committed_id) AS min_id
			FROM event_bus_offset
			WHERE topic NOT LIKE '%.dlq'
			GROUP BY topic
		),
		victim AS (
			SELECT m.id
			FROM event_bus_message m
			JOIN min_offsets o ON m.topic = o.topic AND m.id <= o.min_id
			WHERE m.created_at < now() - interval '5 minutes'
			ORDER BY m.topic, m.id ASC
			LIMIT 5000
		)
		DELETE FROM event_bus_message
		WHERE id IN (SELECT id FROM victim)
	`, `
		WITH subscribed AS (
			SELECT DISTINCT topic FROM event_bus_offset
		),
		victim AS (
			SELECT m.id
			FROM event_bus_message m
			WHERE m.topic NOT LIKE '%.dlq'
			  AND m.created_at < now() - interval '1 hour'
			  AND m.topic NOT IN (SELECT topic FROM subscribed)
			ORDER BY m.topic, m.id ASC
			LIMIT 5000
		)
		DELETE FROM event_bus_message
		WHERE id IN (SELECT id FROM victim)
	`}
	for {
		fullBatch := false
		for _, query := range queries {
			result, err := s.pool.Exec(ctx, query)
			if err != nil {
				return 0, err
			}
			fullBatch = fullBatch || result.RowsAffected() == 5000
		}
		if !fullBatch {
			return 0, nil
		}
		if time.Now().After(deadline) {
			break
		}
	}
	// Only count remaining candidates when the budget is exhausted. A drained
	// pass already observed no backlog; avoid scanning retained rows every tick.
	var remaining int64
	err := s.pool.QueryRow(ctx, `
		WITH offsets AS (
			SELECT topic, MIN(committed_id) AS min_id FROM event_bus_offset GROUP BY topic
		)
		SELECT count(*) FROM event_bus_message m
		LEFT JOIN offsets o ON o.topic = m.topic
		WHERE m.topic NOT LIKE '%.dlq' AND (
			(o.topic IS NOT NULL AND m.id <= o.min_id AND m.created_at < now() - interval '5 minutes')
			OR (o.topic IS NULL AND m.created_at < now() - interval '1 hour')
		)
	`).Scan(&remaining)
	return remaining, err
}

func (s *pgBusStore) ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

type busSubscription struct {
	topic, group string
}

type busGroupProgress struct {
	inFlight int64
	lastDone time.Time
}

// Bus is a durable PostgreSQL-backed EventBus for lightweight single-node
// deployments when IOT_KAFKA_BROKERS is unset. It preserves per-key lane
// ordering, contiguous offset commits, transient-outage blocking, dead-letter
// topics, and lag metrics.
type Bus struct {
	store          busStore
	tracker        *buscommon.Tracker
	metrics        BusMetrics
	mu             sync.Mutex
	closed         bool
	stopBg         context.CancelFunc
	subCancels     []context.CancelFunc
	wg             sync.WaitGroup
	log            *slog.Logger
	lanes          int
	pollInterval   time.Duration
	now            func() time.Time
	retryDelay     func(attempt int) time.Duration
	publishDLQ     func(ctx context.Context, topic, key string, payload []byte) error
	consumerErrors map[string]error
	progress       map[string]*busGroupProgress
	subscriptions  []busSubscription
	wake           map[string]map[string]chan struct{}
}

// NewBus constructs a durable PostgreSQL-backed EventBus sharing pool.
func NewBus(pool *pgxpool.Pool) *Bus {
	b := newBusWithStore(&pgBusStore{pool: pool})
	bgCtx, cancel := context.WithCancel(context.Background())
	b.stopBg = cancel
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		ticker := time.NewTicker(busCompactInterval)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				compactCtx, cCancel := context.WithTimeout(bgCtx, 15*time.Second)
				if err := b.compact(compactCtx); err != nil && bgCtx.Err() == nil {
					b.logger().Warn("compact postgres event bus", "error", err)
				}
				cCancel()
			}
		}
	}()
	return b
}

func newBusWithStore(store busStore) *Bus {
	b := &Bus{
		store:          store,
		tracker:        buscommon.NewTracker(),
		lanes:          16,
		pollInterval:   busPollInterval,
		now:            time.Now,
		retryDelay:     buscommon.Backoff,
		consumerErrors: map[string]error{},
		progress:       map[string]*busGroupProgress{},
		wake:           map[string]map[string]chan struct{}{},
	}
	b.publishDLQ = b.Publish
	return b
}

func (b *Bus) SetLogger(log *slog.Logger) {
	b.mu.Lock()
	b.log = log
	b.mu.Unlock()
}

func (b *Bus) SetMetrics(m BusMetrics) {
	b.tracker.SetMetrics(m)
	b.mu.Lock()
	b.metrics = m
	b.mu.Unlock()
}

func (b *Bus) compact(ctx context.Context) error {
	remaining, err := b.store.compact(ctx)
	b.mu.Lock()
	m := b.metrics
	b.mu.Unlock()
	if m != nil {
		value := float64(remaining)
		if err != nil {
			value = math.NaN()
		}
		m.Set("postgres_bus_compaction_pending", value)
	}
	return err
}

func (b *Bus) SetConsumerConcurrency(lanes int) {
	b.mu.Lock()
	b.lanes = lanes
	b.mu.Unlock()
}

func (b *Bus) SetMaxBlock(d time.Duration) {
	b.tracker.SetMaxBlock(d)
}

func (b *Bus) logger() *slog.Logger {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.log != nil {
		return b.log
	}
	return slog.Default()
}

func (b *Bus) wakeTopic(topic, group string) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	groups := b.wake[topic]
	if groups == nil {
		groups = map[string]chan struct{}{}
		b.wake[topic] = groups
	}
	ch := groups[group]
	if ch == nil {
		ch = make(chan struct{}, 1)
		groups[group] = ch
	}
	return ch
}

func (b *Bus) notifyTopic(topic string) {
	b.mu.Lock()
	var channels []chan struct{}
	for _, ch := range b.wake[topic] {
		channels = append(channels, ch)
	}
	b.mu.Unlock()
	for _, ch := range channels {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (b *Bus) notifyAll() {
	b.mu.Lock()
	var channels []chan struct{}
	for _, groups := range b.wake {
		for _, ch := range groups {
			channels = append(channels, ch)
		}
	}
	b.mu.Unlock()
	for _, ch := range channels {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (b *Bus) Publish(ctx context.Context, topic, key string, payload []byte) error {
	if err := b.store.insertMessage(ctx, topic, key, payload); err != nil {
		return err
	}
	b.notifyTopic(topic)
	return nil
}

func (b *Bus) Subscribe(ctx context.Context, topic, group string, h ports.Handler) error {
	fullGroup := "iot-platform-" + group
	if err := b.store.ensureOffset(ctx, fullGroup, topic); err != nil {
		b.logger().Warn("initialize postgres event bus offset", "topic", topic, "group", group, "error", err)
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("postgres event bus is closed")
	}
	subCtx, subCancel := context.WithCancel(ctx)
	b.subCancels = append(b.subCancels, subCancel)
	b.subscriptions = append(b.subscriptions, busSubscription{topic: topic, group: fullGroup})
	lanes := max(b.lanes, 1)
	b.wg.Add(1)
	b.mu.Unlock()
	go func() {
		defer b.wg.Done()
		defer subCancel()
		b.supervise(subCtx, topic, group, fullGroup, lanes, h)
	}()
	return nil
}

func (b *Bus) supervise(ctx context.Context, topic, group, fullGroup string, lanes int, h ports.Handler) {
	delay := time.Second
	for ctx.Err() == nil && !b.isClosed() {
		err := b.consume(ctx, topic, group, fullGroup, lanes, h)
		if err == nil || ctx.Err() != nil || b.isClosed() {
			return
		}
		b.setConsumerError(group, err)
		b.logger().Error("postgres event bus consumer stopped; restarting", "topic", topic, "group", group, "retryIn", delay.String(), "error", err)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, busMaxRestartDelay)
	}
}

func (b *Bus) consume(ctx context.Context, topic, group, fullGroup string, lanes int, h ports.Handler) error {
	committed, err := b.store.loadOffset(ctx, fullGroup, topic)
	if err != nil {
		return err
	}
	b.setConsumerError(group, nil)
	tracker := newSeqTracker(committed)
	queues := make([]chan busRecord, lanes)
	var workers sync.WaitGroup
	for i := range queues {
		queues[i] = make(chan busRecord, 16)
		workers.Add(1)
		go func(queue <-chan busRecord) {
			defer workers.Done()
			for rec := range queue {
				settled := b.handle(ctx, topic, group, h, rec)
				b.finishedMessage(group)
				if !settled {
					return
				}
				tracker.finish(rec.ID)
			}
		}(queues[i])
	}

	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	commitCtx, stopCommits := context.WithCancel(context.Background())
	commitDone := make(chan struct{})
	go func() {
		defer close(commitDone)
		ticker := time.NewTicker(busCommitInterval)
		defer ticker.Stop()
		for {
			select {
			case <-commitCtx.Done():
				finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				b.commitReady(finalCtx, fullGroup, topic, tracker)
				cancel()
				return
			case <-ticker.C:
				b.commitReady(loopCtx, fullGroup, topic, tracker)
			}
		}
	}()

	wakeCh := b.wakeTopic(topic, fullGroup)
	cursor := committed
	var fetchErr error
	for ctx.Err() == nil && !b.isClosed() {
		batch, err := b.store.fetchBatch(ctx, topic, cursor, 256)
		if err != nil {
			if ctx.Err() == nil {
				fetchErr = err
			}
			break
		}
		b.setConsumerError(group, nil)
		if len(batch) == 0 {
			timer := time.NewTimer(b.pollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-wakeCh:
				timer.Stop()
			case <-timer.C:
			}
			continue
		}
		for _, rec := range batch {
			cursor = rec.ID
			tracker.start(rec.ID)
			b.startedMessage(group)
			select {
			case queues[busLaneFor(rec, lanes)] <- rec:
			case <-ctx.Done():
				b.finishedMessage(group)
			}
			if ctx.Err() != nil {
				break
			}
		}
	}

	for _, q := range queues {
		close(q)
	}
	workers.Wait()
	stopLoop()
	stopCommits()
	<-commitDone
	return fetchErr
}

func (b *Bus) commitReady(ctx context.Context, fullGroup, topic string, tracker *seqTracker) {
	ready, ok := tracker.ready()
	if !ok {
		return
	}
	if err := buscommon.RetryUntilSuccess(ctx, 250*time.Millisecond, func() error {
		return b.store.saveOffset(ctx, fullGroup, topic, ready)
	}); err == nil {
		tracker.markCommitted(ready)
	}
}

func (b *Bus) handle(ctx context.Context, topic, group string, h ports.Handler, rec busRecord) bool {
	return b.tracker.HandleMessage(ctx, buscommon.HandleOptions{
		Now:        b.now,
		RetryDelay: b.retryDelay,
		PublishDLQ: b.publishDLQ,
		Logger:     b.logger,
	}, topic, group, rec.Key, rec.Payload, h)
}

func (b *Bus) Health(ctx context.Context) error {
	b.mu.Lock()
	failed := make([]string, 0, len(b.consumerErrors))
	for group, err := range b.consumerErrors {
		failed = append(failed, group+": "+err.Error())
	}
	now := b.now()
	for group, p := range b.progress {
		if p.inFlight > 0 && now.Sub(p.lastDone) > buscommon.ConsumerStallAfter {
			failed = append(failed, fmt.Sprintf("%s: %d messages without progress for %s", group, p.inFlight, now.Sub(p.lastDone).Round(time.Second)))
		}
	}
	b.mu.Unlock()
	if len(failed) > 0 {
		sort.Strings(failed)
		return fmt.Errorf("postgres event bus consumer unhealthy: %s", strings.Join(failed, "; "))
	}
	return b.store.ping(ctx)
}

func (b *Bus) Close() error {
	b.mu.Lock()
	b.closed = true
	stopBg := b.stopBg
	cancels := append([]context.CancelFunc(nil), b.subCancels...)
	b.subCancels = nil
	b.mu.Unlock()
	if stopBg != nil {
		stopBg()
	}
	for _, cancel := range cancels {
		cancel()
	}
	b.notifyAll()
	b.wg.Wait()
	return nil
}

// ConsumerLag returns, per subscribed consumer group, the uncommitted message count.
func (b *Bus) ConsumerLag(ctx context.Context) (map[string]int64, error) {
	b.mu.Lock()
	subs := append([]busSubscription(nil), b.subscriptions...)
	b.mu.Unlock()
	lags := map[string]int64{}
	for _, s := range subs {
		lag, err := b.store.countLag(ctx, s.topic, s.group)
		if err != nil {
			return nil, fmt.Errorf("consumer lag of %s on %s: %w", s.group, s.topic, err)
		}
		lags[s.group] += lag
	}
	return lags, nil
}

// GroupLag returns the total backlog of group across topics.
func (b *Bus) GroupLag(ctx context.Context, group string, topics ...string) (int64, error) {
	fullGroup := "iot-platform-" + group
	var total int64
	for _, topic := range topics {
		lag, err := b.store.countLag(ctx, topic, fullGroup)
		if err != nil {
			return 0, fmt.Errorf("consumer lag of %s on %s: %w", group, topic, err)
		}
		total += lag
	}
	return total, nil
}

// DeadLetters returns retained dead-letter count and newest entries for group.
func (b *Bus) DeadLetters(ctx context.Context, group string, limit int) (int64, []model.DeadLetter, error) {
	if _, ok := model.DeadLetterGroups[group]; !ok {
		return 0, nil, fmt.Errorf("unknown dead-letter group %q", group)
	}
	limit = min(max(limit, 1), 200)
	total, records, err := b.store.listDeadLetters(ctx, model.DLQTopic(group), limit)
	if err != nil {
		return 0, nil, err
	}
	items := make([]model.DeadLetter, 0, len(records))
	for _, r := range records {
		items = append(items, buscommon.DecodeDeadLetter(group, 0, r.ID, r.CreatedAt, r.Key, r.Payload))
	}
	return total, items, nil
}

// ReplayDeadLetter republishes one dead letter's original payload to its group's source topic.
func (b *Bus) ReplayDeadLetter(ctx context.Context, group string, partition int, offset int64) (model.DeadLetter, error) {
	target, ok := model.DeadLetterGroups[group]
	if !ok {
		return model.DeadLetter{}, fmt.Errorf("unknown dead-letter group %q", group)
	}
	if partition != 0 {
		return model.DeadLetter{}, fmt.Errorf("dead letter %d/%d not found: %w", partition, offset, model.ErrNotFound)
	}
	rec, err := b.store.getDeadLetter(ctx, model.DLQTopic(group), offset)
	if err != nil {
		return model.DeadLetter{}, fmt.Errorf("dead letter %d/%d not found: %w", partition, offset, err)
	}
	payload, err := buscommon.ExtractReplayPayload(rec.Payload, target, partition, offset)
	if err != nil {
		return model.DeadLetter{}, err
	}
	if err = b.Publish(ctx, target, rec.Key, payload); err != nil {
		return model.DeadLetter{}, err
	}
	return buscommon.DecodeDeadLetter(group, 0, rec.ID, rec.CreatedAt, rec.Key, rec.Payload), nil
}

func (b *Bus) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

func (b *Bus) setConsumerError(group string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		delete(b.consumerErrors, group)
		return
	}
	if !b.closed {
		b.consumerErrors[group] = err
	}
}

func (b *Bus) startedMessage(group string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.progress[group]
	if p == nil {
		p = &busGroupProgress{lastDone: b.now()}
		b.progress[group] = p
	}
	if p.inFlight == 0 {
		p.lastDone = b.now()
	}
	p.inFlight++
}

func (b *Bus) finishedMessage(group string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.progress[group]; p != nil {
		p.inFlight--
		p.lastDone = b.now()
	}
}

func busLaneFor(rec busRecord, lanes int) int {
	if lanes <= 1 {
		return 0
	}
	if rec.Key == "" {
		return int(rec.ID % int64(lanes))
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(rec.Key))
	return int(h.Sum32() % uint32(lanes))
}

type seqTracker struct {
	mu        sync.Mutex
	pending   []int64
	done      map[int64]bool
	lastDone  int64
	committed int64
}

func newSeqTracker(initialCommitted int64) *seqTracker {
	return &seqTracker{
		done:      map[int64]bool{},
		lastDone:  initialCommitted,
		committed: initialCommitted,
	}
}

func (t *seqTracker) start(id int64) {
	t.mu.Lock()
	t.pending = append(t.pending, id)
	t.mu.Unlock()
}

func (t *seqTracker) finish(id int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.done[id] = true
	for len(t.pending) > 0 && t.done[t.pending[0]] {
		head := t.pending[0]
		delete(t.done, head)
		t.pending = t.pending[1:]
		if head > t.lastDone {
			t.lastDone = head
		}
	}
}

func (t *seqTracker) ready() (int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastDone > t.committed {
		return t.lastDone, true
	}
	return 0, false
}

func (t *seqTracker) markCommitted(id int64) {
	t.mu.Lock()
	if id > t.committed {
		t.committed = id
	}
	t.mu.Unlock()
}
