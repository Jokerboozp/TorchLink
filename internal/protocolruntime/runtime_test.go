package protocolruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/protocolworker"
)

func TestConnectionCountsAcrossListeners(t *testing.T) {
	r := &Listeners{}
	var got []bool
	r.SetConnectionReporter(func(_ context.Context, tenant, product, device string, connected bool, at int64) error {
		got = append(got, connected)
		return nil
	})
	p := model.DeviceAccessProfile{TenantID: "t", ProductID: "p"}
	r.reportConnection(p, "d", true)
	r.reportConnection(p, "d", true)
	r.reportConnection(p, "d", false)
	if !reflect.DeepEqual(got, []bool{true}) {
		t.Fatal(got)
	}
	r.reportConnection(p, "d", false)
	r.reportConnection(p, "d", false)
	if !reflect.DeepEqual(got, []bool{true, false}) {
		t.Fatal(got)
	}
}

func TestCoordinatorLossCancelsOldExecution(t *testing.T) {
	repo := memory.NewRepository()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := model.DeviceAccessProfile{TenantID: "tenant", ID: "profile", Enabled: true}
	if err := repo.SaveDeviceAccessProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	first := NewCoordinator(repo, "first", "http://first")
	second := NewCoordinator(repo, "second", "http://second")
	done := make(chan struct{})
	go func() { first.Run(ctx); close(done) }()
	execution, ok := first.Claim(ctx, p)
	if !ok {
		t.Fatal("first owner rejected")
	}
	if _, ok := second.Claim(ctx, p); ok {
		t.Fatal("duplicate executor")
	}
	if err := first.Validate(execution, p); err != nil {
		t.Fatal(err)
	}
	lease, err := repo.GetExecutionLease(ctx, p.TenantID, "profile/"+p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.ReleaseExecutionLease(ctx, lease); err != nil {
		t.Fatal(err)
	}
	next, ok := second.Claim(ctx, p)
	if !ok {
		t.Fatal("takeover rejected")
	}
	select {
	case <-execution.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("old execution survived lease loss")
	}
	if err := first.Validate(execution, p); err == nil {
		t.Fatal("old execution may ingest")
	}
	if err := second.Validate(next, p); err != nil {
		t.Fatal("new execution rejected", err)
	}
	p.Enabled = false
	if err := repo.SaveDeviceAccessProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := second.Validate(next, p); err == nil {
		t.Fatal("disabled profile may ingest")
	}
	cancel()
	<-done
	second.mu.Lock()
	for _, h := range second.held {
		h.timer.Stop()
		h.cancel()
	}
	second.mu.Unlock()
}

func TestCentralRuntimeDoesNotExecuteEdgeProfiles(t *testing.T) {
	ctx := context.Background()
	listeners, store, _, listener := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	listener.EdgeNodeID = "remote"
	_ = store.SaveDeviceAccessProfile(ctx, listener)
	listeners.reconcile(ctx)
	if len(listeners.hosts) != 0 {
		t.Fatal("listener kept running after reassignment")
	}
}

func TestResolveAllowedTarget(t *testing.T) {
	addr, err := ResolveAllowedTarget(context.Background(), "127.0.0.1", []string{"127.0.0.0/8"})
	if err != nil || addr != "127.0.0.1" {
		t.Fatalf("expected 127.0.0.1 allowed, got addr=%q err=%v", addr, err)
	}
	if _, err := ResolveAllowedTarget(context.Background(), "127.0.0.1", []string{"10.0.0.0/8"}); err == nil {
		t.Fatal("expected outside CIDR to be rejected")
	}
}

func listenerFixture(t *testing.T, ingest IngestFunc, configure ...func(*Listeners)) (*Listeners, *memory.Repository, net.Conn, model.DeviceAccessProfile) {
	t.Helper()
	ctx := context.Background()
	repo := memory.NewRepository()
	_ = repo.SaveProduct(ctx, model.Product{TenantID: "tenant", ID: "product", Status: "ENABLED"})
	release := model.ProtocolRelease{TenantID: "tenant", ProtocolID: "package", Version: "1", Transport: "TCP_UDP", ParserType: parser.GoProtocolParserName, Status: "PUBLISHED", Artifact: map[string]any{"runtime": protocolworker.Runtime}, Capabilities: []string{"decode", "ingress", "encode"}}
	_ = repo.CreateProtocolRelease(ctx, release)
	release.Version = "2"
	_ = repo.CreateProtocolRelease(ctx, release)
	_ = repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "tenant", ProductID: "product", ProtocolID: "package", Version: "1"})
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := socket.Addr().(*net.TCPAddr).Port
	address := socket.Addr().String()
	_ = socket.Close()
	p := model.DeviceAccessProfile{TenantID: "tenant", ID: "access", ProductID: "product", Mode: "listener", Network: "tcp", Host: "127.0.0.1", Port: port, Enabled: true, AutoRegister: true, TimeoutMs: 1000}
	_ = repo.SaveDeviceAccessProfile(ctx, p)
	r := NewListeners(repo, "", ingest, nil)
	for _, configure := range configure {
		configure(r)
	}
	r.call = func(_ context.Context, _ string, _ model.ProtocolRelease, in protocolworker.Request) (protocolworker.Response, error) {
		if in.Operation == "encode" {
			return protocolworker.Response{Reply: "22", CorrelationID: "pending"}, nil
		}
		if len(in.Data) < 4 {
			return protocolworker.Response{NeedMore: true}, nil
		}
		return protocolworker.Response{Consumed: 2, DeviceID: "device", Reply: "11"}, nil
	}
	r.reconcile(ctx)
	t.Cleanup(r.stop)
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return r, repo, conn, p
}

func TestListenerPinsPartialFrameAndStopsPendingCommand(t *testing.T) {
	raws := make(chan model.RawMessage, 8)
	r, repo, conn, p := listenerFixture(t, func(_ context.Context, raw model.RawMessage) error { raws <- raw; return nil })
	read := func(want byte) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var data [1]byte
		if _, err := io.ReadFull(conn, data[:]); err != nil || data[0] != want {
			t.Fatalf("read=%x err=%v", data, err)
		}
	}
	_, _ = conn.Write([]byte{0xaa})
	// Observe the actual partial state before changing a binding.
	deadline := time.Now().Add(2 * time.Second)
	partial := false
	for time.Now().Before(deadline) {
		r.mu.Lock()
		h := r.hosts[listenerKey("tenant", "access")]
		r.mu.Unlock()
		h.mu.Lock()
		var sessions []*listenerSession
		for _, s := range h.sessions {
			sessions = append(sessions, s)
		}
		h.mu.Unlock()
		for _, s := range sessions {
			s.mu.Lock()
			partial = s.partial
			s.mu.Unlock()
		}
		if partial {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !partial {
		t.Fatal("partial frame was not observed")
	}
	_ = repo.SaveProductProtocolBinding(context.Background(), model.ProductProtocolBinding{TenantID: "tenant", ProductID: "product", ProtocolID: "package", Version: "2"})
	r.ProtocolsChanged("tenant")
	_, _ = conn.Write([]byte{0xbb})
	read(0x11)
	if raw := <-raws; raw.ProtocolVersion != "1" {
		t.Fatalf("partial used version %s", raw.ProtocolVersion)
	}
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	read(0x11)
	if raw := <-raws; raw.ProtocolVersion != "2" {
		t.Fatalf("next frame used version %s", raw.ProtocolVersion)
	}
	if _, err := r.Command(context.Background(), "other-tenant", "access", "device", map[string]any{"type": "test"}); err == nil {
		t.Fatal("cross tenant command accepted")
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.Command(context.Background(), "tenant", "access", "device", map[string]any{"type": "test"})
		done <- err
	}()
	read(0x22)
	p.Enabled = false
	_ = repo.SaveDeviceAccessProfile(context.Background(), p)
	r.reconcile(context.Background())
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "closed") {
			t.Fatalf("pending command: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending command hung after disable")
	}
}

func TestListenerDoesNotAcknowledgeFailedArchive(t *testing.T) {
	_, _, conn, _ := listenerFixture(t, func(context.Context, model.RawMessage) error { return errors.New("archive unavailable") })
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var buf [1]byte
	if n, err := conn.Read(buf[:]); n != 0 || err == nil {
		t.Fatalf("failed ingest was acknowledged: %d %v", n, err)
	}
}

// Backpressure drops the frame without a reply but keeps the session, so the
// device's retransmission on the same connection succeeds once ingest resumes.
func TestListenerKeepsSessionThroughTransientIngestFailure(t *testing.T) {
	var paused atomic.Bool
	paused.Store(true)
	r, _, conn, _ := listenerFixture(t, func(context.Context, model.RawMessage) error {
		if paused.Load() {
			return model.ErrBackpressure
		}
		return nil
	})
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	deadline := time.Now().Add(3 * time.Second)
	for r.DroppedFrames() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if r.DroppedFrames() != 1 {
		t.Fatalf("dropped frames = %d, want 1", r.DroppedFrames())
	}
	paused.Store(false)
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var b [1]byte
	if _, err := io.ReadFull(conn, b[:]); err != nil || b[0] != 0x11 {
		t.Fatalf("retransmission on the kept session was not acknowledged: %x %v", b, err)
	}
}

func TestListenerCommandTimeoutClearsPending(t *testing.T) {
	r, _, conn, _ := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	var b [1]byte
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = io.ReadFull(conn, b[:])
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := r.Command(ctx, "tenant", "access", "device", map[string]any{"type": "test"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	if _, err = io.ReadFull(conn, b[:]); err != nil || b[0] != 0x22 {
		t.Fatal("query was not sent", err)
	}
	if _, err = conn.Read(b[:]); err == nil {
		t.Fatal("timed out connection must close to isolate late responses")
	}
	if _, err = r.Command(context.Background(), "tenant", "access", "device", map[string]any{"type": "test"}); err == nil {
		t.Fatal("reused timed out session")
	}

}

func TestListenerStatusRetainsAcceptedFrameAfterDisconnect(t *testing.T) {
	r, _, connection, p := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	status, _, last := r.Status(p.TenantID, p.ID)
	if status != "LISTENING" || last != 0 {
		t.Fatal("empty listener reported data", status, last)
	}
	connection.SetDeadline(time.Now().Add(2 * time.Second))
	connection.Write([]byte{0xaa, 0xbb})
	reply := make([]byte, 1)
	if _, err := io.ReadFull(connection, reply); err != nil {
		t.Fatal(err)
	}
	connection.Close()
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		h := r.hosts[listenerKey(p.TenantID, p.ID)]
		r.mu.Unlock()
		h.mu.Lock()
		closed := len(h.sessions) == 0
		h.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session did not close")
		}
		time.Sleep(time.Millisecond)
	}
	status, _, last = r.Status(p.TenantID, p.ID)
	if status != "LISTENING" || last <= 0 {
		t.Fatal("disconnected successful frame lost", status, last)
	}
	rejected, _, conn, q := listenerFixture(t, func(context.Context, model.RawMessage) error { return errors.New("archive unavailable") })
	conn.SetDeadline(time.Now().Add(time.Second))
	conn.Write([]byte{0xaa, 0xbb})
	conn.Read(reply)
	_, _, last = rejected.Status(q.TenantID, q.ID)
	if last != 0 {
		t.Fatal("rejected frame reported success", last)
	}
}

// Peers beyond the session limit are closed and counted instead of vanishing.
func TestListenerCountsPeersRefusedAtSessionLimit(t *testing.T) {
	r, _, first, p := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil }, func(r *Listeners) { r.SetMaxSessions(1) })
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		h := r.hosts[listenerKey(p.TenantID, p.ID)]
		r.mu.Unlock()
		h.mu.Lock()
		n := len(h.sessions)
		h.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first session not registered")
		}
		time.Sleep(time.Millisecond)
	}
	second, err := net.Dial("tcp", first.RemoteAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err = second.Read(make([]byte, 1)); err == nil {
		t.Fatal("a peer beyond the limit must be closed")
	}
	if got := r.RejectedSessions(); got != 1 {
		t.Fatalf("refused peers must be counted, got %d", got)
	}
}

func TestListenerSkipConsumesWithoutIngestOrConnect(t *testing.T) {
	var ingested atomic.Int32
	var connected atomic.Int32
	r, _, conn, _ := listenerFixture(t, func(context.Context, model.RawMessage) error {
		ingested.Add(1)
		return nil
	}, func(r *Listeners) {
		r.SetConnectionReporter(func(context.Context, string, string, string, bool, int64) error {
			connected.Add(1)
			return nil
		})
	})
	r.call = func(_ context.Context, _ string, _ model.ProtocolRelease, in protocolworker.Request) (protocolworker.Response, error) {
		raw, _ := hex.DecodeString(in.Data)
		if len(raw) >= 2 && raw[0] == 0xde && raw[1] == 0xad {
			return protocolworker.Response{Consumed: 2, Reply: "06", Skip: true}, nil
		}
		if len(raw) >= 2 && raw[0] == 0xaa && raw[1] == 0xbb {
			return protocolworker.Response{Consumed: 2, DeviceID: "device", Reply: "11"}, nil
		}
		return protocolworker.Response{NeedMore: true}, nil
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	// Send skipped bad frame first: must reply 0x06 without ingesting or connecting.
	_, _ = conn.Write([]byte{0xde, 0xad})
	var b [1]byte
	if _, err := io.ReadFull(conn, b[:]); err != nil || b[0] != 0x06 {
		t.Fatalf("expected NAK 0x06 for skipped frame, got %x err=%v", b, err)
	}
	if ingested.Load() != 0 || connected.Load() != 0 {
		t.Fatalf("skipped frame must not ingest or mark connected: ingested=%d connected=%d", ingested.Load(), connected.Load())
	}
	// Next valid frame on the same connection must still work cleanly.
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	if _, err := io.ReadFull(conn, b[:]); err != nil || b[0] != 0x11 {
		t.Fatalf("expected ACK 0x11 after skip, got %x err=%v", b, err)
	}
	if ingested.Load() != 1 || connected.Load() != 1 {
		t.Fatalf("valid frame after skip: ingested=%d connected=%d", ingested.Load(), connected.Load())
	}
}

type countingListenerRepo struct {
	*memory.Repository
	bindingReads atomic.Int32
	releaseReads atomic.Int32
	deviceReads  atomic.Int32
}

func (c *countingListenerRepo) GetProductProtocolBinding(ctx context.Context, tenant, product string) (model.ProductProtocolBinding, error) {
	c.bindingReads.Add(1)
	return c.Repository.GetProductProtocolBinding(ctx, tenant, product)
}

func (c *countingListenerRepo) GetProtocolRelease(ctx context.Context, tenant, protocol, version string) (model.ProtocolRelease, error) {
	c.releaseReads.Add(1)
	return c.Repository.GetProtocolRelease(ctx, tenant, protocol, version)
}

func (c *countingListenerRepo) GetManagedDevice(ctx context.Context, tenant, id string) (model.ManagedDevice, error) {
	c.deviceReads.Add(1)
	return c.Repository.GetManagedDevice(ctx, tenant, id)
}

func TestListenerHotPathCacheAndInvalidation(t *testing.T) {
	ctx := context.Background()
	repo := &countingListenerRepo{Repository: memory.NewRepository()}
	_ = repo.SaveProduct(ctx, model.Product{TenantID: "tenant", ID: "product", Status: "ENABLED"})
	_ = repo.SaveManagedDevice(ctx, model.ManagedDevice{TenantID: "tenant", ID: "dev1", ProductID: "product", Status: "ENABLED"})
	_ = repo.CreateProtocolRelease(ctx, model.ProtocolRelease{TenantID: "tenant", ProtocolID: "pkg", Version: "1", Transport: "TCP", ParserType: parser.GoProtocolParserName, Status: "PUBLISHED", Artifact: map[string]any{"runtime": protocolworker.Runtime}, Capabilities: []string{"decode", "ingress"}})
	_ = repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "tenant", ProductID: "product", ProtocolID: "pkg", Version: "1"})
	p := model.DeviceAccessProfile{TenantID: "tenant", ID: "access", ProductID: "product", Mode: "listener", Network: "tcp", Host: "127.0.0.1", Port: 19001, Enabled: true}
	_ = repo.SaveDeviceAccessProfile(ctx, p)

	r := NewListeners(repo, "", func(context.Context, model.RawMessage) error { return nil }, nil)
	for i := 0; i < 5; i++ {
		if _, err := r.release(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := r.device(ctx, p, "dev1", ""); err != nil {
			t.Fatal(err)
		}
	}
	if repo.bindingReads.Load() != 1 || repo.releaseReads.Load() != 1 || repo.deviceReads.Load() != 1 {
		t.Fatalf("expected 1 read each with cache, got binding=%d release=%d device=%d", repo.bindingReads.Load(), repo.releaseReads.Load(), repo.deviceReads.Load())
	}
	r.ProtocolsChanged("tenant")
	if _, err := r.release(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := r.device(ctx, p, "dev1", ""); err != nil {
		t.Fatal(err)
	}
	if repo.bindingReads.Load() != 2 || repo.releaseReads.Load() != 2 || repo.deviceReads.Load() != 2 {
		t.Fatalf("expected cache invalidation after ProtocolsChanged, got binding=%d release=%d device=%d", repo.bindingReads.Load(), repo.releaseReads.Load(), repo.deviceReads.Load())
	}
}

func TestTCPDialQueriesRegistrationAndReconnect(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	repo := memory.NewRepository()
	repo.SaveProduct(ctx, model.Product{ID: "p", TenantID: "t", Status: "ENABLED"})
	repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "d", TenantID: "t", ProductID: "p", Status: "ENABLED", AccessKey: "d"})
	release := model.ProtocolRelease{TenantID: "t", ProtocolID: "proto", Version: "1", Transport: "TCP", Status: "PUBLISHED", ParserType: parser.GoProtocolParserName, Artifact: map[string]any{"runtime": protocolworker.Runtime}, Capabilities: []string{"ingress", "decode", "encode"}}
	repo.CreateProtocolRelease(ctx, release)
	repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "t", ProductID: "p", ProtocolID: "proto", Version: "1"})
	p := model.DeviceAccessProfile{ID: "dial", TenantID: "t", ProductID: "p", DeviceID: "d", Mode: "listener", Network: "tcp", ConnectionMode: "dial", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Enabled: true, TimeoutMs: 1000, Queries: []model.ProtocolQuery{{Type: "read", IntervalSec: 1}}}
	repo.SaveDeviceAccessProfile(ctx, p)
	raws := make(chan model.RawMessage, 8)
	r := NewListeners(repo, "", func(_ context.Context, raw model.RawMessage) error { raws <- raw; return nil }, nil)
	r.call = func(_ context.Context, _ string, _ model.ProtocolRelease, q protocolworker.Request) (protocolworker.Response, error) {
		if q.Operation == "encode" {
			return protocolworker.Response{Reply: "01", CorrelationID: "read"}, nil
		}
		if q.Data != "02" {
			return protocolworker.Response{}, errors.New("unexpected response")
		}
		return protocolworker.Response{Consumed: 1, DeviceID: "d", CorrelationID: "read"}, nil
	}
	r.reconcile(ctx)
	defer r.stop()
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	for i := 0; i < 2; i++ {
		c, e := listener.Accept()
		if e != nil {
			t.Fatal(e)
		}
		c.SetDeadline(time.Now().Add(2 * time.Second))
		b := make([]byte, 1)
		if _, e = io.ReadFull(c, b); e != nil || b[0] != 1 {
			c.Close()
			t.Fatal("no scheduled query", e)
		}
		if _, e = r.Command(ctx, "t", p.ID, "d", map[string]any{"type": "manual"}); e == nil {
			c.Close()
			t.Fatal("overlapping query accepted")
		}
		c.Write([]byte{2})
		select {
		case raw := <-raws:
			if raw.DeviceID != "d" {
				t.Fatal(raw)
			}
		case <-time.After(time.Second):
			t.Fatal("no raw response")
		}
		c.Close()
	}
}

func TestTCPChildrenRegistrationAndSeparateProtocol(t *testing.T) {
	raws := make(chan model.RawMessage, 8)
	r, repo, conn, p := listenerFixture(t, func(_ context.Context, raw model.RawMessage) error { raws <- raw; return nil })
	ctx := context.Background()
	repo.SaveProduct(ctx, model.Product{TenantID: p.TenantID, ID: "sensor", Status: "ENABLED"})
	repo.CreateProtocolRelease(ctx, model.ProtocolRelease{TenantID: p.TenantID, ProtocolID: "child", Version: "v1", Status: "PUBLISHED", PayloadFormat: "hex"})
	repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: p.TenantID, ProductID: "sensor", ProtocolID: "child", Version: "v1"})
	p.ChildProducts = []model.ChildProductBinding{{Type: "smoke", ProductID: "sensor"}}
	repo.SaveDeviceAccessProfile(ctx, p)
	r.reconcile(ctx)
	// Swap worker stub only before the first byte; the real socket and repositories run normally.
	r.call = func(_ context.Context, _ string, _ model.ProtocolRelease, q protocolworker.Request) (protocolworker.Response, error) {
		if q.Data == "00" {
			return protocolworker.Response{Consumed: 1, DeviceID: "device", Reply: "01"}, nil
		}
		data, _ := hex.DecodeString(q.Data)
		if len(data) != 1 {
			return protocolworker.Response{}, errors.New("bad frame")
		}
		return protocolworker.Response{Consumed: 1, DeviceID: "device", Reply: "03", Children: []protocolworker.ChildFrame{{ChildIdentity: model.ChildIdentity{Address: "1", Type: "smoke", Name: "探测器"}, Payload: "002a"}}}, nil
	}
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	conn.Write([]byte{0})
	if _, err := io.ReadFull(conn, buf); err != nil || buf[0] != 1 {
		t.Fatal(err)
	}
	<-raws
	for i := 0; i < 2; i++ {
		conn.Write([]byte{2})
		if _, err := io.ReadFull(conn, buf); err != nil || buf[0] != 3 {
			t.Fatal(err)
		}
		parent, child := <-raws, <-raws
		if child.GatewayID != "device" || child.ProductID != "sensor" || child.ProtocolID != "child" || child.ProtocolVersion != "v1" || child.Metadata["parentRawMessageId"] != parent.MessageID {
			t.Fatal(child)
		}
	}
	devices, _ := repo.ListManagedDevices(ctx, p.TenantID)
	if len(devices) != 2 {
		t.Fatal("duplicate child records", devices)
	}
}

func TestTCPReconnectedIdentityReplacesOldSocket(t *testing.T) {
	r, _, old, _ := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	old.SetDeadline(time.Now().Add(2 * time.Second))
	old.Write([]byte{0xaa, 0xbb})
	b := make([]byte, 1)
	if _, err := io.ReadFull(old, b); err != nil {
		t.Fatal(err)
	}
	next, err := net.Dial("tcp", old.RemoteAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.SetDeadline(time.Now().Add(2 * time.Second))
	next.Write([]byte{0xaa, 0xbb})
	if _, err = io.ReadFull(next, b); err != nil {
		t.Fatal(err)
	}
	if _, err = old.Read(b); err == nil {
		t.Fatal("previous connection remains active")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(r.Sessions("tenant", "access")) == 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("duplicate identified sessions")
}

func TestListenerCommandPanicDoesNotDeadlockAndCloseDoesNotBlockOnWorker(t *testing.T) {
	r, _, conn, p := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write([]byte{0xaa, 0xbb})
	var b [1]byte
	if _, err := io.ReadFull(conn, b[:]); err != nil {
		t.Fatal(err)
	}

	origCall := r.call
	blockEncode := make(chan struct{})
	encodeStarted := make(chan struct{})
	r.call = func(ctx context.Context, root string, rel model.ProtocolRelease, q protocolworker.Request) (protocolworker.Response, error) {
		if q.Operation == "encode" {
			select {
			case <-encodeStarted:
			default:
				close(encodeStarted)
			}
			<-blockEncode
		}
		return origCall(ctx, root, rel, q)
	}

	// Verify session close does not block waiting on s.mu while encode is slow.
	cmdDone := make(chan error, 1)
	go func() {
		_, err := r.Command(context.Background(), p.TenantID, p.ID, "device", map[string]any{"type": "test"})
		cmdDone <- err
	}()
	<-encodeStarted

	r.mu.Lock()
	h := r.hosts[listenerKey(p.TenantID, p.ID)]
	r.mu.Unlock()
	h.mu.Lock()
	var sess *listenerSession
	for _, s := range h.sessions {
		sess = s
	}
	h.mu.Unlock()
	if sess == nil {
		t.Fatal("expected active session")
	}

	closedDone := make(chan struct{})
	go func() {
		sess.close()
		close(closedDone)
	}()
	select {
	case <-closedDone:
	case <-time.After(time.Second):
		close(blockEncode)
		t.Fatal("session close blocked on s.mu during worker encode")
	}
	close(blockEncode)
	<-cmdDone

	// Now verify a panic in encodeCommand does not self-deadlock on s.mu.
	r2, _, conn2, p2 := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	_ = conn2.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn2.Write([]byte{0xaa, 0xbb})
	if _, err := io.ReadFull(conn2, b[:]); err != nil {
		t.Fatal(err)
	}
	r2.call = func(ctx context.Context, root string, rel model.ProtocolRelease, q protocolworker.Request) (protocolworker.Response, error) {
		if q.Operation == "encode" {
			panic("simulated panic")
		}
		return origCall(ctx, root, rel, q)
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_, _ = r2.Command(context.Background(), p2.TenantID, p2.ID, "device", map[string]any{"type": "test"})
	}()
	if !panicked {
		t.Fatal("expected panic to propagate")
	}
	// Session must remain lockable (not self-deadlocked) and reject or handle subsequent calls.
	r2.stop()
}

func TestProductListenerAdmission(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	_ = repo.SaveProduct(ctx, model.Product{TenantID: "tenant", ID: "product", Status: "ENABLED"})
	release := model.ProtocolRelease{TenantID: "tenant", ProtocolID: "package", Version: "1", Transport: "TCP_UDP", ParserType: parser.GoProtocolParserName, Status: "PUBLISHED", Artifact: map[string]any{"runtime": protocolworker.Runtime}, Capabilities: []string{"decode", "ingress", "encode"}}
	_ = repo.CreateProtocolRelease(ctx, release)
	release.Version = "2"
	_ = repo.CreateProtocolRelease(ctx, release)
	_ = repo.SaveProductProtocolBinding(ctx, model.ProductProtocolBinding{TenantID: "tenant", ProductID: "product", ProtocolID: "package", Version: "1"})
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := socket.Addr().(*net.TCPAddr).Port

	_ = socket.Close()
	p := model.DeviceAccessProfile{TenantID: "tenant", ID: "access", ProductID: "product", Mode: "listener", Network: "tcp", Host: "127.0.0.1", Port: port, Enabled: true, AutoRegister: true, TimeoutMs: 1000}

	prod := model.Product{TenantID: p.TenantID, ID: p.ProductID, Status: "ENABLED", Transport: "TCP", Listener: &model.ProductListenerConfig{Enabled: true, Host: p.Host, Network: p.Network, Port: p.Port, IdleTimeoutSec: 1}}
	if err := repo.SaveProduct(ctx, prod); err != nil {
		t.Fatal(err)
	}
	p, _ = prod.ListenerProfile()
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "d1", TenantID: p.TenantID, ProductID: p.ProductID, Status: "ENABLED"}); err != nil {
		t.Fatal(err)
	}
	received := make(chan model.RawMessage, 1)
	r := NewListeners(repo, "", func(ctx context.Context, m model.RawMessage) error { received <- m; return nil }, nil)
	r.call = func(_ context.Context, _ string, _ model.ProtocolRelease, in protocolworker.Request) (protocolworker.Response, error) {
		return protocolworker.Response{Consumed: len(in.Data) / 2, DeviceID: "d1", Reply: "11"}, nil
	}
	defer r.stop()
	r.reconcile(ctx)
	if status, reason, _ := r.Status(p.TenantID, p.ID); status == "PENDING" || status == "ERROR" {
		t.Fatalf("%s %s", status, reason)
	}
	if _, err := r.device(ctx, p, "d1", ""); err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := udp.LocalAddr().String()
	p.Port = udp.LocalAddr().(*net.UDPAddr).Port
	p.Network = "udp"
	udp.Close()
	product, err := repo.GetProduct(ctx, p.TenantID, p.ProductID)
	if err != nil {
		t.Fatal(err)
	}
	product.Transport = "UDP"
	product.Listener.Network = "udp"
	product.Listener.Port = p.Port
	if err = repo.SaveProduct(ctx, product); err != nil {
		t.Fatal(err)
	}
	r.reconcile(ctx)
	conn, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err = conn.Write([]byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 1)
	if _, err = conn.Read(reply); err != nil || reply[0] != 0x11 {
		t.Fatalf("UDP reply %x: %v", reply, err)
	}
	if raw := <-received; raw.DeviceID != "d1" || raw.TenantID != "tenant" {
		t.Fatal(raw)
	}
	p.Port++
	if _, err := r.device(ctx, p, "d1", ""); err == nil {
		t.Fatal("changed listener admitted")
	}
}

func TestAdmissionCacheConcurrentInvalidate(t *testing.T) {
	ctx := context.Background()
	r, _, _, p := listenerFixture(t, func(context.Context, model.RawMessage) error { return nil })
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if id%2 == 0 {
					_, _ = r.device(ctx, p, "device", "")
				} else {
					r.ProtocolsChanged("tenant")
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestListenerSkipBindsDeviceUpdatesStateAndWakesCommand(t *testing.T) {
	var ingested atomic.Int32
	r, _, conn, p := listenerFixture(t, func(context.Context, model.RawMessage) error {
		ingested.Add(1)
		return nil
	})
	var lastState atomic.Value
	r.call = func(_ context.Context, _ string, _ model.ProtocolRelease, in protocolworker.Request) (protocolworker.Response, error) {
		if in.Operation == "encode" {
			return protocolworker.Response{Reply: "22", CorrelationID: "ack-1", State: in.State}, nil
		}
		lastState.Store(string(in.State))
		switch in.Data {
		case "0102":
			return protocolworker.Response{Consumed: 2, Skip: true, DeviceID: "dev-skip", Reply: "aa", State: json.RawMessage(`{"step":1}`)}, nil
		case "0304":
			return protocolworker.Response{Consumed: 2, Skip: true, Reply: "bb", State: nil, CorrelationID: "ack-1"}, nil
		case "0506":
			return protocolworker.Response{Consumed: 2, Skip: true, Reply: "cc"}, nil
		default:
			return protocolworker.Response{NeedMore: true}, nil
		}
	}
	readByte := func(want byte) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var b [1]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil || b[0] != want {
			t.Fatalf("read=%x want=%x err=%v", b[0], want, err)
		}
	}
	// 1. Skip login frame binds deviceID and sets state without ingesting.
	if _, err := conn.Write([]byte{0x01, 0x02}); err != nil {
		t.Fatal(err)
	}
	readByte(0xaa)
	if sessions := r.Sessions(p.TenantID, p.ID); len(sessions) != 1 || sessions[0]["deviceId"] != "dev-skip" {
		t.Fatalf("skip frame did not bind deviceId: %+v", sessions)
	}
	// 2. Command waits on correlationId and is woken by a Skip ack that also clears state.
	cmdCh := make(chan map[string]any, 1)
	errCh := make(chan error, 1)
	go func() {
		res, err := r.Command(context.Background(), p.TenantID, p.ID, "dev-skip", map[string]any{"type": "ping"})
		if err != nil {
			errCh <- err
			return
		}
		cmdCh <- res
	}()
	readByte(0x22)
	if _, err := conn.Write([]byte{0x03, 0x04}); err != nil {
		t.Fatal(err)
	}
	readByte(0xbb)
	select {
	case err := <-errCh:
		t.Fatalf("command failed: %v", err)
	case res := <-cmdCh:
		if res["status"] != "acknowledged" || res["correlationId"] != "ack-1" {
			t.Fatalf("unexpected command result: %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending command was not woken by Skip frame")
	}
	if got := lastState.Load(); got != `{"step":1}` {
		t.Fatalf("state before clear = %v", got)
	}
	// 3. Subsequent frame observes cleared state.
	if _, err := conn.Write([]byte{0x05, 0x06}); err != nil {
		t.Fatal(err)
	}
	readByte(0xcc)
	if got := lastState.Load(); got != "" {
		t.Fatalf("skip did not clear state, got %q", got)
	}
	if ingested.Load() != 0 {
		t.Fatalf("skip frames ingested %d raw messages", ingested.Load())
	}
}
