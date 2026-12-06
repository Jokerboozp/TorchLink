package repositorytest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

// ReplayCoordination verifies shared replay concurrency quotas, stale-task
// recovery, cancellation intent preservation, and tenant isolation.
func ReplayCoordination(t *testing.T, repo ports.Repository) {
	t.Helper()
	ctx := context.Background()
	const (
		baseNow     int64 = 1_000_000
		staleWindow int64 = 60_000
	)

	// Concurrent submissions for the same tenant must enforce maxPerTenant=1.
	var succeeded atomic.Int32
	var busy atomic.Int32
	var winnerID string
	var winnerMu sync.Mutex
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := model.ReplayRequest{
				ID:            fmt.Sprintf("replay-race-t1-%d", i),
				TenantID:      "t1",
				Start:         1,
				End:           100,
				Mode:          "DRY_RUN",
				RatePerSecond: 10,
				Status:        "PENDING",
				Owner:         fmt.Sprintf("api-%d", i),
				CreatedAt:     baseNow,
				HeartbeatAt:   baseNow,
			}
			err := repo.ReserveReplay(ctx, req, 1, 2, baseNow, baseNow-staleWindow)
			switch {
			case err == nil:
				succeeded.Add(1)
				winnerMu.Lock()
				winnerID = req.ID
				winnerMu.Unlock()
			case errors.Is(err, model.ErrReplayBusy):
				busy.Add(1)
			default:
				t.Errorf("unexpected ReserveReplay error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if succeeded.Load() != 1 || busy.Load() != 7 {
		t.Fatalf("same-tenant quota race failed: succeeded=%d busy=%d", succeeded.Load(), busy.Load())
	}

	// Second tenant can acquire the remaining global slot (maxTotal=2), third is rejected.
	t2 := model.ReplayRequest{
		ID:            "replay-t2",
		TenantID:      "t2",
		Start:         1,
		End:           100,
		Mode:          "DRY_RUN",
		RatePerSecond: 10,
		Status:        "RUNNING",
		Owner:         "api-b",
		CreatedAt:     baseNow,
		HeartbeatAt:   baseNow,
	}
	if err := repo.ReserveReplay(ctx, t2, 1, 2, baseNow, baseNow-staleWindow); err != nil {
		t.Fatalf("second tenant should acquire slot: %v", err)
	}
	t3 := model.ReplayRequest{
		ID:            "replay-t3",
		TenantID:      "t3",
		Start:         1,
		End:           100,
		Mode:          "DRY_RUN",
		RatePerSecond: 10,
		Status:        "PENDING",
		Owner:         "api-c",
		CreatedAt:     baseNow,
		HeartbeatAt:   baseNow,
	}
	if err := repo.ReserveReplay(ctx, t3, 1, 2, baseNow, baseNow-staleWindow); !errors.Is(err, model.ErrReplayBusy) {
		t.Fatalf("global quota must reject third tenant, got %v", err)
	}

	// Wrong tenant and missing replay ID must return ErrNotFound.
	if err := repo.RequestReplayCancel(ctx, "other-tenant", winnerID, baseNow+1000, baseNow+1000-staleWindow); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("cross-tenant cancel must return ErrNotFound, got %v", err)
	}
	if err := repo.RequestReplayCancel(ctx, "t1", "missing-replay", baseNow+1000, baseNow+1000-staleWindow); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("missing replay cancel must return ErrNotFound, got %v", err)
	}

	// Requesting cancel on an active replay preserves intent across progress updates.
	cancelAt := baseNow + 1000
	if err := repo.RequestReplayCancel(ctx, "t1", winnerID, cancelAt, cancelAt-staleWindow); err != nil {
		t.Fatalf("RequestReplayCancel active replay failed: %v", err)
	}
	// Repeat cancel while still active is idempotent and preserves CancelRequestedAt.
	if err := repo.RequestReplayCancel(ctx, "t1", winnerID, cancelAt+500, cancelAt+500-staleWindow); err != nil {
		t.Fatalf("repeat RequestReplayCancel failed: %v", err)
	}
	progress, err := repo.GetReplay(ctx, winnerID)
	if err != nil {
		t.Fatal(err)
	}
	progress.Status = "RUNNING"
	progress.Processed = 3
	progress.HeartbeatAt = cancelAt + 1000
	progress.CancelRequested = false // Simulate stale local copy on owner replica.
	progress.CancelRequestedAt = 0
	cancelRequested, err := repo.UpdateReplayProgress(ctx, progress)
	if err != nil || !cancelRequested {
		t.Fatalf("UpdateReplayProgress must observe and preserve cancel intent: cancelRequested=%v err=%v", cancelRequested, err)
	}
	stored, err := repo.GetReplay(ctx, winnerID)
	if err != nil || !stored.CancelRequested || stored.CancelRequestedAt != cancelAt || stored.Processed != 3 {
		t.Fatalf("cancel intent lost during progress update: %+v err=%v", stored, err)
	}

	// Finalizing the cancelled replay frees the slot and rejects subsequent cancel.
	progress.Status = "CANCELLED"
	progress.CompletedAt = cancelAt + 1500
	if cancelRequested, err := repo.UpdateReplayProgress(ctx, progress); err != nil || !cancelRequested {
		t.Fatalf("final UpdateReplayProgress failed: cancelRequested=%v err=%v", cancelRequested, err)
	}
	if err := repo.RequestReplayCancel(ctx, "t1", winnerID, cancelAt+2000, cancelAt+2000-staleWindow); !errors.Is(err, model.ErrReplayNotRunning) {
		t.Fatalf("cancelling terminal replay must return ErrReplayNotRunning, got %v", err)
	}

	// Stale active replay (owner died without heartbeat) is expired to INTERRUPTED
	// on next reservation and frees its quota slot.
	afterStale := baseNow + staleWindow + 1000
	t2Retry := model.ReplayRequest{
		ID:            "replay-t2-next",
		TenantID:      "t2",
		Start:         1,
		End:           100,
		Mode:          "DRY_RUN",
		RatePerSecond: 10,
		Status:        "PENDING",
		Owner:         "api-b",
		CreatedAt:     afterStale,
		HeartbeatAt:   afterStale,
	}
	if err := repo.ReserveReplay(ctx, t2Retry, 1, 2, afterStale, afterStale-staleWindow); err != nil {
		t.Fatalf("stale replay should have been expired to free slot: %v", err)
	}
	expiredT2, err := repo.GetReplay(ctx, t2.ID)
	if err != nil || expiredT2.Status != "INTERRUPTED" || expiredT2.CompletedAt != afterStale {
		t.Fatalf("stale replay not marked INTERRUPTED: %+v err=%v", expiredT2, err)
	}
	// A revived owner attempting to write RUNNING to an already-INTERRUPTED task is fenced.
	t2.HeartbeatAt = afterStale + 500
	if cancelRequested, err := repo.UpdateReplayProgress(ctx, t2); err != nil || !cancelRequested {
		t.Fatalf("revived owner must be signalled to stop: cancelRequested=%v err=%v", cancelRequested, err)
	}
	if stillExpired, err := repo.GetReplay(ctx, t2.ID); err != nil || stillExpired.Status != "INTERRUPTED" {
		t.Fatalf("revived owner overwrote INTERRUPTED status: %+v err=%v", stillExpired, err)
	}

	// Cancelling a stale active replay transitions it directly to CANCELLED and frees quota.
	later := afterStale + staleWindow + 1000
	if err := repo.RequestReplayCancel(ctx, "t2", t2Retry.ID, later, later-staleWindow); err != nil {
		t.Fatalf("cancel stale replay failed: %v", err)
	}
	staleCancelled, err := repo.GetReplay(ctx, t2Retry.ID)
	if err != nil || staleCancelled.Status != "CANCELLED" || staleCancelled.CompletedAt != later || !staleCancelled.CancelRequested {
		t.Fatalf("stale cancel did not finalize cleanly: %+v err=%v", staleCancelled, err)
	}

	// ExpireStaleReplay expires stale active replays without disturbing fresh ones.
	fresh := model.ReplayRequest{
		ID:            "replay-fresh",
		TenantID:      "t2",
		Start:         1,
		End:           100,
		Mode:          "DRY_RUN",
		RatePerSecond: 10,
		Status:        "RUNNING",
		Owner:         "api-a",
		CreatedAt:     later,
		HeartbeatAt:   later,
	}
	if err := repo.ReserveReplay(ctx, fresh, 1, 2, later, later-staleWindow); err != nil {
		t.Fatalf("reserve after stale cancel failed: %v", err)
	}
	if err := repo.ExpireStaleReplay(ctx, fresh.ID, later+1000, later+1000-staleWindow); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetReplay(ctx, fresh.ID); err != nil || got.Status != "RUNNING" {
		t.Fatalf("fresh replay should remain RUNNING: %+v err=%v", got, err)
	}
	evenLater := later + staleWindow + 500
	if err := repo.ExpireStaleReplay(ctx, fresh.ID, evenLater, evenLater-staleWindow); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.GetReplay(ctx, fresh.ID); err != nil || got.Status != "INTERRUPTED" || got.CompletedAt != evenLater {
		t.Fatalf("stale replay should be expired by ExpireStaleReplay: %+v err=%v", got, err)
	}
}
