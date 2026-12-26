package cameras

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ZLMClient talks to the optional ZLMediaKit HTTP API on the internal network.
type ZLMClient struct {
	BaseURL    string
	Secret     string
	HTTPClient *http.Client
}

func NewZLMClient(baseURL, secret string) *ZLMClient {
	return &ZLMClient{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Secret:  strings.TrimSpace(secret),
		HTTPClient: &http.Client{
			Timeout: 0, // per-request timeouts enforced via context
		},
	}
}

func (c *ZLMClient) Configured() bool {
	return c != nil && c.BaseURL != ""
}

type zlmResponse struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Port int             `json:"port"`
	Key  string          `json:"key"`
	Data json.RawMessage `json:"data"`
}

func (c *ZLMClient) endpointURL(apiPath string, params url.Values) string {
	if params == nil {
		params = url.Values{}
	}
	if c.Secret != "" {
		params.Set("secret", c.Secret)
	}
	endpoint := c.BaseURL + apiPath
	if encoded := params.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	return endpoint
}

func (c *ZLMClient) call(ctx context.Context, apiPath string, params url.Values) (zlmResponse, error) {
	if !c.Configured() {
		return zlmResponse{}, ErrMediaUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, c.endpointURL(apiPath, params), nil)
	if err != nil {
		return zlmResponse{}, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return zlmResponse{}, fmt.Errorf("请求流媒体网关失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return zlmResponse{}, err
	}
	if resp.StatusCode >= 400 {
		return zlmResponse{}, fmt.Errorf("流媒体网关返回异常状态 %d", resp.StatusCode)
	}
	var out zlmResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return zlmResponse{}, fmt.Errorf("解析流媒体网关响应失败: %w", err)
	}
	if out.Code != 0 {
		msg := strings.TrimSpace(out.Msg)
		if msg == "" {
			msg = fmt.Sprintf("code=%d", out.Code)
		}
		return out, fmt.Errorf("流媒体网关操作失败: %s", msg)
	}
	return out, nil
}

// SetServerConfig applies runtime configuration keys (e.g. rtc.externIP) to ZLMediaKit.
func (c *ZLMClient) SetServerConfig(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	params := url.Values{}
	for k, v := range values {
		params.Set(k, v)
	}
	_, err := c.call(ctx, "/index/api/setServerConfig", params)
	return err
}

// OpenRtpServer allocates an RTP receiver port in ZLMediaKit for one GB/T 28181 stream.
// tcpMode: 0=UDP, 1=TCP passive, 2=TCP active.
func (c *ZLMClient) OpenRtpServer(ctx context.Context, streamID string, tcpMode int, ssrc uint32) (int, error) {
	params := url.Values{}
	params.Set("port", "0")
	params.Set("tcp_mode", strconv.Itoa(tcpMode))
	params.Set("stream_id", streamID)
	if ssrc > 0 {
		params.Set("ssrc", strconv.FormatUint(uint64(ssrc), 10))
	}
	res, err := c.call(ctx, "/index/api/openRtpServer", params)
	if err != nil {
		return 0, err
	}
	if res.Port <= 0 {
		return 0, fmt.Errorf("流媒体网关未分配有效 RTP 端口")
	}
	return res.Port, nil
}

// CloseRtpServer closes an allocated GB/T 28181 RTP receiver.
func (c *ZLMClient) CloseRtpServer(ctx context.Context, streamID string) error {
	params := url.Values{}
	params.Set("stream_id", streamID)
	_, err := c.call(ctx, "/index/api/closeRtpServer", params)
	return err
}

// AddStreamProxy starts an on-demand pull proxy for RTSP/RTMP/HLS/FLV cameras.
func (c *ZLMClient) AddStreamProxy(ctx context.Context, app, stream, targetURL string) (string, error) {
	params := url.Values{}
	params.Set("vhost", "__defaultVhost__")
	params.Set("app", app)
	params.Set("stream", stream)
	params.Set("url", targetURL)
	params.Set("rtp_type", "0") // TCP for RTSP reliability on LAN
	params.Set("enable_hls", "0")
	params.Set("enable_mp4", "0")
	params.Set("enable_rtmp", "1")
	params.Set("enable_rtsp", "1")
	params.Set("enable_fmp4", "1")
	params.Set("auto_close", "1")
	res, err := c.call(ctx, "/index/api/addStreamProxy", params)
	if err != nil {
		return "", err
	}
	var data struct {
		Key string `json:"key"`
	}
	if len(res.Data) > 0 {
		_ = json.Unmarshal(res.Data, &data)
	}
	if data.Key != "" {
		return data.Key, nil
	}
	return res.Key, nil
}

// DelStreamProxy stops a pull proxy by key.
func (c *ZLMClient) DelStreamProxy(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	params := url.Values{}
	params.Set("key", key)
	_, err := c.call(ctx, "/index/api/delStreamProxy", params)
	return err
}

// StreamAlive checks whether app/stream currently has an active media track in ZLM.
func (c *ZLMClient) StreamAlive(ctx context.Context, app, stream string) (bool, error) {
	params := url.Values{}
	params.Set("vhost", "__defaultVhost__")
	params.Set("app", app)
	params.Set("stream", stream)
	res, err := c.call(ctx, "/index/api/getMediaList", params)
	if err != nil {
		return false, err
	}
	var items []json.RawMessage
	if len(res.Data) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(res.Data, &items); err != nil {
		return false, nil
	}
	return len(items) > 0, nil
}

// WebRTCPlay proxies a browser WebRTC SDP offer to ZLM and returns the raw JSON answer.
func (c *ZLMClient) WebRTCPlay(ctx context.Context, app, stream string, offerSDP []byte) ([]byte, int, error) {
	if !c.Configured() {
		return nil, http.StatusServiceUnavailable, ErrMediaUnavailable
	}
	params := url.Values{}
	params.Set("app", app)
	params.Set("stream", stream)
	params.Set("type", "play")
	rtcCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rtcCtx, http.MethodPost, c.endpointURL("/index/api/webrtc", params), bytes.NewReader(offerSDP))
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("WebRTC 信令转发失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	return body, resp.StatusCode, nil
}

// GetSnap requests a JPEG snapshot frame from ZLM for a stream URL (local RTSP loopback or source URL).
func (c *ZLMClient) GetSnap(ctx context.Context, targetURL string, timeoutSec int) ([]byte, error) {
	if !c.Configured() {
		return nil, ErrMediaUnavailable
	}
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	params := url.Values{}
	params.Set("url", targetURL)
	params.Set("timeout_sec", strconv.Itoa(timeoutSec))
	params.Set("expire_sec", "1")
	snapCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec+5)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(snapCtx, http.MethodGet, c.endpointURL("/index/api/getSnap", params), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("抓拍请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, err
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode >= 400 || (!strings.Contains(ct, "image/") && !bytes.HasPrefix(body, []byte{0xFF, 0xD8, 0xFF})) {
		return nil, fmt.Errorf("抓拍失败，流可能尚未就绪（status=%d）", resp.StatusCode)
	}
	return body, nil
}

// InternalStreamRTSPURL builds the loopback RTSP URL inside ZLM for getSnap on an active stream.
func (c *ZLMClient) InternalStreamRTSPURL(app, stream string) string {
	return fmt.Sprintf("rtsp://127.0.0.1:554/%s/%s", url.PathEscape(app), url.PathEscape(stream))
}

// StartRecord starts an MP4 short-clip recording on ZLMediaKit (type=1).
func (c *ZLMClient) StartRecord(ctx context.Context, app, stream string, maxSecond int) error {
	if maxSecond <= 0 {
		maxSecond = 30
	}
	params := url.Values{}
	params.Set("type", "1")
	params.Set("vhost", "__defaultVhost__")
	params.Set("app", app)
	params.Set("stream", stream)
	params.Set("max_second", strconv.Itoa(maxSecond))
	_, err := c.call(ctx, "/index/api/startRecord", params)
	return err
}

// StopRecord stops an MP4 recording on ZLMediaKit (type=1).
func (c *ZLMClient) StopRecord(ctx context.Context, app, stream string) error {
	params := url.Values{}
	params.Set("type", "1")
	params.Set("vhost", "__defaultVhost__")
	params.Set("app", app)
	params.Set("stream", stream)
	_, err := c.call(ctx, "/index/api/stopRecord", params)
	return err
}

// GetMP4RecordFiles returns MP4 file paths recorded by ZLM for one date period (YYYY-MM-DD).
func (c *ZLMClient) GetMP4RecordFiles(ctx context.Context, app, stream, period string) ([]string, error) {
	params := url.Values{}
	params.Set("vhost", "__defaultVhost__")
	params.Set("app", app)
	params.Set("stream", stream)
	if period != "" {
		params.Set("period", period)
	}
	res, err := c.call(ctx, "/index/api/getMP4RecordFile", params)
	if err != nil {
		return nil, err
	}
	var data struct {
		Paths []string `json:"paths"`
	}
	if len(res.Data) > 0 {
		_ = json.Unmarshal(res.Data, &data)
	}
	return data.Paths, nil
}

// DownloadMP4Record downloads a recorded MP4 file served under ZLM's HTTP rootPath/record.
func (c *ZLMClient) DownloadMP4Record(ctx context.Context, app, stream, period, filename string, maxBytes int64) ([]byte, error) {
	if !c.Configured() {
		return nil, ErrMediaUnavailable
	}
	if maxBytes <= 0 {
		maxBytes = 20 << 20
	}
	target := fmt.Sprintf("%s/record/%s/%s/%s/%s",
		c.BaseURL,
		url.PathEscape(app),
		url.PathEscape(stream),
		url.PathEscape(period),
		url.PathEscape(filename),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download mp4 record: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download mp4 record http %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("recorded mp4 exceeds %d bytes", maxBytes)
	}
	return data, nil
}

// InternalFLVURL builds the internal HTTP-FLV URL on ZLM for streaming proxy.
func (c *ZLMClient) InternalFLVURL(app, stream string) string {
	return fmt.Sprintf("%s/%s/%s.live.flv", c.BaseURL, url.PathEscape(app), url.PathEscape(stream))
}

// InternalWSFLVURL builds the internal WS-FLV URL on ZLM for WebSocket proxy.
func (c *ZLMClient) InternalWSFLVURL(app, stream string) string {
	base := c.BaseURL
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	return fmt.Sprintf("%s/%s/%s.live.flv", base, url.PathEscape(app), url.PathEscape(stream))
}
