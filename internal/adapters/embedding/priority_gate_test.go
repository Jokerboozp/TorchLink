package embedding

import (
	"context"
	"testing"
	"time"
)

func TestPriorityGatePrioritizesOnlineQueriesOverBackgroundDocs(t *testing.T) {
	gate := newPriorityGate(2)
	ctx := context.Background()

	// Background doc batch occupies 1 slot; 1 slot stays reserved for online queries.
	releaseDoc1, err := gate.acquire(ctx, false)
	if err != nil {
		t.Fatalf("acquire doc1: %v", err)
	}

	// Online query acquires immediately without waiting for doc1.
	releaseQuery1, err := gate.acquire(ctx, true)
	if err != nil {
		t.Fatalf("acquire query1: %v", err)
	}

	// Second background doc must wait while doc1 is running.
	doc2Acquired := make(chan func(), 1)
	go func() {
		rel, err := gate.acquire(ctx, false)
		if err == nil {
			doc2Acquired <- rel
		}
	}()
	select {
	case <-doc2Acquired:
		t.Fatal("second background doc should not run concurrently with first doc")
	case <-time.After(30 * time.Millisecond):
	}

	// Release query1 and doc1; doc2 should now proceed.
	releaseQuery1()
	releaseDoc1()
	select {
	case rel := <-doc2Acquired:
		rel()
	case <-time.After(time.Second):
		t.Fatal("doc2 did not acquire after doc1 finished")
	}
}
