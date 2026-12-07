package kafkaadapter

import (
	"context"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"

	"iot-platform/internal/adapters/buscommon"
	"iot-platform/internal/ports"
)

// messageSource is the part of *kafka.Reader the consumer uses.
type messageSource interface {
	FetchMessage(context.Context) (kafka.Message, error)
	CommitMessages(context.Context, ...kafka.Message) error
	Close() error
}

const commitInterval = 100 * time.Millisecond

// consume processes messages on parallel lanes. Messages with the same key
// (device ID for raw and standard topics, alarm ID for alarm topics) always use
// the same lane, so their order is preserved; different keys run in parallel.
// Offsets are committed only up to the highest contiguous finished message of
// each partition, so a crash can redeliver but never skip a message.
//
// It returns nil when ctx ends and the fetch error otherwise, after the
// already fetched messages are handled and their offsets committed where the
// broker still accepts it; the caller then starts a new reader.
func (b *Bus) consume(ctx context.Context, source messageSource, topic, group string, lanes int, h ports.Handler) error {
	if lanes < 1 {
		lanes = 1
	}
	tracker := newOffsetTracker()
	queues := make([]chan kafka.Message, lanes)
	var workers sync.WaitGroup
	for i := range queues {
		queues[i] = make(chan kafka.Message, 16)
		workers.Add(1)
		go func(queue <-chan kafka.Message) {
			defer workers.Done()
			aborted := false
			for m := range queue {
				if !aborted {
					if b.handle(ctx, topic, group, h, m) {
						tracker.finish(m)
					} else {
						aborted = true
					}
				}
				b.state.Finished(group, b.now())
			}
		}(queues[i])
	}
	// Periodic commits stop with the consumer; the final commit below uses
	// its own short context because ctx may already be cancelled.
	loopCtx, stopLoop := context.WithCancel(ctx)
	defer stopLoop()
	commitCtx, stopCommits := context.WithCancel(context.Background())
	committed := make(chan struct{})
	go func() {
		defer close(committed)
		ticker := time.NewTicker(commitInterval)
		defer ticker.Stop()
		for {
			select {
			case <-commitCtx.Done():
				final, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				commitReady(final, source, tracker)
				cancel()
				return
			case <-ticker.C:
				commitReady(loopCtx, source, tracker)
			}
		}
	}()
	var fetchErr error
	for {
		m, err := source.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() == nil {
				fetchErr = err
			}
			break
		}
		if ctx.Err() != nil {
			break
		}
		tracker.start(m)
		b.state.Started(group, b.now())
		select {
		case queues[buscommon.LaneFor(string(m.Key), int64(m.Partition), lanes)] <- m:
		case <-ctx.Done():
			b.state.Finished(group, b.now())
		}
		if ctx.Err() != nil {
			break
		}
	}
	for _, queue := range queues {
		close(queue)
	}
	workers.Wait()
	stopLoop()
	stopCommits()
	<-committed
	return fetchErr
}

// supervise keeps a subscription consuming until ctx ends. A reader that fails
// is closed and replaced after an increasing delay, instead of leaving the
// topic silently unconsumed; the failure is logged and reported by Health
// until a new reader fetches again.
func (b *Bus) supervise(ctx context.Context, topic, group string, lanes int, h ports.Handler) {
	buscommon.Supervise(ctx, topic, group, maxRestartDelay, b.logger, "kafka", b.isClosed, b.state, func() error {
		source := b.newSource(topic, group)
		b.trackReader(source, true)
		err := b.consume(ctx, &healthySource{messageSource: source, onFetch: func() { b.state.ClearError(group) }}, topic, group, lanes, h)
		b.trackReader(source, false)
		_ = source.Close()
		return err
	})
}

const maxRestartDelay = 30 * time.Second

// healthySource clears a subscription's recorded failure once it fetches again.
type healthySource struct {
	messageSource
	onFetch func()
}

func (s *healthySource) FetchMessage(ctx context.Context) (kafka.Message, error) {
	m, err := s.messageSource.FetchMessage(ctx)
	if err == nil {
		s.onFetch()
	}
	return m, err
}

// handle runs the handler until the message is settled:
//
//   - success settles it;
//   - an error marked model.ErrPermanent moves it to the dead-letter topic at
//     once, because retrying a malformed message cannot help;
//   - any other error is retried with backoff. When other messages of the
//     group keep succeeding meanwhile, the failure belongs to this message
//     and it is dead-lettered after the initial attempts. When nothing
//     succeeds, a dependency (database, broker) is down: the lane keeps
//     retrying, so messages such as fire alarms wait for the recovery instead
//     of leaving the normal path, until maxBlock passes.
//
// It returns false only when the context ends before the message is settled.
func (b *Bus) handle(ctx context.Context, topic, group string, h ports.Handler, m kafka.Message) bool {
	return b.tracker.HandleMessage(ctx, buscommon.HandleOptions{
		Now:        b.now,
		RetryDelay: b.retryDelay,
		PublishDLQ: b.publishDLQ,
		Logger:     b.logger,
	}, topic, group, string(m.Key), m.Value, h)
}

// commitReady commits every partition whose contiguous finished offset moved.
func commitReady(ctx context.Context, source messageSource, tracker *offsetTracker) bool {
	ready := tracker.ready()
	if len(ready) == 0 {
		return true
	}
	if err := buscommon.RetryUntilSuccess(ctx, 250*time.Millisecond, func() error { return source.CommitMessages(ctx, ready...) }); err != nil {
		return false
	}
	tracker.committed(ready)
	return true
}

// offsetTracker records fetched offsets per partition in fetch order and the
// ones already finished, to find the highest contiguous finished offset.
type offsetTracker struct {
	mu         sync.Mutex
	partitions map[partitionKey]*partitionOffsets
}

type partitionKey struct {
	topic     string
	partition int
}

type partitionOffsets struct {
	pending   []int64
	done      map[int64]bool
	lastDone  kafka.Message
	hasReady  bool
	committed int64
}

func newOffsetTracker() *offsetTracker {
	return &offsetTracker{partitions: map[partitionKey]*partitionOffsets{}}
}

func (t *offsetTracker) start(m kafka.Message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := partitionKey{m.Topic, m.Partition}
	state := t.partitions[key]
	if state == nil {
		state = &partitionOffsets{done: map[int64]bool{}, committed: -1}
		t.partitions[key] = state
	}
	state.pending = append(state.pending, m.Offset)
}

func (t *offsetTracker) finish(m kafka.Message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.partitions[partitionKey{m.Topic, m.Partition}]
	if state == nil {
		return
	}
	state.done[m.Offset] = true
	for len(state.pending) > 0 && state.done[state.pending[0]] {
		offset := state.pending[0]
		delete(state.done, offset)
		state.pending = state.pending[1:]
		state.lastDone = kafka.Message{Topic: m.Topic, Partition: m.Partition, Offset: offset}
		state.hasReady = true
	}
}

// ready returns, per partition, the last message of the contiguous finished
// prefix that has not been committed yet.
func (t *offsetTracker) ready() []kafka.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []kafka.Message{}
	for _, state := range t.partitions {
		if state.hasReady && state.lastDone.Offset > state.committed {
			out = append(out, state.lastDone)
		}
	}
	return out
}

func (t *offsetTracker) committed(messages []kafka.Message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range messages {
		if state := t.partitions[partitionKey{m.Topic, m.Partition}]; state != nil && m.Offset > state.committed {
			state.committed = m.Offset
		}
	}
}
