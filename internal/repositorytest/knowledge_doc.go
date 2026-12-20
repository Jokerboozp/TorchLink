package repositorytest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"iot-platform/internal/model"
)

// KnowledgeTestSchema isolates tables and coordinates integration tests that
// exercise the same database-wide advisory lock from separate Go test binaries.
func KnowledgeTestSchema(t *testing.T, ctx context.Context, dsn string) (string, string) {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	// Wait outside PostgreSQL. A blocked SELECT would hold a snapshot which
	// the other test's CREATE INDEX CONCURRENTLY must wait for. Closing this
	// session releases the test lock, independent of the real index locks.
	for {
		var locked bool
		if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtext('torchlink.knowledge.integration')::bigint)").Scan(&locked); err != nil {
			t.Fatal(err)
		}
		if locked {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	schema := fmt.Sprintf("knowledge_test_%d", time.Now().UnixNano())
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err = conn.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, dropErr := conn.Exec(context.Background(), "DROP SCHEMA "+identifier+" CASCADE"); dropErr != nil {
			t.Errorf("drop knowledge test schema: %v", dropErr)
		}
	})
	// Config.ConnString returns the original DSN, without RuntimeParams edits.
	path := schema + ",public"
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, parseErr := url.Parse(dsn)
		if parseErr != nil {
			t.Fatal("invalid test PostgreSQL URL")
		}
		query := u.Query()
		query.Set("search_path", path)
		u.RawQuery = query.Encode()
		return schema, u.String()
	}
	return schema, dsn + " search_path=" + path
}

type knowledgeDocRepository interface {
	SaveKnowledgeDoc(context.Context, model.KnowledgeDoc) error
	GetKnowledgeDoc(context.Context, string, string) (model.KnowledgeDoc, error)
}

// KnowledgeDocLookupStaysInTenant checks the single-document lookup used by
// detail, delete and retry: it finds the tenant's document and never another
// tenant's document with the same ID.
func KnowledgeDocLookupStaysInTenant(t *testing.T, repo knowledgeDocRepository) {
	t.Helper()
	ctx := context.Background()
	doc := model.KnowledgeDoc{ID: "kdoc-lookup", TenantID: "kdoc-a", WorkflowID: "ops-assistant", Filename: "手册.pdf", Status: "INDEXED", ObjectBucket: "b", ObjectKey: "k", Metadata: map[string]any{"chunks": float64(3)}, CreatedAt: 1000}
	if err := repo.SaveKnowledgeDoc(ctx, doc); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetKnowledgeDoc(ctx, "kdoc-a", doc.ID)
	if err != nil || got.ID != doc.ID || got.Filename != doc.Filename || got.Status != "INDEXED" {
		t.Fatalf("lookup = %+v err=%v", got, err)
	}
	if _, err = repo.GetKnowledgeDoc(ctx, "kdoc-b", doc.ID); !errors.Is(err, model.ErrNotFound) {
		t.Fatalf("another tenant must not see the document: %v", err)
	}
}
