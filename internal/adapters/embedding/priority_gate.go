package embedding

import (
	"context"
	"sync"
)

// priorityGate isolates online retrieval queries (EmbedQuery) from background
// document indexing batches (EmbedDocument) on CPU-bound local embedding
// services. Online queries get immediate priority while background indexing
// yields whenever a query is waiting and is capped at 1 concurrent batch.
type priorityGate struct {
	mu             sync.Mutex
	cond           *sync.Cond
	maxTotal       int
	activeQueries  int
	activeDocs     int
	waitingQueries int
}

func newPriorityGate(maxTotal int) *priorityGate {
	if maxTotal < 2 {
		maxTotal = 2
	}
	g := &priorityGate{maxTotal: maxTotal}
	g.cond = sync.NewCond(&g.mu)
	return g
}

func (g *priorityGate) acquire(ctx context.Context, isQuery bool) (func(), error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	g.mu.Lock()
	if isQuery {
		g.waitingQueries++
	}
	stopWatch := context.AfterFunc(ctx, func() {
		g.mu.Lock()
		g.cond.Broadcast()
		g.mu.Unlock()
	})
	defer stopWatch()

	for {
		if ctx.Err() != nil {
			if isQuery {
				g.waitingQueries--
			}
			g.cond.Broadcast()
			g.mu.Unlock()
			return nil, ctx.Err()
		}
		if isQuery {
			if g.activeQueries+g.activeDocs < g.maxTotal {
				g.waitingQueries--
				g.activeQueries++
				g.mu.Unlock()
				return func() {
					g.mu.Lock()
					g.activeQueries--
					g.cond.Broadcast()
					g.mu.Unlock()
				}, nil
			}
		} else {
			// Background indexing yields whenever an online query is waiting
			// and allows at most 1 document batch in flight at a time so at
			// least 1 parallel slot remains immediately free for queries.
			if g.waitingQueries == 0 && g.activeDocs < 1 && g.activeQueries+g.activeDocs < g.maxTotal {
				g.activeDocs++
				g.mu.Unlock()
				return func() {
					g.mu.Lock()
					g.activeDocs--
					g.cond.Broadcast()
					g.mu.Unlock()
				}, nil
			}
		}
		g.cond.Wait()
	}
}
