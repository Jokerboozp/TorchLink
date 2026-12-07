package config

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// VideoConfig holds the deployment side of the optional camera live module.
// An empty MediaAPIURL means the media service is not deployed; the rest of
// the platform, including basic camera management, never depends on it.
type VideoConfig struct {
	MediaAPIURL      string
	MediaSecret      string
	MediaServerID    string
	HookSecret       string
	CredentialKey    []byte
	CredentialKeyID  string
	AllowedCIDRs     []*net.IPNet
	DeniedCIDRs      []*net.IPNet
	AllowedPorts     map[int]bool
	HLSPublicPath    string
	LeaseTTL         time.Duration
	IdleGrace        time.Duration
	StartTimeout     time.Duration
	MaxSessions      int
	MaxSourceStreams int
	Transcode        bool
	MaxTranscodes    int
	GB28181          GB28181Config
	// Standbys are further media servers; the module uses the first healthy
	// server in the order primary, standbys (see video.failoverMedia).
	Standbys []MediaEndpoint
	loadErr  error
}

// MediaEndpoint is a standby media server: its API origin, the server ID it
// reports in hooks, and the address GB28181 devices send RTP to.
type MediaEndpoint struct {
	URL     string
	ID      string
	MediaIP string
}

// GB28181Config is the platform's SIP server for GB/T 28181 devices. It runs
// with the live module; a problem here only affects GB28181 cameras.
type GB28181Config struct {
	Enabled bool
	// ServerID is the platform's 20-digit SIP ID; Domain the 10-digit realm.
	ServerID string
	Domain   string
	// Listen is the UDP/TCP listen address; SIPPort the port devices use.
	Listen  string
	SIPPort int
	// SIPHost is the address devices reach the platform at (Contact). Empty
	// uses the local address that routes to each device.
	SIPHost string
	// MediaIP is the media server address devices send RTP to.
	MediaIP string
	loadErr error
}

// Deployed reports whether the media service was configured for this API.
func (c VideoConfig) Deployed() bool { return c.MediaAPIURL != "" }

func videoBool(name string, fallback bool, errs *[]error) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s=%q: must be true or false", name, raw))
		return fallback
	}
	return v
}

func videoInt(name string, fallback int, allowZero bool, errs *[]error) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		*errs = append(*errs, fmt.Errorf("%s=%q: must be a non-negative integer", name, raw))
		return fallback
	}
	if v == 0 && !allowZero {
		return fallback
	}
	return v
}

func videoDuration(name string, fallback time.Duration, allowZero bool, errs *[]error) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		if _, numeric := strconv.ParseFloat(raw, 64); numeric == nil {
			*errs = append(*errs, fmt.Errorf("%s=%q: needs a unit, such as 90s or 5m", name, raw))
		} else {
			*errs = append(*errs, fmt.Errorf("%s=%q: must be a duration such as 90s or 5m", name, raw))
		}
		return fallback
	}
	if v < 0 || (v == 0 && !allowZero) {
		*errs = append(*errs, fmt.Errorf("%s=%q: must be a valid duration", name, raw))
		return fallback
	}
	return v
}

func loadVideo() VideoConfig {
	var videoErrs, gbErrs []error
	cfg := VideoConfig{
		MediaAPIURL:      trimURL(os.Getenv("IOT_VIDEO_MEDIA_API_URL")),
		MediaSecret:      strings.TrimSpace(os.Getenv("IOT_VIDEO_MEDIA_SECRET")),
		MediaServerID:    get("IOT_VIDEO_MEDIA_SERVER_ID", "torchlink-media-1"),
		HookSecret:       strings.TrimSpace(os.Getenv("IOT_VIDEO_HOOK_SECRET")),
		HLSPublicPath:    strings.TrimRight(get("IOT_VIDEO_HLS_PUBLIC_PATH", "/media/hls"), "/"),
		LeaseTTL:         videoDuration("IOT_VIDEO_SESSION_LEASE", 45*time.Second, false, &videoErrs),
		IdleGrace:        videoDuration("IOT_VIDEO_IDLE_GRACE", 20*time.Second, true, &videoErrs),
		StartTimeout:     videoDuration("IOT_VIDEO_START_TIMEOUT", 15*time.Second, false, &videoErrs),
		MaxSessions:      videoInt("IOT_VIDEO_MAX_SESSIONS", 64, false, &videoErrs),
		MaxSourceStreams: videoInt("IOT_VIDEO_MAX_SOURCE_STREAMS", 32, false, &videoErrs),
		Transcode:        videoBool("IOT_VIDEO_TRANSCODE_ENABLED", false, &videoErrs),
		MaxTranscodes:    videoInt("IOT_VIDEO_TRANSCODE_MAX", 2, true, &videoErrs),
		AllowedPorts:     map[int]bool{},
	}
	cfg.GB28181 = GB28181Config{
		Enabled:  videoBool("IOT_GB28181_ENABLED", true, &gbErrs),
		ServerID: get("IOT_GB28181_SERVER_ID", "34020000002000000001"),
		Domain:   strings.TrimSpace(os.Getenv("IOT_GB28181_DOMAIN")),
		SIPPort:  videoInt("IOT_GB28181_SIP_PORT", 5060, true, &gbErrs),
		SIPHost:  strings.TrimSpace(os.Getenv("IOT_GB28181_SIP_HOST")),
		MediaIP:  strings.TrimSpace(os.Getenv("IOT_GB28181_MEDIA_IP")),
		loadErr:  errors.Join(gbErrs...),
	}
	if cfg.GB28181.Domain == "" && len(cfg.GB28181.ServerID) >= 10 {
		cfg.GB28181.Domain = cfg.GB28181.ServerID[:10]
	}
	cfg.GB28181.Listen = ":" + strconv.Itoa(cfg.GB28181.SIPPort)
	if cfg.GB28181.MediaIP == "" {
		// Devices usually reach the media server at the same address as browsers.
		if ips := split(os.Getenv("IOT_VIDEO_RTC_EXTERN_IP")); len(ips) > 0 {
			cfg.GB28181.MediaIP = ips[0]
		}
	}
	urls, ids, ips := split(os.Getenv("IOT_VIDEO_MEDIA_STANDBY_URLS")), split(os.Getenv("IOT_VIDEO_MEDIA_STANDBY_IDS")), split(os.Getenv("IOT_GB28181_MEDIA_STANDBY_IPS"))
	for i, raw := range urls {
		endpoint := MediaEndpoint{URL: trimURL(raw)}
		if i < len(ids) {
			endpoint.ID = ids[i]
		}
		if i < len(ips) {
			endpoint.MediaIP = ips[i]
		} else if u, err := url.Parse(endpoint.URL); err == nil && net.ParseIP(u.Hostname()) != nil {
			endpoint.MediaIP = u.Hostname()
		}
		cfg.Standbys = append(cfg.Standbys, endpoint)
	}
	if len(ids) != len(urls) {
		videoErrs = append(videoErrs, fmt.Errorf("IOT_VIDEO_MEDIA_STANDBY_IDS must name each IOT_VIDEO_MEDIA_STANDBY_URLS entry"))
	}
	if raw := strings.TrimSpace(os.Getenv("IOT_VIDEO_CREDENTIAL_KEY")); raw != "" {
		key, err := base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != 32 {
			videoErrs = append(videoErrs, fmt.Errorf("IOT_VIDEO_CREDENTIAL_KEY must be 32 random bytes encoded as standard base64"))
		} else {
			sum := sha256.Sum256(key)
			cfg.CredentialKey, cfg.CredentialKeyID = key, hex.EncodeToString(sum[:4])
		}
	}
	// Camera networks must be named explicitly; there is no implicit allow-all.
	for _, value := range split(get("IOT_VIDEO_ALLOWED_CIDRS", "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16")) {
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			videoErrs = append(videoErrs, fmt.Errorf("IOT_VIDEO_ALLOWED_CIDRS contains an invalid CIDR: %s", value))
			break
		}
		cfg.AllowedCIDRs = append(cfg.AllowedCIDRs, network)
	}
	// Denied networks win over allowed ones, so a broad camera CIDR can still
	// exclude the platform's own container network.
	for _, value := range split(get("IOT_VIDEO_DENIED_CIDRS", "")) {
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			videoErrs = append(videoErrs, fmt.Errorf("IOT_VIDEO_DENIED_CIDRS contains an invalid CIDR: %s", value))
			break
		}
		cfg.DeniedCIDRs = append(cfg.DeniedCIDRs, network)
	}
	for _, value := range split(get("IOT_VIDEO_ALLOWED_PORTS", "80,443,554,8000,8080,8554,8899,10554,2020,5000,37777")) {
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			videoErrs = append(videoErrs, fmt.Errorf("IOT_VIDEO_ALLOWED_PORTS contains an invalid port: %s", value))
			break
		}
		cfg.AllowedPorts[port] = true
	}
	cfg.loadErr = errors.Join(videoErrs...)
	return cfg
}

// Problem reports a deployment configuration error. It is deliberately not
// part of Config.Validate: a broken optional module is reported as a module
// state and must not stop the API or other business interfaces.
func (c VideoConfig) Problem() error {
	if !c.Deployed() {
		return nil
	}
	if c.loadErr != nil {
		return c.loadErr
	}
	u, err := url.Parse(c.MediaAPIURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("IOT_VIDEO_MEDIA_API_URL must be an HTTP(S) origin without credentials")
	}
	var problems []string
	if len(c.MediaSecret) < 24 || insecurePlaceholder(c.MediaSecret) {
		problems = append(problems, "IOT_VIDEO_MEDIA_SECRET must be at least 24 random characters")
	}
	if len(c.HookSecret) < 24 || insecurePlaceholder(c.HookSecret) {
		problems = append(problems, "IOT_VIDEO_HOOK_SECRET must be at least 24 random characters")
	}
	if len(c.CredentialKey) != 32 {
		problems = append(problems, "IOT_VIDEO_CREDENTIAL_KEY is required when the video module is deployed")
	}
	if !strings.HasPrefix(c.HLSPublicPath, "/") || strings.ContainsAny(c.HLSPublicPath, "?#") {
		problems = append(problems, "IOT_VIDEO_HLS_PUBLIC_PATH must be an absolute path such as /media/hls")
	}
	if c.LeaseTTL < 15*time.Second || c.LeaseTTL > 5*time.Minute {
		problems = append(problems, "IOT_VIDEO_SESSION_LEASE must be between 15s and 5m")
	}
	if c.IdleGrace < 0 || c.IdleGrace > 10*time.Minute {
		problems = append(problems, "IOT_VIDEO_IDLE_GRACE must be between 0 and 10m")
	}
	if c.MaxTranscodes > 64 || c.MaxSessions > 10000 || c.MaxSourceStreams > 1000 {
		problems = append(problems, "video limits are out of range")
	}
	seen := map[string]bool{c.MediaServerID: true}
	for _, standby := range c.Standbys {
		u, err := url.Parse(standby.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			problems = append(problems, "IOT_VIDEO_MEDIA_STANDBY_URLS must be HTTP(S) origins without credentials")
		}
		if standby.ID == "" || seen[standby.ID] {
			problems = append(problems, "each media server needs its own IOT_VIDEO_MEDIA_STANDBY_IDS entry")
		}
		seen[standby.ID] = true
		if standby.MediaIP != "" && net.ParseIP(standby.MediaIP) == nil {
			problems = append(problems, "IOT_GB28181_MEDIA_STANDBY_IPS must be IP addresses")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid video module configuration: %s", strings.Join(problems, "; "))
	}
	return nil
}

var gbCode = regexp.MustCompile(`^[0-9]+$`)

// Problem reports a GB28181 configuration error. RTSP and ONVIF cameras keep
// working when it is not nil.
func (c GB28181Config) Problem() error {
	if !c.Enabled {
		return nil
	}
	if c.loadErr != nil {
		return c.loadErr
	}
	var problems []string
	if len(c.ServerID) != 20 || !gbCode.MatchString(c.ServerID) {
		problems = append(problems, "IOT_GB28181_SERVER_ID must be 20 digits")
	}
	if len(c.Domain) != 10 || !gbCode.MatchString(c.Domain) {
		problems = append(problems, "IOT_GB28181_DOMAIN must be 10 digits")
	}
	// 0 binds an ephemeral port (tests); deployments use a fixed port.
	if c.SIPPort < 0 || c.SIPPort > 65535 {
		problems = append(problems, "IOT_GB28181_SIP_PORT must be a port number")
	}
	if c.SIPHost != "" && net.ParseIP(c.SIPHost) == nil {
		problems = append(problems, "IOT_GB28181_SIP_HOST must be an IP address")
	}
	if c.MediaIP != "" && net.ParseIP(c.MediaIP) == nil {
		problems = append(problems, "IOT_GB28181_MEDIA_IP must be an IP address")
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid GB28181 configuration: %s", strings.Join(problems, "; "))
	}
	return nil
}
