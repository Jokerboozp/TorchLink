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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

const (
	busPollInterval        = 200 * time.Millisecond
	busCommitInterval      = 100 * time.Millisecond
	busCompactInterval     = time.Minute
	busConsumerStallAfter  = 2 * time.Minute
	busInitialAttempts     = 3
	busDefaultMaxBlock     = 30 * time.Minute
	busMaxRestartDelay     = 30 * time.Second
	busMaxDeadLetterLength = 4096
)

// BusMetrics receives consumer counters and gauges; *metrics.Registry implements it.
type BusMetrics interface {
	Inc(string)
	Set(string, float64)
}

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
	compact(ctx context.Context) error
	ping(ctx context.Context) error
}

type pgBusStore struct {
	pool *pgxpool.Pool
}

func (s *pgBusStore) insertMessage(ctx context.Context, topic, key string, payload []byte) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO event_bus_message(topic, message_key, payload) VALUES ($1, $2, $3)`, topic, key, payload)
	return err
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

func (s *pgBusStore) compact(ctx context.Context) error {
	// Delete non-DLQ messages already committed by every registered consumer group
	// (with a 5-minute grace window so all startup subscribers register first).
	_, err := s.pool.Exec(ctx, `
		DELETE FROM event_bus_message
		WHERE id IN (
			SELECT m.id
			FROM event_bus_message m
			WHERE m.topic NOT LIKE '%.dlq'
			  AND m.created_at < now() - interval '5 minutes'
			  AND EXISTS (SELECT 1 FROM event_bus_offset o WHERE o.topic = m.topic)
			  AND m.id <= (SELECT MIN(o.committed_id) FROM event_bus_offset o WHERE o.topic = m.topic)
			ORDER BY m.id ASC
			LIMIT 5000
		)
	`)
	if err != nil {
		return err
	}
	// Delete unsubscribed non-DLQ event notifications older than 1 hour.
	_, err = s.pool.Exec(ctx, `
		DELETE FROM event_bus_message
		WHERE id IN (
			SELECT m.id
			FROM event_bus_message m
			WHERE m.topic NOT LIKE '%.dlq'
			  AND m.created_at < now() - interval '1 hour'
			  AND NOT EXISTS (SELECT 1 FROM event_bus_offset o WHERE o.topic = m.topic)
			ORDER BY m.id ASC
			LIMIT 5000
		)
	`)
	return err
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
	mu             sync.Mutex
	closed         bool
	stopBg         context.CancelFunc
	wg             sync.WaitGroup
	log            *slog.Logger
	metrics        BusMetrics
	lanes          int
	maxBlock       time.Duration
	pollInterval   time.Duration
	now            func() time.Time
	retryDelay     func(attempt int) time.Duration
	publishDLQ     func(ctx context.Context, topic, key string, payload []byte) error
	consumerErrors map[string]error
	progress       map[string]*busGroupProgress
	subscriptions  []busSubscription
	lastSuccess    map[string]time.Time
	blocked        map[string]map[uint64]time.Time
	blockSeq       uint64
	wake           map[string]chan struct{}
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
				if err := b.store.compact(compactCtx); err != nil && bgCtx.Err() == nil {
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
		lanes:          16,
		pollInterval:   busPollInterval,
		now:            time.Now,
		retryDelay:     busBackoff,
		consumerErrors: map[string]error{},
		progress:       map[string]*busGroupProgress{},
		lastSuccess:    map[string]time.Time{},
		blocked:        map[string]map[uint64]time.Time{},
		wake:           map[string]chan struct{}{},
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
	b.mu.Lock()
	b.metrics = m
	b.mu.Unlock()
}

func (b *Bus) SetConsumerConcurrency(lanes int) {
	b.mu.Lock()
	b.lanes = lanes
	b.mu.Unlock()
}

func (b *Bus) SetMaxBlock(d time.Duration) {
	b.mu.Lock()
	b.maxBlock = d
	b.mu.Unlock()
}

func (b *Bus) logger() *slog.Logger {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.log != nil {
		return b.log
	}
	return slog.Default()
}

func (b *Bus) maxBlockDuration() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.maxBlock <= 0 {
		return busDefaultMaxBlock
	}
	return b.maxBlock
}

func (b *Bus) wakeTopic(topic string) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := b.wake[topic]
	if ch == nil {
		ch = make(chan struct{}, 1)
		b.wake[topic] = ch
	}
	return ch
}

func (b *Bus) notifyTopic(topic string) {
	b.mu.Lock()
	ch := b.wake[topic]
	b.mu.Unlock()
	if ch != nil {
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
	b.subscriptions = append(b.subscriptions, busSubscription{topic: topic, group: fullGroup})
	lanes := max(b.lanes, 1)
	b.mu.Unlock()
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		b.supervise(ctx, topic, group, fullGroup, lanes, h)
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

	wakeCh := b.wakeTopic(topic)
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
	if err := busRetryUntilSuccess(ctx, 250*time.Millisecond, func() error {
		return b.store.saveOffset(ctx, fullGroup, topic, ready)
	}); err == nil {
		tracker.markCommitted(ready)
	}
}

func (b *Bus) handle(ctx context.Context, topic, group string, h ports.Handler, rec busRecord) bool {
	var handleErr error
	firstFailure := time.Time{}
	blockID := uint64(0)
	defer func() {
		if blockID != 0 {
			b.unblock(group, blockID)
		}
	}()
	for attempt := 1; ; attempt++ {
		handleErr = h(ctx, rec.Payload)
		if handleErr == nil {
			b.succeeded(group)
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if errors.Is(handleErr, model.ErrPermanent) {
			break
		}
		now := b.now()
		if firstFailure.IsZero() {
			firstFailure = now
		}
		if attempt >= busInitialAttempts {
			if b.succeededSince(group, firstFailure) || now.Sub(firstFailure) >= b.maxBlockDuration() {
				break
			}
			if blockID == 0 {
				blockID = b.block(group, firstFailure)
				b.logger().Warn("message processing blocked by a transient failure; retrying until dependencies recover", "topic", topic, "group", group, "error", handleErr)
			}
			b.count("consumer_retry_total")
			b.updateBlockedGauge(group)
		}
		timer := time.NewTimer(b.retryDelay(attempt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	dlq := encodeBusDeadLetter(topic, group, handleErr, rec.Payload)
	if busRetryUntilSuccess(ctx, 250*time.Millisecond, func() error {
		return b.publishDLQ(ctx, model.DLQTopic(group), rec.Key, dlq)
	}) != nil {
		return false
	}
	b.count("dlq_published_total", "dlq_published_"+busMetricGroup(group)+"_total")
	b.logger().Error("message moved to dead-letter topic", "topic", topic, "group", group, "error", handleErr)
	return true
}

func (b *Bus) Health(ctx context.Context) error {
	b.mu.Lock()
	failed := make([]string, 0, len(b.consumerErrors))
	for group, err := range b.consumerErrors {
		failed = append(failed, group+": "+err.Error())
	}
	now := b.now()
	for group, p := range b.progress {
		if p.inFlight > 0 && now.Sub(p.lastDone) > busConsumerStallAfter {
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
	b.mu.Unlock()
	if stopBg != nil {
		stopBg()
	}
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
		items = append(items, decodeBusDeadLetter(group, r))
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
	var body struct {
		SourceTopic     string          `json:"sourceTopic"`
		Payload         json.RawMessage `json:"payload"`
		PayloadEncoding string          `json:"payloadEncoding"`
	}
	if err = json.Unmarshal(rec.Payload, &body); err != nil || body.SourceTopic != target {
		return model.DeadLetter{}, fmt.Errorf("dead letter %d/%d does not belong to %s", partition, offset, target)
	}
	payload := []byte(body.Payload)
	if body.PayloadEncoding == "base64" {
		var encoded string
		if err = json.Unmarshal(body.Payload, &encoded); err != nil {
			return model.DeadLetter{}, err
		}
		if payload, err = base64.StdEncoding.DecodeString(encoded); err != nil {
			return model.DeadLetter{}, err
		}
	}
	if err = b.Publish(ctx, target, rec.Key, payload); err != nil {
		return model.DeadLetter{}, err
	}
	return decodeBusDeadLetter(group, rec), nil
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

func (b *Bus) succeeded(group string) {
	b.mu.Lock()
	b.lastSuccess[group] = b.now()
	b.mu.Unlock()
}

func (b *Bus) succeededSince(group string, since time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastSuccess[group].After(since)
}

func (b *Bus) block(group string, since time.Time) uint64 {
	b.mu.Lock()
	b.blockSeq++
	id := b.blockSeq
	if b.blocked[group] == nil {
		b.blocked[group] = map[uint64]time.Time{}
	}
	b.blocked[group][id] = since
	b.mu.Unlock()
	b.updateBlockedGauge(group)
	return id
}

func (b *Bus) unblock(group string, id uint64) {
	b.mu.Lock()
	delete(b.blocked[group], id)
	b.mu.Unlock()
	b.updateBlockedGauge(group)
}

func (b *Bus) updateBlockedGauge(group string) {
	b.mu.Lock()
	m := b.metrics
	oldest := time.Time{}
	for _, since := range b.blocked[group] {
		if oldest.IsZero() || since.Before(oldest) {
			oldest = since
		}
	}
	now := b.now()
	b.mu.Unlock()
	if m == nil {
		return
	}
	seconds := 0.0
	if !oldest.IsZero() {
		seconds = now.Sub(oldest).Seconds()
	}
	m.Set("consumer_blocked_seconds_"+busMetricGroup(group), seconds)
}

func (b *Bus) count(names ...string) {
	b.mu.Lock()
	m := b.metrics
	b.mu.Unlock()
	if m != nil {
		for _, name := range names {
			m.Inc(name)
		}
	}
}

func busMetricGroup(group string) string {
	return strings.NewReplacer("iot-platform-", "", "-", "_", ".", "_").Replace(group)
}

func busBackoff(attempt int) time.Duration {
	return min(time.Duration(attempt*attempt)*250*time.Millisecond, 30*time.Second)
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

func encodeBusDeadLetter(topic, group string, cause error, payload []byte) []byte {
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

func decodeBusDeadLetter(group string, rec busRecord) model.DeadLetter {
	var body struct {
		SourceTopic     string          `json:"sourceTopic"`
		Error           string          `json:"error"`
		RetryCount      int             `json:"retryCount"`
		Payload         json.RawMessage `json:"payload"`
		PayloadEncoding string          `json:"payloadEncoding"`
	}
	item := model.DeadLetter{Group: group, Partition: 0, Offset: rec.ID, Time: rec.CreatedAt, Key: rec.Key}
	if json.Unmarshal(rec.Payload, &body) != nil {
		item.Error = "死信内容无法解析"
		return item
	}
	item.SourceTopic, item.Error, item.RetryCount, item.PayloadEncoding = body.SourceTopic, body.Error, body.RetryCount, body.PayloadEncoding
	payload := string(body.Payload)
	if body.PayloadEncoding == "base64" {
		_ = json.Unmarshal(body.Payload, &payload)
	}
	if len(payload) > busMaxDeadLetterLength {
		payload, item.Truncated = payload[:busMaxDeadLetterLength], true
	}
	item.Payload = payload
	return item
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
