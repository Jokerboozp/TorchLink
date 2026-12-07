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
	publishByMonth := map[time.Time]map[rawKey]publishMark{}
	for k, v := range publish {
		month := markMonth(k.receivedAt)
		if publishByMonth[month] == nil {
			publishByMonth[month] = map[rawKey]publishMark{}
		}
		publishByMonth[month][k] = v
	}
	for month, group := range publishByMonth {
		m.flushPublishGroup(ctx, month, group)
	}
	parseByMonth := map[time.Time]map[rawKey]parseMark{}
	for k, v := range parse {
		month := markMonth(k.receivedAt)
		if parseByMonth[month] == nil {
			parseByMonth[month] = map[rawKey]parseMark{}
		}
		parseByMonth[month][k] = v
	}
	for month, group := range parseByMonth {
		m.flushParseGroup(ctx, month, group)
	}
}

func (m *rawMarks) flushPublishGroup(ctx context.Context, month time.Time, group map[rawKey]publishMark) {
	tenants, ids, ats := make([]string, 0, len(group)), make([]string, 0, len(group)), make([]int64, 0, len(group))
	for k, v := range group {
		tenants, ids, ats = append(tenants, k.tenant), append(ids, k.id), append(ats, v.at)
	}
	query := publishBatchSQL + monthRange(month)
	if _, err := m.r.pool.Exec(ctx, query, tenants, ids, ats); err == nil {
		return
	} else {
		m.requeuePublish(ctx, query, group, err)
	}
}

func (m *rawMarks) requeuePublish(ctx context.Context, query string, group map[rawKey]publishMark, batchErr error) {
	failed := make(map[rawKey]publishMark, len(group))
	lastErr := batchErr
	if len(group) > 1 {
		for k, v := range group {
			if _, err := m.r.pool.Exec(ctx, query, []string{k.tenant}, []string{k.id}, []int64{v.at}); err != nil {
				lastErr = err
				failed[k] = v
			}
		}
	} else {
		failed = group
	}
	dropped := 0
	m.mu.Lock()
	for k, v := range failed {
		if v.attempts+1 >= rawMarkMaxRetries {
			dropped++
			continue
		}
		if _, newer := m.publish[k]; !newer && len(m.publish) < rawMarkMaxPending {
			v.attempts++
			m.publish[k] = v
		}
	}
	m.mu.Unlock()
	if dropped > 0 {
		slog.Default().Warn("dropped raw publish marks after retry limit", "dropped", dropped, "error", lastErr)
	}
}

func (m *rawMarks) flushParseGroup(ctx context.Context, month time.Time, group map[rawKey]parseMark) {
	tenants, ids, ats, messages := make([]string, 0, len(group)), make([]string, 0, len(group)), make([]int64, 0, len(group)), make([]string, 0, len(group))
	for k, v := range group {
		clean := model.SanitizePGText(v.message)
		v.message = clean
		group[k] = v
		tenants, ids, ats, messages = append(tenants, k.tenant), append(ids, k.id), append(ats, v.at), append(messages, clean)
	}
	query := parseBatchSQL + monthRange(month)
	if _, err := m.r.pool.Exec(ctx, query, tenants, ids, ats, messages); err == nil {
		return
	} else {
		m.requeueParse(ctx, query, group, err)
	}
}

func (m *rawMarks) requeueParse(ctx context.Context, query string, group map[rawKey]parseMark, batchErr error) {
	failed := make(map[rawKey]parseMark, len(group))
	lastErr := batchErr
	if len(group) > 1 {
		for k, v := range group {
			clean := model.SanitizePGText(v.message)
			v.message = clean
			if _, err := m.r.pool.Exec(ctx, query, []string{k.tenant}, []string{k.id}, []int64{v.at}, []string{clean}); err != nil {
				lastErr = err
				failed[k] = v
			}
		}
	} else {
		failed = group
	}
	dropped := 0
	m.mu.Lock()
	for k, v := range failed {
		if v.attempts+1 >= rawMarkMaxRetries {
			dropped++
			continue
		}
		if _, newer := m.parse[k]; !newer && len(m.parse) < rawMarkMaxPending {
			v.attempts++
			m.parse[k] = v
		}
	}
	m.mu.Unlock()
	if dropped > 0 {
		slog.Default().Warn("dropped raw parse marks after retry limit", "dropped", dropped, "error", lastErr)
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
