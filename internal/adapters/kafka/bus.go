package kafkaadapter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"

	"iot-platform/internal/adapters/buscommon"
	"iot-platform/internal/ports"
)

type Bus struct {
	brokers   []string
	dialer    *kafka.Dialer
	transport *kafka.Transport
	tracker   *buscommon.Tracker
	state     *buscommon.ConsumerTracker
	mu        sync.Mutex
	writers   map[string]*kafka.Writer
	// readers holds the live reader of each running subscription.
	readers    map[messageSource]struct{}
	subCancels map[uint64]context.CancelFunc
	wg         sync.WaitGroup
	closed     bool
	log        *slog.Logger
	// newSource creates a subscription reader; tests replace it.
	newSource func(topic, group string) messageSource
	now       func() time.Time
	// lanes bounds the parallel handlers of each subscription.
	lanes int
	// noAutoCreate makes publishing to a missing topic fail instead of
	// creating it with the broker defaults (for example one replica).
	noAutoCreate bool
	// retryDelay and publishDLQ are replaced by tests.
	retryDelay func(attempt int) time.Duration
	publishDLQ func(ctx context.Context, topic, key string, payload []byte) error
}

// SetMaxBlock sets how long a dependency outage may hold a message before
// it is moved to the dead-letter topic.
func (b *Bus) SetMaxBlock(d time.Duration) { b.tracker.SetMaxBlock(d) }

// Metrics receives the consumer's counters and gauges; *metrics.Registry
// implements it.
type Metrics = buscommon.Metrics

// SetMetrics enables consumer counters such as dlq_published_total.
func (b *Bus) SetMetrics(m Metrics) { b.tracker.SetMetrics(m) }

// SetAutoCreateTopics controls whether publishing may create a missing topic.
// Clusters disable it and create topics from model.AllTopics (cluster-init).
func (b *Bus) SetAutoCreateTopics(enabled bool) {
	b.mu.Lock()
	b.noAutoCreate = !enabled
	b.mu.Unlock()
}

func New(brokers []string) *Bus {
	b, _ := NewWithSecurity(brokers, SecurityConfig{})
	return b
}

func NewWithSecurity(brokers []string, security SecurityConfig) (*Bus, error) {
	dialer, err := NewDialer(security)
	if err != nil {
		return nil, err
	}
	transport, err := NewTransport(security)
	if err != nil {
		return nil, err
	}
	b := &Bus{brokers: append([]string(nil), brokers...), dialer: dialer, transport: transport, tracker: buscommon.NewTracker(), state: buscommon.NewConsumerTracker(), writers: map[string]*kafka.Writer{}, readers: map[messageSource]struct{}{}, subCancels: map[uint64]context.CancelFunc{}, now: time.Now, retryDelay: buscommon.Backoff}
	b.publishDLQ = b.Publish
	b.newSource = func(topic, group string) messageSource {
		return kafka.NewReader(kafka.ReaderConfig{Brokers: b.brokers, Dialer: b.dialer, Topic: topic, GroupID: "iot-platform-" + group, MinBytes: 1, MaxBytes: 10e6, CommitInterval: 0})
	}
	return b, nil
}

// SetLogger sets the logger for consumer failures; slog.Default is used otherwise.
func (b *Bus) SetLogger(log *slog.Logger) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.log = log
}

func (b *Bus) logger() *slog.Logger {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.log != nil {
		return b.log
	}
	return slog.Default()
}

func (b *Bus) trackReader(source messageSource, live bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if live {
		b.readers[source] = struct{}{}
	} else {
		delete(b.readers, source)
	}
}

func (b *Bus) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}
func (b *Bus) writer(topic string) *kafka.Writer {
	b.mu.Lock()
	defer b.mu.Unlock()
	if w := b.writers[topic]; w != nil {
		return w
	}
	w := &kafka.Writer{Addr: kafka.TCP(b.brokers...), Transport: b.transport, Topic: topic, Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll, Async: false, AllowAutoTopicCreation: !b.noAutoCreate, BatchSize: 500, BatchBytes: 4 << 20, BatchTimeout: 10 * time.Millisecond}
	b.writers[topic] = w
	return w
}
func (b *Bus) Publish(ctx context.Context, topic, key string, payload []byte) error {
	return b.writer(topic).WriteMessages(ctx, kafka.Message{Key: []byte(key), Value: payload})
}
func (b *Bus) Subscribe(ctx context.Context, topic, group string, h ports.Handler) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errors.New("kafka event bus is closed")
	}
	subCtx, subCancel := context.WithCancel(ctx)
	subID := b.state.AddSubscription(topic, "iot-platform-"+group)
	b.subCancels[subID] = subCancel
	lanes := max(b.lanes, 1)
	b.wg.Add(1)
	b.mu.Unlock()
	go func() {
		defer b.wg.Done()
		defer subCancel()
		defer func() {
			b.state.RemoveSubscription(subID)
			b.mu.Lock()
			delete(b.subCancels, subID)
			b.mu.Unlock()
		}()
		b.supervise(subCtx, topic, group, lanes, h)
	}()
	return nil
}

// SetConsumerConcurrency sets the parallel lanes per subscription.
func (b *Bus) SetConsumerConcurrency(lanes int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lanes = lanes
}
func (b *Bus) Health(ctx context.Context) error {
	if len(b.brokers) == 0 {
		return fmt.Errorf("no kafka brokers")
	}
	if err := b.state.Health("kafka consumer unhealthy", b.now()); err != nil {
		return err
	}
	conn, err := b.dialer.DialContext(ctx, "tcp", b.brokers[0])
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline := time.Now().Add(10 * time.Second)
	if parent, ok := ctx.Deadline(); ok && parent.Before(deadline) {
		deadline = parent
	}
	_ = conn.SetDeadline(deadline)
	_, err = conn.Brokers()
	return err
}
func (b *Bus) Close() error {
	b.mu.Lock()
	b.closed = true
	cancels := make([]context.CancelFunc, 0, len(b.subCancels))
	for _, cancel := range b.subCancels {
		cancels = append(cancels, cancel)
	}
	b.subCancels = map[uint64]context.CancelFunc{}
	readers := make([]messageSource, 0, len(b.readers))
	for r := range b.readers {
		readers = append(readers, r)
	}
	writers := make([]*kafka.Writer, 0, len(b.writers))
	for _, w := range b.writers {
		writers = append(writers, w)
	}
	transport := b.transport
	b.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	var errs []string
	for _, r := range readers {
		if err := r.Close(); err != nil {
			errs = append(errs, err.Error())
		}
	}
	b.wg.Wait()
	for _, w := range writers {
		if err := w.Close(); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if transport != nil {
		transport.CloseIdleConnections()
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
