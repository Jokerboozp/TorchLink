package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/ports"
)

const (
	defaultJWTSecret     = "change-me-in-production"
	defaultAdminPassword = "admin123"
)

type Config struct {
	// InstanceID names this process in metrics, leases and durable paths.
	InstanceID string
	// InstanceIDExplicit is true when IOT_INSTANCE_ID was set; only then do
	// durable per-instance paths (MQTT inbox) include the ID.
	InstanceIDExplicit bool
	// ClusterInstances is the replica count used to split rate-limit budgets (1 = single process).
	ClusterInstances int64
	// APIEmbeddedWorkers keeps parser/processor/jobs inside the api role.
	APIEmbeddedWorkers bool
	// EnabledPlugins lists enabled optional/AI plugins (comma-separated, empty = defaults).
	EnabledPlugins     []string
	AccessCoordination bool
	AccessNodeURL      string
	ProcessRole        string
	AccessGatewayURL   string
	HTTPAddr           string
	CORSAllowedOrigins []string
	DataDir            string
	// MetricsToken, when set, is the bearer token /metrics requires.
	MetricsToken string
	JWTSecret    string
	// MCPJWTSecret signs AI MCP credentials; empty derives one from JWTSecret.
	MCPJWTSecret  string
	AdminUser     string
	AdminPassword string
	AdminTenants  []string
	PostgresDSN   string
	// Postgres pool and replica tuning (see postgres.PoolOptions).
	PostgresMaxConnLifetime   time.Duration
	PostgresHealthCheckPeriod time.Duration
	PostgresConnectTimeout    time.Duration
	PostgresReadDSN           string
	PostgresMaxReplicaLag     time.Duration
	// MQTTDeviceTokenTTL is the lifetime of standard MQTT/HTTP device tokens.
	MQTTDeviceTokenTTL time.Duration
	// IngestMaxBacklog pauses new raw ingest while the parser plus storage
	// backlog exceeds it; ingest resumes below 80%. Zero disables the pause.
	IngestMaxBacklog int64
	// ProtocolListenerMaxSessions bounds concurrent peers per TCP/UDP listener.
	ProtocolListenerMaxSessions int64
	// PostgresMaxConns sizes this process's PostgreSQL pool unless the DSN sets pool_max_conns.
	PostgresMaxConns int64
	// ConsumerConcurrency is the parallel lanes per PG Bus subscription.
	ConsumerConcurrency int64
	// ConsumerMaxBlock bounds how long a dependency outage may hold a message.
	ConsumerMaxBlock time.Duration
	// ProtocolRunnerSocket is the optional protocol runner's Unix socket.
	ProtocolRunnerSocket string
	// ProtocolSandbox is "runner", "none" or empty.
	ProtocolSandbox     string
	EMQXAPIURL          string
	EMQXAPIKey          string
	EMQXAPISecret       string
	MQTTBroker          string
	MQTTUsername        string
	MQTTPassword        string
	MQTTToolUsername    string
	MQTTWebSocketURL    string
	MQTTPublicURL       string
	DeviceHTTPPublicURL string
	AIProvider          string
	AIBaseURL           string
	AIModel             string
	AIAPIKey            string
	AIChatTimeout       time.Duration
	AIBusinessTimeout   time.Duration
	// AIDailyTokenBudget caps input+output tokens per tenant per day (0: unlimited).
	AIDailyTokenBudget   int64
	AIRunsPerMinute      int64
	EmbeddingDimensions  int
	EmbeddingBatchSize   int
	EmbeddingURL         string
	EmbeddingModel       string
	EmbeddingAPIKey      string
	EmbeddingQueryPrompt string
	EmbeddingTimeout     time.Duration
	LocalAIHosts         string
	RerankURL            string
	RerankTimeout        time.Duration
	OfflineScan          time.Duration
	// DeviceSignalInterval recomputes device health signals over DeviceSignalWindow.
	DeviceSignalInterval time.Duration
	DeviceSignalWindow   time.Duration
	DeviceSignalAlarm    bool
	// InspectionScheduleInterval runs scheduled automatic smart inspections when > 0.
	InspectionScheduleInterval time.Duration
	// InspectionScheduleAt optionally runs daily smart inspection at HH:MM (CST, e.g. "02:00").
	InspectionScheduleAt string
	// AIAutoDiagnosisLevels enables opt-in automatic cloud AI alarm attribution
	// for newly raised alarms matching listed levels (e.g. CRITICAL,HIGH).
	AIAutoDiagnosisLevels []string
	ModbusAllowedCIDRs    []string
	DevMode               bool
	Retention             RetentionConfig
	Notify                NotifyConfig
	loadErr               error
}

func Load() Config {
	secretErr := ApplySecretFiles()
	parse := beginParse()
	cfg := load()
	cfg.loadErr = errors.Join(cfg.loadErr, secretErr, parse.end())
	return cfg
}

func load() Config {
	devMode, devModeErr := strictBoolValue("IOT_DEV_MODE", false)
	aiProvider := strings.ToLower(strings.TrimSpace(os.Getenv("IOT_AI_PROVIDER")))
	deepSeekAPIKey := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY"))
	if aiProvider == "" {
		aiProvider = "deepseek"
	}
	aiAPIKey := strings.TrimSpace(os.Getenv("IOT_AI_API_KEY"))
	if aiAPIKey == "" && aiProvider == "deepseek" {
		aiAPIKey = deepSeekAPIKey
	}
	instance, explicitInstance := instanceID()
	return Config{
		InstanceID:                  instance,
		InstanceIDExplicit:          explicitInstance,
		ClusterInstances:            int64Value("IOT_CLUSTER_INSTANCES", 1),
		APIEmbeddedWorkers:          boolValue("IOT_API_EMBEDDED_WORKERS", true),
		EnabledPlugins:              split(os.Getenv("IOT_ENABLED_PLUGINS")),
		AccessCoordination:          boolValue("IOT_ACCESS_COORDINATION", false),
		AccessNodeURL:               strings.TrimRight(os.Getenv("IOT_ACCESS_NODE_URL"), "/"),
		ProcessRole:                 strings.ToLower(get("IOT_PROCESS_ROLE", "combined")),
		AccessGatewayURL:            strings.TrimRight(os.Getenv("IOT_ACCESS_GATEWAY_URL"), "/"),
		HTTPAddr:                    get("IOT_HTTP_ADDR", ":8081"),
		CORSAllowedOrigins:          split(os.Getenv("IOT_CORS_ALLOWED_ORIGINS")),
		DataDir:                     get("IOT_DATA_DIR", "./data"),
		JWTSecret:                   get("IOT_JWT_SECRET", defaultJWTSecret),
		MCPJWTSecret:                os.Getenv("IOT_MCP_JWT_SECRET"),
		MetricsToken:                get("IOT_METRICS_TOKEN", ""),
		AdminUser:                   get("IOT_ADMIN_USER", "admin"),
		AdminPassword:               get("IOT_ADMIN_PASSWORD", defaultAdminPassword),
		AdminTenants:                split(get("IOT_ADMIN_TENANTS", "tenant_001")),
		PostgresDSN:                 postgresDSN(os.Getenv("IOT_POSTGRES_DSN")),
		PostgresMaxConnLifetime:     duration("IOT_POSTGRES_MAX_CONN_LIFETIME", 30*time.Minute),
		PostgresHealthCheckPeriod:   duration("IOT_POSTGRES_HEALTH_CHECK_PERIOD", 15*time.Second),
		PostgresConnectTimeout:      duration("IOT_POSTGRES_CONNECT_TIMEOUT", 5*time.Second),
		PostgresReadDSN:             postgresDSN(os.Getenv("IOT_POSTGRES_READ_DSN")),
		PostgresMaxReplicaLag:       duration("IOT_POSTGRES_MAX_REPLICA_LAG", 5*time.Second),
		ConsumerConcurrency:         int64Value("IOT_CONSUMER_CONCURRENCY", 16),
		ConsumerMaxBlock:            duration("IOT_CONSUMER_MAX_BLOCK", 30*time.Minute),
		ProtocolRunnerSocket:        strings.TrimSpace(get("IOT_PROTOCOL_RUNNER_SOCKET", "")),
		ProtocolSandbox:             strings.ToLower(strings.TrimSpace(get("IOT_PROTOCOL_SANDBOX", ""))),
		PostgresMaxConns:            int64Value("IOT_POSTGRES_MAX_CONNS", 64),
		ProtocolListenerMaxSessions: int64Value("IOT_PROTOCOL_LISTENER_MAX_SESSIONS", 20000),
		MQTTDeviceTokenTTL:          duration("IOT_MQTT_DEVICE_TOKEN_TTL", 24*time.Hour),
		IngestMaxBacklog:            int64ValueOrZero("IOT_INGEST_MAX_BACKLOG", 50000),
		EMQXAPIURL:                  os.Getenv("IOT_EMQX_API_URL"),
		EMQXAPIKey:                  os.Getenv("IOT_EMQX_API_KEY"),
		EMQXAPISecret:               os.Getenv("IOT_EMQX_API_SECRET"),
		MQTTBroker:                  os.Getenv("IOT_MQTT_BROKER"),
		MQTTUsername:                os.Getenv("IOT_MQTT_USERNAME"),
		MQTTPassword:                os.Getenv("IOT_MQTT_PASSWORD"),
		MQTTToolUsername:            get("IOT_MQTT_TOOL_USERNAME", "admin"),
		MQTTWebSocketURL:            os.Getenv("IOT_MQTT_WEBSOCKET_PUBLIC_URL"),
		MQTTPublicURL:               os.Getenv("IOT_DEVICE_MQTT_PUBLIC_URL"),
		DeviceHTTPPublicURL:         os.Getenv("IOT_DEVICE_HTTP_PUBLIC_URL"),
		AIProvider:                  aiProvider,
		AIBaseURL:                   strings.TrimRight(os.Getenv("IOT_AI_BASE_URL"), "/"),
		AIModel:                     strings.TrimSpace(os.Getenv("IOT_AI_MODEL")),
		AIAPIKey:                    aiAPIKey,
		AIChatTimeout:               duration("IOT_AI_CHAT_TIMEOUT", 90*time.Second),
		AIBusinessTimeout:           duration("IOT_AI_BUSINESS_TIMEOUT", 4*time.Minute),
		AIDailyTokenBudget:          int64ValueOrZero("IOT_AI_DAILY_TOKEN_BUDGET", 0),
		AIRunsPerMinute:             int64ValueOrZero("IOT_AI_RUNS_PER_MINUTE", 0),
		EmbeddingDimensions:         int(int64Value("IOT_EMBEDDING_DIMENSIONS", 1024)),
		EmbeddingBatchSize:          int(int64Value("IOT_EMBEDDING_BATCH_SIZE", 10)),
		EmbeddingURL:                strings.TrimRight(strings.TrimSpace(get("IOT_EMBEDDING_URL", "http://embedding:8080/v1")), "/"),
		EmbeddingModel:              get("IOT_EMBEDDING_MODEL", "bge-m3"),
		LocalAIHosts:                get("IOT_LOCAL_AI_HOSTS", ports.DefaultLocalAIHosts),
		RerankURL:                   strings.TrimRight(strings.TrimSpace(os.Getenv("IOT_RERANK_URL")), "/"),
		RerankTimeout:               duration("IOT_RERANK_TIMEOUT", 8*time.Second),
		EmbeddingAPIKey:             strings.TrimSpace(os.Getenv("IOT_EMBEDDING_API_KEY")),
		EmbeddingQueryPrompt:        embeddingQueryPrompt(),
		EmbeddingTimeout:            duration("IOT_EMBEDDING_TIMEOUT", time.Minute),
		OfflineScan:                 duration("IOT_OFFLINE_SCAN_INTERVAL", 30*time.Second),
		DeviceSignalInterval:        duration("IOT_DEVICE_SIGNAL_INTERVAL", 10*time.Minute),
		DeviceSignalWindow:          duration("IOT_DEVICE_SIGNAL_WINDOW", 24*time.Hour),
		DeviceSignalAlarm:           boolValue("IOT_DEVICE_SIGNAL_ALARM", false),
		InspectionScheduleInterval:  duration("IOT_INSPECTION_SCHEDULE_INTERVAL", 0),
		InspectionScheduleAt:        strings.TrimSpace(os.Getenv("IOT_INSPECTION_SCHEDULE_AT")),
		AIAutoDiagnosisLevels:       split(os.Getenv("IOT_AI_AUTO_DIAGNOSIS_LEVELS")),
		ModbusAllowedCIDRs:          split(get("IOT_MODBUS_ALLOWED_CIDRS", "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,127.0.0.0/8,fc00::/7,::1/128")),
		DevMode:                     devMode,
		Retention:                   loadRetention(),
		Notify:                      loadNotify(),
		loadErr:                     devModeErr,
	}
}

func (c Config) Validate() error {
	if c.loadErr != nil {
		return c.loadErr
	}
	if c.Notify.loadErr != nil {
		return c.Notify.loadErr
	}
	if c.Retention.Enabled || c.Retention.retentionError != nil {
		if err := c.Retention.Validate(); err != nil {
			return err
		}
	}
	if c.AccessCoordination && (c.PostgresDSN == "" || c.AccessNodeURL == "") {
		return fmt.Errorf("access coordination requires PostgreSQL and IOT_ACCESS_NODE_URL")
	}
	if err := c.validateRole(); err != nil {
		return err
	}
	if c.ConsumerMaxBlock < 0 || c.ConsumerMaxBlock > 24*time.Hour {
		return fmt.Errorf("IOT_CONSUMER_MAX_BLOCK must be between 0 and 24h (0 uses the default 30m)")
	}
	if c.ConsumerConcurrency < 0 || c.ConsumerConcurrency > 64 {
		return fmt.Errorf("IOT_CONSUMER_CONCURRENCY must be between 1 and 64 (0 uses the default 16)")
	}
	if c.PostgresMaxConns < 0 || c.PostgresMaxConns > 1000 {
		return fmt.Errorf("IOT_POSTGRES_MAX_CONNS must be between 1 and 1000 (0 uses the default 64)")
	}
	if c.MQTTDeviceTokenTTL != 0 && (c.MQTTDeviceTokenTTL < time.Minute || c.MQTTDeviceTokenTTL > 30*24*time.Hour) {
		return fmt.Errorf("IOT_MQTT_DEVICE_TOKEN_TTL must be between 1m and 720h")
	}
	if c.IngestMaxBacklog < 0 {
		return fmt.Errorf("IOT_INGEST_MAX_BACKLOG must not be negative (0 disables ingest backpressure)")
	}
	if c.ProtocolListenerMaxSessions < 0 || c.ProtocolListenerMaxSessions > 100000 {
		return fmt.Errorf("IOT_PROTOCOL_LISTENER_MAX_SESSIONS must be between 1 and 100000 (0 uses the default 20000)")
	}
	if c.Runs(ComponentManagement) && !c.DevMode && c.PostgresDSN == "" {
		return fmt.Errorf("IOT_POSTGRES_DSN is required for the persistent PostgreSQL knowledge index")
	}
	if c.Runs(ComponentManagement) && c.pluginEnabled("knowledge") && (!c.DevMode || c.PostgresDSN != "" || c.EmbeddingURL != "") {
		if c.EmbeddingURL == "" {
			return fmt.Errorf("IOT_EMBEDDING_URL is required for the PostgreSQL knowledge index")
		}
		if u, err := url.Parse(c.EmbeddingURL); err != nil || (u.Scheme != "https" && !ports.LocalAIEndpoint(c.EmbeddingURL, c.LocalAIHosts)) || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("IOT_EMBEDDING_URL must be the bundled vector service (IOT_LOCAL_AI_HOSTS) or an HTTPS external API URL without credentials or query")
		}
	}
	if c.RerankURL != "" && !ports.LocalAIEndpoint(c.RerankURL, c.LocalAIHosts) {
		if u, err := url.Parse(c.RerankURL); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return fmt.Errorf("IOT_RERANK_URL must be the bundled rerank service (IOT_LOCAL_AI_HOSTS) or an HTTPS URL")
		}
	}
	if (c.EmbeddingDimensions != 0 && (c.EmbeddingDimensions < 1 || c.EmbeddingDimensions > 2000)) || (c.EmbeddingBatchSize != 0 && (c.EmbeddingBatchSize < 1 || c.EmbeddingBatchSize > 100)) {
		return fmt.Errorf("embedding dimensions must be 1..2000 and batch size 1..100")
	}
	for _, origin := range []string{c.AccessGatewayURL, c.AccessNodeURL} {
		if origin == "" {
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("gateway/node URL must be an HTTP(S) origin without credentials")
		}
	}
	if c.InspectionScheduleAt != "" {
		if _, _, err := ParseDailyHHMM(c.InspectionScheduleAt); err != nil {
			return fmt.Errorf("IOT_INSPECTION_SCHEDULE_AT must be HH:MM (00:00..23:59): %w", err)
		}
	}
	if c.ProtocolSandbox != "" && c.ProtocolSandbox != "runner" && c.ProtocolSandbox != "none" {
		return fmt.Errorf("IOT_PROTOCOL_SANDBOX must be runner or none")
	}
	if c.ProtocolSandbox == "runner" && c.ProtocolRunnerSocket == "" {
		return fmt.Errorf("IOT_PROTOCOL_SANDBOX=runner requires IOT_PROTOCOL_RUNNER_SOCKET")
	}
	if c.DevMode {
		return nil
	}
	var invalid []string
	if c.JWTSecret == defaultJWTSecret || len(c.JWTSecret) < 32 || insecurePlaceholder(c.JWTSecret) {
		invalid = append(invalid, "IOT_JWT_SECRET must be explicitly set to at least 32 characters and must not be a placeholder")
	}
	if c.AdminPassword == "" || c.AdminPassword == defaultAdminPassword {
		invalid = append(invalid, "IOT_ADMIN_PASSWORD must be explicitly set and must not use the default password")
	}
	if c.MCPJWTSecret != "" && (len(c.MCPJWTSecret) < 32 || c.MCPJWTSecret == c.JWTSecret || insecurePlaceholder(c.MCPJWTSecret)) {
		invalid = append(invalid, "IOT_MCP_JWT_SECRET must be at least 32 characters, differ from IOT_JWT_SECRET and not be a placeholder")
	}
	if c.MetricsToken != "" && (len(c.MetricsToken) < 32 || insecurePlaceholder(c.MetricsToken)) {
		invalid = append(invalid, "IOT_METRICS_TOKEN must be at least 32 characters and not be a placeholder")
	}
	if len(invalid) > 0 {
		return fmt.Errorf("invalid production security configuration: %s", strings.Join(invalid, "; "))
	}
	return nil
}

func (c Config) pluginEnabled(id string) bool {
	if len(c.EnabledPlugins) == 0 {
		return true
	}
	hasPositive := false
	explicitlyAllowed := false
	for _, raw := range c.EnabledPlugins {
		item := strings.ToLower(strings.TrimSpace(raw))
		if item == "" {
			continue
		}
		if strings.HasPrefix(item, "-") {
			if strings.TrimPrefix(item, "-") == id {
				return false
			}
			continue
		}
		hasPositive = true
		if item == id {
			explicitlyAllowed = true
		}
	}
	if hasPositive {
		return explicitlyAllowed
	}
	return true
}

func strictBoolValue(name string, fallback bool) (bool, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("invalid configuration: %s must be true or false", name)
	}
	return parsed, nil
}

func insecurePlaceholder(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	for _, marker := range []string{"change-me", "change-this", "replace_me", "replace-me", "local-iot-", "public-change-me"} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

// embeddingQueryPrompt reads IOT_EMBEDDING_QUERY_INSTRUCTION. Empty keeps the
// empty instruction, "none" explicitly disables the prefix, and a
// literal \n is accepted so the value fits on one env-file line.
func embeddingQueryPrompt() string {
	value := os.Getenv("IOT_EMBEDDING_QUERY_INSTRUCTION")
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return ""
	case "none":
		return ""
	}
	return strings.ReplaceAll(value, `\n`, "\n")
}

func get(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
func split(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	values := strings.Split(v, ",")
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// Typed configuration values: an unset (empty) variable takes the default;
// a value that cannot be parsed is reported by Validate instead of silently
// falling back, so a typo such as "yes" or "90" (no unit) stops the start.
type parseErrors struct {
	mu   sync.Mutex
	errs []error
}

var (
	parseMu      sync.Mutex
	activeParser *parseErrors
)

// beginParse collects the parse errors of one Load; Loads are serialized.
func beginParse() *parseErrors {
	parseMu.Lock()
	activeParser = &parseErrors{}
	return activeParser
}

func (p *parseErrors) end() error {
	activeParser = nil
	parseMu.Unlock()
	return errors.Join(p.errs...)
}

func invalidValue(name, value, want string) {
	if p := activeParser; p != nil {
		p.mu.Lock()
		p.errs = append(p.errs, fmt.Errorf("%s=%q: %s", name, value, want))
		p.mu.Unlock()
	}
}

func boolValue(name string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		invalidValue(name, raw, "must be true or false")
		return fallback
	}
	return v
}

// int64Value reads a positive integer; zero keeps the default.
func int64Value(name string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		invalidValue(name, raw, "must be a non-negative integer")
		return fallback
	}
	if v == 0 {
		return fallback
	}
	return v
}

// int64ValueOrZero is int64Value for settings where 0 means "off".
func int64ValueOrZero(name string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		invalidValue(name, raw, "must be a non-negative integer")
		return fallback
	}
	return v
}

func duration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		if _, numeric := strconv.ParseFloat(raw, 64); numeric == nil {
			invalidValue(name, raw, "needs a unit, such as 90s or 5m")
		} else {
			invalidValue(name, raw, "must be a duration such as 90s or 5m")
		}
		return fallback
	}
	if v == 0 && name == "IOT_INSPECTION_SCHEDULE_INTERVAL" {
		return 0
	}
	if v <= 0 {
		invalidValue(name, raw, "must be a positive duration such as 90s or 5m")
		return fallback
	}
	return v
}

// ParseDailyHHMM parses a 24-hour clock string "HH:MM" (00:00..23:59).
func ParseDailyHHMM(raw string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, 0, fmt.Errorf("invalid time %q", raw)
	}
	hour, err1 := strconv.Atoi(parts[0])
	minute, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("invalid time %q", raw)
	}
	return hour, minute, nil
}
