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
