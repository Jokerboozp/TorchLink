package buscommon

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// LaneFor maps a non-empty message key to a deterministic consumer lane via
// FNV-1a; messages with an empty key fall back to partition/sequence modulo.
func LaneFor(key string, fallback int64, lanes int) int {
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

// Subscription identifies one registered topic/group consumer subscription.
type Subscription struct {
	ID    uint64
	Topic string
	Group string
}

// GroupProgress reports a consumer group's current in-flight count and last progress time.
type GroupProgress struct {
	InFlight int64
	LastDone time.Time
}

// ConsumerTracker centralizes active subscriptions, consumer errors, and
// per-group in-flight progress shared by Kafka and PostgreSQL event buses.
type ConsumerTracker struct {
	mu        sync.Mutex
	nextSubID uint64
	subs      map[uint64]Subscription
	errors    map[string]error
	progress  map[string]*GroupProgress
}

func NewConsumerTracker() *ConsumerTracker {
	return &ConsumerTracker{
		subs:     map[uint64]Subscription{},
		errors:   map[string]error{},
		progress: map[string]*GroupProgress{},
	}
}

func (t *ConsumerTracker) AddSubscription(topic, group string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextSubID++
	id := t.nextSubID
	t.subs[id] = Subscription{ID: id, Topic: topic, Group: group}
	return id
}

// RemoveSubscription deletes the subscription with id and reports its topic,
// group, and whether any other active subscription still uses the same pair.
func (t *ConsumerTracker) RemoveSubscription(id uint64) (topic, group string, stillActive bool) {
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
func (t *ConsumerTracker) UniqueSubscriptions() []Subscription {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := make(map[string]Subscription, len(t.subs))
	for _, s := range t.subs {
		seen[s.Topic+"\x00"+s.Group] = s
	}
	out := make([]Subscription, 0, len(seen))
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

func (t *ConsumerTracker) SetError(group string, err error, closed bool) {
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

func (t *ConsumerTracker) ClearError(group string) {
	t.mu.Lock()
	delete(t.errors, group)
	t.mu.Unlock()
}

func (t *ConsumerTracker) Error(group string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.errors[group]
}

func (t *ConsumerTracker) Started(group string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.progress[group]
	if p == nil {
		p = &GroupProgress{LastDone: now}
		t.progress[group] = p
	}
	if p.InFlight == 0 {
		p.LastDone = now
	}
	p.InFlight++
}

func (t *ConsumerTracker) Finished(group string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if p := t.progress[group]; p != nil {
		if p.InFlight > 0 {
			p.InFlight--
		}
		p.LastDone = now
	}
}

func (t *ConsumerTracker) Progress(group string) (GroupProgress, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.progress[group]
	if p == nil {
		return GroupProgress{}, false
	}
	return *p, true
}

func (t *ConsumerTracker) Health(prefix string, now time.Time) error {
	t.mu.Lock()
	failed := make([]string, 0, len(t.errors))
	for group, err := range t.errors {
		failed = append(failed, group+": "+err.Error())
	}
	for group, p := range t.progress {
		if p.InFlight > 0 && now.Sub(p.LastDone) > ConsumerStallAfter {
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

// Supervise restarts consume with exponential backoff until ctx ends or the bus
// closes, clearing any transient group error when the subscription exits.
func Supervise(ctx context.Context, topic, group string, maxDelay time.Duration, logFn func() *slog.Logger, label string, isClosed func() bool, state *ConsumerTracker, consume func() error) {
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
