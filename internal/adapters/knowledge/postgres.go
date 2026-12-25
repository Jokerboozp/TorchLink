package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"iot-platform/internal/idgen"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

var ErrKnowledgeIndexStale = errors.New("嵌入模型已变更，需要重建知识库索引")

const knowledgeVersionLock int64 = 728194604

// PostgresOptions describes the vector space, including preprocessing. Keys
// are intentionally excluded: rotating credentials must not invalidate vectors.
type PostgresOptions struct {
	Provider       string
	Dimensions     int
	Preprocessing  string
	ExpectedConfig *ports.EmbeddingConfig
	// Optional secret crypto hooks so __embedding_active__ keeps API keys
	// encrypted even on environment-only first deployments.
	EncryptSecret func(string) (string, error)
	DecryptSecret func(string) (string, error)
	// Reranker, when set, reorders the best candidates; on failure or timeout
	// the hybrid order is kept.
	Reranker ports.Reranker
}

// Postgres shares the platform repository pool. It owns neither the pool nor
// document originals. Rebuilds write a separate version and only activate it
// after all documents have been written successfully.
type Postgres struct {
	pool                  *pgxpool.Pool
	embedder              ports.Embedder
	options               PostgresOptions
	signature             string
	mu                    sync.Mutex
	pending               string
	readID                string
	activeConfigPersisted bool
	extMu                 sync.Mutex
	bigmChecked           bool
	hasBigm               bool
}

var (
	_ ports.KnowledgeBase            = (*Postgres)(nil)
	_ ports.FilteredKnowledgeBase    = (*Postgres)(nil)
	_ ports.BatchKnowledgeBase       = (*Postgres)(nil)
	_ ports.InspectableKnowledgeBase = (*Postgres)(nil)
	_ ports.RebuildableKnowledgeBase = (*Postgres)(nil)
	_ ports.KnowledgeDocumentDeleter = (*Postgres)(nil)
)

func NewPostgres(pool *pgxpool.Pool, embedder ports.Embedder, options PostgresOptions) *Postgres {
	if options.ExpectedConfig != nil {
		cfg := *options.ExpectedConfig
		options.ExpectedConfig = &cfg
	}
	if options.Dimensions <= 0 {
		options.Dimensions = 1024
	}
	if options.Preprocessing == "" {
		options.Preprocessing = "eino-semantic/chunk500-overlap80/v2"
	}
	modelName := ""
	if embedder != nil {
		modelName = embedder.Model()
		if identified, ok := embedder.(interface{ Signature() string }); ok {
			options.Preprocessing += "\nembedding-signature=" + identified.Signature()
		}
	}
	descriptor := strings.Join([]string{options.Provider, modelName, strconv.Itoa(options.Dimensions), options.Preprocessing}, "\x00")
	sum := sha256.Sum256([]byte(descriptor))
	return &Postgres{pool: pool, embedder: embedder, options: options, signature: hex.EncodeToString(sum[:])}
}

func (p *Postgres) EmbeddingModel() string {
	if p.embedder == nil {
		return ""
	}
	return p.embedder.Model()
}

func (p *Postgres) configured() error {
	if p.pool == nil {
		return errors.New("knowledge PostgreSQL pool is not configured")
	}
	if p.embedder == nil {
		return errors.New("knowledge embedding API is not configured")
	}
	// pgvector HNSW supports up to 2000 dimensions for single precision vectors.
	if p.options.Dimensions < 1 || p.options.Dimensions > 2000 {
		return errors.New("knowledge embedding dimensions must be between 1 and 2000")
	}
	return nil
}

func (p *Postgres) Index(ctx context.Context, tenant, product, id string, data []byte) error {
	return p.IndexKnowledge(ctx, ports.KnowledgeIndexInput{TenantID: tenant, ProductID: product, DocumentID: id, ChunkID: id, Content: data})
}

func (p *Postgres) IndexKnowledge(ctx context.Context, input ports.KnowledgeIndexInput) error {
	return p.indexBatch(ctx, []ports.KnowledgeIndexInput{input}, false)
}

func (p *Postgres) IndexKnowledgeBatch(ctx context.Context, inputs []ports.KnowledgeIndexInput) error {
	return p.indexBatch(ctx, inputs, true)
}

func (p *Postgres) indexBatch(ctx context.Context, inputs []ports.KnowledgeIndexInput, replace bool) error {
	if len(inputs) == 0 {
		return nil
	}
	if err := p.configured(); err != nil {
		return err
	}
	first := inputs[0]
	texts := make([]string, len(inputs))
	seen := make(map[string]bool, len(inputs))
	for i, input := range inputs {
		if strings.TrimSpace(input.TenantID) == "" || strings.TrimSpace(input.DocumentID) == "" || strings.TrimSpace(input.ChunkID) == "" || strings.TrimSpace(string(input.Content)) == "" {
			return errors.New("knowledge tenant, document, chunk and content are required")
		}
		if input.TenantID != first.TenantID || input.WorkflowID != first.WorkflowID || input.DocumentID != first.DocumentID {
			return errors.New("knowledge batch must contain exactly one scoped document")
		}
		if seen[input.ChunkID] {
			return errors.New("knowledge batch contains duplicate chunk IDs")
		}
		seen[input.ChunkID] = true
		texts[i] = string(input.Content)
	}
	vectors, err := p.embedder.Embed(ctx, texts, ports.EmbedDocument)
	if err != nil {
		return fmt.Errorf("knowledge embedding: %w", err)
	}
	if err = validateVectors(vectors, len(inputs), p.options.Dimensions); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, knowledgeVersionLock); err != nil {
		return err
	}
	// Lock the original metadata row as well as the index version. Deleting a
	// document cascades all versions, and an already deleted document cannot be
	// resurrected by a background embedding request that finishes late.
	var documentPresent bool
	err = tx.QueryRow(ctx, `SELECT true FROM ai_knowledge_doc WHERE tenant_id=$1 AND workflow_id=$2 AND id=$3 AND status<>'DELETING' FOR KEY SHARE`, first.TenantID, first.WorkflowID, first.DocumentID).Scan(&documentPresent)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.ErrNotFound
	}
	if err != nil {
		return err
	}
	versionID, err := p.writeVersion(ctx, tx)
	if err != nil {
		return err
	}
	if replace {
		if _, err = tx.Exec(ctx, `DELETE FROM ai_knowledge_chunk WHERE version_id=$1 AND tenant_id=$2 AND workflow_id=$3 AND document_id=$4`, versionID, first.TenantID, first.WorkflowID, first.DocumentID); err != nil {
			return err
		}
	}
	batch := &pgx.Batch{}
	const upsertChunkSQL = `INSERT INTO ai_knowledge_chunk(version_id,tenant_id,workflow_id,document_id,chunk_id,product_id,category,tags,chunk_index,start_char,end_char,character_count,overlap_chars,content,dimensions,embedding)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16::public.vector)
			ON CONFLICT(version_id,tenant_id,workflow_id,document_id,chunk_id) DO UPDATE SET product_id=excluded.product_id,category=excluded.category,tags=excluded.tags,chunk_index=excluded.chunk_index,start_char=excluded.start_char,end_char=excluded.end_char,character_count=excluded.character_count,overlap_chars=excluded.overlap_chars,content=excluded.content,dimensions=excluded.dimensions,embedding=excluded.embedding`
	for i, input := range inputs {
		count := len([]rune(texts[i]))
		if input.CharacterCount > 0 && input.CharacterCount != count {
			return errors.New("knowledge chunk character count does not match its content")
		}
		start, end := input.StartChar, input.EndChar
		if end == 0 && start == 0 {
			end = count
		}
		if start < 0 || end-start != count || input.OverlapChars < 0 || input.OverlapChars > count {
			return errors.New("knowledge chunk has invalid character positions")
		}
		batch.Queue(upsertChunkSQL,
			versionID, input.TenantID, input.WorkflowID, input.DocumentID, input.ChunkID, strings.TrimSpace(input.ProductID), strings.TrimSpace(input.Category), normalizedValues(input.Tags), max(input.ChunkIndex, 1), start, end, count, input.OverlapChars, texts[i], p.options.Dimensions, vectorLiteral(vectors[i]))
	}
	br := tx.SendBatch(ctx, batch)
	for range inputs {
		if _, err = br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("write knowledge chunk: %w", err)
		}
	}
	if err = br.Close(); err != nil {
		return fmt.Errorf("write knowledge chunk: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if p.pending == "" {
		p.readID = versionID
	}
	ports.ReportKnowledgeIndexProgress(ctx, len(inputs), len(inputs))
	return nil
}

func (p *Postgres) writeVersion(ctx context.Context, tx pgx.Tx) (string, error) {
	if p.pending != "" {
		var signature, status string
		err := tx.QueryRow(ctx, `SELECT signature,status FROM ai_knowledge_index_version WHERE id=$1 FOR UPDATE`, p.pending).Scan(&signature, &status)
		if err != nil {
			return "", err
		}
		if signature != p.signature || status != "building" {
			return "", ErrKnowledgeIndexStale
		}
		return p.pending, nil
	}
	var id, signature string
	err := tx.QueryRow(ctx, `SELECT id,signature FROM ai_knowledge_index_version WHERE status='active' FOR UPDATE`).Scan(&id, &signature)
	if errors.Is(err, pgx.ErrNoRows) {
		return p.createVersion(ctx, tx, "active")
	}
	if err != nil {
		return "", err
	}
	if signature != p.signature {
		return "", ErrKnowledgeIndexStale
	}
	return id, nil
}

func (p *Postgres) createVersion(ctx context.Context, tx pgx.Tx, status string) (string, error) {
	id := idgen.NewString()
	_, err := tx.Exec(ctx, `INSERT INTO ai_knowledge_index_version(id,signature,provider,model,dimensions,preprocessing,status,activated_at) VALUES($1,$2,$3,$4,$5,$6,$7,CASE WHEN $7='active' THEN now() END)`, id, p.signature, p.options.Provider, p.EmbeddingModel(), p.options.Dimensions, p.options.Preprocessing, status)
	if err != nil {
		return "", err
	}
	// A partial expression index keeps every model and dimension isolated.
	name := pgx.Identifier{"ai_knowledge_hnsw_" + strings.ReplaceAll(id, "-", "")}.Sanitize()
	query := fmt.Sprintf(`CREATE INDEX %s ON ai_knowledge_chunk USING hnsw ((embedding::public.vector(%d)) public.vector_cosine_ops) WHERE version_id='%s'`, name, p.options.Dimensions, id)
	if _, err = tx.Exec(ctx, query); err != nil {
		return "", fmt.Errorf("create knowledge cosine index: %w", err)
	}
	return id, nil
}

func (p *Postgres) NeedsRebuild(ctx context.Context) (bool, error) {
	if err := p.configured(); err != nil {
		return false, err
	}
	var id, signature string
	err := p.pool.QueryRow(ctx, `SELECT id,signature FROM ai_knowledge_index_version WHERE status='active'`).Scan(&id, &signature)
	if errors.Is(err, pgx.ErrNoRows) {
		var present bool
		// Pending/failed uploads belong to the durable document worker. Only
		// already indexed historical documents require an initial full rebuild.
		err = p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ai_knowledge_doc WHERE status='INDEXED' OR metadata @> '{"rebuildRequired":true}'::jsonb)`).Scan(&present)
		return present, err
	}
	if err != nil {
		return false, err
	}
	if signature != p.signature {
		return true, nil
	}
	var missing bool
	err = p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ai_knowledge_doc d WHERE d.status<>'DELETING' AND (d.status='INDEXED' OR d.metadata @> '{"rebuildRequired":true}'::jsonb) AND NOT EXISTS(SELECT 1 FROM ai_knowledge_chunk c WHERE c.version_id=$1 AND c.tenant_id=d.tenant_id AND c.workflow_id=d.workflow_id AND c.document_id=d.id))`, id).Scan(&missing)
	return missing, err
}

// RebuildDocumentIDs excludes failed or pending uploads which have never served
// readers. Existing indexed documents and failed replacement attempts remain
// required, including documents migrated from the previous index implementation.
func (p *Postgres) RebuildDocumentIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := p.pool.Query(ctx, `SELECT d.id FROM ai_knowledge_doc d WHERE d.status<>'DELETING' AND (`+rebuildDocumentCondition+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

const rebuildDocumentCondition = `d.status='INDEXED' OR d.metadata @> '{"rebuildRequired":true}'::jsonb OR EXISTS(SELECT 1 FROM ai_knowledge_chunk old_chunk JOIN ai_knowledge_index_version old_version ON old_version.id=old_chunk.version_id AND old_version.status='active' WHERE old_chunk.document_id=d.id AND old_chunk.tenant_id=d.tenant_id AND old_chunk.workflow_id=d.workflow_id)`

// ResetIndex starts a replacement version. The live version remains intact.
// Callers serialize the entire rebuild using KnowledgeReindexStore's lock.
func (p *Postgres) ResetIndex(ctx context.Context) error {
	if err := p.configured(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, knowledgeVersionLock); err != nil {
		return err
	}
	// A restarted/retried rebuild supersedes unfinished attempts. Their model
	// descriptors remain available for audit, but their partial chunks and
	// indexes have never served readers and need not accumulate on each retry.
	if _, err = tx.Exec(ctx, `UPDATE ai_knowledge_index_version SET status='failed' WHERE status='building'`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM ai_knowledge_chunk c USING ai_knowledge_index_version v WHERE c.version_id=v.id AND v.status='failed'`); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM ai_knowledge_index_version WHERE status='failed'`)
	if err != nil {
		return err
	}
	failedIDs := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if parseErr := idgen.Parse(id); parseErr != nil {
			rows.Close()
			return errors.New("knowledge index version has an invalid identifier")
		}
		failedIDs = append(failedIDs, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range failedIDs {
		indexName := pgx.Identifier{"ai_knowledge_hnsw_" + strings.ReplaceAll(id, "-", "")}.Sanitize()
		if _, err = tx.Exec(ctx, `DROP INDEX IF EXISTS `+indexName); err != nil {
			return err
		}
	}
	if err = p.cleanupRetiredVersions(ctx, tx); err != nil {
		return err
	}
	id, err := p.createVersion(ctx, tx, "building")
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	p.pending = id
	return nil
}

// cleanupRetiredVersions removes chunks, partial HNSW indexes, and version
// metadata for retired index versions so embedding model switches do not leak
// duplicate indexes or vectors indefinitely.
func (p *Postgres) cleanupRetiredVersions(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT id FROM ai_knowledge_index_version WHERE status='retired'`)
	if err != nil {
		return err
	}
	retiredIDs := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if parseErr := idgen.Parse(id); parseErr != nil {
			rows.Close()
			return errors.New("knowledge index version has an invalid identifier")
		}
		retiredIDs = append(retiredIDs, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	if len(retiredIDs) == 0 {
		return nil
	}
	if _, err = tx.Exec(ctx, `DELETE FROM ai_knowledge_chunk WHERE version_id = ANY($1::text[])`, retiredIDs); err != nil {
		return err
	}
	for _, id := range retiredIDs {
		indexName := pgx.Identifier{"ai_knowledge_hnsw_" + strings.ReplaceAll(id, "-", "")}.Sanitize()
		if _, err = tx.Exec(ctx, `DROP INDEX IF EXISTS `+indexName); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `DELETE FROM ai_knowledge_index_version WHERE id = ANY($1::text[])`, retiredIDs)
	return err
}

// ActivateIndex commits the completed version atomically and cleans up retired
// versions along with their chunks and partial HNSW indexes.
func (p *Postgres) ActivateIndex(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == "" {
		return nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, knowledgeVersionLock); err != nil {
		return err
	}
	var missing int
	if err = p.checkExpectedConfig(ctx, tx); err != nil {
		return err
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM ai_knowledge_doc d WHERE d.status<>'DELETING' AND (`+rebuildDocumentCondition+`) AND NOT EXISTS(SELECT 1 FROM ai_knowledge_chunk c WHERE c.version_id=$1 AND c.tenant_id=d.tenant_id AND c.workflow_id=d.workflow_id AND c.document_id=d.id)`, p.pending).Scan(&missing); err != nil {
		return err
	}
	if missing > 0 {
		return fmt.Errorf("knowledge replacement is incomplete: %d documents missing", missing)
	}
	if _, err = tx.Exec(ctx, `UPDATE ai_knowledge_index_version SET status='retired' WHERE status='active'`); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE ai_knowledge_index_version SET status='active',activated_at=now() WHERE id=$1 AND signature=$2 AND status='building'`, p.pending, p.signature)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrKnowledgeIndexStale
	}
	if err = p.persistActiveConfig(ctx, tx); err != nil {
		return err
	}
	if err = p.cleanupRetiredVersions(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	p.readID, p.pending = p.pending, ""
	p.activeConfigPersisted = p.options.ExpectedConfig != nil
	return nil
}

func (p *Postgres) checkExpectedConfig(ctx context.Context, tx pgx.Tx) error {
	if p.options.ExpectedConfig == nil {
		return nil
	}
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT config FROM ai_model_config WHERE id='__embedding__' AND enabled=true`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		// An environment-only first deployment has no saved desired configuration.
		return nil
	}
	if err != nil {
		return err
	}
	var cfg ports.EmbeddingConfig
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return errors.New("stored embedding configuration is invalid")
	}
	expected := *p.options.ExpectedConfig
	if strings.HasPrefix(cfg.APIKey, "enc:v1:") {
		if p.options.DecryptSecret != nil {
			plain, decErr := p.options.DecryptSecret(cfg.APIKey)
			if decErr != nil {
				return errors.New("stored embedding configuration is invalid")
			}
			cfg.APIKey = plain
		} else {
			if (cfg.APIKey != "") != (expected.APIKey != "") {
				return errors.New("embedding configuration changed during rebuild")
			}
			cfg.APIKey = ""
			expected.APIKey = ""
		}
	}
	if cfg != expected {
		return errors.New("embedding configuration changed during rebuild")
	}
	return nil
}

func (p *Postgres) persistActiveConfig(ctx context.Context, tx pgx.Tx) error {
	if p.options.ExpectedConfig == nil {
		return nil
	}
	cfg := *p.options.ExpectedConfig
	if cfg.APIKey != "" && !strings.HasPrefix(cfg.APIKey, "enc:v1:") {
		if p.options.EncryptSecret != nil {
			enc, err := p.options.EncryptSecret(cfg.APIKey)
			if err != nil {
				return err
			}
			cfg.APIKey = enc
		} else {
			// Reuse the already-encrypted API key from the desired __embedding__
			// row when present so __embedding_active__ never stores plaintext.
			var rawDesired []byte
			if err := tx.QueryRow(ctx, `SELECT config FROM ai_model_config WHERE id='__embedding__' AND enabled=true`).Scan(&rawDesired); err == nil {
				var desired ports.EmbeddingConfig
				if json.Unmarshal(rawDesired, &desired) == nil && strings.HasPrefix(desired.APIKey, "enc:v1:") {
					cfg.APIKey = desired.APIKey
				}
			}
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ai_model_config(id,tenant_id,provider,model,config,enabled,updated_at) VALUES('__embedding_active__','__global__','embedding-api',$1,$2,true,now()) ON CONFLICT(id) DO UPDATE SET model=excluded.model,config=excluded.config,enabled=true,updated_at=now()`, cfg.Model, raw)
	return err
}

// ActiveEmbeddingConfigPersisted reports successful atomic activation, rather
// than merely advertising support: credential-only changes also require a CAS.
func (p *Postgres) ActiveEmbeddingConfigPersisted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeConfigPersisted
}

// PersistActiveEmbeddingConfig handles a matching space already activated by
// another replica and same-space credential or request-setting changes.
func (p *Postgres) PersistActiveEmbeddingConfig(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.options.ExpectedConfig == nil {
		return nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, knowledgeVersionLock); err != nil {
		return err
	}
	if err = p.checkExpectedConfig(ctx, tx); err != nil {
		return err
	}
	var signature string
	err = tx.QueryRow(ctx, `SELECT signature FROM ai_knowledge_index_version WHERE status='active'`).Scan(&signature)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// Before the first indexed upload there is no vector space to mismatch.
	if err == nil && signature != p.signature {
		return ErrKnowledgeIndexStale
	}
	if err = p.persistActiveConfig(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	p.activeConfigPersisted = true
	return nil
}

func (p *Postgres) readVersion(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var id, signature string
	err := p.pool.QueryRow(ctx, `SELECT id,signature FROM ai_knowledge_index_version WHERE status='active'`).Scan(&id, &signature)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if signature == p.signature {
		p.readID = id
		return id, nil
	}
	if p.readID != "" {
		var present bool
		err = p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ai_knowledge_index_version WHERE id=$1 AND signature=$2 AND status IN ('active','retired'))`, p.readID, p.signature).Scan(&present)
		if err != nil {
			return "", err
		}
		if present {
			return p.readID, nil
		}
	}
	// A runtime can restart while the configured replacement is still rebuilding
	// or while its active configuration is being persisted. Recover the last
	// fully activated snapshot for this exact vector space; a partial build must
	// never be eligible. NeedsRebuild still reports the current mismatch.
	err = p.pool.QueryRow(ctx, `SELECT id FROM ai_knowledge_index_version WHERE signature=$1 AND status='retired' ORDER BY activated_at DESC NULLS LAST,created_at DESC LIMIT 1`, p.signature).Scan(&id)
	if err == nil {
		p.readID = id
		return id, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	return "", ErrKnowledgeIndexStale
}

func (p *Postgres) Search(ctx context.Context, tenant, question string, limit int) ([]string, error) {
	hits, err := p.SearchKnowledge(ctx, ports.KnowledgeSearchRequest{TenantID: tenant, Question: question, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(hits))
	for _, hit := range hits {
		out = append(out, hit.Content)
	}
	return out, nil
}

func (p *Postgres) SearchKnowledge(ctx context.Context, input ports.KnowledgeSearchRequest) ([]ports.KnowledgeHit, error) {
	if err := p.configured(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.TenantID) == "" {
		return nil, errors.New("knowledge tenant scope is required")
	}
	input.Question = ports.BoundKnowledgeQuery(input.Question)
	if input.Question == "" {
		return []ports.KnowledgeHit{}, nil
	}
	version, err := p.readVersion(ctx)
	if err != nil {
		return nil, err
	}
	if version == "" {
		return []ports.KnowledgeHit{}, nil
	}
	// Scope conditions are identical for the empty check, semantic and lexical
	// retrieval. An empty authorized index does not need an embedding API call.
	versionLiteral := "'" + strings.ReplaceAll(version, "'", "''") + "'"
	where := fmt.Sprintf(`version_id=%s AND tenant_id=$1 AND ($2='' OR workflow_id=$2) AND (cardinality($3::text[])=0 OR lower(product_id)=ANY($3::text[])) AND (cardinality($4::text[])=0 OR lower(category)=ANY($4::text[])) AND tags @> $5::text[] AND EXISTS(SELECT 1 FROM ai_knowledge_doc d WHERE d.id=ai_knowledge_chunk.document_id AND d.tenant_id=ai_knowledge_chunk.tenant_id AND d.workflow_id=ai_knowledge_chunk.workflow_id AND d.status<>'DELETING')`, versionLiteral)
	args := []any{input.TenantID, input.WorkflowID, normalizedValues(input.ProductIDs), normalizedValues(input.Categories), normalizedValues(input.Tags)}
	var searchable bool
	if err = p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ai_knowledge_chunk WHERE `+where+`)`, args...).Scan(&searchable); err != nil {
		return nil, err
	}
	if !searchable {
		return []ports.KnowledgeHit{}, nil
	}
	limit := min(max(input.Limit, 1), 100)
	if input.Limit <= 0 {
		limit = 5
	}
	candidateLimit := min(max(limit*5, 30), 500)
	poolLimit := rerankPool(limit)
	useBigm := p.hasPGExtension(ctx, "pg_bigm")

	// A slow or failing vector service must not stall or fail every AI run;
	// retrieval then continues on pg_bigm full-text search alone.
	embedCtx, cancel := context.WithTimeout(ctx, queryEmbeddingTimeout)
	vectors, err := p.embedder.Embed(embedCtx, []string{input.Question}, ports.EmbedQuery)
	cancel()
	if err == nil {
		err = validateVectors(vectors, 1, p.options.Dimensions)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("knowledge query embedding: %w", err)
		}
		return p.keywordSearch(ctx, input.Question, where, args, candidateLimit, poolLimit, limit, input.MinScore, useBigm)
	}

	terms := extractSearchTerms(input.Question, maxLexicalSearchTerms)
	query := buildHybridRRFQuery(where, p.options.Dimensions, useBigm, len(terms))
	args = append(args, vectorLiteral(vectors[0]), candidateLimit, input.Question, input.MinScore, poolLimit)
	for _, term := range terms {
		args = append(args, term)
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan='strict_order'`); err != nil {
		return nil, err
	}
	hits, err := queryKnowledgeHits(ctx, tx, query, args...)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return p.rerank(ctx, input.Question, hits, limit), nil
}

func (p *Postgres) hasPGExtension(ctx context.Context, name string) bool {
	if p.pool == nil {
		return false
	}
	if name == "pg_bigm" {
		p.extMu.Lock()
		checked, installed := p.bigmChecked, p.hasBigm
		p.extMu.Unlock()
		if checked {
			return installed
		}
	}
	var installed bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname=$1)`, name).Scan(&installed); err != nil {
		return false
	}
	if name == "pg_bigm" {
		p.extMu.Lock()
		p.bigmChecked = true
		p.hasBigm = installed
		p.extMu.Unlock()
	}
	return installed
}

const maxLexicalSearchTerms = 12

// extractSearchTerms splits a natural-language query into up to maxTerms
// deduplicated lexical tokens. For contiguous CJK runs of >= 4 runes without
// spaces, overlapping 2-rune and 3-rune n-grams are also emitted so Chinese
// queries achieve strong pg_bigm lexical recall.
func extractSearchTerms(question string, maxTerms int) []string {
	if maxTerms <= 0 {
		maxTerms = maxLexicalSearchTerms
	}
	rawTokens := strings.FieldsFunc(strings.TrimSpace(question), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	seen := map[string]struct{}{}
	var terms, shortTerms []string
	var cjkRuns [][]rune
	addTerm := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return
		}
		key := strings.ToLower(tok)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		terms = append(terms, tok)
	}
	for _, tok := range rawTokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		runes := []rune(tok)
		if len(runes) >= 2 {
			addTerm(tok)
		} else {
			key := strings.ToLower(tok)
			if _, dup := seen[key]; !dup {
				seen[key] = struct{}{}
				shortTerms = append(shortTerms, tok)
			}
		}
		// Extract contiguous CJK runs (and any separate non-CJK segments in
		// mixed tokens such as "E01消防水泵压力异常").
		for i := 0; i < len(runes); {
			isHan := unicode.Is(unicode.Han, runes[i])
			j := i + 1
			for j < len(runes) && unicode.Is(unicode.Han, runes[j]) == isHan {
				j++
			}
			seg := runes[i:j]
			if i > 0 || j < len(runes) {
				if len(seg) >= 2 {
					addTerm(string(seg))
				}
			}
			if isHan && len(seg) >= 4 {
				cjkRuns = append(cjkRuns, seg)
			}
			i = j
		}
	}
	// Emit CJK n-grams in balanced passes across all long CJK runs:
	// 1) stride-2 bigrams (full-query coverage),
	// 2) odd-offset overlapping bigrams (catches shifted word boundaries),
	// 3) overlapping 3-rune n-grams.
	for _, run := range cjkRuns {
		for i := 0; i+2 <= len(run) && len(terms) < maxTerms; i += 2 {
			addTerm(string(run[i : i+2]))
		}
		if len(run)%2 == 1 && len(terms) < maxTerms {
			addTerm(string(run[len(run)-2:]))
		}
	}
	for _, run := range cjkRuns {
		for i := 1; i+2 <= len(run) && len(terms) < maxTerms; i += 2 {
			addTerm(string(run[i : i+2]))
		}
	}
	for _, run := range cjkRuns {
		for i := 0; i+3 <= len(run) && len(terms) < maxTerms; i++ {
			addTerm(string(run[i : i+3]))
		}
	}
	if len(terms) == 0 {
		terms = shortTerms
	}
	if len(terms) == 0 {
		if q := strings.TrimSpace(question); q != "" {
			terms = []string{q}
		}
	}
	if len(terms) > maxTerms {
		terms = terms[:maxTerms]
	}
	return terms
}

// buildLexicalMatchSQL returns the WHERE predicate, score expression, and ORDER BY
// expression for matching any of termCount parameters starting at firstParamIdx.
func buildLexicalMatchSQL(useBigm bool, fullQuestionParamIdx, firstParamIdx, termCount int) (pred, score, order string) {
	if termCount <= 0 {
		if useBigm {
			p := fmt.Sprintf(`content LIKE '%%' || public.likequery($%d) || '%%'`, fullQuestionParamIdx)
			s := fmt.Sprintf(`public.bigm_similarity(content, $%d)::float8`, fullQuestionParamIdx)
			return p, s, s + ` DESC, chunk_index ASC`
		}
		p := fmt.Sprintf(`strpos(lower(content), lower($%d)) > 0`, fullQuestionParamIdx)
		return p, `0.5::float8`, `chunk_index ASC`
	}
	preds := make([]string, 0, termCount)
	cases := make([]string, 0, termCount)
	for i := 0; i < termCount; i++ {
		idx := firstParamIdx + i
		var cond string
		if useBigm {
			cond = fmt.Sprintf(`content LIKE '%%' || public.likequery($%d) || '%%'`, idx)
		} else {
			cond = fmt.Sprintf(`strpos(lower(content), lower($%d)) > 0`, idx)
		}
		preds = append(preds, cond)
		cases = append(cases, fmt.Sprintf(`CASE WHEN %s THEN 1.0 ELSE 0.0 END`, cond))
	}
	pred = "(" + strings.Join(preds, " OR ") + ")"
	matchRatio := fmt.Sprintf(`((%s) / %d.0)`, strings.Join(cases, " + "), termCount)
	if useBigm {
		sim := fmt.Sprintf(`public.bigm_similarity(content, $%d)::float8`, fullQuestionParamIdx)
		score = fmt.Sprintf(`least(1.0, greatest(%s, %s * 0.75))::float8`, sim, matchRatio)
		order = fmt.Sprintf(`%s DESC, %s DESC, chunk_index ASC`, score, sim)
		return pred, score, order
	}
	score = fmt.Sprintf(`%s::float8`, matchRatio)
	order = fmt.Sprintf(`%s DESC, chunk_index ASC`, score)
	return pred, score, order
}

// buildHybridRRFQuery constructs a single read-only CTE SQL query that fuses
// pgvector HNSW semantic recall and pg_bigm full-text recall via Reciprocal
// Rank Fusion (1/(60+r_sem) + 1/(60+r_lex)) directly inside PostgreSQL.
func buildHybridRRFQuery(where string, dimensions int, useBigm bool, termCount int) string {
	vectorExpr := fmt.Sprintf(`embedding::public.vector(%d) OPERATOR(public.<=>) $6::public.vector(%d)`, dimensions, dimensions)
	lexicalPred, lexicalScore, lexicalOrder := buildLexicalMatchSQL(useBigm, 8, 11, termCount)
	return fmt.Sprintf(`
WITH semantic_hits AS (
	SELECT document_id, chunk_id, workflow_id, product_id, category, tags, content,
	       chunk_index, start_char, end_char, character_count, overlap_chars,
	       greatest(0, least(1, 1 - (%s)))::float8 AS sem_score,
	       row_number() OVER (ORDER BY %s) AS rn
	FROM ai_knowledge_chunk
	WHERE %s
	ORDER BY %s
	LIMIT $7
),
lexical_hits AS (
	SELECT document_id, chunk_id, workflow_id, product_id, category, tags, content,
	       chunk_index, start_char, end_char, character_count, overlap_chars,
	       %s AS lex_score,
	       row_number() OVER (ORDER BY %s) AS rn
	FROM ai_knowledge_chunk
	WHERE %s AND %s
	ORDER BY %s
	LIMIT $7
)
SELECT
	COALESCE(s.document_id, l.document_id),
	COALESCE(s.chunk_id, l.chunk_id),
	COALESCE(s.workflow_id, l.workflow_id),
	COALESCE(s.product_id, l.product_id),
	COALESCE(s.category, l.category),
	COALESCE(s.tags, l.tags),
	COALESCE(s.content, l.content),
	COALESCE(s.chunk_index, l.chunk_index),
	COALESCE(s.start_char, l.start_char),
	COALESCE(s.end_char, l.end_char),
	COALESCE(s.character_count, l.character_count),
	COALESCE(s.overlap_chars, l.overlap_chars),
	(SELECT d.filename FROM ai_knowledge_doc d WHERE d.id=COALESCE(s.document_id, l.document_id) AND d.tenant_id=$1),
	greatest(COALESCE(s.sem_score, 0), COALESCE(l.lex_score, 0)) AS score
FROM semantic_hits s
FULL OUTER JOIN lexical_hits l
	ON s.workflow_id = l.workflow_id AND s.document_id = l.document_id AND s.chunk_id = l.chunk_id
WHERE greatest(COALESCE(s.sem_score, 0), COALESCE(l.lex_score, 0)) >= $9
ORDER BY (COALESCE(1.0 / (60.0 + s.rn), 0.0) + COALESCE(1.0 / (60.0 + l.rn), 0.0)) DESC, score DESC
LIMIT $10`,
		vectorExpr, vectorExpr, where, vectorExpr,
		lexicalScore, lexicalOrder, where, lexicalPred, lexicalOrder,
	)
}

// Reranking runs a cross-encoder on CPU; 600 runes covers a full 500-rune
// semantic chunk without truncating the tail of the passage.
const (
	rerankCandidates    = 10
	rerankMaxCandidates = 20
	rerankPassageRunes  = 600
)

func rerankPool(limit int) int { return min(max(limit, rerankCandidates), rerankMaxCandidates) }

// rerank orders hits by the cross-encoder's relevance and returns the best
// limit; without a reranker, or when it fails, the incoming order is kept.
func (p *Postgres) rerank(ctx context.Context, question string, hits []ports.KnowledgeHit, limit int) []ports.KnowledgeHit {
	if p.options.Reranker == nil || len(hits) < 2 {
		return hits[:min(limit, len(hits))]
	}
	passages := make([]string, len(hits))
	for i, hit := range hits {
		passages[i] = hit.Content
		if r := []rune(hit.Content); len(r) > rerankPassageRunes {
			passages[i] = string(r[:rerankPassageRunes])
		}
	}
	scores, err := p.options.Reranker.Rerank(ctx, question, passages)
	if err != nil || len(scores) != len(hits) {
		return hits[:min(limit, len(hits))]
	}
	ranked := append([]ports.KnowledgeHit(nil), hits...)
	for i := range ranked {
		ranked[i].Score = scores[i]
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].Score > ranked[j].Score })
	return ranked[:min(limit, len(ranked))]
}

// queryEmbeddingTimeout bounds the vector service call of one search.
const queryEmbeddingTimeout = 10 * time.Second

// keywordSearch falls back to pg_bigm full-text search (or ILIKE when pg_bigm
// is unavailable) when the embedding service is down.
func (p *Postgres) keywordSearch(ctx context.Context, question, where string, args []any, candidates, poolLimit, limit int, minScore float64, useBigm bool) ([]ports.KnowledgeHit, error) {
	fields := `document_id,chunk_id,workflow_id,product_id,category,tags,content,chunk_index,start_char,end_char,character_count,overlap_chars,(SELECT d.filename FROM ai_knowledge_doc d WHERE d.id=ai_knowledge_chunk.document_id AND d.tenant_id=ai_knowledge_chunk.tenant_id)`
	terms := extractSearchTerms(question, maxLexicalSearchTerms)
	lexicalPred, lexicalScore, lexicalOrder := buildLexicalMatchSQL(useBigm, 6, 9, len(terms))
	query := `SELECT ` + fields + `,` + lexicalScore + ` AS score FROM ai_knowledge_chunk WHERE ` + where + ` AND ` + lexicalPred + ` AND (` + lexicalScore + `) >= $7 ORDER BY ` + lexicalOrder + ` LIMIT $8`
	args = append(args, question, minScore, min(candidates, poolLimit))
	for _, term := range terms {
		args = append(args, term)
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	hits, err := queryKnowledgeHits(ctx, tx, query, args...)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	for i := range hits {
		hits[i].KeywordOnly = true
	}
	return p.rerank(ctx, question, hits, limit), nil
}

func queryKnowledgeHits(ctx context.Context, tx pgx.Tx, query string, args ...any) ([]ports.KnowledgeHit, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.KnowledgeHit{}
	for rows.Next() {
		var hit ports.KnowledgeHit
		if err = rows.Scan(&hit.DocumentID, &hit.ChunkID, &hit.WorkflowID, &hit.ProductID, &hit.Category, &hit.Tags, &hit.Content, &hit.ChunkIndex, &hit.StartChar, &hit.EndChar, &hit.CharacterCount, &hit.OverlapChars, &hit.Filename, &hit.Score); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	return out, rows.Err()
}

func (p *Postgres) ListKnowledgeChunks(ctx context.Context, tenant, documentID string) ([]model.KnowledgeChunk, error) {
	if p.pool == nil || strings.TrimSpace(tenant) == "" {
		return nil, errors.New("knowledge PostgreSQL and tenant scope are required")
	}
	version, err := p.readVersion(ctx)
	if err != nil {
		return nil, err
	}
	if version == "" {
		return []model.KnowledgeChunk{}, nil
	}
	rows, err := p.pool.Query(ctx, `SELECT document_id,chunk_id,chunk_index,start_char,end_char,character_count,overlap_chars,content FROM ai_knowledge_chunk WHERE version_id=$1 AND tenant_id=$2 AND ($3='' OR document_id=$3) AND EXISTS(SELECT 1 FROM ai_knowledge_doc d WHERE d.id=ai_knowledge_chunk.document_id AND d.tenant_id=ai_knowledge_chunk.tenant_id AND d.workflow_id=ai_knowledge_chunk.workflow_id AND d.status<>'DELETING') ORDER BY document_id,chunk_index,chunk_id`, version, tenant, documentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.KnowledgeChunk{}
	for rows.Next() {
		var chunk model.KnowledgeChunk
		if err = rows.Scan(&chunk.DocumentID, &chunk.ChunkID, &chunk.Index, &chunk.StartChar, &chunk.EndChar, &chunk.CharacterCount, &chunk.OverlapChars, &chunk.Content); err != nil {
			return nil, err
		}
		chunk.Vectorized = true
		out = append(out, chunk)
	}
	return out, rows.Err()
}

func (p *Postgres) DeleteKnowledgeDocument(ctx context.Context, tenant, documentID, workflowID string) error {
	if p.pool == nil || strings.TrimSpace(tenant) == "" || strings.TrimSpace(documentID) == "" {
		return errors.New("knowledge PostgreSQL, tenant and document are required")
	}
	_, err := p.pool.Exec(ctx, `DELETE FROM ai_knowledge_chunk WHERE tenant_id=$1 AND document_id=$2 AND ($3='' OR workflow_id=$3)`, tenant, documentID, workflowID)
	return err
}

func (p *Postgres) Health(ctx context.Context) error {
	if p.pool == nil {
		return errors.New("knowledge PostgreSQL pool is not configured")
	}
	var ready bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname='vector') AND to_regclass('ai_knowledge_chunk') IS NOT NULL`).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return errors.New("knowledge pgvector schema is not initialized")
	}
	return nil
}

func validateVectors(vectors [][]float32, count, dimensions int) error {
	if len(vectors) != count {
		return fmt.Errorf("embedding API returned %d vectors for %d inputs", len(vectors), count)
	}
	for _, vector := range vectors {
		if len(vector) != dimensions {
			return fmt.Errorf("embedding vector dimension is %d, expected %d", len(vector), dimensions)
		}
		norm := float64(0)
		for _, value := range vector {
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return errors.New("embedding API returned a non-finite vector")
			}
			norm += float64(value) * float64(value)
		}
		if norm == 0 {
			return errors.New("embedding API returned a zero vector")
		}
	}
	return nil
}

func vectorLiteral(vector []float32) string {
	parts := make([]string, len(vector))
	for i, value := range vector {
		parts[i] = strconv.FormatFloat(float64(value), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func normalizedValues(values []string) []string {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			set[value] = true
		}
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
