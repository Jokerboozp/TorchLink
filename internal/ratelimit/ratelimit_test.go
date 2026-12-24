package ratelimit

import (
	"context"
	"testing"
	"time"
)

func TestLocalFixedWindow(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLocal()
	l.Now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow(ctx, "k", 3, time.Second); !ok {
			t.Fatal("rejected within budget")
		}
	}
	if ok, _ := l.Allow(ctx, "k", 3, time.Second); ok {
		t.Fatal("budget exceeded")
	}
	if n, reset, _ := l.Hits(ctx, "k", time.Second); n != 3 || reset != time.Second {
		t.Fatal(n, reset)
	}
	now = now.Add(time.Second)
	if ok, _ := l.Allow(ctx, "k", 3, time.Second); !ok {
		t.Fatal("next window rejected")
	}
	_ = l.Reset(ctx, "k", time.Second)
	if n, _, _ := l.Hits(ctx, "k", time.Second); n != 0 {
		t.Fatal("reset kept count")
	}
}

func TestClusterDividesBudgetByInstances(t *testing.T) {
	ctx := context.Background()
	single := NewCluster(1)
	allowed := 0
	for i := 0; i < 30; i++ {
		if ok, _ := single.Allow(ctx, "k", 20, time.Minute); ok {
			allowed++
		}
	}
	if allowed != 20 {
		t.Fatal("single process must keep the full budget", allowed)
	}
	localCluster := NewCluster(4)
	allowed = 0
	for i := 0; i < 30; i++ {
		if ok, _ := localCluster.Allow(ctx, "k", 20, time.Minute); ok {
			allowed++
		}
	}
	if allowed != 5 {
		t.Fatalf("local multi-instance cluster allowed %d, want 5", allowed)
	}
	if n, _, _ := localCluster.Hits(ctx, "k", time.Minute); n != 20 {
		t.Fatalf("local multi-instance cluster hits=%d, want 20", n)
	}
}
