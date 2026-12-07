package platformapp

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

func TestVideoControlRunsOnOneInstanceAndHandsOver(t *testing.T) {
	repo := memory.NewRepository()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var runningA, runningB atomic.Int32
	a, b := &videoControl{}, &videoControl{}
	ctxA, stopA := context.WithCancel(context.Background())
	ctxB, stopB := context.WithCancel(context.Background())
	defer stopB()
	starter := func(n *atomic.Int32) func(context.Context) {
		return func(ctx context.Context) {
			n.Add(1)
			go func() { <-ctx.Done(); n.Add(-1) }()
		}
	}
	go a.run(ctxA, repo, "a", "http://a:8080", starter(&runningA), func() {}, log, 20*time.Millisecond)
	waitFor(t, func() bool { local, _ := a.state(); return local })
	go b.run(ctxB, repo, "b", "http://b:8080", starter(&runningB), func() {}, log, 20*time.Millisecond)
	waitFor(t, func() bool { _, endpoint := b.state(); return endpoint == "http://a:8080" })
	if local, _ := b.state(); local || runningB.Load() != 0 || runningA.Load() != 1 {
		t.Fatal("standby started the live module")
	}
	stopA()
	waitFor(t, func() bool { local, _ := b.state(); return local })
	waitFor(t, func() bool { return runningA.Load() == 0 && runningB.Load() == 1 })
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type orderedLeaseStore struct {
	ports.OperationsStore
	mu     sync.Mutex
	events *[]string
}

func (s *orderedLeaseStore) ReleaseExecutionLease(ctx context.Context, lease model.ExecutionLease) error {
	s.mu.Lock()
	*s.events = append(*s.events, "release-lease")
	s.mu.Unlock()
	return s.OperationsStore.ReleaseExecutionLease(ctx, lease)
}

func TestVideoControlStopsLiveBeforeReleasingLeaseOnShutdown(t *testing.T) {
	repo := memory.NewRepository()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var events []string
	store := &orderedLeaseStore{OperationsStore: repo, events: &events}
	v := &videoControl{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		v.run(ctx, store, "a", "http://a:8080",
			func(context.Context) {
				store.mu.Lock()
				events = append(events, "start")
				store.mu.Unlock()
			},
			func() {
				store.mu.Lock()
				events = append(events, "stop")
				store.mu.Unlock()
			},
			log, 20*time.Millisecond)
		close(done)
	}()
	waitFor(t, func() bool { local, _ := v.state(); return local })
	cancel()
	<-done
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(events) != 3 || events[0] != "start" || events[1] != "stop" || events[2] != "release-lease" {
		t.Fatalf("unexpected shutdown sequence: %v (want [start stop release-lease])", events)
	}
}
