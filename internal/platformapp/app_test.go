package platformapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iot-platform/internal/config"
	"iot-platform/internal/model"
	"iot-platform/internal/protocolrunner"
)

func TestNextDailyScheduleTimeCST(t *testing.T) {
	h, m, err := config.ParseDailyHHMM("02:30")
	if err != nil || h != 2 || m != 30 {
		t.Fatalf("ParseDailyHHMM = (%d,%d,%v)", h, m, err)
	}
	if _, _, err := config.ParseDailyHHMM("25:00"); err == nil {
		t.Fatal("expected invalid hour error")
	}
	// 2026-12-23 18:00 UTC == 2026-12-24 02:00 CST -> next 02:30 CST is same day 18:30 UTC.
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	next := nextDailyScheduleTime(now, 2, 30, model.ReportZone)
	want := time.Date(2026, 12, 23, 18, 30, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("same-day next = %v, want %v", next.UTC(), want)
	}
	// 2026-12-23 18:30 UTC == 2026-12-24 02:30 CST -> rolls to next CST day.
	nextDay := nextDailyScheduleTime(want, 2, 30, model.ReportZone)
	wantNextDay := want.Add(24 * time.Hour)
	if !nextDay.Equal(wantNextDay) {
		t.Fatalf("next-day next = %v, want %v", nextDay.UTC(), wantNextDay)
	}
}

// The container probe passes only for a live endpoint on the configured port,
// including the wildcard listen address used in containers.
func TestHealthcheckExitCode(t *testing.T) {
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health/live" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer live.Close()
	port := live.Listener.Addr().String()[strings.LastIndex(live.Listener.Addr().String(), ":"):]
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	down.Close()
	for addr, want := range map[string]int{port: 0, "0.0.0.0" + port: 0, down.Listener.Addr().String(): 1} {
		if got := healthcheck(addr); got != want {
			t.Fatalf("healthcheck(%q) = %d, want %d", addr, got, want)
		}
	}
}

func TestRunnerHealthcheckProbesTheSocket(t *testing.T) {
	// Unix socket paths are limited to about 100 bytes.
	dir, err := os.MkdirTemp("/tmp", "runner-hc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "runner.sock")
	if code := runnerHealthcheck(socket); code != 1 {
		t.Fatalf("missing runner reported healthy: %d", code)
	}
	if code := runnerHealthcheck(""); code != 1 {
		t.Fatalf("unset socket reported healthy: %d", code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = (&protocolrunner.Server{Dir: filepath.Join(dir, "work")}).Serve(ctx, socket) }()
	for i := 0; runnerHealthcheck(socket) != 0; i++ {
		if i == 100 {
			t.Fatal("running runner reported unhealthy")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
