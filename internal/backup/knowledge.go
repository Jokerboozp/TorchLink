package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var (
	knowledgeTablesV2 = []string{"ai_knowledge_doc", "ai_workflow_knowledge_binding", "ai_knowledge_index_version", "ai_knowledge_chunk"}
	knowledgeTablesV3 = []string{
		"ai_knowledge_doc", "ai_workflow_knowledge_binding", "ai_knowledge_index_version", "ai_knowledge_chunk",
		"ai_workflow_manifest", "ai_conversation", "ai_conversation_message",
	}
)
var backupIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type knowledgeColumn struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	NotNull bool   `json:"notNull"`
}
type knowledgeTable struct {
	Name       string            `json:"name"`
	Columns    []knowledgeColumn `json:"columns"`
	PrimaryKey []string          `json:"primaryKey"`
}
type knowledgeSchema struct {
	Tables []knowledgeTable `json:"tables"`
}
type knowledgeRow struct {
	Table string          `json:"table"`
	Row   json.RawMessage `json:"row"`
}
type knowledgeObject struct {
	Bucket      string `json:"bucket"`
	Key         string `json:"key"`
	Entry       string `json:"entry"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType,omitempty"`
}

// Only types used by knowledge tables can be replayed. No SQL, default
// expressions or executable hooks from a backup are evaluated on restore.
var knowledgeSQLTypes = map[string]string{
	"text": "text", "_text": "text[]", "int4": "integer", "int8": "bigint",
	"jsonb": "jsonb", "timestamptz": "timestamptz", "bool": "boolean", "vector": "public.vector",
}

func (s *Service) exportKnowledgeAndAgents(ctx context.Context, dir string, manifest *Manifest) ([]string, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	schema := knowledgeSchema{}
	counts := map[string]int64{}
	dataPath := filepath.Join(dir, "knowledge-postgres.jsonl.gz")
	err = writeGzip(dataPath, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		for _, table := range knowledgeTablesV3 {
			t := knowledgeTable{Name: table}
			rows, e := tx.Query(ctx, `SELECT a.attname,t.typname,a.attnotnull FROM pg_attribute a JOIN pg_type t ON t.oid=a.atttypid WHERE a.attrelid=to_regclass($1) AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`, table)
			if e != nil {
				return e
			}
			for rows.Next() {
				var c knowledgeColumn
				if e = rows.Scan(&c.Name, &c.Type, &c.NotNull); e != nil {
					rows.Close()
					return e
				}
				if !backupIdentifier.MatchString(c.Name) || knowledgeSQLTypes[c.Type] == "" {
					rows.Close()
					return fmt.Errorf("unsupported knowledge column in %s", table)
				}
				t.Columns = append(t.Columns, c)
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return e
			}
			if len(t.Columns) == 0 {
				return fmt.Errorf("knowledge table %s is missing", table)
			}
			e = tx.QueryRow(ctx, `SELECT array_agg(a.attname ORDER BY k.ordinality) FROM pg_constraint c CROSS JOIN LATERAL unnest(c.conkey) WITH ORDINALITY k(attnum,ordinality) JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum=k.attnum WHERE c.conrelid=to_regclass($1) AND c.contype='p'`, table).Scan(&t.PrimaryKey)
			if e != nil {
				return e
			}
			schema.Tables = append(schema.Tables, t)
			rows, e = tx.Query(ctx, "SELECT to_jsonb(t) FROM "+pgx.Identifier{table}.Sanitize()+" t")
			if e != nil {
				return e
			}
			counts[table] = 0
			for rows.Next() {
				var body []byte
				if e = rows.Scan(&body); e != nil {
					rows.Close()
					return e
				}
				if e = enc.Encode(knowledgeRow{Table: table, Row: body}); e != nil {
					rows.Close()
					return e
				}
				counts[table]++
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("knowledge database: %w", err)
	}
	schemaPath := filepath.Join(dir, "knowledge-schema.json")
	if err = writeJSON(schemaPath, schema); err != nil {
		return nil, err
	}
	refs := []knowledgeObject{}
	rows, err := tx.Query(ctx, `SELECT DISTINCT object_bucket,object_key FROM ai_knowledge_doc ORDER BY object_bucket,object_key`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ref knowledgeObject
		if err = rows.Scan(&ref.Bucket, &ref.Key); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, ref)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	objectPath := filepath.Join(dir, "knowledge-objects.tar.gz")
	var objectBytes int64
	err = writeGzip(objectPath, func(w io.Writer) error {
		tw := tar.NewWriter(w)
		for i := range refs {
			if err = ctx.Err(); err != nil {
				return err
			}
			sourceStore := s.knowledgeStore
			if sourceStore == nil {
				sourceStore = s.store
			}
			if sourceStore == nil {
				return errors.New("knowledge object source is not configured")
			}
			ref := &refs[i]
			ref.Entry = fmt.Sprintf("objects/%012d", i)
			obj, e := sourceStore.GetObject(ctx, ref.Bucket, ref.Key)
			if e != nil {
				return e
			}
			info, e := obj.Stat()
			if e != nil {
				obj.Close()
				return e
			}
			ref.Size = info.Size
			ref.ContentType = info.ContentType
			if e = tw.WriteHeader(&tar.Header{Name: ref.Entry, Mode: 0600, Size: ref.Size, Typeflag: tar.TypeReg}); e != nil {
				obj.Close()
				return e
			}
			h := sha256.New()
			n, e := io.Copy(io.MultiWriter(tw, h), obj)
			obj.Close()
			if e != nil {
				return e
			}
			if n != ref.Size {
				return errors.New("knowledge original changed during backup")
			}
			ref.SHA256 = hex.EncodeToString(h.Sum(nil))
			objectBytes += n
		}
		index, e := json.Marshal(refs)
		if e != nil {
			return e
		}
		if e = tw.WriteHeader(&tar.Header{Name: "index.json", Mode: 0600, Size: int64(len(index)), Typeflag: tar.TypeReg}); e != nil {
			return e
		}
		if _, e = tw.Write(index); e != nil {
			return e
		}
		return tw.Close()
	})
	if err != nil {
		return nil, fmt.Errorf("knowledge originals: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	manifest.Components["knowledge"] = map[string]any{"status": "included", "tables": counts}
	manifest.Components["knowledgeObjects"] = map[string]any{"status": "included", "objects": len(refs), "bytes": objectBytes}
	manifest.Components["aiState"] = map[string]any{"status": "included", "storage": "postgresql", "tables": []string{"ai_workflow_manifest", "ai_conversation", "ai_conversation_message"}}
	return []string{schemaPath, dataPath, objectPath}, nil
}

func writeGzip(path string, write func(io.Writer) error) (err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	err = write(gz)
	if e := gz.Close(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}
