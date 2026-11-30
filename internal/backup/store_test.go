package backup

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalObjectStoreRoundTripAndSafety(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "store")
	store, err := newLocalObjectStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureBucket(ctx, "iot-backups"); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(t.TempDir(), "sample.bin")
	payload := []byte("fire-safety-backup-payload")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.PutFile(ctx, "iot-backups", "backup/b1/sample.bin", src, "application/octet-stream", "abc"); err != nil {
		t.Fatal(err)
	}
	info, err := store.StatObject(ctx, "iot-backups", "backup/b1/sample.bin")
	if err != nil || info.Size != int64(len(payload)) {
		t.Fatalf("stat=%+v err=%v", info, err)
	}
	obj, err := store.GetObject(ctx, "iot-backups", "backup/b1/sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	gotInfo, err := obj.Stat()
	if err != nil || gotInfo.Size != int64(len(payload)) {
		obj.Close()
		t.Fatalf("obj.Stat=%+v err=%v", gotInfo, err)
	}
	got, err := io.ReadAll(obj)
	_ = obj.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("got=%q err=%v", got, err)
	}

	// Reject path traversal keys and buckets.
	for _, badKey := range []string{"../escape", "../../etc/passwd", "", "."} {
		if err := store.PutFile(ctx, "iot-backups", badKey, src, "", ""); err == nil {
			t.Fatalf("accepted unsafe key %q", badKey)
		}
		if _, err := store.GetObject(ctx, "iot-backups", badKey); err == nil {
			t.Fatalf("read unsafe key %q", badKey)
		}
	}

	// Put another backup and ensure DeletePrefix only removes b1.
	if err := store.PutFile(ctx, "iot-backups", "backup/b2/sample.bin", src, "application/octet-stream", "abc"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeletePrefix(ctx, "iot-backups", "backup/b1/"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StatObject(ctx, "iot-backups", "backup/b1/sample.bin"); err == nil {
		t.Fatal("b1 artifact remained after DeletePrefix")
	}
	if _, err := os.Stat(filepath.Join(root, "iot-backups", "backup", "b1")); !os.IsNotExist(err) {
		t.Fatalf("expected empty b1 directory to be pruned, stat err=%v", err)
	}
	if _, err := store.StatObject(ctx, "iot-backups", "backup/b2/sample.bin"); err != nil {
		t.Fatalf("b2 artifact unexpectedly deleted: %v", err)
	}

	// Read-only store reads existing files without mutating or creating directories.
	ro, err := newReadOnlyLocalObjectStore(root)
	if err != nil {
		t.Fatal(err)
	}
	roObj, err := ro.GetObject(ctx, "iot-backups", "backup/b2/sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	_ = roObj.Close()
	if err := ro.PutFile(ctx, "iot-backups", "backup/b3/sample.bin", src, "", ""); err == nil {
		t.Fatal("read-only store accepted write")
	}
}
