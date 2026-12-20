package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"iot-platform/internal/config"
)

// Uses real PostgreSQL and both object stores, but only writes fixtures in a
// unique source schema and the independently configured restore database.
func TestFullKnowledgeAndAgentRestoreIntegration(t *testing.T) {
	envFile := os.Getenv("IOT_BACKUP_FULL_RESTORE_TEST_ENV")
	if envFile != "" {
		if err := config.LoadEnvFile(envFile); err != nil {
			t.Fatal("cannot load private integration configuration")
		}
	}
	if os.Getenv("IOT_BACKUP_FULL_RESTORE_TEST") != "1" && envFile == "" {
		t.Skip("set IOT_BACKUP_FULL_RESTORE_TEST_ENV for the isolated full restore drill")
	}
	source := os.Getenv("IOT_TEST_POSTGRES_DSN")
	if source == "" {
		t.Fatal("IOT_TEST_POSTGRES_DSN must identify the independent fixture database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, source)
	if err != nil {
		t.Fatal("fixture database configuration invalid")
	}
	t.Cleanup(pool.Close)
	schema := "backup_fixture_" + time.Now().UTC().Format("20060102150405")
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal("cannot create isolated fixture schema")
	}
	t.Cleanup(func() { pool.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE") })
	for _, table := range append(append([]string{}, knowledgeTablesV3...), "raw_message_log", "standard_message", "backup_task") {
		if _, err = pool.Exec(ctx, "CREATE TABLE "+pgx.Identifier{schema, table}.Sanitize()+" (LIKE "+pgx.Identifier{"public", table}.Sanitize()+" INCLUDING ALL)"); err != nil {
			t.Fatalf("cannot create fixture table %s: %v", table, err)
		}
	}
	if _, err = pool.Exec(ctx, "CREATE TABLE "+pgx.Identifier{schema, "external_data_entry"}.Sanitize()+externalDataTableDefinition); err != nil {
		t.Fatal("cannot create external data fixture", err)
	}
	connConfig, err := pgx.ParseConfig(source)
	if err != nil {
		t.Fatal("invalid source configuration")
	}
	connConfig.RuntimeParams["search_path"] = schema + ",public"
	fixture, err := pgx.ConnectConfig(ctx, connConfig)
	if err != nil {
		t.Fatal("fixture connection failed")
	}
	defer fixture.Close(context.Background())
	if _, err = fixture.Exec(ctx, `INSERT INTO external_data_entry(tenant_id,kind,id,revision,created_at,updated_at,body) VALUES('fixture-tenant','source','video-platform',1,1,1,'{"name":"视频平台"}')`); err != nil {
		t.Fatal("cannot populate external data fixture", err)
	}
	const original = "消防控制器离线时检查网络与供电。"
	objectBucket := "iot-backup-fixture-" + time.Now().UTC().Format("20060102150405")
	store, err := minio.New(os.Getenv("IOT_MINIO_ENDPOINT"), &minio.Options{Creds: credentials.NewStaticV4(os.Getenv("IOT_MINIO_ACCESS_KEY"), os.Getenv("IOT_MINIO_SECRET_KEY"), ""), Secure: os.Getenv("IOT_MINIO_USE_TLS") == "true"})
	if err != nil {
		t.Fatal("source object store configuration invalid")
	}
	if err = store.MakeBucket(ctx, objectBucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatal("fixture original bucket creation failed")
	}
	t.Cleanup(func() {
		store.RemoveObject(context.Background(), objectBucket, "manual.txt", minio.RemoveObjectOptions{})
		store.RemoveBucket(context.Background(), objectBucket)
	})
	if _, err = store.PutObject(ctx, objectBucket, "manual.txt", strings.NewReader(original), int64(len(original)), minio.PutObjectOptions{ContentType: "text/plain"}); err != nil {
		t.Fatal("fixture original upload failed")
	}
	for _, query := range []string{
		`INSERT INTO ai_knowledge_doc(id,tenant_id,workflow_id,object_bucket,object_key,filename,status) VALUES('document','fixture-tenant','fire-operator',$1,'manual.txt','manual.txt','READY')`,
		`INSERT INTO ai_workflow_knowledge_binding(tenant_id,workflow_id,body) VALUES('fixture-tenant','fire-operator','{"workflowId":"fire-operator","documentIds":["document"]}')`,
		`INSERT INTO ai_knowledge_index_version(id,signature,provider,model,dimensions,preprocessing,status) VALUES('version','fixture-signature','fixture','fixture-embedding',3,'fixture-v1','active')`,
		`INSERT INTO ai_knowledge_chunk(version_id,tenant_id,workflow_id,document_id,chunk_id,chunk_index,start_char,end_char,character_count,content,dimensions,embedding) VALUES('version','fixture-tenant','fire-operator','document','chunk',0,0,2,2,'测试',3,'[1,0,0]')`,
		`INSERT INTO ai_workflow_manifest(id,manifest) VALUES('fire-operator','{"name":"消防值守"}')`,
		`INSERT INTO ai_conversation(tenant_id,actor,id,workflow_id,title,message_count,created_at,updated_at) VALUES('fixture-tenant','operator','conversation','fire-operator','值班记录',1,1,1)`,
		`INSERT INTO ai_conversation_message(tenant_id,actor,conversation_id,seq,role,text,created_at) VALUES('fixture-tenant','operator','conversation',1,'user','检查控制器',1)`,
	} {
		args := []any{}
		if strings.Contains(query, "$1") {
			args = append(args, objectBucket)
		}
		if _, err = fixture.Exec(ctx, query, args...); err != nil {
			t.Fatal("cannot populate knowledge fixture", err)
		}
	}
	day := time.Now().AddDate(0, 0, -1)
	var rawBody = []byte(`{"messageId":"backup-fixture-raw"}`)
	if _, err = fixture.Exec(ctx, `INSERT INTO raw_message_log(tenant_id,message_id,product_id,device_id,payload_hash,payload_size,received_at,stored_at,body) VALUES('fixture-tenant','raw','product','device','hash',1,$2,$2,$1)`, rawBody, day.UnixMilli()); err != nil {
		t.Fatal("cannot populate raw fixture", err)
	}
	if _, err = fixture.Exec(ctx, `INSERT INTO standard_message(tenant_id,message_id,raw_message_id,product_id,device_id,message_type,ts,body) VALUES('fixture-tenant','parsed','raw','product','device','PROPERTY_REPORT',$1,'{"messageId":"backup-fixture-parsed"}')`, day.UnixMilli()); err != nil {
		t.Fatal("cannot populate parsed fixture", err)
	}
	// Real PostgreSQL and fixture HTTP exports exercise both message storage
	// paths without reading live ClickHouse device data.
	ch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Query().Get("query"), "iot_raw_message") {
			json.NewEncoder(w).Encode(map[string]string{"body": `{"messageId":"backup-fixture-ch-raw"}`})
		} else {
			json.NewEncoder(w).Encode(map[string]string{"message_id": "backup-fixture-ch-parsed"})
		}
	}))
	defer ch.Close()
	backupPoolConfig, err := pgxpool.ParseConfig(source)
	if err != nil {
		t.Fatal("backup fixture configuration invalid")
	}
	backupPoolConfig.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	backupPool, err := pgxpool.NewWithConfig(ctx, backupPoolConfig)
	if err != nil {
		t.Fatal("backup fixture connection failed")
	}
	defer backupPool.Close()
	cfg := Config{PostgresDSN: source, BackupDir: t.TempDir(), BackupBucket: objectBucket, MinIOEndpoint: os.Getenv("IOT_MINIO_ENDPOINT"), MinIOAccessKey: os.Getenv("IOT_MINIO_ACCESS_KEY"), MinIOSecretKey: os.Getenv("IOT_MINIO_SECRET_KEY"), MinIOUseTLS: os.Getenv("IOT_MINIO_USE_TLS") == "true", ClickHouseURL: ch.URL, BackupTimezone: "Asia/Shanghai", RestoreTargetDSN: os.Getenv("IOT_BACKUP_RESTORE_TARGET_DSN"), RestoreMinIOEndpoint: os.Getenv("IOT_BACKUP_RESTORE_MINIO_ENDPOINT"), RestoreMinIOAccessKey: os.Getenv("IOT_BACKUP_RESTORE_MINIO_ACCESS_KEY"), RestoreMinIOSecretKey: os.Getenv("IOT_BACKUP_RESTORE_MINIO_SECRET_KEY"), RestoreMinIOUseTLS: os.Getenv("IOT_BACKUP_RESTORE_MINIO_USE_TLS") == "true"}
	s := &Service{cfg: cfg, pool: backupPool, store: &minioObjectStore{client: store}, knowledgeStore: &minioObjectStore{client: store}}
	manifest, err := s.Run(ctx, "FULL")
	if err != nil {
		t.Fatal("FULL fixture backup failed", err)
	}
	t.Cleanup(func() {
		for _, a := range manifest.Artifacts {
			store.RemoveObject(context.Background(), objectBucket, a.ObjectKey, minio.RemoveObjectOptions{})
		}
	})
	if manifest.FormatVersion != 3 || len(manifest.Artifacts) != 7 || manifestRecords(manifest.Components["externalData"]) != 1 {
		t.Fatal("FULL composition incomplete")
	}
	if _, err = s.Verify(ctx, manifest.ID); err != nil {
		t.Fatal("fixture artifact verification failed", err)
	}
	daily, err := s.RunDaily(ctx, day)
	if err != nil {
		t.Fatal("daily fixture backup failed", err)
	}
	t.Cleanup(func() {
		for _, a := range daily.Artifacts {
			store.RemoveObject(context.Background(), objectBucket, a.ObjectKey, minio.RemoveObjectOptions{})
		}
	})
	if daily.Type != "DEVICE_DAILY" || len(daily.Artifacts) != 3 || daily.Components["knowledge"] != nil {
		t.Fatal("daily scope must contain raw and parsed messages only")
	}
	if _, err = s.Verify(ctx, daily.ID); err != nil {
		t.Fatal("daily artifact verification failed", err)
	}
	dailyRestore, err := s.Restore(ctx, daily.ID)
	if err != nil || dailyRestore.Status != "COMPLETED" {
		t.Fatal("daily message restore failed", err)
	}
	for _, kind := range []string{"rawMessages", "parsedMessages"} {
		if summary := dailyRestore.Kinds[kind]; summary.Restored != 2 || !summary.Matches {
			t.Fatal("daily PostgreSQL/ClickHouse fixture restore incomplete", kind)
		}
	}
	result, err := s.Restore(ctx, manifest.ID)
	if err != nil {
		t.Fatal("isolated full restore failed", err)
	}
	if result.Status != "COMPLETED" {
		t.Fatal("full restore not completed")
	}
	target, err := pgx.Connect(ctx, cfg.RestoreTargetDSN)
	if err != nil {
		t.Fatal("cannot verify restore target")
	}
	defer target.Close(context.Background())
	externalRestored := result.Components["externalData"].(map[string]any)["schema"].(string)
	var externalName string
	if err = target.QueryRow(ctx, "SELECT body->>'name' FROM "+pgx.Identifier{externalRestored, "external_data_entry"}.Sanitize()+" WHERE tenant_id='fixture-tenant' AND kind='source' AND id='video-platform'").Scan(&externalName); err != nil || externalName != "视频平台" {
		t.Fatal("restored external data configuration mismatch", err)
	}
	restored := result.Components["knowledge"].(map[string]any)["schema"].(string)
	for _, table := range knowledgeTablesV3 {
		var count int
		if err = target.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{restored, table}.Sanitize()).Scan(&count); err != nil || count != 1 {
			t.Fatalf("restored table %s count=%d err=%v", table, count, err)
		}
	}
	var content string
	if err = target.QueryRow(ctx, "SELECT content FROM "+pgx.Identifier{restored, "ai_knowledge_chunk"}.Sanitize()+" WHERE version_id='version' ORDER BY embedding::public.vector(3) OPERATOR(public.<=>) '[1,0,0]'::public.vector(3) LIMIT 1").Scan(&content); err != nil || content != "测试" {
		t.Fatal("restored vector query failed", err)
	}
	var bucket, key string
	if err = target.QueryRow(ctx, "SELECT object_bucket,object_key FROM "+pgx.Identifier{restored, "ai_knowledge_doc"}.Sanitize()+" WHERE id='document'").Scan(&bucket, &key); err != nil {
		t.Fatal("restored document reference unavailable")
	}
	dr, err := minio.New(cfg.RestoreMinIOEndpoint, &minio.Options{Creds: credentials.NewStaticV4(cfg.RestoreMinIOAccessKey, cfg.RestoreMinIOSecretKey, ""), Secure: cfg.RestoreMinIOUseTLS})
	if err != nil {
		t.Fatal("DR connection invalid")
	}
	object, err := dr.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		t.Fatal("restored original unavailable")
	}
	body, err := io.ReadAll(object)
	object.Close()
	if err != nil || !bytes.Equal(body, []byte(original)) {
		t.Fatal("restored original content mismatch")
	}
	var agent, message string
	query := "SELECT w.manifest->>'name', m.text FROM " + pgx.Identifier{restored, "ai_conversation"}.Sanitize() + " c " +
		"JOIN " + pgx.Identifier{restored, "ai_workflow_manifest"}.Sanitize() + " w ON w.id=c.workflow_id " +
		"JOIN " + pgx.Identifier{restored, "ai_conversation_message"}.Sanitize() + " m ON (m.tenant_id,m.actor,m.conversation_id)=(c.tenant_id,c.actor,c.id) " +
		"WHERE c.tenant_id='fixture-tenant' AND c.actor='operator' AND c.id='conversation' AND m.seq=1"
	if err = target.QueryRow(ctx, query).Scan(&agent, &message); err != nil || agent != "消防值守" || message != "检查控制器" {
		t.Fatal("restored workflow and conversation mismatch", err)
	}
	var sourceCount int
	if err = fixture.QueryRow(ctx, "SELECT count(*) FROM ai_knowledge_doc").Scan(&sourceCount); err != nil || sourceCount != 1 {
		t.Fatal("source knowledge changed during restore")
	}
	t.Logf("FULL v3 and daily verified and restored: PostgreSQL/ClickHouse messages, external data, knowledge/AI tables, 1 original; restoreId=%s schema=%s", result.RestoreID, restored)
}
