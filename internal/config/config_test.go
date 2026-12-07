package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKafkaSecurityConfiguration(t *testing.T) {
	t.Setenv("IOT_KAFKA_PUBLIC_BROKERS", "kafka.example:9093, [2001:db8::1]:9093")
	t.Setenv("IOT_KAFKA_SASL_USERNAME", "service")
	t.Setenv("IOT_KAFKA_SASL_PASSWORD", "private-password")
	t.Setenv("IOT_KAFKA_SASL_MECHANISM", "scram-sha-512")
	t.Setenv("IOT_KAFKA_TLS", "true")
	t.Setenv("IOT_KAFKA_TLS_CA_FILE", "/certs/ca.pem")
	t.Setenv("IOT_KAFKA_ADMIN_URL", "https://redpanda:9644/")
	t.Setenv("IOT_KAFKA_ADMIN_USERNAME", "manager")
	t.Setenv("IOT_KAFKA_ADMIN_PASSWORD", "private-admin-password")
	cfg := Load()
	if err := cfg.validateKafkaSecurity(); err != nil {
		t.Fatal(err)
	}
	if len(cfg.KafkaPublicBrokers) != 2 || cfg.KafkaPublicBrokers[1] != "[2001:db8::1]:9093" || cfg.KafkaSASLUsername != "service" || cfg.KafkaSASLMechanism != "SCRAM-SHA-512" || !cfg.KafkaTLS || cfg.KafkaTLSCAFile != "/certs/ca.pem" || cfg.KafkaAdminURL != "https://redpanda:9644" || cfg.KafkaAdminUsername != "manager" {
		t.Fatal("Kafka security configuration was not loaded")
	}
	t.Setenv("IOT_KAFKA_TLS", "tru")
	if Load().Validate() == nil {
		t.Fatal("invalid TLS boolean silently disabled transport security")
	}
}

func TestKafkaDisabledKeepsSavedAdminCredentials(t *testing.T) {
	// setup-local --minimal clears both endpoints but retains credentials so
	// re-enabling Kafka can connect to an already initialized broker.
	cfg := Config{DevMode: true, AIHarnessURL: "http://harness:8091", KafkaAdminUsername: "saved-admin", KafkaAdminPassword: "saved-password"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled Kafka rejected saved credentials: %v", err)
	}
	cfg.KafkaBrokers = []string{"broker:9092"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("enabled Kafka accepted admin credentials without an endpoint")
	}
	cfg.KafkaAdminURL = "http://broker:9644"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("re-enabled Kafka rejected saved credentials: %v", err)
	}
}

func TestKafkaSecurityConfigurationRejectsPartialCredentials(t *testing.T) {
	for _, cfg := range []Config{
		{KafkaPublicBrokers: []string{"https://broker:9093"}}, {KafkaPublicBrokers: []string{"broker:0"}}, {KafkaPublicBrokers: []string{"private-password@broker:9093"}},
		{KafkaSASLUsername: "user"}, {KafkaSASLPassword: "private-password"}, {KafkaSASLMechanism: "PLAIN"},
		{KafkaTLSCAFile: "/certs/ca.pem"}, {KafkaAdminURL: "http://redpanda:9644"},
		{KafkaAdminURL: "http://user:private-password@redpanda:9644", KafkaAdminUsername: "admin", KafkaAdminPassword: "private-admin-password"},
	} {
		err := cfg.validateKafkaSecurity()
		if err == nil || strings.Contains(err.Error(), "private-password") || strings.Contains(err.Error(), "private-admin-password") {
			t.Fatal("invalid configuration accepted or secret exposed")
		}
	}
}

func TestLocalCapacityConfigurationAndExplicitDisable(t *testing.T) {
	t.Setenv("IOT_OPS_CAPACITY_LOCAL", "true")
	t.Setenv("IOT_CAPACITY_MODULE", "on")
	t.Setenv("IOT_OPS_CAPACITY_URL", "http://capacity:7080")
	t.Setenv("IOT_OPS_CAPACITY_TOKEN", strings.Repeat("s", 32))
	if ops := Load().Ops; !ops.CapacityLocal || ops.CapacityURL == "" || ops.CapacityToken == "" {
		t.Fatal("local capacity opt-in or configured remote service was lost")
	}
	t.Setenv("IOT_CAPACITY_MODULE", "off")
	if ops := Load().Ops; ops.CapacityLocal || ops.CapacityURL != "" || ops.CapacityToken != "" {
		t.Fatal("explicit opt-out left a capacity service enabled")
	}
	t.Setenv("IOT_CAPACITY_MODULE", "")
	t.Setenv("IOT_OPS_CAPACITY_LOCAL", "")
	if Load().Ops.CapacityLocal {
		t.Fatal("ordinary deployments must not implicitly start an in-process controller")
	}
}

func TestAIKeyFallbackIsProviderScoped(t *testing.T) {
	t.Setenv("IOT_AI_PROVIDER", "openai-compatible")
	t.Setenv("IOT_AI_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "deepseek-secret")
	if got := Load().AIAPIKey; got != "" {
		t.Fatalf("DeepSeek key leaked into generic provider config: %q", got)
	}

	t.Setenv("IOT_AI_PROVIDER", "deepseek")
	if got := Load().AIAPIKey; got != "deepseek-secret" {
		t.Fatalf("DeepSeek provider key=%q", got)
	}

	t.Setenv("IOT_AI_API_KEY", "generic-secret")
	if got := Load().AIAPIKey; got != "generic-secret" {
		t.Fatalf("generic provider key did not take precedence: %q", got)
	}
}

func TestDeepSeekKeyEnablesProviderWhenProviderIsUnset(t *testing.T) {
	t.Setenv("IOT_AI_PROVIDER", "")
	t.Setenv("IOT_AI_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "deepseek-secret")

	cfg := Load()
	if cfg.AIProvider != "deepseek" {
		t.Fatalf("AI provider=%q, want deepseek", cfg.AIProvider)
	}
	if cfg.AIAPIKey != "deepseek-secret" {
		t.Fatalf("AI API key=%q", cfg.AIAPIKey)
	}
}

func TestHarnessConfiguration(t *testing.T) {
	t.Setenv("IOT_AI_HARNESS_URL", "https://harness.example/")
	t.Setenv("IOT_AI_HARNESS_TOKEN", "service-token")
	t.Setenv("IOT_AI_HARNESS_MCP_URL", "https://api.example/mcp/harness")
	t.Setenv("IOT_AI_HARNESS_MODEL", "deepseek-chat")
	t.Setenv("IOT_AI_HARNESS_TIMEOUT", "45s")
	cfg := Load()
	if cfg.AIHarnessURL != "https://harness.example" || cfg.AIHarnessToken != "service-token" || cfg.AIHarnessMCPURL != "https://api.example/mcp/harness" || cfg.AIHarnessModel != "deepseek-chat" || cfg.AIHarnessTimeout != 45*time.Second {
		t.Fatalf("unexpected harness configuration: %#v", cfg)
	}
}

func TestAdminTenantAllowlist(t *testing.T) {
	t.Setenv("IOT_ADMIN_TENANTS", "tenant-a, tenant-b")
	cfg := Load()
	if len(cfg.AdminTenants) != 2 || cfg.AdminTenants[0] != "tenant-a" || cfg.AdminTenants[1] != "tenant-b" {
		t.Fatalf("unexpected admin tenant allowlist: %#v", cfg.AdminTenants)
	}
}

func TestProductionConfigRequiresExplicitStrongJWTSecret(t *testing.T) {
	t.Setenv("IOT_POSTGRES_DSN", "test-dsn")
	t.Setenv("IOT_AI_HARNESS_URL", testHarnessURL)
	t.Setenv("IOT_AI_HARNESS_TOKEN", strings.Repeat("h", 40))
	t.Setenv("IOT_DEV_MODE", "false")
	t.Setenv("IOT_JWT_SECRET", "")
	t.Setenv("IOT_ADMIN_PASSWORD", "")
	if err := Load().Validate(); err == nil {
		t.Fatal("production configuration accepted built-in authentication fallbacks")
	}

	t.Setenv("IOT_JWT_SECRET", strings.Repeat("j", 48))
	t.Setenv("IOT_ADMIN_PASSWORD", strings.Repeat("p", 20))
	if err := Load().Validate(); err != nil {
		t.Fatalf("production configuration rejected explicit strong secrets: %v", err)
	}
	// A dedicated Harness key must be strong and must not reuse the session key.
	t.Setenv("IOT_HARNESS_JWT_SECRET", strings.Repeat("j", 48))
	if err := Load().Validate(); err == nil {
		t.Fatal("production configuration accepted the session key as the Harness key")
	}
	t.Setenv("IOT_HARNESS_JWT_SECRET", strings.Repeat("h", 48))
	if err := Load().Validate(); err != nil {
		t.Fatalf("production configuration rejected a dedicated Harness key: %v", err)
	}
	t.Setenv("IOT_METRICS_TOKEN", "short")
	if err := Load().Validate(); err == nil {
		t.Fatal("production configuration accepted a weak metrics token")
	}
}

func TestDevelopmentConfigAllowsLocalFallbacks(t *testing.T) {
	t.Setenv("IOT_AI_HARNESS_URL", testHarnessURL)
	t.Setenv("IOT_AI_HARNESS_TOKEN", strings.Repeat("h", 40))
	t.Setenv("IOT_DEV_MODE", "true")
	t.Setenv("IOT_JWT_SECRET", "")
	t.Setenv("IOT_ADMIN_PASSWORD", "")
	if err := Load().Validate(); err != nil {
		t.Fatalf("development configuration rejected local fallbacks: %v", err)
	}
}

func TestProductionConfigRejectsPlaceholderSecretsAndInvalidMode(t *testing.T) {
	t.Setenv("IOT_DEV_MODE", "false")
	t.Setenv("IOT_JWT_SECRET", "change-this-"+strings.Repeat("j", 48))
	t.Setenv("IOT_ADMIN_PASSWORD", "replace-me-"+strings.Repeat("p", 20))
	if err := Load().Validate(); err == nil {
		t.Fatal("production configuration accepted placeholder secrets")
	}

	t.Setenv("IOT_DEV_MODE", "not-a-boolean")
	t.Setenv("IOT_JWT_SECRET", strings.Repeat("j", 48))
	t.Setenv("IOT_ADMIN_PASSWORD", strings.Repeat("p", 20))
	if err := Load().Validate(); err == nil {
		t.Fatal("configuration accepted an invalid IOT_DEV_MODE value")
	}
}

func TestExplicitConfigValueCanBeValidatedWithoutEnvironmentProvenance(t *testing.T) {
	cfg := Config{DevMode: false, PostgresDSN: "test-dsn", JWTSecret: strings.Repeat("j", 48), AdminPassword: strings.Repeat("p", 20), AIHarnessURL: testHarnessURL, AIHarnessToken: strings.Repeat("h", 40), EmbeddingURL: "https://api.example.com/v1"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("explicit configuration values were rejected: %v", err)
	}
}

func TestSplitRolesRequireSharedDependencies(t *testing.T) {
	cfg := Config{DevMode: true, ProcessRole: "api", AIHarnessURL: testHarnessURL}
	if cfg.Validate() == nil {
		t.Fatal("split mode accepted process-local storage")
	}
	cfg.PostgresDSN = "test-dsn"
	cfg.KafkaBrokers = []string{"broker:9092"}
	if cfg.Validate() == nil {
		t.Fatal("API accepted missing gateway")
	}
	cfg.AccessGatewayURL = "http://gateway:8080"
	cfg.EmbeddingURL = "https://api.example.com/v1"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.AccessGatewayURL = "http://user:password@gateway:8080"
	if cfg.Validate() == nil {
		t.Fatal("gateway URL accepted inline credentials")
	}
	cfg.AccessGatewayURL = ""
	cfg.ProcessRole = "gateway"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.ProcessRole = "other"
	if cfg.Validate() == nil {
		t.Fatal("unknown role accepted")
	}
	// Worker roles need the shared stores but not Harness.
	for _, role := range []string{RoleParser, RoleProcessor, RoleJobs} {
		worker := Config{DevMode: true, ProcessRole: role, PostgresDSN: "dsn", KafkaBrokers: []string{"b:9092"}}
		if err := worker.Validate(); err != nil {
			t.Fatal(role, err)
		}
		worker.KafkaBrokers = nil
		if worker.Validate() == nil {
			t.Fatal(role, "accepted process-local queue")
		}
	}
	if (Config{DevMode: true, ProcessRole: RoleParser, PostgresDSN: "dsn", KafkaBrokers: []string{"b:9092"}, InstanceID: "bad id!"}).Validate() == nil {
		t.Fatal("invalid instance ID accepted")
	}
}

func TestRoleComponents(t *testing.T) {
	type want struct{ access, management, parser, processor, jobs, aiRuntime bool }
	cases := map[string]struct {
		cfg  Config
		want want
	}{
		"combined":     {Config{ProcessRole: RoleCombined}, want{true, true, true, true, true, true}},
		"default":      {Config{}, want{true, true, true, true, true, true}},
		"api embedded": {Config{ProcessRole: RoleAPI, APIEmbeddedWorkers: true}, want{false, true, true, true, true, true}},
		"api only":     {Config{ProcessRole: RoleAPI}, want{false, true, false, false, false, true}},
		"gateway":      {Config{ProcessRole: RoleGateway, APIEmbeddedWorkers: true}, want{true, false, false, false, false, false}},
		"parser":       {Config{ProcessRole: RoleParser}, want{false, false, true, false, false, false}},
		"processor":    {Config{ProcessRole: RoleProcessor}, want{false, false, false, true, false, false}},
		"jobs":         {Config{ProcessRole: RoleJobs}, want{false, false, false, false, true, false}},
	}
	for name, c := range cases {
		got := want{c.cfg.Runs(ComponentAccess), c.cfg.Runs(ComponentManagement), c.cfg.Runs(ComponentParser), c.cfg.Runs(ComponentProcessor), c.cfg.Runs(ComponentJobs), c.cfg.Runs(ComponentAIRuntime)}
		if got != c.want {
			t.Errorf("%s: got %+v want %+v", name, got, c.want)
		}
	}
	t.Setenv("IOT_INSTANCE_ID", "")
	if cfg := Load(); !cfg.APIEmbeddedWorkers || cfg.InstanceIDExplicit || cfg.InstanceID == "" || !cfg.PublishExternalTopics {
		t.Fatalf("defaults must keep existing deployments unchanged: %+v", cfg)
	}
	t.Setenv("IOT_INSTANCE_ID", "gw-2")
	if cfg := Load(); cfg.InstanceID != "gw-2" || !cfg.InstanceIDExplicit {
		t.Fatal("explicit instance ID ignored")
	}
}

func TestProductionConfigAllowsCustomAdminPasswords(t *testing.T) {
	t.Setenv("IOT_POSTGRES_DSN", "test-dsn")
	t.Setenv("IOT_DEV_MODE", "false")
	t.Setenv("IOT_AI_HARNESS_URL", testHarnessURL)
	t.Setenv("IOT_AI_HARNESS_TOKEN", strings.Repeat("h", 40))
	t.Setenv("IOT_JWT_SECRET", strings.Repeat("j", 48))
	for _, password := range []string{"", "admin123", "1", "自定义密码", "a $!#'", "change-this-password"} {
		t.Run(password, func(t *testing.T) {
			t.Setenv("IOT_ADMIN_PASSWORD", password)
			cfg := Load()
			expected := password
			if expected == "" {
				expected = "admin123"
			}
			if cfg.AdminPassword != expected {
				t.Fatal("admin password was not preserved or defaulted correctly")
			}
			if err := cfg.Validate(); err != nil {
				t.Fatalf("custom admin password rejected: %v", err)
			}
		})
	}
	cfg := Load()
	cfg.AdminPassword = ""
	if err := cfg.Validate(); err == nil {
		t.Fatal("explicit empty admin password accepted")
	}
}

const testHarnessURL = "http://deepseek-harness:8091"

func TestHarnessIsRequiredExceptForAccessGateway(t *testing.T) {
	cfg := Config{DevMode: true}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "IOT_AI_HARNESS_URL") {
		t.Fatalf("combined role accepted a missing Harness: %v", err)
	}
	cfg.AIHarnessURL = "ftp://harness"
	if cfg.Validate() == nil {
		t.Fatal("non-HTTP Harness URL was accepted")
	}
	gateway := Config{DevMode: true, ProcessRole: "gateway", PostgresDSN: "dsn", KafkaBrokers: []string{"broker:9092"}}
	if err := gateway.Validate(); err != nil {
		t.Fatalf("access gateway must not require Harness: %v", err)
	}
}

func TestDefaultDeepSeekDoesNotRequireKeyAtConfigLoad(t *testing.T) {
	t.Setenv("IOT_AI_PROVIDER", "")
	t.Setenv("IOT_AI_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
	cfg := Load()
	if cfg.AIProvider != "deepseek" || cfg.AIAPIKey != "" {
		t.Fatal("first installation must select DeepSeek without a bundled chat model or key")
	}
}

func TestLoadEnvFileLocalConfiguration(t *testing.T) {
	for _, key := range []string{"IOT_TEST_DSN", "IOT_TEST_LITERAL", "IOT_TEST_EMPTY", "IOT_TEST_OVERRIDE", "IOT_TEST_LAST"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("IOT_TEST_OVERRIDE", "from-process")
	t.Setenv("IOT_TEST_EMPTY", "")
	path := filepath.Join(t.TempDir(), "local.env")
	contents := "\ufeff# local config\r\nIOT_TEST_DSN=postgres://iot:abc@127.0.0.1:15432/iot?sslmode=disable\r\n" +
		"IOT_TEST_LITERAL='a$HOME#b=c' # literal secret\nIOT_TEST_EMPTY=file-value\nIOT_TEST_OVERRIDE=file-value\n" +
		"IOT_TEST_LAST=old\nIOT_TEST_LAST=\"new value\"\n"
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err := LoadEnvFile(path); err != nil {
		t.Fatal(err)
	}
	for key, expected := range map[string]string{
		"IOT_TEST_DSN":     "postgres://iot:abc@127.0.0.1:15432/iot?sslmode=disable",
		"IOT_TEST_LITERAL": "a$HOME#b=c", "IOT_TEST_EMPTY": "", "IOT_TEST_OVERRIDE": "from-process", "IOT_TEST_LAST": "new value",
	} {
		if os.Getenv(key) != expected {
			t.Errorf("unexpected value for %s", key)
		}
	}
}

func TestLoadEnvFileRejectsInvalidInputWithoutLeakingValues(t *testing.T) {
	for _, invalid := range []string{"bad line secret-value", "9KEY=secret-value", "IOT_TEST_BAD='secret-value", "IOT_TEST_BAD=\"secret-value\" trailing", "IOT_TEST_BAD=secret-value\x00"} {
		t.Run(invalid[:4], func(t *testing.T) {
			t.Setenv("IOT_TEST_ATOMIC", "")
			if err := os.Unsetenv("IOT_TEST_ATOMIC"); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "bad.env")
			if err := os.WriteFile(path, []byte("IOT_TEST_ATOMIC=must-not-load\n"+invalid), 0600); err != nil {
				t.Fatal(err)
			}
			err := LoadEnvFile(path)
			if err == nil || !strings.Contains(err.Error(), "line 2") {
				t.Fatalf("expected line error, got %v", err)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Fatal("error leaked a secret")
			}
			if _, exists := os.LookupEnv("IOT_TEST_ATOMIC"); exists {
				t.Fatal("invalid file was partially applied")
			}
		})
	}
}

func TestLoadEnvFileRequiresExistingFile(t *testing.T) {
	if err := LoadEnvFile(filepath.Join(t.TempDir(), "missing.env")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestEmbeddingConfiguration(t *testing.T) {
	t.Setenv("IOT_EMBEDDING_URL", "https://api.example.com/v1/")
	t.Setenv("IOT_EMBEDDING_MODEL", "")
	t.Setenv("IOT_EMBEDDING_QUERY_INSTRUCTION", "")
	cfg := Load()
	if cfg.EmbeddingURL != "https://api.example.com/v1" || cfg.EmbeddingModel != "bge-m3" || cfg.LocalAIHosts != "embedding,reranker" || cfg.EmbeddingQueryPrompt != "" || cfg.EmbeddingDimensions != 1024 || cfg.EmbeddingBatchSize != 10 {
		t.Fatalf("unexpected embedding defaults: %+v", cfg)
	}
	t.Setenv("IOT_EMBEDDING_QUERY_INSTRUCTION", "none")
	if Load().EmbeddingQueryPrompt != "" {
		t.Fatal("none must disable the query instruction")
	}
	t.Setenv("IOT_EMBEDDING_QUERY_INSTRUCTION", `Instruct: x\nQuery: `)
	if Load().EmbeddingQueryPrompt != "Instruct: x\nQuery: " {
		t.Fatal("escaped newline must be expanded")
	}

	management := Config{DevMode: true, AIHarnessURL: "http://harness:8091", PostgresDSN: "postgres://example.invalid/iot"}
	if err := management.Validate(); err == nil || !strings.Contains(err.Error(), "IOT_EMBEDDING_URL") {
		t.Fatalf("persistent knowledge index without embedding service must be rejected, got %v", err)
	}
	management.EmbeddingURL = "http://user:pw@embedding/v1"
	if err := management.Validate(); err == nil {
		t.Fatal("embedding URL with credentials must be rejected")
	}
	management.EmbeddingURL = "https://api.example.com/v1"
	if err := management.Validate(); err != nil {
		t.Fatalf("valid embedding configuration rejected: %v", err)
	}
	// Plain HTTP and private addresses only for the bundled services.
	management.EmbeddingURL, management.RerankURL = "http://embedding:8080/v1", "http://reranker:8080"
	if err := management.Validate(); err == nil {
		t.Fatal("bundled service accepted without IOT_LOCAL_AI_HOSTS")
	}
	management.LocalAIHosts = "embedding,reranker,192.168.10.0/24"
	if err := management.Validate(); err != nil {
		t.Fatalf("bundled services rejected: %v", err)
	}
	management.EmbeddingURL = "http://192.168.10.5:8093/v1"
	if err := management.Validate(); err != nil {
		t.Fatalf("listed dependency host rejected: %v", err)
	}
	management.EmbeddingURL = "http://10.0.0.5:8093/v1"
	if err := management.Validate(); err == nil {
		t.Fatal("unlisted plain-HTTP embedding host accepted")
	}
	management.EmbeddingURL, management.RerankURL = "https://api.example.com/v1", "http://intranet-host/rerank"
	if err := management.Validate(); err == nil {
		t.Fatal("unlisted plain-HTTP rerank host accepted")
	}
}

func TestRetentionDaysAcceptZeroAndRejectInvalid(t *testing.T) {
	t.Setenv("IOT_RETENTION_STANDARD_DAYS", "0")
	t.Setenv("IOT_RETENTION_RESERVATION_DAYS", "3")
	c := loadRetention()
	if c.StandardDays != 0 || c.ReservationDays != 3 || c.RawDays != 180 || !c.Enabled {
		t.Fatalf("retention %+v", c)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IOT_RETENTION_RAW_DAYS", "-1")
	if err := loadRetention().Validate(); err == nil {
		t.Fatal("negative days accepted")
	}
	t.Setenv("IOT_RETENTION_RAW_DAYS", "2")
	if err := loadRetention().Validate(); err == nil {
		t.Fatal("reservations outliving the raw index accepted")
	}
}

func TestProtocolSandboxModes(t *testing.T) {
	base := Config{DevMode: true, AIHarnessURL: testHarnessURL}
	required := base
	required.ProtocolSandbox = "runner"
	if err := required.Validate(); err == nil {
		t.Fatal("a required runner without a socket was accepted")
	}
	required.ProtocolRunnerSocket = "/run/torchlink/runner.sock"
	if err := required.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := base
	bad.ProtocolSandbox = "docker"
	if err := bad.Validate(); err == nil {
		t.Fatal("unknown sandbox mode accepted")
	}
}

// Development mode skips the production secret checks, so a process started
// without IOT_DEV_MODE must run in production mode.
func TestUnsetDevModeMeansProduction(t *testing.T) {
	t.Setenv("IOT_DEV_MODE", "")
	if Load().DevMode {
		t.Fatal("an unset IOT_DEV_MODE enabled development mode")
	}
	t.Setenv("IOT_DEV_MODE", "yes")
	if err := Load().Validate(); err == nil || !strings.Contains(err.Error(), "IOT_DEV_MODE") {
		t.Fatalf("invalid value must be rejected and named: %v", err)
	}
}

// A typed setting with an unreadable value stops the start and names the
// variable instead of silently running with the default.
func TestInvalidTypedValuesAreReported(t *testing.T) {
	cases := map[string]string{
		"IOT_API_EMBEDDED_WORKERS": "no",
		"IOT_NOTIFY_ENABLED":       "off",
		"IOT_AI_HARNESS_TIMEOUT":   "90",
		"IOT_CLUSTER_INSTANCES":    "two",
		"IOT_INGEST_MAX_BACKLOG":   "-1",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("IOT_DEV_MODE", "true")
			t.Setenv(name, value)
			err := Load().Validate()
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("%s=%s: expected an error naming the variable, got %v", name, value, err)
			}
		})
	}
}

func TestIngestBacklogZeroDisablesThePause(t *testing.T) {
	t.Setenv("IOT_INGEST_MAX_BACKLOG", "0")
	if got := Load().IngestMaxBacklog; got != 0 {
		t.Fatalf("IOT_INGEST_MAX_BACKLOG=0 must disable the pause, got %d", got)
	}
	t.Setenv("IOT_INGEST_MAX_BACKLOG", "")
	if got := Load().IngestMaxBacklog; got != 50000 {
		t.Fatalf("unset backlog keeps the default, got %d", got)
	}
}

func TestProductionRejectsPlaceholderServiceTokens(t *testing.T) {
	base := Config{PostgresDSN: "test-dsn", JWTSecret: strings.Repeat("j", 48), AdminPassword: "p", AIHarnessURL: testHarnessURL, AIHarnessToken: strings.Repeat("h", 40), EmbeddingURL: "https://api.example.com/v1", BackupURL: "http://backup-service:8090", BackupToken: strings.Repeat("b", 40)}
	if err := base.Validate(); err != nil {
		t.Fatalf("strong service tokens rejected: %v", err)
	}
	harness := base
	harness.AIHarnessToken = "local-harness-gateway-token-change-me-now"
	backup := base
	backup.BackupToken = "change-me-backup-admin-token"
	for name, cfg := range map[string]Config{"IOT_AI_HARNESS_TOKEN": harness, "IOT_BACKUP_ADMIN_TOKEN": backup} {
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s placeholder accepted: %v", name, err)
		}
	}
}

func TestSecretsAreReadFromFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// Resolved values are set with os.Setenv; registering them restores them.
	for _, name := range []string{"IOT_JWT_SECRET", "IOT_POSTGRES_PASSWORD", "IOT_OPS_LOKI_RUNTIME", "IOT_BACKUP_ADMIN_TOKEN"} {
		t.Setenv(name, "")
	}
	t.Setenv("IOT_JWT_SECRET_FILE", write("jwt", "from-file-jwt-secret-0123456789abcdef\n"))
	t.Setenv("IOT_POSTGRES_DSN", "postgres://iot@db:5432/iot?sslmode=disable")
	t.Setenv("IOT_POSTGRES_PASSWORD_FILE", write("pg", "p@ss:word/1\r\n"))
	// Only secret-like names are resolved; other *_FILE variables are paths.
	t.Setenv("IOT_OPS_LOKI_RUNTIME_FILE", write("runtime", "keep-as-path"))
	cfg := Load()
	if cfg.JWTSecret != "from-file-jwt-secret-0123456789abcdef" {
		t.Fatalf("jwt secret %q", cfg.JWTSecret)
	}
	if cfg.PostgresDSN != "postgres://iot:p%40ss%3Aword%2F1@db:5432/iot?sslmode=disable" {
		t.Fatalf("dsn %q", cfg.PostgresDSN)
	}
	if os.Getenv("IOT_OPS_LOKI_RUNTIME") != "" {
		t.Fatal("a non-secret _FILE variable was resolved")
	}
	if cfg.loadErr != nil {
		t.Fatalf("load error %v", cfg.loadErr)
	}

	t.Setenv("IOT_AI_API_KEY", "inline")
	t.Setenv("IOT_AI_API_KEY_FILE", write("ai", "file"))
	t.Setenv("IOT_BACKUP_ADMIN_TOKEN_FILE", filepath.Join(dir, "missing"))
	err := ApplySecretFiles()
	if err == nil || !strings.Contains(err.Error(), "IOT_AI_API_KEY") || !strings.Contains(err.Error(), "IOT_BACKUP_ADMIN_TOKEN_FILE") {
		t.Fatalf("conflicting or missing secret files accepted: %v", err)
	}
}

func TestVideoConfigZeroValuesAndOptionalIsolation(t *testing.T) {
	t.Setenv("IOT_DEV_MODE", "true")
	t.Setenv("IOT_AI_HARNESS_URL", testHarnessURL)
	t.Setenv("IOT_VIDEO_MEDIA_API_URL", "")
	t.Setenv("IOT_VIDEO_SESSION_LEASE", "bad")
	t.Setenv("IOT_VIDEO_IDLE_GRACE", "0s")
	t.Setenv("IOT_VIDEO_CREDENTIAL_KEY", "not-base64")
	t.Setenv("IOT_GB28181_SIP_PORT", "0")
	cfg := Load()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("broken optional video env must not block Config.Validate: %v", err)
	}
	if cfg.Video.IdleGrace != 0 {
		t.Fatalf("IOT_VIDEO_IDLE_GRACE=0s was overridden to %v", cfg.Video.IdleGrace)
	}
	if cfg.Video.GB28181.SIPPort != 0 {
		t.Fatalf("IOT_GB28181_SIP_PORT=0 was overridden to %d", cfg.Video.GB28181.SIPPort)
	}
	if err := cfg.Video.Problem(); err != nil {
		t.Fatalf("undeployed video must not report Problem: %v", err)
	}
	if err := cfg.Video.GB28181.Problem(); err != nil {
		t.Fatalf("valid GB28181 with port 0 reported Problem: %v", err)
	}

	t.Setenv("IOT_VIDEO_MEDIA_API_URL", "http://zlmediakit:80")
	t.Setenv("IOT_VIDEO_MEDIA_SECRET", strings.Repeat("m", 32))
	t.Setenv("IOT_VIDEO_HOOK_SECRET", strings.Repeat("h", 32))
	deployed := Load()
	if deployed.Video.Problem() == nil {
		t.Fatal("deployed video with invalid lease/credential key must report Problem")
	}

	// Valid deployed video with 0s idle grace must pass Problem().
	t.Setenv("IOT_VIDEO_SESSION_LEASE", "45s")
	t.Setenv("IOT_VIDEO_CREDENTIAL_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	valid := Load()
	if err := valid.Video.Problem(); err != nil {
		t.Fatalf("valid video with 0s idle grace failed Problem: %v", err)
	}
}

func TestKafkaAdminRequiresBrokersAndReadDSNInheritsPassword(t *testing.T) {
	t.Setenv("IOT_DEV_MODE", "true")
	t.Setenv("IOT_POSTGRES_DSN", "postgres://iot@db:5432/iot")
	t.Setenv("IOT_POSTGRES_READ_DSN", "postgres://iot@replica:5432/iot")
	t.Setenv("IOT_POSTGRES_PASSWORD", "secret-pass")
	t.Setenv("IOT_KAFKA_BROKERS", "")
	t.Setenv("IOT_KAFKA_ADMIN_URL", "http://redpanda:9644")
	t.Setenv("IOT_KAFKA_ADMIN_USERNAME", "admin")
	t.Setenv("IOT_KAFKA_ADMIN_PASSWORD", "pw")
	cfg := Load()
	if !strings.Contains(cfg.PostgresReadDSN, "secret-pass") {
		t.Fatalf("PostgresReadDSN missing password: %q", cfg.PostgresReadDSN)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "IOT_KAFKA_BROKERS") {
		t.Fatalf("KafkaAdminURL without KafkaBrokers accepted: %v", err)
	}

	t.Setenv("IOT_KAFKA_ADMIN_URL", "")
	t.Setenv("IOT_KAFKA_ADMIN_USERNAME", "")
	t.Setenv("IOT_KAFKA_ADMIN_PASSWORD", "")
	t.Setenv("IOT_REDIS_MASTER_NAME", "mymaster")
	t.Setenv("IOT_REDIS_SENTINELS", "")
	if err := Load().Validate(); err == nil || !strings.Contains(err.Error(), "IOT_REDIS_SENTINELS") {
		t.Fatalf("half-configured Redis Sentinel accepted: %v", err)
	}

	t.Setenv("IOT_REDIS_MASTER_NAME", "")
	t.Setenv("IOT_OPS_CAPACITY_URL", "ftp://capacity:8092")
	if err := Load().Validate(); err == nil || !strings.Contains(err.Error(), "IOT_OPS_CAPACITY_URL") {
		t.Fatalf("invalid IOT_OPS_CAPACITY_URL accepted: %v", err)
	}
	prod := Config{
		PostgresDSN:    "postgres://iot:p@db:5432/iot",
		JWTSecret:      strings.Repeat("j", 48),
		AdminPassword:  "p",
		AIHarnessURL:   testHarnessURL,
		AIHarnessToken: strings.Repeat("h", 40),
		EmbeddingURL:   "https://api.example.com/v1",
		Ops: OpsConfig{
			CapacityURL:   "http://capacity:8092",
			CapacityToken: "change-me-capacity-token-1234567890",
		},
	}
	if err := prod.Validate(); err == nil || !strings.Contains(err.Error(), "IOT_OPS_CAPACITY_TOKEN") {
		t.Fatalf("placeholder CapacityToken accepted in production: %v", err)
	}
}
