package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"iot-platform/internal/model"
)

// rawMarks batches the two bookkeeping updates every raw message receives
// on raw_archive_index — "published to the queue" and "parse attempted" —
// into one UPDATE per kind every few milliseconds instead of one statement
// per message. They are not on the correctness path: a lost published mark
// only makes the publish-retry job republish (processing is idempotent per
// message), and a lost parse mark only leaves the parse status unknown.
// Failed publishes are still recorded synchronously.
type rawMarks struct {
	r       *Repository
	mu      sync.Mutex
	publish map[rawKey]publishMark
	parse   map[rawKey]parseMark
	wake    chan struct{}
	done    chan struct{}
	stopped chan struct{}
}

// rawKey identifies a raw message; receivedAt (0 when unknown) selects its
// monthly partition.
type rawKey struct {
	tenant, id string
	receivedAt int64
}

type publishMark struct {
	at       int64
	attempts int
}

type parseMark struct {
	at       int64
	message  string
	attempts int
}

const (
	rawMarkInterval   = 50 * time.Millisecond
	rawMarkBatch      = 2000
	rawMarkMaxRetries = 5
	rawMarkMaxPending = 50000
)

func newRawMarks(r *Repository) *rawMarks {
	m := &rawMarks{r: r, publish: map[rawKey]publishMark{}, parse: map[rawKey]parseMark{}, wake: make(chan struct{}, 1), done: make(chan struct{}), stopped: make(chan struct{})}
	go m.run()
	return m
}

func (m *rawMarks) addPublished(tenant, id string, receivedAt, at int64) {
	k := rawKey{tenant, id, receivedAt}
	m.mu.Lock()
	if _, exists := m.publish[k]; exists || len(m.publish) < rawMarkMaxPending {
		m.publish[k] = publishMark{at: at}
	}
	full := len(m.publish) >= rawMarkBatch
	m.mu.Unlock()
	if full {
		m.signal()
	}
}

func (m *rawMarks) addParsed(tenant, id string, receivedAt, at int64, message string) {
	k := rawKey{tenant, id, receivedAt}
	clean := model.SanitizePGText(message)
	m.mu.Lock()
	if _, exists := m.parse[k]; exists || len(m.parse) < rawMarkMaxPending {
		m.parse[k] = parseMark{at: at, message: clean}
	}
	full := len(m.parse) >= rawMarkBatch
	m.mu.Unlock()
	if full {
		m.signal()
	}
}

func (m *rawMarks) signal() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *rawMarks) run() {
	defer close(m.stopped)
	ticker := time.NewTicker(rawMarkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.done:
			m.flush()
			return
		case <-ticker.C:
		case <-m.wake:
		}
		m.flush()
	}
}

// markMonth is the partition month of a mark; the zero month holds marks of
// unknown receive time, which are matched across all partitions.
func markMonth(receivedAt int64) time.Time {
	if receivedAt <= 0 {
		return time.Time{}
	}
	return monthStart(time.UnixMilli(receivedAt))
}

// monthRange restricts a batch to one monthly partition with constants the
// planner prunes on.
func monthRange(month time.Time) string {
	if month.IsZero() {
		return ""
	}
	return fmt.Sprintf(" AND r.received_at >= %d AND r.received_at < %d", month.UnixMilli(), month.AddDate(0, 1, 0).UnixMilli())
}

const (
	publishBatchSQL = `UPDATE raw_archive_index AS r SET publish_attempts=r.publish_attempts+1,last_publish_error='',published_at=v.at
FROM unnest($1::text[],$2::text[],$3::bigint[]) AS v(tenant,id,at) WHERE r.tenant_id=v.tenant AND r.message_id=v.id`
	parseBatchSQL = `UPDATE raw_archive_index AS r SET parse_attempted_at=v.at,parse_error=v.message
FROM unnest($1::text[],$2::text[],$3::bigint[],$4::text[]) AS v(tenant,id,at,message) WHERE r.tenant_id=v.tenant AND r.message_id=v.id`
)

func bucketMarksByMonth[V any](marks map[rawKey]V) map[time.Time]map[rawKey]V {
	byMonth := make(map[time.Time]map[rawKey]V)
	for k, v := range marks {
		month := markMonth(k.receivedAt)
		if byMonth[month] == nil {
			byMonth[month] = map[rawKey]V{}
		}
		byMonth[month][k] = v
	}
	return byMonth
}

func requeueFailedMarks[V any](
	mu *sync.Mutex,
	pending map[rawKey]V,
	group map[rawKey]V,
	batchErr error,
	execOne func(rawKey, V) error,
	nextAttempt func(V) (V, bool),
	dropMsg string,
) {
	failed := group
	lastErr := batchErr
	if len(group) > 1 {
		failed = make(map[rawKey]V, len(group))
		for k, v := range group {
			if err := execOne(k, v); err != nil {
				lastErr = err
				failed[k] = v
			}
		}
	}
	dropped := 0
	mu.Lock()
	for k, v := range failed {
		next, keep := nextAttempt(v)
		if !keep {
			dropped++
			continue
		}
		if _, newer := pending[k]; !newer && len(pending) < rawMarkMaxPending {
			pending[k] = next
		}
	}
	mu.Unlock()
	if dropped > 0 {
		slog.Default().Warn(dropMsg, "dropped", dropped, "error", lastErr)
	}
}

// flush writes the pending marks, one statement per kind and partition
// month; on failure it isolates failing entries and bounds retries so one
// invalid mark cannot poison the entire month or grow memory unboundedly.
func (m *rawMarks) flush() {
	m.mu.Lock()
	publish, parse := m.publish, m.parse
	m.publish, m.parse = map[rawKey]publishMark{}, map[rawKey]parseMark{}
	m.mu.Unlock()
	if len(publish) == 0 && len(parse) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for month, group := range bucketMarksByMonth(publish) {
		m.flushPublishGroup(ctx, month, group)
	}
	for month, group := range bucketMarksByMonth(parse) {
		m.flushParseGroup(ctx, month, group)
	}
}

func (m *rawMarks) flushPublishGroup(ctx context.Context, month time.Time, group map[rawKey]publishMark) {
	tenants, ids, ats := make([]string, 0, len(group)), make([]string, 0, len(group)), make([]int64, 0, len(group))
	for k, v := range group {
		tenants, ids, ats = append(tenants, k.tenant), append(ids, k.id), append(ats, v.at)
	}
	query := publishBatchSQL + monthRange(month)
	if _, err := m.r.pool.Exec(ctx, query, tenants, ids, ats); err != nil {
		requeueFailedMarks(&m.mu, m.publish, group, err,
			func(k rawKey, v publishMark) error {
				_, e := m.r.pool.Exec(ctx, query, []string{k.tenant}, []string{k.id}, []int64{v.at})
				return e
			},
			func(v publishMark) (publishMark, bool) {
				v.attempts++
				return v, v.attempts < rawMarkMaxRetries
			},
			"dropped raw publish marks after retry limit",
		)
	}
}

func (m *rawMarks) flushParseGroup(ctx context.Context, month time.Time, group map[rawKey]parseMark) {
	tenants, ids, ats, messages := make([]string, 0, len(group)), make([]string, 0, len(group)), make([]int64, 0, len(group)), make([]string, 0, len(group))
	for k, v := range group {
		v.message = model.SanitizePGText(v.message)
		group[k] = v
		tenants, ids, ats, messages = append(tenants, k.tenant), append(ids, k.id), append(ats, v.at), append(messages, v.message)
	}
	query := parseBatchSQL + monthRange(month)
	if _, err := m.r.pool.Exec(ctx, query, tenants, ids, ats, messages); err != nil {
		requeueFailedMarks(&m.mu, m.parse, group, err,
			func(k rawKey, v parseMark) error {
				_, e := m.r.pool.Exec(ctx, query, []string{k.tenant}, []string{k.id}, []int64{v.at}, []string{model.SanitizePGText(v.message)})
				return e
			},
			func(v parseMark) (parseMark, bool) {
				v.attempts++
				return v, v.attempts < rawMarkMaxRetries
			},
			"dropped raw parse marks after retry limit",
		)
	}
}

// close flushes what is pending and stops the writer.
func (m *rawMarks) close() {
	select {
	case <-m.done:
	default:
		close(m.done)
	}
	<-m.stopped
}
