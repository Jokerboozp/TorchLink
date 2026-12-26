package protocolruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/protocolworker"
)

const (
	listenerMaxBuffer = protocolworker.MaxFrameBytes
	listenerMaxState  = 64 << 10
	// DefaultListenerMaxSessions bounds concurrent devices per listener; one
	// fire-alarm transmission device holds one session. Each session holds
	// one file descriptor, so the process limit (ulimit -n) must exceed it.
	DefaultListenerMaxSessions = 20000
	listenerIdle               = 2 * time.Minute
	listenerFrameTimeout       = 30 * time.Second
)

type listenerCall func(context.Context, string, model.ProtocolRelease, protocolworker.Request) (protocolworker.Response, error)

// Listeners owns generic TCP/UDP sockets. Protocol packages own framing,
// session state and wire encoding; the host owns tenant/product identity and
// only acknowledges an incoming frame after the ingest callback succeeds.
type Listeners struct {
	allowedCIDRs       []string
	connectionMu       sync.Mutex
	connectionCounts   map[string]int
	connectionReporter func(context.Context, string, string, string, bool, int64) error
	repo               Store
	root               string
	ingest             IngestFunc
	log                *slog.Logger
	call               listenerCall
	workers            chan struct{}
	mu                 sync.Mutex
	hosts              map[string]*protocolListener
	failures           map[string]string
	registerMu         sync.Mutex
	once               sync.Once
	maxSessions        int
	// rejected counts connections and datagram peers refused at the session limit.
	rejected     atomic.Int64
	lastRejectAt atomic.Int64
	// dropped counts frames dropped for a transient ingest failure
	// (backpressure, storage or queue outage); the session stays open.
	dropped atomic.Int64
	// checks caches profile and product state for frame admission.
	checks admissionCache
}

// DroppedFrames is the number of frames dropped for transient ingest failures.
func (r *Listeners) DroppedFrames() int64 { return r.dropped.Load() }

// admissionTTL bounds how long a disabled or changed profile, product, binding,
// release or device stays cached on the hot path; ProtocolsChanged invalidates
// immediately for local changes.
const admissionTTL = 2 * time.Second

type ttlEntry[T any] struct {
	value T
	at    time.Time
}

type ttlMap[T any] struct {
	items map[string]ttlEntry[T]
}

func (m *ttlMap[T]) get(key string) (T, bool) {
	v, found := m.items[key]
	return v.value, found && time.Since(v.at) < admissionTTL
}

func (m *ttlMap[T]) put(key string, value T) {
	if m.items == nil || len(m.items) > 4096 {
		m.items = map[string]ttlEntry[T]{}
	}
	m.items[key] = ttlEntry[T]{value: value, at: time.Now()}
}

func (m *ttlMap[T]) invalidate(prefix string) {
	if prefix == "" {
		m.items = nil
		return
	}
	for k := range m.items {
		if strings.HasPrefix(k, prefix) {
			delete(m.items, k)
		}
	}
}

type cachedAdmission struct {
	ok     bool
	config string
}

type admissionCache struct {
	mu       sync.RWMutex
	profiles ttlMap[cachedAdmission]
	products ttlMap[cachedAdmission]
	bindings ttlMap[model.ProductProtocolBinding]
	releases ttlMap[model.ProtocolRelease]
	devices  ttlMap[model.ManagedDevice]
}

func cacheGet[T any](mu *sync.RWMutex, m *ttlMap[T], key string) (T, bool) {
	mu.RLock()
	defer mu.RUnlock()
	return m.get(key)
}

func cachePut[T any](mu *sync.RWMutex, m *ttlMap[T], key string, value T) {
	mu.Lock()
	defer mu.Unlock()
	m.put(key, value)
}

func (c *admissionCache) invalidate(tenantID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := ""
	if tenantID != "" {
		prefix = tenantID + "\x00"
	}
	c.profiles.invalidate(prefix)
	c.products.invalidate(prefix)
	c.bindings.invalidate(prefix)
	c.releases.invalidate(prefix)
	c.devices.invalidate(prefix)
}

// ProtocolsChanged invalidates cached protocol bindings, releases, profiles,
// products and devices for tenantID (or all tenants when tenantID is empty).
func (r *Listeners) ProtocolsChanged(tenantID string) {
	r.checks.invalidate(tenantID)
}

// transientFrameError marks a frame that was dropped because ingest failed
// for a reason retrying can fix. The device gets no reply and retransmits.
type transientFrameError struct{ error }

func (e transientFrameError) Unwrap() error { return e.error }

// SetMaxSessions sets the per-listener session limit; values below 1 keep the default.
func (r *Listeners) SetMaxSessions(n int) {
	if n > 0 {
		r.maxSessions = n
	}
}

// RejectedSessions is the number of peers refused because a listener was full.
func (r *Listeners) RejectedSessions() int64 { return r.rejected.Load() }

func (r *Listeners) sessionLimit() int {
	if r.maxSessions > 0 {
		return r.maxSessions
	}
	return DefaultListenerMaxSessions
}

// refuse records a peer turned away at the session limit, logging at most
// once every ten seconds so a connection storm does not flood the log.
func (r *Listeners) refuse(p model.DeviceAccessProfile, remote string) {
	total := r.rejected.Add(1)
	now := time.Now().UnixMilli()
	last := r.lastRejectAt.Load()
	if now-last < 10_000 || !r.lastRejectAt.CompareAndSwap(last, now) || r.log == nil {
		return
	}
	r.log.Warn("protocol listener is full; refusing new peers", "profile", p.ID, "network", p.Network, "port", p.Port, "maxSessions", r.sessionLimit(), "remote", remote, "rejectedTotal", total)
}

type protocolListener struct {
	lastAcceptedAt int64
	lastError      string
	owner          *Listeners
	ctx            context.Context
	cancel         context.CancelFunc
	mu             sync.Mutex
	profile        atomic.Pointer[model.DeviceAccessProfile]
	tcp            net.Listener
	udp            net.PacketConn
	sessions       map[string]*listenerSession
	identified     map[string]*listenerSession
}

type listenerSession struct {
	commandChild *model.ManagedDevice
	childRelease model.ProtocolRelease
	host         *protocolListener
	remote       string
	conn         net.Conn
	addr         net.Addr
	packets      chan []byte
	done         chan struct{}
	once         sync.Once
	polling      atomic.Bool
	ioMu         sync.Mutex
	mu           sync.Mutex
	closed       bool
	deviceID     string
	state        json.RawMessage
	release      model.ProtocolRelease
	partial      bool
	frameStarted time.Time
	lastSeen     time.Time
	pending      map[string]chan commandResult
	commandBusy  bool
}

type commandResult struct {
	value map[string]any
	err   error
}

func NewListeners(repo Store, root string, ingest IngestFunc, log *slog.Logger) *Listeners {
	return &Listeners{repo: repo, root: root, ingest: ingest, log: log, call: protocolworker.Call, workers: make(chan struct{}, 32), hosts: make(map[string]*protocolListener), failures: make(map[string]string)}
}

func (r *Listeners) Start(ctx context.Context) {
	r.once.Do(func() {
		go func() {
			r.reconcile(ctx)
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			defer r.stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					r.reconcile(ctx)
				}
			}
		}()
	})
}

func listenerKey(tenant, profile string) string { return tenant + "\x00" + profile }

// Status reports the sockets in this process, without overwriting profile
// configuration when an operator edits or disables it concurrently.
func (r *Listeners) Status(tenant, profile string) (string, string, int64) {
	key := listenerKey(tenant, profile)
	r.mu.Lock()
	h, failure := r.hosts[key], r.failures[key]
	r.mu.Unlock()
	if h == nil {
		if failure != "" {
			return "ERROR", failure, 0
		}
		return "PENDING", "", 0
	}
	p := h.snapshot()
	if _, err := r.release(h.ctx, p); err != nil {
		return "ERROR", err.Error(), 0
	}
	h.mu.Lock()
	last, lastError, sessionCount := h.lastAcceptedAt, h.lastError, len(h.sessions)
	h.mu.Unlock()
	if p.ConnectionMode == "dial" {
		if sessionCount == 0 {
			return "CONNECTING", lastError, last
		}
		return "CONNECTED", "", last
	}
	return "LISTENING", lastError, last
}

func (r *Listeners) reconcile(ctx context.Context) {
	profiles, err := r.repo.ListDeviceAccessProfiles(ctx, "")
	if err != nil {
		r.warn("list protocol listeners", err)
		return
	}
	products, err := r.repo.ListListenerProducts(ctx)
	if err != nil {
		r.warn("list product listeners", err)
		return
	}
	for _, prod := range products {
		if profile, ok := prod.ListenerProfile(); ok {
			profiles = append(profiles, profile)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	wanted := make(map[string]bool)
	for _, p := range profiles {
		if !p.Enabled || p.EdgeNodeID != "" || !strings.EqualFold(p.Mode, "listener") {
			continue
		}
		executionCtx := ctx
		p.Network = strings.ToLower(strings.TrimSpace(p.Network))
		key := listenerKey(p.TenantID, p.ID)
		wanted[key] = true
		if current := r.hosts[key]; current != nil {
			old := current.snapshot()
			unchanged := current.ctx.Err() == nil && old.ConnectionMode == p.ConnectionMode && old.Host == p.Host && old.Port == p.Port && old.Network == p.Network && old.ProductID == p.ProductID && old.DeviceID == p.DeviceID
			if unchanged {
				current.setProfile(p)
				if len(p.Queries) > 0 {
					current.startPolling()
				}
				continue
			}
			current.stop()
			delete(r.hosts, key)
		}
		if model.ValidateProtocolAccess(p) != nil || p.TenantID == "" || p.ProductID == "" || p.Port < 1 || p.Port > 65535 || (p.Network != "tcp" && p.Network != "udp") {
			r.warn("invalid protocol listener profile", fmt.Errorf("profile %s", p.ID))
			continue
		}
		if _, err := r.release(ctx, p); err != nil {
			r.failures[key] = err.Error()
			r.warn("protocol listener binding", err)
			continue
		}
		hostCtx, cancel := context.WithCancel(executionCtx)
		h := &protocolListener{owner: r, ctx: hostCtx, cancel: cancel, sessions: make(map[string]*listenerSession), identified: make(map[string]*listenerSession)}
		h.setProfile(p)
		address := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		if p.ConnectionMode == "dial" {
			err = nil
		} else if p.Network == "tcp" {
			h.tcp, err = net.Listen("tcp", address)
		} else {
			h.udp, err = net.ListenPacket("udp", address)
		}
		if err != nil {
			cancel()
			r.failures[key] = err.Error()
			r.warn("open protocol listener", fmt.Errorf("profile %s: %w", p.ID, err))
			continue
		}
		context.AfterFunc(hostCtx, h.stop)
		r.hosts[key] = h
		delete(r.failures, key)
		if p.ConnectionMode == "dial" {
			go h.dial()
		} else if h.tcp != nil {
			go h.accept()
		} else {
			go h.receiveUDP()
		}
	}
	for key, h := range r.hosts {
		if !wanted[key] {
			h.stop()
			delete(r.hosts, key)
		}
	}
	for key := range r.failures {
		if !wanted[key] {
			delete(r.failures, key)
		}
	}
}

func (r *Listeners) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, h := range r.hosts {
		h.stop()
		delete(r.hosts, key)
	}
}

func (r *Listeners) warn(message string, err error) {
	if r.log != nil {
		r.log.Warn(message, "error", err)
	}
}

func (r *Listeners) release(ctx context.Context, p model.DeviceAccessProfile) (model.ProtocolRelease, error) {
	bindingKey := p.TenantID + "\x00" + p.ProductID
	binding, ok := cacheGet(&r.checks.mu, &r.checks.bindings, bindingKey)
	if !ok {
		var err error
		binding, err = r.repo.GetProductProtocolBinding(ctx, p.TenantID, p.ProductID)
		if err != nil {
			return model.ProtocolRelease{}, fmt.Errorf("product binding: %w", err)
		}
		cachePut(&r.checks.mu, &r.checks.bindings, bindingKey, binding)
	}
	releaseKey := p.TenantID + "\x00" + binding.ProtocolID + "\x00" + binding.Version
	release, ok := cacheGet(&r.checks.mu, &r.checks.releases, releaseKey)
	if !ok {
		var err error
		release, err = r.repo.GetProtocolRelease(ctx, p.TenantID, binding.ProtocolID, binding.Version)
		if err != nil {
			return release, err
		}
		cachePut(&r.checks.mu, &r.checks.releases, releaseKey, release)
	}
	if release.Status != "PUBLISHED" {
		return release, errors.New("listener protocol release is not published")
	}
	if release.ParserType != parser.GoProtocolParserName || release.Artifact["runtime"] != protocolworker.Runtime || !protocolworker.HasCapability(release, "ingress") {
		return release, errors.New("listener requires a complete Go protocol package")
	}
	if !strings.EqualFold(release.Transport, p.Network) && release.Transport != "TCP_UDP" {
		return release, errors.New("listener network does not match bound protocol transport")
	}
	return release, nil
}

func (h *protocolListener) setProfile(p model.DeviceAccessProfile) {
	copyProfile := p
	h.profile.Store(&copyProfile)
}

func (h *protocolListener) snapshot() model.DeviceAccessProfile {
	if p := h.profile.Load(); p != nil {
		return *p
	}
	return model.DeviceAccessProfile{}
}

func (h *protocolListener) idleTimeout() time.Duration {
	if sec := h.snapshot().IdleTimeoutSec; sec > 0 {
		return time.Duration(sec) * time.Second
	}
	return listenerIdle
}

func (h *protocolListener) startPolling() {
	h.mu.Lock()
	sessions := make([]*listenerSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		if s.conn != nil {
			sessions = append(sessions, s)
		}
	}
	h.mu.Unlock()
	for _, s := range sessions {
		s.ensurePoll()
	}
}

func (h *protocolListener) stop() {
	h.cancel()
	if h.tcp != nil {
		_ = h.tcp.Close()
	}
	if h.udp != nil {
		_ = h.udp.Close()
	}
	h.mu.Lock()
	sessions := make([]*listenerSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		sessions = append(sessions, s)
	}
	h.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
}

func (h *protocolListener) newSession(remote string, conn net.Conn, addr net.Addr) *listenerSession {
	return &listenerSession{host: h, remote: remote, conn: conn, addr: addr, done: make(chan struct{}), lastSeen: time.Now(), pending: make(map[string]chan commandResult)}
}

func (h *protocolListener) accept() {
	for {
		conn, err := h.tcp.Accept()
		if err != nil {
			if h.ctx.Err() == nil {
				h.owner.warn("accept protocol connection", err)
			}
			return
		}
		h.mu.Lock()
		if h.ctx.Err() != nil {
			h.mu.Unlock()
			_ = conn.Close()
			continue
		}
		if len(h.sessions) >= h.owner.sessionLimit() {
			h.mu.Unlock()
			h.owner.refuse(h.snapshot(), conn.RemoteAddr().String())
			_ = conn.Close()
			continue
		}
		s := h.newSession(conn.RemoteAddr().String(), conn, nil)
		h.sessions[s.remote] = s
		h.mu.Unlock()
		go s.receiveTCP()
		if len(h.snapshot().Queries) > 0 {
			s.ensurePoll()
		}
	}
}

func (s *listenerSession) close() {
	s.once.Do(func() {
		close(s.done)
		if s.conn != nil {
			_ = s.conn.Close()
		}
		s.mu.Lock()
		s.closed = true
		deviceID := s.deviceID
		for id, ch := range s.pending {
			ch <- commandResult{err: errors.New("device session closed")}
			delete(s.pending, id)
		}
		s.mu.Unlock()
		s.host.mu.Lock()
		if s.host.identified[deviceID] == s {
			delete(s.host.identified, deviceID)
		}
		if s.host.sessions[s.remote] == s {
			delete(s.host.sessions, s.remote)
		}
		s.host.mu.Unlock()
		if deviceID != "" {
			s.host.owner.reportConnection(s.host.snapshot(), deviceID, false)
		}
	})
}

func (s *listenerSession) receiveTCP() {
	defer s.close()
	buffer := make([]byte, 0, 16384)
	chunk := make([]byte, 16384)
	for {
		s.mu.Lock()
		idle := s.host.idleTimeout()
		for _, q := range s.host.snapshot().Queries {
			idle = max(idle, time.Duration(q.IntervalSec)*time.Second+idle)
		}
		deadline := time.Now().Add(idle)
		if s.partial {
			deadline = s.frameStarted.Add(listenerFrameTimeout)
		}
		s.mu.Unlock()
		_ = s.conn.SetReadDeadline(deadline)
		n, err := s.conn.Read(chunk[:min(len(chunk), listenerMaxBuffer-len(buffer))])
		if n > 0 {
			if len(buffer)+n > listenerMaxBuffer {
				return
			}
			buffer = append(buffer, chunk[:n]...)
			for len(buffer) > 0 {
				consumed, needMore, frameErr := s.frame(buffer, false)
				var transient transientFrameError
				if errors.As(frameErr, &transient) {
					// Keep the connection: closing every session during
					// backpressure would turn into a reconnect storm.
					s.host.owner.dropped.Add(1)
					s.host.owner.warn("protocol TCP frame dropped, device will retransmit", frameErr)
					buffer = consumeFrameBuffer(buffer, consumed)
					continue
				}
				if frameErr != nil {
					s.host.mu.Lock()
					s.host.lastError = limitError(frameErr.Error(), 512)
					s.host.mu.Unlock()
					s.host.owner.warn("protocol TCP frame rejected", frameErr)
					return
				}
				if needMore {
					break
				}
				buffer = consumeFrameBuffer(buffer, consumed)
			}
		}
		if err != nil {
			return
		}
	}
}

func consumeFrameBuffer(buf []byte, consumed int) []byte {
	if consumed <= 0 {
		return buf
	}
	if consumed >= len(buf) {
		return buf[:0]
	}
	n := copy(buf, buf[consumed:])
	return buf[:n]
}

func (h *protocolListener) receiveUDP() {
	go h.expireUDPLoop()
	buffer := make([]byte, 65536)
	for {
		n, addr, err := h.udp.ReadFrom(buffer)
		if err != nil {
			if h.ctx.Err() != nil {
				return
			}
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				continue
			}
			h.owner.warn("receive protocol datagram", err)
			return
		}
		if n == 0 {
			continue
		}
		h.mu.Lock()
		s := h.sessions[addr.String()]
		full := false
		if s == nil && len(h.sessions) < h.owner.sessionLimit() {
			s = h.newSession(addr.String(), nil, addr)
			s.packets = make(chan []byte, 16)
			h.sessions[s.remote] = s
			go s.processUDP()
		} else if s == nil {
			full = true
		}
		h.mu.Unlock()
		if full {
			h.owner.refuse(h.snapshot(), addr.String())
		}
		if s != nil {
			select {
			case s.packets <- append([]byte(nil), buffer[:n]...):
			default:
			}
		}
	}
}

func (h *protocolListener) expireUDPLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
			h.expireUDP()
		}
	}
}

func (h *protocolListener) expireUDP() {
	idle := h.idleTimeout()
	h.mu.Lock()
	sessions := make([]*listenerSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		sessions = append(sessions, s)
	}
	h.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		expired := time.Since(s.lastSeen) > idle && len(s.pending) == 0
		s.mu.Unlock()
		if expired {
			s.close()
		}
	}
}

func (s *listenerSession) processUDP() {
	defer s.close()
	for {
		select {
		case <-s.done:
			return
		case <-s.host.ctx.Done():
			return
		case packet := <-s.packets:
			if _, _, err := s.frame(packet, true); err != nil {
				var transient transientFrameError
				if errors.As(err, &transient) {
					s.host.owner.dropped.Add(1)
				}
				s.host.owner.warn("protocol UDP frame rejected", err)
			}
		}
	}
}

// prepareRelease selects the release under the session I/O lock without
// holding s.mu across repository/coordinator lookups.
func (s *listenerSession) prepareRelease(ctx context.Context, p model.DeviceAccessProfile) (model.ProtocolRelease, json.RawMessage, error) {
	s.mu.Lock()
	if s.closed || s.host.ctx.Err() != nil {
		s.mu.Unlock()
		return model.ProtocolRelease{}, nil, errors.New("listener stopped")
	}
	if s.release.Version != "" && (s.partial || len(s.pending) > 0) {
		rel, st := s.release, append(json.RawMessage(nil), s.state...)
		s.mu.Unlock()
		return rel, st, nil
	}
	s.mu.Unlock()
	release, err := s.host.owner.release(ctx, p)
	if err != nil {
		return model.ProtocolRelease{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.host.ctx.Err() != nil {
		return model.ProtocolRelease{}, nil, errors.New("listener stopped")
	}
	if s.release.Version != "" && (s.partial || len(s.pending) > 0) {
		return s.release, append(json.RawMessage(nil), s.state...), nil
	}
	if s.release.ProtocolID != release.ProtocolID || s.release.Version != release.Version {
		s.state = nil
	}
	s.release = release
	return s.release, append(json.RawMessage(nil), s.state...), nil
}

func profileTimeout(p model.DeviceAccessProfile) time.Duration {
	timeout := time.Duration(p.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		return 5 * time.Second
	}
	return min(timeout, 30*time.Second)
}

func (s *listenerSession) invokeWith(ctx context.Context, p model.DeviceAccessProfile, release model.ProtocolRelease, state json.RawMessage, deviceID string, request protocolworker.Request) (protocolworker.Response, error) {
	r := s.host.owner
	timeout := profileTimeout(p)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case r.workers <- struct{}{}:
	case <-ctx.Done():
		return protocolworker.Response{}, ctx.Err()
	}
	defer func() { <-r.workers }()
	request.Version = 2
	if request.DeviceID == "" {
		request.DeviceID = deviceID
	}
	if request.DeviceID == "" {
		request.DeviceID = p.DeviceID
	}
	request.State = append(json.RawMessage(nil), state...)
	if request.Now == 0 {
		request.Now = time.Now().UnixMilli()
	}
	response, err := r.call(ctx, r.root, release, request)
	if err != nil {
		return response, err
	}
	if response.Error != "" {
		return response, errors.New(response.Error)
	}
	if len(response.State) > listenerMaxState || (len(response.State) > 0 && !json.Valid(response.State)) {
		return response, errors.New("protocol state is invalid or too large")
	}
	if len(response.Reply) > listenerMaxBuffer*2 {
		return response, errors.New("protocol reply is too large")
	}
	return response, nil
}

func (s *listenerSession) frame(data []byte, datagram bool) (int, bool, error) {
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	s.mu.Lock()
	if s.closed || s.host.ctx.Err() != nil {
		s.mu.Unlock()
		return 0, false, errors.New("listener stopped")
	}
	sessionDeviceID := s.deviceID
	s.mu.Unlock()

	p := s.host.snapshot()
	if sessionDeviceID != "" {
		s.host.mu.Lock()
		current := s.host.identified[sessionDeviceID]
		s.host.mu.Unlock()
		if current != s {
			return 0, false, errors.New("device reconnected on another session")
		}
	}
	release, stateSnapshot, err := s.prepareRelease(s.host.ctx, p)
	if err != nil {
		return 0, false, err
	}
	receivedAt := time.Now().UnixMilli()
	response, err := s.invokeWith(s.host.ctx, p, release, stateSnapshot, sessionDeviceID, protocolworker.Request{Operation: "ingress", Data: hex.EncodeToString(data), Now: receivedAt})
	if err != nil {
		return 0, false, err
	}
	if response.NeedMore {
		if datagram || response.Consumed != 0 || len(data) >= listenerMaxBuffer {
			return 0, false, errors.New("invalid incomplete protocol frame")
		}
		s.mu.Lock()
		if !s.partial {
			s.frameStarted = time.Now()
		}
		s.partial = true
		s.mu.Unlock()
		return 0, true, nil
	}
	if response.Consumed <= 0 || response.Consumed > len(data) || (datagram && response.Consumed != len(data)) {
		return 0, false, errors.New("invalid protocol consumed length")
	}
	reply, err := hex.DecodeString(response.Reply)
	if err != nil {
		return 0, false, errors.New("invalid protocol reply hex")
	}
	if response.Skip {
		now := time.Now()
		skipDeviceID := strings.TrimSpace(response.DeviceID)
		if skipDeviceID != "" {
			if sessionDeviceID != "" && skipDeviceID != sessionDeviceID {
				return 0, false, errors.New("protocol session device identity changed")
			}
			device, err := s.host.owner.device(s.host.ctx, p, skipDeviceID, response.DeviceName)
			if err != nil {
				return 0, false, err
			}
			if err := s.commitIdentified(p, device, response.State, now); err != nil {
				return 0, false, err
			}
		} else {
			s.mu.Lock()
			s.partial = false
			s.lastSeen = now
			s.state = append(json.RawMessage(nil), response.State...)
			s.mu.Unlock()
		}
		if err := s.replyAndAck(release, response, reply, ""); err != nil {
			return 0, false, err
		}
		return response.Consumed, false, nil
	}
	deviceID := strings.TrimSpace(response.DeviceID)
	if deviceID == "" {
		deviceID = sessionDeviceID
	}
	if deviceID == "" {
		deviceID = p.DeviceID
	}
	if deviceID == "" && !datagram && len(reply) == 0 && len(response.Children) == 0 && response.CorrelationID == "" {
		s.mu.Lock()
		s.partial = false
		s.state = append(json.RawMessage(nil), response.State...)
		s.mu.Unlock()
		return response.Consumed, false, nil
	}
	if sessionDeviceID != "" && deviceID != sessionDeviceID {
		return 0, false, errors.New("protocol session device identity changed")
	}
	if len(response.Children) > 0 && sessionDeviceID == "" {
		return 0, false, errors.New("主设备注册完成后才能上报子设备")
	}
	device, err := s.host.owner.device(s.host.ctx, p, deviceID, response.DeviceName)
	if err != nil {
		return 0, false, err
	}
	payload, _ := json.Marshal(strings.ToUpper(hex.EncodeToString(data[:response.Consumed])))
	raw := model.RawMessage{Source: "go-protocol-" + p.Network + "-listener", TenantID: p.TenantID, ProductID: p.ProductID, DeviceID: device.ID, DeviceName: device.Name, Protocol: release.ProtocolID, Transport: strings.ToUpper(p.Network), PayloadFormat: "hex", Payload: payload, RemoteAddress: s.remote, ProtocolID: release.ProtocolID, ProtocolVersion: release.Version, PointTableVersion: release.PointTableVersion, CollectorID: p.CollectorID, Metadata: map[string]any{"profileId": p.ID, "profileFingerprint": p.ConfigurationFingerprint()}}
	// Decode runs in a fresh process, possibly asynchronously or during replay.
	// Preserve the state from before this frame instead of consulting a live session.
	if len(stateSnapshot) > 0 {
		raw.Metadata["protocolState"] = append(json.RawMessage(nil), stateSnapshot...)
	}
	if len(response.Children) > 0 {
		raw.Metadata["children"] = response.Children
	}
	raw.ReceivedAt = receivedAt
	raw.Normalize(time.Now())
	if err := s.host.owner.ingest(s.host.ctx, raw); err != nil {
		if !errors.Is(err, model.ErrPermanent) && s.host.ctx.Err() == nil {
			s.mu.Lock()
			s.partial = false
			s.mu.Unlock()
			return response.Consumed, false, transientFrameError{fmt.Errorf("ingest protocol frame: %w", err)}
		}
		return 0, false, fmt.Errorf("ingest protocol frame: %w", err)
	}
	if err := s.ingestChildren(p, device, raw, response.Children); err != nil {
		return 0, false, err
	}
	if err := s.commitIdentified(p, device, response.State, time.Now()); err != nil {
		return 0, false, err
	}
	if err := s.replyAndAck(release, response, reply, raw.MessageID); err != nil {
		return 0, false, err
	}
	return response.Consumed, false, nil
}

func (s *listenerSession) commitIdentified(p model.DeviceAccessProfile, device model.ManagedDevice, state json.RawMessage, now time.Time) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("listener stopped")
	}
	wasUnidentified := s.deviceID == ""
	s.partial = false
	s.deviceID = device.ID
	s.lastSeen = now
	s.state = append(json.RawMessage(nil), state...)
	s.mu.Unlock()
	if wasUnidentified {
		s.host.owner.reportConnection(p, device.ID, true)
	}
	s.host.mu.Lock()
	previous := s.host.identified[device.ID]
	s.host.identified[device.ID] = s
	s.host.lastError = ""
	s.host.lastAcceptedAt = max(s.host.lastAcceptedAt, now.UnixMilli())
	s.host.mu.Unlock()
	if previous != nil && previous != s {
		go previous.close()
	}
	return nil
}

func (s *listenerSession) replyAndAck(release model.ProtocolRelease, response protocolworker.Response, reply []byte, rawMessageID string) error {
	if len(reply) > 0 {
		if err := s.write(reply); err != nil {
			return err
		}
	}
	if response.CorrelationID == "" {
		return nil
	}
	s.mu.Lock()
	ch := s.pending[response.CorrelationID]
	cmdChild := s.commandChild
	matched := true
	if ch != nil && cmdChild != nil {
		matched = false
		for _, c := range response.Children {
			if c.Address == cmdChild.ChildAddress && c.Type == cmdChild.ChildType {
				matched = true
				break
			}
		}
	}
	if ch != nil && matched {
		delete(s.pending, response.CorrelationID)
	}
	s.mu.Unlock()
	if ch != nil && matched {
		ack := map[string]any{"status": "acknowledged", "correlationId": response.CorrelationID, "protocolId": release.ProtocolID, "protocolVersion": release.Version}
		if rawMessageID != "" {
			ack["rawMessageId"] = rawMessageID
		}
		ch <- commandResult{value: ack}
	}
	return nil
}

func (r *Listeners) device(ctx context.Context, p model.DeviceAccessProfile, id, name string) (model.ManagedDevice, error) {
	if !protocolworker.ValidDeviceID(id) {
		return model.ManagedDevice{}, errors.New("protocol returned invalid device id")
	}
	if p.DeviceID != "" && p.DeviceID != id {
		return model.ManagedDevice{}, errors.New("protocol device does not match access profile")
	}
	// Profile and product state is checked at most every admissionTTL per
	// listener, not with two queries on every frame.
	profileKey := p.TenantID + "\x00" + p.ID
	productKey := p.TenantID + "\x00" + p.ProductID
	profile, cached := cacheGet(&r.checks.mu, &r.checks.profiles, profileKey)
	if !cached || profile.config != p.Configuration() {
		var current model.DeviceAccessProfile
		var e error
		if p.ID == model.ProductListenerID(p.ProductID) {
			var prod model.Product
			prod, e = r.repo.GetProduct(ctx, p.TenantID, p.ProductID)
			current, _ = prod.ListenerProfile()
			if e == nil {
				cachePut(&r.checks.mu, &r.checks.products, productKey, cachedAdmission{ok: prod.Status == "ENABLED"})
			}
		} else {
			current, e = r.repo.GetDeviceAccessProfile(ctx, p.TenantID, p.ID)
		}
		profile = cachedAdmission{ok: e == nil && current.Enabled, config: current.Configuration()}
		if e == nil {
			cachePut(&r.checks.mu, &r.checks.profiles, profileKey, profile)
		}
	}
	if !profile.ok || profile.config != p.Configuration() {
		return model.ManagedDevice{}, errors.New("protocol access profile is disabled or changed")
	}
	product, cached := cacheGet(&r.checks.mu, &r.checks.products, productKey)
	if !cached {
		current, e := r.repo.GetProduct(ctx, p.TenantID, p.ProductID)
		product = cachedAdmission{ok: e == nil && current.Status == "ENABLED"}
		if e == nil {
			cachePut(&r.checks.mu, &r.checks.products, productKey, product)
		}
	}
	if !product.ok {
		return model.ManagedDevice{}, errors.New("protocol product is disabled or unavailable")
	}
	deviceKey := p.TenantID + "\x00" + id
	if device, cached := cacheGet(&r.checks.mu, &r.checks.devices, deviceKey); cached {
		return checkedProtocolDevice(device, p)
	}
	device, err := r.repo.GetManagedDevice(ctx, p.TenantID, id)
	if err == nil {
		cachePut(&r.checks.mu, &r.checks.devices, deviceKey, device)
		return checkedProtocolDevice(device, p)
	}
	if !p.AutoRegister {
		return device, fmt.Errorf("protocol device is not registered: %w", err)
	}
	// Only automatic registration needs the lock; it rechecks the device so
	// two sessions of a new device register it once.
	r.registerMu.Lock()
	defer r.registerMu.Unlock()
	if device, err = r.repo.GetManagedDevice(ctx, p.TenantID, id); err == nil {
		cachePut(&r.checks.mu, &r.checks.devices, deviceKey, device)
		return checkedProtocolDevice(device, p)
	}
	device, _, err = r.repo.RegisterProtocolDevice(ctx, p, id, name)
	if err == nil {
		cachePut(&r.checks.mu, &r.checks.devices, deviceKey, device)
	}
	return device, err
}

func checkedProtocolDevice(device model.ManagedDevice, p model.DeviceAccessProfile) (model.ManagedDevice, error) {
	if device.GatewayID != "" || device.TenantID != p.TenantID || device.ProductID != p.ProductID || strings.EqualFold(device.Status, "DISABLED") {
		return device, errors.New("protocol device is disabled or belongs to another product")
	}
	return device, nil
}

// write is serialized by the session lock with ingress and command encoding.
func (s *listenerSession) write(data []byte) error {
	if s.conn != nil {
		_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		for len(data) > 0 {
			n, err := s.conn.Write(data)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			data = data[n:]
		}
		return nil
	}
	_ = s.host.udp.SetWriteDeadline(time.Now().Add(5 * time.Second))
	n, err := s.host.udp.WriteTo(data, s.addr)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

// ErrListenerNotLocal means this process does not run the access profile's
// listener, so it holds none of its device sessions.
var ErrListenerNotLocal = errors.New("protocol listener is not running")

// Command dispatches through the package that owns the online session. A
// nonempty correlationId waits for matching, successfully ingested ingress;
// packages without correlation support return an explicit sent status.
func (r *Listeners) Command(ctx context.Context, tenant, profileID, deviceID string, command map[string]any) (map[string]any, error) {
	r.mu.Lock()
	h := r.hosts[listenerKey(tenant, profileID)]
	r.mu.Unlock()
	if h == nil {
		return nil, ErrListenerNotLocal
	}
	requestedDevice := deviceID
	var child *model.ManagedDevice
	if d, e := r.repo.GetManagedDevice(ctx, tenant, deviceID); e == nil && d.GatewayID != "" {
		child = &d
		deviceID = d.GatewayID
	}
	h.mu.Lock()
	sessions := make([]*listenerSession, 0, len(h.sessions))
	if active := h.identified[deviceID]; active != nil {
		sessions = append(sessions, active)
	} else {
		for _, s := range h.sessions {
			sessions = append(sessions, s)
		}
	}
	h.mu.Unlock()
	for _, s := range sessions {
		matched, result, err := r.sendSessionCommand(ctx, s, deviceID, requestedDevice, child, command)
		if !matched {
			continue
		}
		return result, err
	}
	return nil, errors.New("device has no online protocol session")
}

func (r *Listeners) sendSessionCommand(ctx context.Context, s *listenerSession, deviceID, requestedDevice string, child *model.ManagedDevice, command map[string]any) (bool, map[string]any, error) {
	s.ioMu.Lock()
	ioLocked := true
	defer func() {
		if ioLocked {
			s.ioMu.Unlock()
		}
	}()
	p := s.host.snapshot()
	var sessionDeviceID string
	matched, err := func() (bool, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || (s.deviceID != deviceID && !(s.deviceID == "" && p.ConnectionMode == "dial" && p.DeviceID == deviceID)) || deviceID == "" {
			return false, nil
		}
		if s.partial {
			return true, errors.New("device is receiving an incomplete frame; retry command")
		}
		if s.commandBusy || len(s.pending) > 0 {
			return true, errors.New("device query is in progress; wait for its response")
		}
		sessionDeviceID = s.deviceID
		s.commandBusy = true
		return true, nil
	}()
	if !matched {
		return false, nil, nil
	}
	if err != nil {
		return true, nil, err
	}
	// s.mu is unlocked before registering clearBusy, so a panic inside
	// encodeCommand or write never self-deadlocks on s.mu.
	defer func() {
		s.mu.Lock()
		s.commandBusy = false
		s.commandChild = nil
		s.childRelease = model.ProtocolRelease{}
		s.mu.Unlock()
	}()
	if _, err := r.device(ctx, p, deviceID, ""); err != nil {
		return true, nil, err
	}
	release, stateSnapshot, err := s.prepareRelease(ctx, p)
	if err != nil {
		return true, nil, err
	}
	response, childRelease, err := s.encodeCommand(ctx, p, release, stateSnapshot, sessionDeviceID, child, command)
	if err != nil {
		return true, nil, err
	}
	wire, err := hex.DecodeString(response.Reply)
	if err != nil || len(wire) == 0 || (s.conn == nil && len(wire) > 65507) {
		return true, nil, errors.New("protocol command bytes are empty or invalid")
	}
	id := response.CorrelationID
	if command["_scheduled"] == true && id == "" {
		return true, nil, errors.New("scheduled query requires response correlation")
	}
	if len(id) > 256 {
		return true, nil, errors.New("protocol command correlation id is too long")
	}
	ch := make(chan commandResult, 1)
	if err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return errors.New("device session closed")
		}
		if _, exists := s.pending[id]; id != "" && exists {
			return errors.New("duplicate protocol command correlation id")
		}
		if id != "" {
			s.pending[id] = ch
		}
		if child != nil {
			s.commandChild = child
			s.childRelease = childRelease
		}
		return nil
	}(); err != nil {
		return true, nil, err
	}
	if err := s.write(wire); err != nil {
		if id != "" {
			s.mu.Lock()
			if s.pending[id] == ch {
				delete(s.pending, id)
			}
			s.mu.Unlock()
		}
		s.close()
		return true, nil, err
	}
	s.mu.Lock()
	s.state = append(json.RawMessage(nil), response.State...)
	version, protocolID := s.release.Version, s.release.ProtocolID
	s.mu.Unlock()
	if id == "" {
		return true, map[string]any{"status": "sent", "protocolId": protocolID, "protocolVersion": version, "deviceId": requestedDevice}, nil
	}
	ioLocked = false
	s.ioMu.Unlock()
	waitCtx, cancel := context.WithTimeout(ctx, profileTimeout(p))
	defer cancel()
	defer func() {
		s.mu.Lock()
		if s.pending[id] == ch {
			delete(s.pending, id)
		}
		s.mu.Unlock()
	}()
	select {
	case result := <-ch:
		return true, result.value, result.err
	case <-waitCtx.Done():
		s.close() // Late responses must never satisfy a later query on this connection.
		return true, nil, fmt.Errorf("wait protocol command reply: %w", waitCtx.Err())
	}
}
