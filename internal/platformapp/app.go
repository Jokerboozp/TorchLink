package platformapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/idgen"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	aiadapter "iot-platform/internal/adapters/ai"
	"iot-platform/internal/adapters/buscommon"
	clickhouseadapter "iot-platform/internal/adapters/clickhouse"
	"iot-platform/internal/adapters/embedding"
	kafkaadapter "iot-platform/internal/adapters/kafka"
	"iot-platform/internal/adapters/knowledge"
	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	minioadapter "iot-platform/internal/adapters/minio"
	mqttadapter "iot-platform/internal/adapters/mqtt"
	"iot-platform/internal/adapters/postgres"
	"iot-platform/internal/adapters/rawstore"
	redisadapter "iot-platform/internal/adapters/redis"
	"iot-platform/internal/auth"
	"iot-platform/internal/config"
	"iot-platform/internal/core"
	"iot-platform/internal/httpapi"
	"iot-platform/internal/logctx"
	"iot-platform/internal/messagetopics"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/netguard"
	"iot-platform/internal/notify"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
	"iot-platform/internal/protocolbuild"
	"iot-platform/internal/protocolrunner"
	"iot-platform/internal/protocolruntime"
	"iot-platform/internal/ratelimit"
	"iot-platform/internal/retention"
	"iot-platform/internal/version"

	"iot-platform/internal/adapters/observability"
	"iot-platform/internal/opscenter"
	"iot-platform/internal/video"
)

func runProtocolRunner(log *slog.Logger) {
	socket := strings.TrimSpace(os.Getenv("IOT_PROTOCOL_RUNNER_SOCKET"))
	if socket == "" {
		fatal(log, "start protocol runner", errors.New("IOT_PROTOCOL_RUNNER_SOCKET is required"))
	}
	dir := strings.TrimSpace(os.Getenv("IOT_PROTOCOL_RUNNER_DIR"))
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "protocol-runner")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fatal(log, "protocol runner", (&protocolrunner.Server{Dir: dir, Log: log}).Serve(ctx, socket))
}

// useProtocolRunner sends protocol compilation and execution to the runner;
// without one, uploaded code runs inside this process. Container deployments
// set IOT_PROTOCOL_SANDBOX=runner, which makes the runner mandatory.
func useProtocolRunner(cfg config.Config, log *slog.Logger) {
	if cfg.ProtocolRunnerSocket == "" {
		log.Warn("protocol code runs inside the platform process without isolation", "devMode", cfg.DevMode)
		return
	}
	client := protocolrunner.NewClient(cfg.ProtocolRunnerSocket)
	parser.SetExecutor(client)
	protocolbuild.SetBuilder(client)
	healthCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Health(healthCtx); err != nil {
		log.Warn("protocol runner not reachable yet", "socket", cfg.ProtocolRunnerSocket, "error", err)
	} else {
		log.Info("protocol code runs in the isolated protocol runner", "socket", cfg.ProtocolRunnerSocket)
	}
}

func Run(forcedRole string) {
	envFile := flag.String("env-file", "", "load a KEY=VALUE configuration file (existing environment variables take precedence)")
	flag.Parse()
	logLevel := new(slog.LevelVar)
	log := slog.New(logctx.NewHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel})))
	if *envFile != "" {
		fatal(log, "load environment file", config.LoadEnvFile(*envFile))
	}
	if flag.Arg(0) == "healthcheck" {
		os.Exit(healthcheck(os.Getenv("IOT_HTTP_ADDR")))
	}
	if flag.Arg(0) == "runner-healthcheck" {
		os.Exit(runnerHealthcheck(os.Getenv("IOT_PROTOCOL_RUNNER_SOCKET")))
	}
	if flag.Arg(0) == "migrate" {
		os.Exit(migrateCommand(flag.Args()[1:]))
	}
	level, err := config.LogLevel()
	fatal(log, "validate configuration", err)
	logLevel.Set(level)
	// The protocol runner needs none of the platform configuration or
	// secrets; it only compiles and executes uploaded protocol code.
	if strings.TrimSpace(os.Getenv("IOT_PROCESS_ROLE")) == config.RoleProtocolRunner {
		runProtocolRunner(log)
		return
	}
	cfg := config.Load()
	if forcedRole != "" {
		cfg.ProcessRole = forcedRole
	}
	fatal(log, "validate configuration", cfg.Validate())
	useProtocolRunner(cfg, log)
	a := &app{cfg: cfg, log: log}
	if cfg.ProtocolRunnerSocket == "" {
		a.closers = append(a.closers, func() { parser.StopResidentWorkers(cfg.DataDir) })
	}
	if cfg.Ops.LogPushURL != "" {
		// Host-run processes (local source debugging) ship their own logs; containers
		// are collected by the log collector and leave this unset.
		a.logPush = observability.NewLokiPush(cfg.Ops.LogPushURL, cfg.Ops.LogPushTenant, cfg.Ops.WithDefaults().LogServiceName)
		a.log = slog.New(logctx.NewHandler(observability.NewTeeHandler(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}), slog.NewJSONHandler(a.logPush, &slog.HandlerOptions{Level: logLevel}))))
	}
	var cancel context.CancelFunc
	a.ctx, cancel = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	a.cancel = cancel
	a.openStorage()
	a.openMessaging()
	a.buildEngine()
	embedding.SetLocalHosts(cfg.LocalAIHosts)
	aiadapter.SetLocalHosts(cfg.LocalAIHosts)
	a.startAI()
	a.startKnowledge()
	a.startOps()
	a.startAPI()
	a.startAccess()
	a.startJobs()
	a.wireAPI()
	a.serve()
}

type lagReporter interface {
	ConsumerLag(context.Context) (map[string]int64, error)
	GroupLag(context.Context, string, ...string) (int64, error)
}

// app holds what one platform process opened and started; Run builds it in
// order: storage, messaging, engine, AI, knowledge, operations, API, access,
// jobs, then serves HTTP until a shutdown signal.
type app struct {
	ctx     context.Context
	cancel  context.CancelFunc
	cfg     config.Config
	log     *slog.Logger
	logPush *observability.LokiPush
	closers []func()

	repo         ports.Repository
	postgresRepo *postgres.Repository
	// stores are the repository's optional capabilities, found once storage
	// is open (see storesOf).
	stores        stores
	clickHouseRaw ports.RawMessageDatabase
	limits        *ratelimit.Cluster
	archive       ports.Archive
	// cacheHealth reports the optional Redis cache for readiness.
	cacheHealth func(context.Context) error

	bus           ports.EventBus
	kafkaBus      *kafkaadapter.Bus
	postgresBus   *postgres.Bus
	lagBus        lagReporter
	kafkaSecurity kafkaadapter.SecurityConfig
	realtime      ports.RealtimePublisher
	registry      *metrics.Registry
	mqttClient    *mqttadapter.Client
	// The EMQX management API is optional: it enables immediate credential
	// revocation and broker-side drop counters for the platform session.
	emqxAdmin *mqttadapter.Admin

	parsers *parser.Registry
	engine  *core.Engine
	// deps collects the engine's collaborators until startAPI installs them.
	deps              core.Deps
	runtimeAI         *aiadapter.RuntimeProvider
	harness           *aiadapter.HarnessPool
	aiSync            *aiadapter.ProviderSync
	knowledgeRuntime  *core.KnowledgeRuntime
	opsService        *opscenter.Service
	stopCapacity      func()
	api               *httpapi.Server
	protocolListeners *protocolruntime.Listeners
	bgWg              sync.WaitGroup
}

// every runs fn on each tick until the process stops.
func (a *app) every(interval time.Duration, fn func()) {
	a.bgWg.Add(1)
	go func() {
		defer a.bgWg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-ticker.C:
				fn()
			}
		}
	}()
}

func (a *app) openStorage() {
	cfg, log := a.cfg, a.log
	a.repo = memory.NewRepository()
	if cfg.PostgresDSN != "" {
		r, err := postgres.NewWithOptions(a.ctx, cfg.PostgresDSN, postgres.PoolOptions{MaxConns: int32(positiveOr(cfg.PostgresMaxConns, 64)), MaxConnLifetime: cfg.PostgresMaxConnLifetime, HealthCheckPeriod: cfg.PostgresHealthCheckPeriod, ConnectTimeout: cfg.PostgresConnectTimeout, ReadDSN: cfg.PostgresReadDSN, MaxReplicaLag: cfg.PostgresMaxReplicaLag})
		fatal(log, "initialize postgres", err)
		a.repo, a.postgresRepo = r, r
		log.Info("repository enabled", "adapter", "postgres")
	}
	if cfg.ClickHouseURL != "" {
		r, err := clickhouseadapter.NewWithOptions(a.ctx, cfg.ClickHouseURL, a.repo, clickhouseadapter.Options{Cluster: cfg.ClickHouseCluster, InsertQuorum: cfg.ClickHouseInsertQuorum, TelemetryTTLDays: cfg.Retention.TelemetryDays, RawTTLDays: cfg.Retention.ClickRawDays})
		fatal(log, "initialize clickhouse", err)
		a.repo = r
		a.clickHouseRaw = r
		if a.postgresRepo != nil {
			// ClickHouse keeps the properties of telemetry messages; the
			// ClickHouse repository restores them on read.
			a.postgresRepo.SetExternalTelemetryProperties(true)
		}
		log.Info("telemetry storage enabled", "adapter", "clickhouse")
	}
	// Rate budgets are shared through Redis when configured; otherwise (or
	// during a Redis outage) each process enforces budget/IOT_CLUSTER_INSTANCES.
	var sharedLimits ratelimit.Limiter
	if cfg.RedisAddr != "" || (cfg.RedisMasterName != "" && len(cfg.RedisSentinels) > 0) {
		redisClient := redisadapter.NewClient(redisadapter.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPassword, MasterName: cfg.RedisMasterName, Sentinels: cfg.RedisSentinels})
		cache := redisadapter.New(a.repo, redisClient)
		a.cacheHealth = cache.CacheHealth
		a.repo = cache
		sharedLimits = redisadapter.NewRateLimiter(redisClient)
		log.Info("hot state cache enabled", "adapter", "redis")
	}
	a.limits = ratelimit.NewCluster(sharedLimits, int(cfg.ClusterInstances))
	a.stores = storesOf(a.repo)
	if cfg.MinIOEndpoint != "" {
		m, err := minioadapter.New(cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOUseTLS)
		fatal(log, "initialize minio", err)
		a.archive = m
		log.Info("archive enabled", "adapter", "minio")
	} else {
		archive, err := local.NewArchive(filepath.Join(cfg.DataDir, "objects"))
		fatal(log, "initialize local archive", err)
		a.archive = archive
	}
}

func (a *app) openMessaging() {
	cfg, log := a.cfg, a.log
	a.bus = local.NewBus()
	a.kafkaSecurity = kafkaadapter.SecurityConfig{Username: cfg.KafkaSASLUsername, Password: cfg.KafkaSASLPassword, Mechanism: cfg.KafkaSASLMechanism, TLS: cfg.KafkaTLS, CAFile: cfg.KafkaTLSCAFile}
	if len(cfg.KafkaBrokers) > 0 {
		kafkaBus, err := kafkaadapter.NewWithSecurity(cfg.KafkaBrokers, a.kafkaSecurity)
		fatal(log, "initialize Kafka security", err)
		kafkaBus.SetLogger(log)
		kafkaBus.SetAutoCreateTopics(cfg.KafkaAutoCreateTopics)
		// Parallel lanes keep each device's messages in order.
		kafkaBus.SetConsumerConcurrency(positiveOr(cfg.KafkaConsumerConcurrency, 64))
		kafkaBus.SetMaxBlock(cfg.ConsumerMaxBlock)
		a.kafkaBus, a.bus, a.lagBus = kafkaBus, kafkaBus, kafkaBus
		log.Info("event bus enabled", "adapter", "kafka", "brokers", cfg.KafkaBrokers)
	} else if a.postgresRepo != nil {
		pgBus := postgres.NewBus(a.postgresRepo.Pool())
		pgBus.SetLogger(log)
		pgBus.SetConsumerConcurrency(positiveOr(cfg.KafkaConsumerConcurrency, 16))
		pgBus.SetMaxBlock(cfg.ConsumerMaxBlock)
		a.postgresBus, a.bus, a.lagBus = pgBus, pgBus, pgBus
		log.Info("event bus enabled", "adapter", "postgres")
	}
	// Replaced by the MQTT client when a broker is configured; without one,
	// realtime publications have no subscriber and are dropped.
	discard := local.NewDiscardRealtime()
	a.realtime = discard
	a.registry = metrics.New()
	a.every(15*time.Second, func() { a.registry.Set("realtime_dropped_total", float64(discard.Dropped.Load())) })
	if a.kafkaBus != nil {
		a.kafkaBus.SetMetrics(a.registry)
	}
	if a.postgresBus != nil {
		a.postgresBus.SetMetrics(a.registry)
	}
	if a.lagBus != nil {
		// kafka_lag is the total backlog of this process's consumer groups;
		// kafka_lag_<group> breaks it down. A failed sample exports NaN and
		// kafka_lag_observation_ok 0 rather than a stale value that would
		// keep the lag alert quiet while the backlog grows.
		a.every(15*time.Second, func() {
			sampleCtx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
			lags, err := a.lagBus.ConsumerLag(sampleCtx)
			cancel()
			if err != nil {
				log.Warn("sample consumer lag", "error", err)
				a.registry.Set("kafka_lag", math.NaN())
				a.registry.Set("kafka_lag_observation_ok", 0)
				return
			}
			a.registry.Set("kafka_lag_observation_ok", 1)
			var total int64
			for group, lag := range lags {
				total += lag
				a.registry.Set("kafka_lag_"+buscommon.MetricGroup(group), float64(lag))
			}
			a.registry.Set("kafka_lag", float64(total))
		})
	}
	if cfg.EMQXAPIURL != "" && cfg.EMQXAPIKey != "" && cfg.EMQXAPISecret != "" {
		a.emqxAdmin = &mqttadapter.Admin{URL: cfg.EMQXAPIURL, Key: cfg.EMQXAPIKey, Secret: cfg.EMQXAPISecret, ToolUsername: cfg.MQTTToolUsername}
	}
	if cfg.MQTTBroker != "" {
		a.connectMQTT()
	}
}

func (a *app) connectMQTT() {
	cfg, log := a.cfg, a.log
	credentials := func() (string, string) { return cfg.MQTTUsername, cfg.MQTTPassword }
	if cfg.MQTTPassword == "" {
		manager := auth.New(cfg.JWTSecret)
		acl := []auth.ACLRule{
			{Permission: "allow", Action: "subscribe", Topic: "/iot/up/#"},
			{Permission: "allow", Action: "subscribe", Topic: "/external/raw/#"},
			{Permission: "allow", Action: "subscribe", Topic: "/jetlinks/raw/#"},
			{Permission: "allow", Action: "subscribe", Topic: "/iot/device/state/#"},
			{Permission: "allow", Action: "publish", Topic: "/iot/#"},
		}
		credentials = func() (string, string) {
			token, err := manager.IssueWithACL("iot-platform", "system", "service", nil, acl, time.Hour)
			if err != nil {
				log.Error("issue mqtt service token", "error", err)
				return "iot-platform", ""
			}
			return "iot-platform", token
		}
	}
	mqttConnection, err := mqttadapter.NewDurableWithCredentials(cfg.MQTTBroker, mqttInboxDir(cfg), credentials)
	fatal(log, "connect mqtt", err)
	a.mqttClient = mqttConnection
	if cfg.Runs(config.ComponentAccess) {
		a.registry.Set("mqtt_ingress_enabled", 1)
	}
	registry, emqxAdmin := a.registry, a.emqxAdmin
	var lastDropped int64 = -1
	tick := 0
	a.every(5*time.Second, func() {
		defer func() { tick++ }()
		registry.Set("mqtt_subscription_count", float64(mqttConnection.SubscriptionCount()))
		pending, rejected, corrupt := mqttConnection.InboxCounts()
		registry.Set("mqtt_inbox_pending", float64(pending))
		registry.Set("mqtt_inbox_rejected", float64(rejected))
		registry.Set("mqtt_inbox_corrupt", float64(corrupt))
		// Messages the broker drops for this session never reach the
		// inbox although devices got PUBACK; only the broker can count them.
		if emqxAdmin == nil {
			registry.Set("mqtt_broker_observation_ok", 0)
			return
		}
		if tick%3 != 0 {
			return
		}
		sampleCtx, cancel := context.WithTimeout(a.ctx, 5*time.Second)
		queued, dropped, sampleErr := emqxAdmin.SessionQueue(sampleCtx, mqttConnection.ClientID())
		cancel()
		if sampleErr != nil {
			registry.Set("mqtt_broker_observation_ok", 0)
			return
		}
		registry.Set("mqtt_broker_observation_ok", 1)
		registry.Set("mqtt_broker_queue", float64(queued))
		registry.Set("mqtt_broker_dropped", float64(dropped))
		if lastDropped >= 0 && dropped > lastDropped {
			log.Error("MQTT broker dropped messages for the platform session; ingestion is slower than devices publish", "dropped", dropped-lastDropped, "brokerQueue", queued)
		}
		lastDropped = dropped
	})
	if cfg.AccessCoordination {
		fatal(log, "configure shared MQTT ingestion", a.mqttClient.ConfigureSharedSubscriptions("iot-access"))
	}
	a.realtime = a.mqttClient
	log.Info("realtime enabled", "adapter", "mqtt")
}

func (a *app) buildEngine() {
	cfg, log := a.cfg, a.log
	a.parsers = parser.NewPlatformRegistry(cfg.DataDir)
	engine := core.New(devicescope.Wrap(a.repo), a.archive, a.bus, a.realtime, a.parsers, log)
	a.engine = engine
	engine.SetIdentity(cfg.InstanceID)
	a.deps.AIRuns = a.stores.aiRunStore
	a.deps.AIConversations = a.stores.conversationStore
	a.deps.DeviceSignals, a.deps.TelemetryStats = a.stores.signalStore, a.stores.telemetryStats
	a.deps.SignalOptions = core.DeviceSignalOptions{Window: cfg.DeviceSignalWindow, RaiseAlarms: cfg.DeviceSignalAlarm}
	a.deps.PublishExternalTopics = cfg.PublishExternalTopics
	a.deps.MediaOutbound = netguard.Policy{Allowed: cfg.ExternalDataAllowedCIDRs}
	// Chat and business AI runs sign their MCP credentials with the Harness
	// key, which /mcp/harness verifies with this same issuer.
	a.deps.HarnessTokens = auth.New(auth.HarnessSecret(cfg.JWTSecret, cfg.HarnessJWTSecret))
	a.registry.SetProcessInfo(cfg.ProcessRole, cfg.InstanceID, version.Version)
	log.Info("platform build", "version", version.Version, "revision", version.Commit(), "role", cfg.ProcessRole)
	if a.lagBus != nil && cfg.IngestMaxBacklog > 0 {
		a.watchBacklog()
	}
	var legacyRaw ports.RawMessageReader
	if reader, ok := a.archive.(ports.RawMessageReader); ok {
		legacyRaw = reader
	}
	a.deps.RawStore = rawstore.New(rawstore.Config{
		PostgreSQL:               a.stores.postgresRaw,
		ClickHouse:               a.clickHouseRaw,
		Resolver:                 a.repo,
		Legacy:                   legacyRaw,
		HighFrequencyIntervalSec: cfg.RawHighFrequencyIntervalSec,
	})
	a.deps.Metrics = a.registry
}

// watchBacklog applies backpressure: stop taking new raw messages while
// parsing and storage are far behind, so ingest does not starve them of
// database capacity.
func (a *app) watchBacklog() {
	limit := a.cfg.IngestMaxBacklog
	paused := false
	var lastWarn time.Time
	failed := func(err error) {
		// Backpressure keeps its last decision while the backlog cannot be
		// read; the gauge and a warning every 5 minutes make that visible.
		a.registry.Set("pipeline_backlog_observation_ok", 0)
		if time.Since(lastWarn) >= 5*time.Minute {
			lastWarn = time.Now()
			a.log.Warn("sample processing backlog for backpressure", "error", err, "paused", paused)
		}
	}
	a.every(15*time.Second, func() {
		sampleCtx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		parserLag, err := a.lagBus.GroupLag(sampleCtx, model.GroupParser, model.TopicRaw)
		if err != nil {
			failed(err)
			return
		}
		processorLag, err := a.lagBus.GroupLag(sampleCtx, core.GroupProcessor, model.TopicDeviceBusiness)
		if err != nil {
			failed(err)
			return
		}
		a.registry.Set("pipeline_backlog_observation_ok", 1)
		backlog := parserLag + processorLag
		a.registry.Set("pipeline_backlog", float64(backlog))
		next := paused
		if !paused && backlog > limit {
			next = true
		} else if paused && backlog < limit*8/10 {
			next = false
		}
		if next != paused {
			paused = next
			a.engine.SetIngestPaused(paused)
			if paused {
				a.log.Error("raw ingest paused: processing backlog above limit", "backlog", backlog, "limit", limit)
			} else {
				a.log.Info("raw ingest resumed", "backlog", backlog)
			}
		}
		a.registry.Set("ingest_paused", map[bool]float64{true: 1, false: 0}[paused])
	})
}

func (a *app) startAI() {
	cfg, log := a.cfg, a.log
	if !cfg.Runs(config.ComponentAIRuntime) {
		return
	}
	aiPlugins := aiadapter.NewProviderRegistry()
	a.deps.AIPlugins = aiPlugins
	providerID := cfg.AIProvider
	if providerID == "" {
		providerID = "deepseek"
	}
	providerConfig := ports.AIPluginConfig{Provider: providerID, BaseURL: cfg.AIBaseURL, Model: cfg.AIModel, APIKey: cfg.AIAPIKey}
	if a.stores.aiProviderStore != nil {
		if persisted, found, err := a.stores.aiProviderStore.LoadAIProviderConfig(a.ctx); err != nil {
			log.Warn("load persisted AI provider config", "error", err)
		} else if found {
			providerConfig = persisted
			log.Info("restored persisted AI provider", "provider", providerConfig.Provider, "model", providerConfig.Model)
		}
	}
	// Fill missing official provider settings from the deployment defaults.
	completeProvider := func(c ports.AIPluginConfig) ports.AIPluginConfig {
		if c.Provider != "deepseek" {
			return c
		}
		if c.BaseURL == "" {
			c.BaseURL = cfg.AIBaseURL
			if c.BaseURL == "" {
				c.BaseURL = "https://api.deepseek.com"
			}
		}
		if c.Model == "" {
			for _, item := range aiPlugins.List() {
				if item.ID == "deepseek" {
					c.Model = item.DefaultModel
					break
				}
			}
		}
		if c.APIKey == "" {
			c.APIKey = cfg.AIAPIKey
		}
		return c
	}
	providerConfig = completeProvider(providerConfig)
	var err error
	a.runtimeAI, err = aiadapter.NewRuntimeProvider(aiPlugins, providerConfig)
	fatal(log, "initialize AI provider plugin", err)
	a.deps.AI = a.runtimeAI
	if cfg.AIHarnessURL != "" {
		harnessModel := cfg.AIHarnessModel
		if providerConfig.Model != "" {
			harnessModel = providerConfig.Model
		}
		a.harness, err = aiadapter.NewHarnessPool(cfg.AIHarnessURL, cfg.AIHarnessToken, cfg.AIHarnessMCPURL, harnessModel, cfg.AIHarnessTimeout)
		fatal(log, "initialize AI workflow harness", err)
		if providerConfig.Provider == "deepseek" && strings.TrimSpace(providerConfig.APIKey) == "" {
			log.Warn("DeepSeek API key is not configured; enter it in model management")
		}
		a.deps.AIWorkflows = a.harness
		a.deps.BusinessRunTimeout = cfg.AIBusinessTimeout
		a.deps.ChatRunTimeout = cfg.AIHarnessTimeout
		log.Info("AI workflow harness enabled", "urls", cfg.AIHarnessURL, "instances", a.harness.Size(), "model", providerConfig.Model)
	}
	a.aiSync = aiadapter.NewProviderSync(a.runtimeAI, a.harness, a.stores.aiProviderStore, a.stores.manifestStore, completeProvider)
	// Compose starts the Harness after the API (it calls the platform MCP
	// endpoint), so the first pass may fail; later passes also follow
	// settings saved on other replicas and Harness restarts.
	go reconcileAI(a.ctx, a.aiSync, log)
}

func (a *app) startKnowledge() {
	cfg, log, postgresRepo := a.cfg, a.log, a.postgresRepo
	if !cfg.Runs(config.ComponentManagement) || postgresRepo == nil {
		a.deps.KB = knowledge.NewLocal()
		return
	}
	embeddingConfig := embedding.NormalizeConfig(ports.EmbeddingConfig{BaseURL: cfg.EmbeddingURL, Model: cfg.EmbeddingModel, APIKey: cfg.EmbeddingAPIKey, Dimensions: cfg.EmbeddingDimensions, BatchSize: cfg.EmbeddingBatchSize, QueryInstruction: cfg.EmbeddingQueryPrompt, TimeoutSeconds: int(cfg.EmbeddingTimeout / time.Second)})
	if saved, found, loadErr := postgresRepo.LoadEmbeddingConfig(a.ctx, false); loadErr != nil {
		log.Warn("load embedding config", "error", loadErr)
	} else if found {
		embeddingConfig = saved
	}
	activeConfig := embeddingConfig
	if saved, found, loadErr := postgresRepo.LoadEmbeddingConfig(a.ctx, true); loadErr != nil {
		log.Warn("load active embedding config", "error", loadErr)
	} else if found {
		activeConfig = saved
	}
	var reranker ports.Reranker
	if cfg.RerankURL != "" {
		r, rerankErr := embedding.NewReranker(cfg.RerankURL, cfg.RerankTimeout)
		fatal(log, "initialize knowledge reranker", rerankErr)
		reranker = r
	}
	factory := func(c ports.EmbeddingConfig) (ports.KnowledgeBase, error) {
		client, err := embedding.ClientForConfig(c)
		if err != nil {
			return nil, err
		}
		return knowledge.NewPostgres(postgresRepo.Pool(), client, knowledge.PostgresOptions{Provider: c.BaseURL, Dimensions: c.Dimensions, Preprocessing: client.Signature(), ExpectedConfig: &c, Reranker: reranker}), nil
	}
	runtime, err := core.NewKnowledgeRuntime(embeddingConfig, activeConfig, factory, postgresRepo, postgresRepo, a.stores.knowledgeStore, postgresRepo, a.engine.Archive, log)
	fatal(log, "initialize postgres knowledge index", err)
	a.knowledgeRuntime = runtime
	a.deps.KB = runtime
	a.deps.KnowledgeReindex = runtime.StatusView
	go runtime.Run(a.ctx)
	log.Info("knowledge index enabled", "adapter", "postgres-pgvector", "embeddingModel", embeddingConfig.Model, "bundledService", embedding.IsLocal(embeddingConfig), "apiKeyConfigured", embeddingConfig.APIKey != "", "rerank", reranker != nil)
}

func (a *app) startOps() {
	cfg := a.cfg
	if cfg.Runs(config.ComponentManagement) || cfg.Runs(config.ComponentJobs) {
		a.opsService = newOpsCenter(cfg, a.stores.opsPrefs, a.log)
	}
	if cfg.Runs(config.ComponentManagement) {
		// Dashboard provisioning is an idempotent upsert by UID.
		go a.opsService.RunDefaultDashboards(a.ctx)
		// Configurations written before the Watchdog heartbeat existed get its
		// silent route, so the always-firing alert never notifies anyone.
		go a.opsService.RunHeartbeatRoute(a.ctx)
	}
	if cfg.Runs(config.ComponentJobs) {
		// Alertmanager deduplicates identical alerts, so a notification
		// resent by another jobs replica after a rebalance has no effect.
		fatal(a.log, "start device alarm notifications", a.opsService.StartDeviceNotifications(a.ctx, a.bus, filepath.Join(cfg.DataDir, "ops-state", "device-notifications")))
	}
}

// startAPI creates the HTTP API before the engine's consumers start, so the
// user and scope resolvers are installed before anything is published,
// including in worker-only processes which expose no business routes.
func (a *app) startAPI() {
	log := a.log
	components := core.Components{Parser: a.cfg.Runs(config.ComponentParser), Processor: a.cfg.Runs(config.ComponentProcessor), Jobs: a.cfg.Runs(config.ComponentJobs), OfflineScan: a.cfg.OfflineScan, DeviceSignals: a.cfg.DeviceSignalInterval}
	var capacityErr error
	a.stopCapacity, capacityErr = startLocalCapacity(&a.cfg, log)
	if capacityErr != nil {
		log.Warn("local capacity controller unavailable", "error", capacityErr)
	}
	cfg := a.cfg
	fatal(log, "install engine dependencies", a.engine.Install(a.deps))
	a.api = httpapi.New(cfg, a.engine, a.registry, log)
	// Topic subscriptions are authorized as the API key's user.
	a.engine.MessageTopics.SetAccessResolver(a.api.MessageTopicIdentity)
	// Device, open API and login budgets are shared before any ingress runs.
	a.api.SetRateLimiter(a.limits)
	if a.cacheHealth != nil {
		a.api.SetOptionalHealth("cache", a.cacheHealth)
	}
	if cfg.Notify.Enabled && (cfg.Runs(config.ComponentManagement) || cfg.Runs(config.ComponentJobs)) {
		var store notify.Store = notify.NewMemoryStore()
		if a.postgresRepo != nil {
			store = a.postgresRepo.NotificationStore()
		}
		cipher, err := notify.NewCipher(cfg.JWTSecret)
		fatal(log, "initialize alarm notifications", err)
		notifications := &notify.Service{Store: store, Directory: a.api.NotificationDirectory(), Cipher: cipher, Sender: notify.NewSender(cfg.Notify.AllowedCIDRs), Metrics: a.registry, Log: log, WebURL: cfg.Notify.WebURL}
		a.api.SetNotifications(notifications)
		if cfg.Runs(config.ComponentJobs) {
			// Tasks are leased in the store, so every jobs replica may deliver.
			fatal(log, "subscribe alarm notifications", a.bus.Subscribe(a.ctx, model.TopicAlarmReported, model.GroupAlarmNotifications, notifications.HandleReported))
			fatal(log, "subscribe alarm recovery notifications", a.bus.Subscribe(a.ctx, model.TopicAlarmRecovered, model.GroupAlarmRecoveryNotifications, notifications.HandleRecovered))
			go notifications.Run(a.ctx, 2*time.Second)
		}
	}
	fatal(log, "start engine", a.engine.StartWith(a.ctx, components))
	log.Info("process role started", "role", cfg.ProcessRole, "instance", cfg.InstanceID, "parser", components.Parser, "processor", components.Processor, "jobs", components.Jobs, "access", cfg.Runs(config.ComponentAccess), "management", cfg.Runs(config.ComponentManagement))
}

// startAccess starts device ingress: the active protocol runtime, protocol
// listeners and the MQTT subscriptions.
func (a *app) startAccess() {
	cfg, log, engine, repo := a.cfg, a.log, a.engine, a.repo
	ingest := func(c context.Context, raw model.RawMessage) error {
		_, _, err := engine.IngestRaw(c, raw)
		return err
	}
	if cfg.Runs(config.ComponentAccess) || cfg.Runs(config.ComponentManagement) {
		var coordinator *protocolruntime.Coordinator
		if cfg.AccessCoordination && cfg.Runs(config.ComponentAccess) {
			coordinator = protocolruntime.NewCoordinator(repo, cfg.InstanceID+"-"+strconv.Itoa(os.Getpid())+"-"+idgen.NewString(), cfg.AccessNodeURL)
			go coordinator.Run(a.ctx)
		}
		protocolRuntime := protocolruntime.New(repo, ingest, log, cfg.ModbusAllowedCIDRs...)
		protocolRuntime.SetCoordinator(coordinator)
		if cfg.Runs(config.ComponentAccess) {
			protocolRuntime.Start(a.ctx)
		}
		listeners := protocolruntime.NewListeners(repo, cfg.DataDir, ingest, log)
		a.protocolListeners = listeners
		listeners.SetAllowedCIDRs(cfg.ModbusAllowedCIDRs)
		listeners.SetMaxSessions(int(cfg.ProtocolListenerMaxSessions))
		a.every(5*time.Second, func() {
			a.registry.Set("protocol_listener_rejected_total", float64(listeners.RejectedSessions()))
			a.registry.Set("protocol_listener_dropped_frames_total", float64(listeners.DroppedFrames()))
		})
		listeners.SetConnectionReporter(engine.ReportConnection)
		listeners.SetCoordinator(coordinator)
		if cfg.Runs(config.ComponentAccess) {
			listeners.Start(a.ctx)
			log.Info("active protocol runtime enabled", "transports", []string{"TCP", "UDP", "MODBUS_TCP (legacy)"})
		}
	}
	if cfg.Runs(config.ComponentAccess) && a.mqttClient != nil {
		// The API's onboarding service also checks standard MQTT reports, so
		// both share one device rate budget.
		standardIngress := a.api.Onboarding()
		fatal(log, "subscribe standard mqtt", a.mqttClient.SubscribeStandard(func(c context.Context, tenant, product, device, kind string, payload []byte) error {
			raw, err := standardIngress.PrepareStandard(c, tenant, product, device, kind, "MQTT", payload)
			if err != nil {
				if errors.Is(err, onboarding.ErrAuth) || errors.Is(err, model.ErrInvalidIngress) {
					return mqttadapter.Reject(err)
				}
				return err
			}
			raw.ReceivedAt = mqttadapter.ReceivedAt(c)
			return engine.IngestMQTT(c, raw)
		}))
		fatal(log, "subscribe raw mqtt", a.mqttClient.SubscribeRaw(engine.IngestMQTT))
		fatal(log, "subscribe device state mqtt", a.mqttClient.SubscribeDeviceState(engine.UpdateDeviceState))
	}
	a.every(15*time.Second, func() {
		a.registry.Set("rate_limit_shared_errors", float64(a.limits.SharedErrors()))
		a.storageStats()
	})
	var publishCommand func(context.Context, string, []byte, byte, bool) error
	if a.mqttClient != nil {
		publishCommand = a.mqttClient.Publish
	}
	var revokeUsername func(context.Context, string) error
	if a.emqxAdmin != nil {
		revokeUsername = a.emqxAdmin.RevokeUsername
	}
	a.api.SetDeviceOperations(publishCommand, revokeUsername)
	if a.emqxAdmin != nil {
		a.api.SetMessageTopicMQTTReadiness(a.emqxAdmin.CheckTopicAuthorization)
	}
	if cfg.KafkaAdminURL != "" {
		admin, err := kafkaadapter.NewConsumerAdmin(cfg.KafkaBrokers, a.kafkaSecurity, cfg.KafkaAdminURL, cfg.KafkaAdminUsername, cfg.KafkaAdminPassword)
		fatal(log, "initialize Kafka consumer administration", err)
		a.closers = append(a.closers, admin.Close)
		admin.SetConsumerBrokers(cfg.KafkaPublicBrokers)
		a.api.SetMessageTopicKafkaAdmin(admin)
	}
}

func (a *app) storageStats() {
	// Pool saturation explains slow requests while every dependency reports
	// healthy; alert PostgresPoolSaturated watches acquired/max.
	if a.postgresRepo != nil {
		st := a.postgresRepo.Pool().Stat()
		a.registry.Set("postgres_pool_max_conns", float64(st.MaxConns()))
		a.registry.Set("postgres_pool_total_conns", float64(st.TotalConns()))
		a.registry.Set("postgres_pool_idle_conns", float64(st.IdleConns()))
		a.registry.Set("postgres_pool_acquired_conns", float64(st.AcquiredConns()))
		a.registry.Set("postgres_pool_empty_acquire_total", float64(st.EmptyAcquireCount()))
		a.registry.Set("postgres_pool_acquire_seconds_total", st.AcquireDuration().Seconds())
	}
	if ch, ok := a.clickHouseRaw.(*clickhouseadapter.Repository); ok {
		st := ch.BatchStats()
		a.registry.Set("clickhouse_insert_batches", float64(st.Batches))
		a.registry.Set("clickhouse_insert_rows", float64(st.Rows))
		a.registry.Set("clickhouse_insert_failed", float64(st.Failed))
		a.registry.Set("clickhouse_insert_max_rows", float64(st.MaxRows))
		a.registry.Set("clickhouse_insert_inflight", float64(st.Inflight))
	}
	if pg, ok := a.stores.postgresRaw.(*postgres.Repository); ok {
		if lag, usable := pg.ReplicaLag(); lag >= 0 || usable {
			a.registry.Set("postgres_replica_lag_ms", float64(lag))
			a.registry.Set("postgres_replica_reads", map[bool]float64{true: 1, false: 0}[usable])
		}
	}
}

func (a *app) startJobs() {
	cfg, ctx, engine, api := a.cfg, a.ctx, a.engine, a.api
	if cfg.Runs(config.ComponentJobs) && a.postgresRepo != nil {
		location, err := time.LoadLocation(cfg.Retention.Timezone)
		if err != nil {
			location = time.Local
		}
		purger := retention.New(cfg.Retention, a.postgresRepo, a.registry, a.log, location)
		engine.RunSingleton(ctx, "retention", 10*time.Minute, purger.Tick)
	}
	if !cfg.Runs(config.ComponentJobs) {
		return
	}
	engine.RunSingleton(ctx, "credential-revocation", 30*time.Second, api.RetryCredentialRevocationsOnce)
	engine.RunSingleton(ctx, "object-cleanup", 10*time.Minute, engine.CleanupObjectsOnce)
	engine.RunSingleton(ctx, "message-topic-revocation", 30*time.Second, api.RetryMessageTopicRevocationsOnce)
	queryScheduler := messagetopics.NewQueryScheduler(engine.MessageTopics)
	engine.RunSingleton(ctx, "message-topic-queries", 5*time.Second, func(runCtx context.Context) error {
		return queryScheduler.RunOnce(runCtx, func(sendCtx context.Context, protocol, topic string, payload []byte) error {
			if protocol == "mqtt" && cfg.MQTTBroker != "" && engine.Realtime != nil {
				return engine.Realtime.Publish(sendCtx, topic, payload, 1, false)
			}
			if protocol == "kafka" && len(cfg.KafkaBrokers) > 0 && engine.Bus != nil {
				return engine.Bus.Publish(sendCtx, topic, topic, payload)
			}
			return fmt.Errorf("%s 消息通道未启用", protocol)
		})
	})
	go api.RunOnboardingTasks(ctx)
	api.RunExternalData(ctx)
}

// wireAPI hands the API the optional runtimes it reports on and manages.
func (a *app) wireAPI() {
	cfg, api := a.cfg, a.api
	if cfg.IsWorkerRole() {
		return
	}
	if a.mqttClient != nil {
		api.SetMQTTHealth(a.mqttClient.Probe)
		api.SetCapacityMQTT(a.mqttClient)
	}
	api.SetAIProviderRuntime(a.runtimeAI)
	if a.knowledgeRuntime != nil {
		api.SetEmbeddingRuntime(a.knowledgeRuntime)
	}
	if a.postgresRepo != nil {
		api.SetKnowledgeJobs(a.postgresRepo)
	}
	api.SetAIProviderStore(a.stores.aiProviderStore)
	if a.harness != nil {
		api.SetAIWorkflowProvider(a.harness)
	}
	if a.aiSync != nil {
		api.SetAISync(a.aiSync, a.stores.manifestStore)
	}
	api.SetProtocolListeners(a.protocolListeners)
	if cfg.Runs(config.ComponentManagement) {
		api.SetOpsCenter(a.opsService)
		a.startVideo()
	}
}

// startVideo runs the optional live module: when the media server is absent,
// misconfigured or down, only live features report that state.
func (a *app) startVideo() {
	cfg, log, api := a.cfg, a.log, a.api
	if problem := cfg.Video.Problem(); cfg.Video.Deployed() && problem != nil {
		log.Error("camera live module configuration is invalid; live view stays unavailable", "error", problem)
	}
	newVideo := func() *video.Service {
		return video.New(cfg.Video, a.stores.videoStore, api.VideoCameraLookup, api.VideoAuthorize, log)
	}
	if cfg.NodeURL == "" {
		liveVideo := newVideo()
		a.closers = append(a.closers, liveVideo.Close)
		api.SetVideo(liveVideo)
		liveVideo.Start(a.ctx)
		if cfg.Video.Deployed() {
			a.startAlarmSnapshots(a.ctx, liveVideo)
		}
	} else {
		// Several API instances: one holds video/control and runs the
		// module; the others forward live routes to it.
		var liveMu sync.Mutex
		var activeLive *video.Service
		api.SetVideo(newVideo())
		control := &videoControl{}
		api.SetVideoRouting(control.state)
		go control.run(a.ctx, a.repo, cfg.InstanceID+"-"+idgen.NewString(), cfg.NodeURL, func(leaderCtx context.Context) {
			live := newVideo()
			liveMu.Lock()
			activeLive = live
			liveMu.Unlock()
			api.SetVideo(live)
			live.Start(leaderCtx)
			if cfg.Video.Deployed() {
				a.startAlarmSnapshots(leaderCtx, live)
			}
		}, func() {
			liveMu.Lock()
			prev := activeLive
			activeLive = nil
			liveMu.Unlock()
			prev.Close()
			api.SetVideo(newVideo())
		}, log, videoControlRenew)
	}
	if cfg.Video.Deployed() {
		log.Info("camera live module configured", "mediaApi", cfg.Video.MediaAPIURL, "transcode", cfg.Video.Transcode)
	}
}

func (a *app) startAlarmSnapshots(ctx context.Context, live *video.Service) {
	if a.bus == nil || a.archive == nil {
		return
	}
	handler := video.AlarmSnapshotHandler(
		func() *video.Service { return live },
		func(c context.Context, tenant, deviceID string) ([]model.VideoCameraMapping, error) {
			byDevice, err := a.repo.ListVideoCameraMappingsByDeviceIDs(c, tenant, []string{deviceID})
			if err != nil {
				return nil, err
			}
			return byDevice[deviceID], nil
		},
		a.attachAlarmSnapshot,
		a.log,
	)
	if err := a.bus.Subscribe(ctx, model.TopicAlarmReported, "alarm-snapshots", handler); err != nil && a.log != nil {
		a.log.Warn("subscribe alarm camera snapshots failed", "error", err)
	}
}

func (a *app) attachAlarmSnapshot(ctx context.Context, alarm model.Alarm, snap video.CapturedSnapshot) error {
	if a.archive == nil {
		return nil
	}
	current, err := a.repo.GetAlarm(ctx, alarm.TenantID, alarm.ID)
	if err != nil || current.Status == "CLOSED" || len(current.Attachments) >= model.MaxAlarmAttachments {
		return nil
	}
	name := video.SnapshotAttachmentName(snap.CameraID, snap.CameraName, snap.ContentType)
	for _, existing := range current.Attachments {
		if existing.Name == name {
			return nil
		}
	}
	digest := sha256.Sum256(snap.Data)
	att := model.AlarmAttachment{
		ID:          core.NewAlarmAttachmentID(),
		Name:        name,
		ContentType: snap.ContentType,
		Size:        int64(len(snap.Data)),
		SHA256:      hex.EncodeToString(digest[:]),
	}
	key := model.AlarmAttachmentKey(alarm.TenantID, alarm.ID, att.ID)
	if _, err = a.archive.PutObject(ctx, model.AlarmAttachmentBucket, key, bytes.NewReader(snap.Data), att.Size, snap.ContentType); err != nil {
		return err
	}
	if _, err = a.engine.AddAlarmAttachment(ctx, alarm.TenantID, alarm.ID, att, "video-snapshot"); err != nil {
		a.engine.DeleteObjectLater(ctx, model.AlarmAttachmentBucket, key)
		if errors.Is(err, model.ErrAlarmClosed) || errors.Is(err, model.ErrTooManyAttachments) {
			return nil
		}
		return err
	}
	return nil
}

// serve answers HTTP until a shutdown signal or a listener failure, then
// stops the process's components.
func (a *app) serve() {
	cfg, log := a.cfg, a.log
	server := &http.Server{Addr: cfg.HTTPAddr, Handler: a.api.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		log.Info("iot platform started", "addr", cfg.HTTPAddr, "devMode", cfg.DevMode)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "error", err)
			a.cancel()
		}
	}()
	<-a.ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	if err := server.Shutdown(shutdown); err != nil {
		log.Warn("http server shutdown incomplete", "error", err)
	}
	a.stopCapacity()
	bgDone := make(chan struct{})
	go func() {
		a.bgWg.Wait()
		close(bgDone)
	}()
	select {
	case <-bgDone:
	case <-time.After(5 * time.Second):
		log.Warn("background loops did not finish within shutdown grace window")
	}
	if err := a.realtime.Close(); err != nil {
		log.Warn("close realtime publisher", "error", err)
	}
	if err := a.bus.Close(); err != nil {
		log.Warn("close event bus", "error", err)
	}
	if err := a.repo.Close(); err != nil {
		log.Warn("close repository", "error", err)
	}
	for _, closeFn := range a.closers {
		closeFn()
	}
	log.Info("iot platform stopped")
	if a.logPush != nil {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), 5*time.Second)
		a.logPush.Close(flushCtx)
		flushCancel()
	}
}
func fatal(log *slog.Logger, msg string, err error) {
	if err != nil {
		log.Error(msg, "error", err)
		os.Exit(1)
	}
}

// aiReconcileInterval is how quickly API replicas and Harness instances pick
// up AI settings saved elsewhere or lost by a Harness restart.
const aiReconcileInterval = 10 * time.Second

func reconcileAI(ctx context.Context, reconciler *aiadapter.ProviderSync, log *slog.Logger) {
	ticker := time.NewTicker(aiReconcileInterval)
	defer ticker.Stop()
	lastErr := ""
	for {
		passCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := reconciler.Reconcile(passCtx)
		cancel()
		switch {
		case err != nil && err.Error() != lastErr:
			log.Warn("AI settings reconciliation incomplete; retrying", "error", err)
			lastErr = err.Error()
		case err == nil && lastErr != "":
			log.Info("AI settings reconciled")
			lastErr = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// mqttInboxDir keeps the historical per-role path unless IOT_INSTANCE_ID is
// set, so upgrading a single instance never orphans unacknowledged messages.
// Replicas of one role must each set a distinct IOT_INSTANCE_ID.
func mqttInboxDir(cfg config.Config) string {
	role := cfg.ProcessRole
	if role == "" {
		role = config.RoleCombined
	}
	if cfg.InstanceIDExplicit {
		return filepath.Join(cfg.DataDir, "mqtt-inbox", role, cfg.InstanceID)
	}
	return filepath.Join(cfg.DataDir, "mqtt-inbox", role)
}

func positiveOr(value int64, fallback int) int {
	if value > 0 {
		return int(value)
	}
	return fallback
}
