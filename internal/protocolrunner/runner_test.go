package protocolrunner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startRunner(t *testing.T) *Client {
	t.Helper()
	// Unix socket paths are limited to about 100 bytes.
	dir, err := os.MkdirTemp("/tmp", "runner-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "runner.sock")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server := &Server{Dir: filepath.Join(dir, "work")}
	go func() { _ = server.Serve(ctx, socket) }()
	client := NewClient(socket)
	for i := 0; i < 50; i++ {
		if client.Health(ctx) == nil {
			return client
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("runner did not start")
	return nil
}

func TestRunnerExecutesPrecompiledWorker(t *testing.T) {
	client := startRunner(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "worker")
	build := exec.Command("go", "build", "-o", path, "../../examples/protocols/smoke-mqtt")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture %v %s", err, out)
	}
	worker, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(worker)
	if _, err = client.Invoke(ctx, func() ([]byte, error) { return worker, nil }, hex.EncodeToString(digest[:]), "", time.Second, []byte(`{"operation":"decode","raw":{"deviceId":"d","payloadFormat":"json","payload":{"smoke_ppm":12}}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Invoke(ctx, func() ([]byte, error) { return worker[:10], nil }, hex.EncodeToString(digest[:]), "", time.Second, []byte(`{"operation":"decode","raw":{"deviceId":"d","payloadFormat":"json","payload":{"smoke_ppm":12}}}`)); err != nil {
		t.Fatalf("cached worker must be reused without a new upload: %v", err)
	}
	if _, err = client.Invoke(ctx, func() ([]byte, error) { return []byte("tampered"), nil }, strings.Repeat("0", 64), "", time.Second, []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("a binary not matching its hash must be refused: %v", err)
	}
}

func TestRunnerServeRemovesSocketOnShutdown(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "runner-stop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "runner.sock")
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() { serveErr <- (&Server{Dir: filepath.Join(dir, "work")}).Serve(ctx, socket) }()
	client := NewClient(socket)
	for i := 0; i < 50; i++ {
		if client.Health(ctx) == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-serveErr; err != nil {
		t.Fatalf("Serve returned error on shutdown: %v", err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("runner socket was not removed on shutdown: %v", err)
	}
}
