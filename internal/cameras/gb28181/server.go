package gb28181

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// Config configures the embedded GB/T 28181 SIP signaling server.
type Config struct {
	SIPID           string
	SIPDomain       string
	SIPHost         string
	SIPPort         int
	DefaultPassword string
}

// DeviceAuth resolves a registered GB/T 28181 device's expected password and enabled status.
type DeviceAuth struct {
	Allowed  bool
	Password string
}

// Callbacks bridges SIP signaling events into the FirePulse cameras domain service.
type Callbacks struct {
	LookupDevice func(ctx context.Context, gbDeviceID string) (DeviceAuth, error)
	OnRegister   func(ctx context.Context, gbDeviceID, remoteIP string, remotePort int, online bool)
	OnHeartbeat  func(ctx context.Context, gbDeviceID, remoteIP string, remotePort int)
	OnCatalog    func(ctx context.Context, gbDeviceID, remoteIP string, channels []CatalogChannel)
}

type playDialog struct {
	StreamID    string
	GBDeviceID  string
	GBChannelID string
	RemoteAddr  string
	Transport   string
	CallID      string
	FromURI     sip.Uri
	FromTag     string
	ToURI       sip.Uri
	ToTag       string
	CSeq        uint32
}

type nonceEntry struct {
	expires time.Time
}

// Server implements the GB/T 28181 SIP signaling subset required for device
// registration, heartbeat, catalog discovery, and on-demand live play.
type Server struct {
	cfg       Config
	callbacks Callbacks
	log       *slog.Logger

	ua     *sipgo.UserAgent
	srv    *sipgo.Server
	client *sipgo.Client

	snSeq   atomic.Uint32
	ssrcSeq atomic.Uint32

	mu            sync.Mutex
	nonces        map[string]nonceEntry
	transports    map[string]string // gbDeviceID -> "UDP" | "TCP"
	dialogs       map[string]*playDialog
	recordWaiters map[string]chan recordBatch
}

type recordBatch struct {
	sumNum int
	items  []RecordItem
}

func NewServer(cfg Config, cb Callbacks, log *slog.Logger) (*Server, error) {
	if cfg.SIPID == "" {
		return nil, errors.New("GB/T 28181 SIPID is required")
	}
	if cfg.SIPDomain == "" && len(cfg.SIPID) >= 10 {
		cfg.SIPDomain = cfg.SIPID[:10]
	}
	if cfg.SIPPort <= 0 {
		cfg.SIPPort = 5060
	}
	if log == nil {
		log = slog.Default()
	}
	uaOpts := []sipgo.UserAgentOption{
		sipgo.WithUserAgent("FirePulse-GB28181/1.0"),
	}
	if cfg.SIPHost != "" {
		uaOpts = append(uaOpts, sipgo.WithUserAgentHostname(cfg.SIPHost))
	}
	ua, err := sipgo.NewUA(uaOpts...)
	if err != nil {
		return nil, fmt.Errorf("init sip ua: %w", err)
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("init sip server: %w", err)
	}
	clientOpts := []sipgo.ClientOption{}
	if cfg.SIPHost != "" {
		clientOpts = append(clientOpts, sipgo.WithClientHostname(cfg.SIPHost))
	}
	clientOpts = append(clientOpts, sipgo.WithClientPort(cfg.SIPPort))
	client, err := sipgo.NewClient(ua, clientOpts...)
	if err != nil {
		_ = srv.Close()
		_ = ua.Close()
		return nil, fmt.Errorf("init sip client: %w", err)
	}
	s := &Server{
		cfg:           cfg,
		callbacks:     cb,
		log:           log,
		ua:            ua,
		srv:           srv,
		client:        client,
		nonces:        map[string]nonceEntry{},
		transports:    map[string]string{},
		dialogs:       map[string]*playDialog{},
		recordWaiters: map[string]chan recordBatch{},
	}
	srv.OnRegister(s.handleRegister)
	srv.OnMessage(s.handleMessage)
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	})
	return s, nil
}

// Start launches UDP and TCP SIP listeners until ctx is cancelled.
func (s *Server) Start(ctx context.Context) {
	addr := fmt.Sprintf("0.0.0.0:%d", s.cfg.SIPPort)
	go func() {
		if err := s.srv.ListenAndServe(ctx, "udp", addr); err != nil && ctx.Err() == nil {
			s.log.Warn("gb28181 udp sip listener stopped", "addr", addr, "error", err)
		}
	}()
	go func() {
		if err := s.srv.ListenAndServe(ctx, "tcp", addr); err != nil && ctx.Err() == nil {
			s.log.Warn("gb28181 tcp sip listener stopped", "addr", addr, "error", err)
		}
	}()
	s.log.Info("gb28181 sip server listening", "addr", addr, "sipId", s.cfg.SIPID, "domain", s.cfg.SIPDomain)
}

// Close sends BYE to all active live-play dialogs and closes the SIP user agent.
func (s *Server) Close() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.dialogs))
	for id := range s.dialogs {
		ids = append(ids, id)
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, id := range ids {
		_ = s.StopPlay(ctx, id)
	}
	_ = s.client.Close()
	_ = s.srv.Close()
	_ = s.ua.Close()
}

const maxPendingNonces = 4096

func (s *Server) issueNonce() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.nonces {
		if now.After(v.expires) {
			delete(s.nonces, k)
		}
	}
	if len(s.nonces) >= maxPendingNonces {
		return "", false
	}
	nonce := randomHex(16)
	s.nonces[nonce] = nonceEntry{expires: now.Add(2 * time.Minute)}
	return nonce, true
}

func (s *Server) consumeNonce(nonce string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.nonces[nonce]
	if !ok {
		return false
	}
	delete(s.nonces, nonce)
	return time.Now().Before(entry.expires)
}

func parseSourceHostPort(req *sip.Request) (string, int) {
	src := strings.TrimSpace(req.Source())
	if host, portStr, err := net.SplitHostPort(src); err == nil {
		port, _ := strconv.Atoi(portStr)
		return host, port
	}
	if via := req.Via(); via != nil && via.Host != "" {
		port := via.Port
		if port <= 0 {
			port = 5060
		}
		return via.Host, port
	}
	return "", 0
}

func (s *Server) handleRegister(req *sip.Request, tx sip.ServerTransaction) {
	from := req.From()
	if from == nil || strings.TrimSpace(from.Address.User) == "" {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusBadRequest, "Missing From User", nil))
		return
	}
	deviceID := strings.TrimSpace(from.Address.User)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var authInfo DeviceAuth
	if s.callbacks.LookupDevice != nil {
		info, err := s.callbacks.LookupDevice(ctx, deviceID)
		if err != nil {
			s.log.Warn("gb28181 lookup device failed", "deviceId", deviceID, "error", err)
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusInternalServerError, "Server Error", nil))
			return
		}
		authInfo = info
	}
	if !authInfo.Allowed {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusForbidden, "Unregistered Device", nil))
		return
	}
	password := authInfo.Password
	if password == "" {
		password = s.cfg.DefaultPassword
	}

	if password != "" {
		sendChallenge := func() {
			nonce, ok := s.issueNonce()
			if !ok {
				_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusServiceUnavailable, "Too Many Pending Auth Challenges", nil))
				return
			}
			res := sip.NewResponseFromRequest(req, sip.StatusUnauthorized, "Unauthorized", nil)
			res.AppendHeader(sip.NewHeader("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s",nonce="%s",algorithm=MD5`, s.cfg.SIPDomain, nonce)))
			_ = tx.Respond(res)
		}
		authHdrs := req.GetHeaders("Authorization")
		if len(authHdrs) == 0 {
			sendChallenge()
			return
		}
		authVal := authHdrs[0].Value()
		parsed := ParseDigestHeader(authVal)
		nonce := parsed["nonce"]
		if !s.consumeNonce(nonce) || !VerifyDigestAuth("REGISTER", authVal, deviceID, s.cfg.SIPDomain, password, nonce) {
			sendChallenge()
			return
		}
	}

	expires := 3600
	if hdrs := req.GetHeaders("Expires"); len(hdrs) > 0 {
		if v, err := strconv.Atoi(strings.TrimSpace(hdrs[0].Value())); err == nil && v >= 0 {
			expires = v
		}
	}
	remoteIP, remotePort := parseSourceHostPort(req)
	transport := strings.ToUpper(strings.TrimSpace(req.Transport()))
	if transport == "" {
		transport = "UDP"
	}
	s.mu.Lock()
	s.transports[deviceID] = transport
	s.mu.Unlock()

	res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
	res.AppendHeader(sip.NewHeader("Date", time.Now().Format("2006-01-02T15:04:05.000")))
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	_ = tx.Respond(res)

	online := expires > 0
	if s.callbacks.OnRegister != nil {
		s.callbacks.OnRegister(ctx, deviceID, remoteIP, remotePort, online)
	}
	if online && remoteIP != "" && remotePort > 0 {
		go func() {
			qCtx, qCancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer qCancel()
			_ = s.QueryCatalog(qCtx, deviceID, remoteIP, remotePort)
		}()
	}
}

func (s *Server) handleMessage(req *sip.Request, tx sip.ServerTransaction) {
	_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	body := req.Body()
	if len(body) == 0 {
		return
	}
	env, err := DecodeMANSCDP(body)
	if err != nil {
		s.log.Debug("gb28181 ignore non-xml message", "error", err)
		return
	}
	remoteIP, remotePort := parseSourceHostPort(req)
	deviceID := env.DeviceID
	if deviceID == "" && req.From() != nil {
		deviceID = strings.TrimSpace(req.From().Address.User)
	}
	if deviceID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	switch strings.ToLower(env.CmdType) {
	case "keepalive":
		if s.callbacks.OnHeartbeat != nil {
			s.callbacks.OnHeartbeat(ctx, deviceID, remoteIP, remotePort)
		}
	case "catalog":
		if s.callbacks.OnCatalog != nil && len(env.DeviceList) > 0 {
			s.callbacks.OnCatalog(ctx, deviceID, remoteIP, env.DeviceList)
		}
	case "recordinfo":
		s.mu.Lock()
		ch := s.recordWaiters[env.SN]
		s.mu.Unlock()
		if ch != nil {
			select {
			case ch <- recordBatch{sumNum: env.SumNum, items: env.RecordList}:
			default:
			}
		}
	}
}

func (s *Server) deviceTransport(gbDeviceID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if tp := s.transports[gbDeviceID]; tp != "" {
		return tp
	}
	return "UDP"
}

func (s *Server) localSIPHost() string {
	if s.cfg.SIPHost != "" {
		return s.cfg.SIPHost
	}
	return "127.0.0.1"
}

func tagParams(tag string) sip.HeaderParams {
	p := sip.NewParams()
	p.Add("tag", tag)
	return p
}

func (s *Server) newSIPRequest(method sip.RequestMethod, recipient sip.Uri, transport, dest string, fromURI sip.Uri, fromTag string, toURI sip.Uri, toTag, callIDStr string, cseq uint32) *sip.Request {
	req := sip.NewRequest(method, recipient)
	req.SetTransport(transport)
	req.SetDestination(dest)
	req.AppendHeader(&sip.FromHeader{Address: fromURI, Params: tagParams(fromTag)})
	toHdr := &sip.ToHeader{Address: toURI}
	if toTag != "" {
		toHdr.Params = tagParams(toTag)
	}
	req.AppendHeader(toHdr)
	callID := sip.CallIDHeader(callIDStr)
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: method})
	req.AppendHeader(sip.NewHeader("Max-Forwards", "70"))
	return req
}

func (s *Server) sendMANSCDP(ctx context.Context, gbDeviceID, targetUser, remoteIP string, remotePort int, body []byte, actionLabel string) error {
	if remoteIP == "" || remotePort <= 0 {
		return errors.New("国标设备未记录有效注册地址")
	}
	recipient := sip.Uri{Scheme: "sip", User: targetUser, Host: remoteIP, Port: remotePort}
	fromURI := sip.Uri{Scheme: "sip", User: s.cfg.SIPID, Host: s.cfg.SIPDomain}
	toURI := sip.Uri{Scheme: "sip", User: targetUser, Host: s.cfg.SIPDomain}
	req := s.newSIPRequest(
		sip.MESSAGE, recipient, s.deviceTransport(gbDeviceID), net.JoinHostPort(remoteIP, strconv.Itoa(remotePort)),
		fromURI, randomHex(6), toURI, "", randomHex(12)+"@"+s.localSIPHost(), 1,
	)
	req.AppendHeader(sip.NewHeader("Content-Type", "Application/MANSCDP+xml"))
	req.SetBody(body)

	res, err := s.client.Do(ctx, req)
	if err != nil {
		return fmt.Errorf("发送%s失败: %w", actionLabel, err)
	}
	if res != nil && res.StatusCode >= 300 {
		return fmt.Errorf("国标设备拒绝%s: %d %s", actionLabel, res.StatusCode, res.Reason)
	}
	return nil
}

// QueryCatalog sends a GB/T 28181 Catalog query MESSAGE to discover IPC/NVR channels.
func (s *Server) QueryCatalog(ctx context.Context, gbDeviceID, remoteIP string, remotePort int) error {
	return s.sendMANSCDP(ctx, gbDeviceID, gbDeviceID, remoteIP, remotePort, buildCatalogQueryXML(gbDeviceID, s.snSeq.Add(1)), "国标目录查询")
}

// NextSSRC allocates the next 10-digit GB/T 28181 live-play SSRC and its uint32 value.
func (s *Server) NextSSRC() (string, uint32) {
	str := FormatSSRC(s.cfg.SIPDomain, s.ssrcSeq.Add(1))
	n, _ := strconv.ParseUint(str, 10, 32)
	return str, uint32(n)
}

// NextPlaybackSSRC allocates the next 10-digit GB/T 28181 playback SSRC (prefix 1).
func (s *Server) NextPlaybackSSRC() (string, uint32) {
	str := FormatPlaybackSSRC(s.cfg.SIPDomain, s.ssrcSeq.Add(1))
	n, _ := strconv.ParseUint(str, 10, 32)
	return str, uint32(n)
}

// SendPTZ sends a GB/T 28181 DeviceControl PTZ SIP MESSAGE to a camera channel.
func (s *Server) SendPTZ(ctx context.Context, gbDeviceID, channelID, remoteIP string, remotePort int, cmd string, speed int) error {
	ptzHex, err := EncodePTZCommand(cmd, speed)
	if err != nil {
		return err
	}
	return s.sendMANSCDP(ctx, gbDeviceID, channelID, remoteIP, remotePort, buildPTZControlXML(channelID, ptzHex, s.snSeq.Add(1)), "国标云台控制")
}

// QueryRecordInfo queries historical recording segments from a GB/T 28181 NVR/IPC.
func (s *Server) QueryRecordInfo(ctx context.Context, gbDeviceID, channelID, remoteIP string, remotePort int, startTime, endTime string) ([]RecordItem, error) {
	sn := s.snSeq.Add(1)
	snKey := strconv.FormatUint(uint64(sn), 10)
	ch := make(chan recordBatch, 16)
	s.mu.Lock()
	s.recordWaiters[snKey] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.recordWaiters, snKey)
		s.mu.Unlock()
	}()

	if err := s.sendMANSCDP(ctx, gbDeviceID, channelID, remoteIP, remotePort, buildRecordInfoQueryXML(channelID, startTime, endTime, sn), "录像目录查询"); err != nil {
		return nil, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var collected []RecordItem
	expected := -1
	idle := time.NewTimer(2 * time.Second)
	defer idle.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return collected, nil
		case <-idle.C:
			return collected, nil
		case batch := <-ch:
			if batch.sumNum >= 0 {
				expected = batch.sumNum
			}
			collected = append(collected, batch.items...)
			if expected >= 0 && len(collected) >= expected {
				return collected, nil
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(1500 * time.Millisecond)
		}
	}
}

// StartPlayback sends SIP INVITE + ACK with s=Playback to stream a historical time window to ZLM.
func (s *Server) StartPlayback(ctx context.Context, streamID, gbDeviceID, gbChannelID, remoteIP string, remotePort int, rtpIP string, rtpPort int, tcpPassive bool, ssrc string, startUnix, endUnix int64) (string, error) {
	if ssrc == "" {
		ssrc, _ = s.NextPlaybackSSRC()
	}
	sdp := BuildPlaybackSDP(gbChannelID, rtpIP, rtpPort, tcpPassive, ssrc, startUnix, endUnix)
	return s.startInvite(ctx, streamID, gbDeviceID, gbChannelID, remoteIP, remotePort, ssrc, sdp)
}

// StartPlay sends SIP INVITE + ACK to ask a GB/T 28181 camera/NVR to push PS-over-RTP to ZLM.
func (s *Server) StartPlay(ctx context.Context, streamID, gbDeviceID, gbChannelID, remoteIP string, remotePort int, rtpIP string, rtpPort int, tcpPassive bool, ssrc string) (string, error) {
	if ssrc == "" {
		ssrc, _ = s.NextSSRC()
	}
	sdp := BuildPlaySDP(gbChannelID, rtpIP, rtpPort, tcpPassive, ssrc)
	return s.startInvite(ctx, streamID, gbDeviceID, gbChannelID, remoteIP, remotePort, ssrc, sdp)
}

func (s *Server) startInvite(ctx context.Context, streamID, gbDeviceID, gbChannelID, remoteIP string, remotePort int, ssrc string, sdp []byte) (string, error) {
	if remoteIP == "" || remotePort <= 0 {
		return "", errors.New("国标设备未记录有效注册地址")
	}
	tp := s.deviceTransport(gbDeviceID)
	dest := net.JoinHostPort(remoteIP, strconv.Itoa(remotePort))
	recipient := sip.Uri{Scheme: "sip", User: gbChannelID, Host: remoteIP, Port: remotePort}
	fromTag := randomHex(6)
	fromURI := sip.Uri{Scheme: "sip", User: s.cfg.SIPID, Host: s.cfg.SIPDomain}
	toURI := sip.Uri{Scheme: "sip", User: gbChannelID, Host: s.cfg.SIPDomain}
	callIDStr := randomHex(12) + "@" + s.localSIPHost()

	req := s.newSIPRequest(sip.INVITE, recipient, tp, dest, fromURI, fromTag, toURI, "", callIDStr, 1)
	req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@%s:%d>", s.cfg.SIPID, s.localSIPHost(), s.cfg.SIPPort)))
	req.AppendHeader(sip.NewHeader("Subject", fmt.Sprintf("%s:0,%s:0", gbChannelID, s.cfg.SIPID)))
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	req.SetBody(sdp)

	tx, err := s.client.TransactionRequest(ctx, req)
	if err != nil {
		return "", fmt.Errorf("发起国标 INVITE 失败: %w", err)
	}
	defer tx.Terminate()

	var finalRes *sip.Response
	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("等待国标点播响应超时: %w", ctx.Err())
		case <-tx.Done():
			if finalRes == nil {
				return "", errors.New("国标点播事务提前结束")
			}
		case res := <-tx.Responses():
			if res == nil {
				return "", errors.New("未收到国标点播响应")
			}
			if res.StatusCode < 200 {
				continue
			}
			finalRes = res
		}
		if finalRes != nil {
			break
		}
	}
	if finalRes.StatusCode != sip.StatusOK {
		return "", fmt.Errorf("国标设备拒绝点播: %d %s", finalRes.StatusCode, finalRes.Reason)
	}

	toTag := ""
	if toHdr := finalRes.To(); toHdr != nil && toHdr.Params != nil {
		if t, ok := toHdr.Params.Get("tag"); ok {
			toTag = t
		}
	}

	ack := s.newSIPRequest(sip.ACK, recipient, tp, dest, fromURI, fromTag, toURI, toTag, callIDStr, 1)
	if err := s.client.WriteRequest(ack); err != nil {
		return "", fmt.Errorf("发送国标 ACK 失败: %w", err)
	}

	s.mu.Lock()
	prev := s.dialogs[streamID]
	s.dialogs[streamID] = &playDialog{
		StreamID:    streamID,
		GBDeviceID:  gbDeviceID,
		GBChannelID: gbChannelID,
		RemoteAddr:  dest,
		Transport:   tp,
		CallID:      callIDStr,
		FromURI:     fromURI,
		FromTag:     fromTag,
		ToURI:       toURI,
		ToTag:       toTag,
		CSeq:        1,
	}
	s.mu.Unlock()
	if prev != nil {
		go func(d *playDialog) {
			byeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = s.sendBye(byeCtx, d)
		}(prev)
	}
	return ssrc, nil
}

// StopPlay sends SIP BYE for an active stream dialog.
func (s *Server) StopPlay(ctx context.Context, streamID string) error {
	s.mu.Lock()
	dlg, ok := s.dialogs[streamID]
	if ok {
		delete(s.dialogs, streamID)
	}
	s.mu.Unlock()
	if !ok {
		return nil
	}
	return s.sendBye(ctx, dlg)
}

func (s *Server) sendBye(ctx context.Context, dlg *playDialog) error {
	host, portStr, _ := net.SplitHostPort(dlg.RemoteAddr)
	port, _ := strconv.Atoi(portStr)
	recipient := sip.Uri{Scheme: "sip", User: dlg.GBChannelID, Host: host, Port: port}
	bye := s.newSIPRequest(sip.BYE, recipient, dlg.Transport, dlg.RemoteAddr, dlg.FromURI, dlg.FromTag, dlg.ToURI, dlg.ToTag, dlg.CallID, dlg.CSeq+1)
	_, err := s.client.Do(ctx, bye)
	return err
}
