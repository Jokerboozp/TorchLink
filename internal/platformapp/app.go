package platformapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	aiadapter "iot-platform/internal/adapters/ai"
	einoruntime "iot-platform/internal/adapters/ai/eino"
	"iot-platform/internal/adapters/embedding"
	"iot-platform/internal/adapters/knowledge"
	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	mqttadapter "iot-platform/internal/adapters/mqtt"
	"iot-platform/internal/adapters/postgres"
	"iot-platform/internal/aiworkflow"
	"iot-platform/internal/auth"
	"iot-platform/internal/cameras"
	"iot-platform/internal/config"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/httpapi"
	"iot-platform/internal/logctx"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/notify"
	"iot-platform/internal/onboarding"
	"iot-platform/internal/parser"
	"iot-platform/internal/plugin"
	"iot-platform/internal/ports"

	"iot-platform/internal/protocolrunner"
	"iot-platform/internal/protocolruntime"
	"iot-platform/internal/ratelimit"
	"iot-platform/internal/retention"
	"iot-platform/internal/sites"
	"iot-platform/internal/version"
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

// useProtocolRunner sends protocol execution to the runner; without one,
// uploaded protocol binaries run inside this process.
func useProtocolRunner(cfg config.Config, log *slog.Logger) {
	if cfg.ProtocolRunnerSocket == "" {
		log.Warn("protocol code runs inside the platform process without isolation", "devMode", cfg.DevMode)
		return
	}
	client := protocolrunner.NewClient(cfg.ProtocolRunnerSocket)
	parser.SetExecutor(client)

	healthCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Health(healthCtx); err != nil {
		log.Warn("protocol runner not reachable yet", "socket", cfg.ProtocolRunnerSocket, "error", err)
	} else {
		log.Info("protocol code runs in the isolated protocol runner", "socket", cfg.ProtocolRunnerSocket)
	}
}

func Run() {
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
	if strings.TrimSpace(os.Getenv("IOT_PROCESS_ROLE")) == config.RoleProtocolRunner {
		runProtocolRunner(log)
		return
	}
	cfg := config.Load()
	fatal(log, "validate configuration", cfg.Validate())
	useProtocolRunner(cfg, log)
	a := &app{cfg: cfg, log: log}
	if cfg.ProtocolRunnerSocket == "" {
		a.closers = append(a.closers, func() { parser.StopResidentWorkers(cfg.DataDir) })
	}
	var cancel context.CancelFunc
	a.ctx, cancel = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	a.cancel = cancel
	a.openStorage()
	a.openMessaging()
	a.buildEngine()
	a.plugins = plugin.NewRegistry(cfg.EnabledPlugins)
	a.engine.Plugins = a.plugins
	aiworkflow.RegisterDefaultPlugins(a.plugins, a.engine)
	embedding.SetLocalHosts(cfg.LocalAIHosts)
	aiadapter.SetLocalHosts(cfg.LocalAIHosts)
	if a.plugins.Enabled("ai-diagnosis") || a.plugins.Enabled("ai-inspection") {
		a.startAI()
	}
	if a.plugins.Enabled("knowledge") {
		a.startKnowledge()
	} else {
		log.Info("knowledge module disabled by IOT_ENABLED_PLUGINS")
	}
	if a.plugins.Enabled("cameras") {
		var camStore cameras.Store = cameras.NewMemoryStore()
		if a.postgresRepo != nil {
			camStore = a.postgresRepo.CameraStore()
		}
		camSvc, err := cameras.NewService(cfg.Cameras, cfg.JWTSecret, camStore, log)
		fatal(log, "initialize cameras module", err)
		a.cameras = camSvc
		a.plugins.RegisterModule(camSvc.ModulePlugin())
		camSvc.Start(a.ctx)
		a.closers = append(a.closers, camSvc.Close)
		log.Info("cameras module enabled", "mediaConfigured", camSvc.MediaConfigured(), "gb28181Enabled", camSvc.GB28181Configured())
	}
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
// order: storage, messaging, engine, AI, knowledge, API, access, jobs, then
// serves HTTP until a shutdown signal.
type app struct {
	ctx     context.Context
	cancel  context.CancelFunc
	cfg     config.Config
	log     *slog.Logger
	closers []func()

	repo         ports.Repository
	postgresRepo *postgres.Repository
	stores       stores
	limits       *ratelimit.Local
	archive      ports.Archive

	bus         ports.EventBus
	postgresBus *postgres.Bus
	lagBus      lagReporter
	realtime    ports.RealtimePublisher
	registry    *metrics.Registry
	mqttClient  *mqttadapter.Client
	emqxAdmin   *mqttadapter.Admin

	parsers           *parser.Registry
	engine            *core.Engine
	deps              core.Deps
	runtimeAI         *aiadapter.RuntimeProvider
	einoRuntime       *einoruntime.Runtime
	mcpTokens         *auth.Manager
	knowledgeRuntime  *core.KnowledgeRuntime
	api               *httpapi.Server
	cameras           *cameras.Service
	plugins           *plugin.Registry
	protocolListeners *protocolruntime.Listeners
	bgWg              sync.WaitGroup
}

// runBg tracks a long-lived background loop in bgWg so graceful shutdown waits for it.
func (a *app) runBg(fn func()) {
	a.bgWg.Add(1)
	go func() {
		defer a.bgWg.Done()
		fn()
	}()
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
		r, err := postgres.NewWithOptions(a.ctx, cfg.PostgresDSN, postgres.PoolOptions{
			MaxConns:          int32(positiveOr(cfg.PostgresMaxConns, 64)),
			MaxConnLifetime:   cfg.PostgresMaxConnLifetime,
			HealthCheckPeriod: cfg.PostgresHealthCheckPeriod,
			ConnectTimeout:    cfg.PostgresConnectTimeout,
		})
		fatal(log, "initialize postgres", err)
		r.SetAISecretKey(cfg.JWTSecret)
		a.repo, a.postgresRepo = r, r
		log.Info("repository enabled", "adapter", "postgres")
	}
	a.limits = ratelimit.NewLocal()
	a.stores = storesOf(a.repo)
	archive, err := local.NewArchive(filepath.Join(cfg.DataDir, "objects"))
	fatal(log, "initialize local archive", err)
	a.archive = archive
}

func (a *app) openMessaging() {
	cfg, log := a.cfg, a.log
	a.bus = local.NewBus()
	if a.postgresRepo != nil {
		pgBus := postgres.NewBus(a.postgresRepo.Pool())
		pgBus.SetLogger(log)
		pgBus.SetConsumerConcurrency(positiveOr(cfg.ConsumerConcurrency, 16))
		pgBus.SetMaxBlock(cfg.ConsumerMaxBlock)
		a.postgresBus, a.bus, a.lagBus = pgBus, pgBus, pgBus
		log.Info("event bus enabled", "adapter", "postgres")
	}
	discard := local.NewDiscardRealtime()
	a.realtime = discard
	a.registry = metrics.New()
	a.every(15*time.Second, func() { a.registry.Set("realtime_dropped_total", float64(discard.Dropped.Load())) })
	if a.postgresBus != nil {
		a.postgresBus.SetMetrics(a.registry)
	}
	if a.lagBus != nil {
		a.every(15*time.Second, func() {
			sampleCtx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
			lags, err := a.lagBus.ConsumerLag(sampleCtx)
			cancel()
			if err != nil {
				log.Warn("sample consumer lag", "error", err)
				a.registry.Set("bus_lag", math.NaN())
				a.registry.Set("bus_lag_observation_ok", 0)
				return
			}
			a.registry.Set("bus_lag_observation_ok", 1)
			var total int64
			for group, lag := range lags {
				total += lag
				a.registry.Set("bus_lag_"+postgres.MetricGroup(group), float64(lag))
			}
			a.registry.Set("bus_lag", float64(total))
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
			{Permission: "allow", Action: "subscribe", Topic: "/iot/raw/#"},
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
	a.registry.Set("mqtt_ingress_enabled", 1)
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
	a.mcpTokens = auth.New(auth.MCPSecret(cfg.JWTSecret, cfg.MCPJWTSecret))
	a.deps.MCPTokens = a.mcpTokens
	a.registry.SetProcessInfo("combined", cfg.InstanceID, version.Version)
	log.Info("platform build", "version", version.Version, "revision", version.Commit())
	if a.lagBus != nil && cfg.IngestMaxBacklog > 0 {
		a.watchBacklog()
	}
	var legacyRaw ports.RawMessageReader
	if reader, ok := a.archive.(ports.RawMessageReader); ok {
		legacyRaw = reader
	}
	a.deps.RawStore = &rawMessageStore{
		postgres: a.stores.postgresRaw,
		legacy:   legacyRaw,
	}
	a.deps.Metrics = a.registry
}

func (a *app) watchBacklog() {
	limit := a.cfg.IngestMaxBacklog
	paused := false
	var lastWarn time.Time
	failed := func(err error) {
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

	var activeRuns einoruntime.ActiveRunStore
	if a.postgresRepo != nil {
		activeRuns = einoruntime.NewPostgresActiveRunStore(a.postgresRepo.Pool(), cfg.InstanceID, log)
	}
	a.einoRuntime, err = einoruntime.New(einoruntime.Options{
		Engine:            a.engine,
		ManifestStore:     a.stores.manifestStore,
		ConversationStore: a.stores.conversationStore,
		ActiveRuns:        activeRuns,
		TokenVerifier:     a.mcpTokens,
		ProviderConfig:    providerConfig,
		LocalAIHosts:      cfg.LocalAIHosts,
		DefaultTimeout:    cfg.AIChatTimeout,
		Metrics:           a.registry,
		Log:               log,
	})
	fatal(log, "initialize embedded Eino AI workflow runtime", err)
	a.einoRuntime.StartStopListener(a.ctx)
	if providerConfig.Provider == "deepseek" && strings.TrimSpace(providerConfig.APIKey) == "" {
		log.Warn("DeepSeek API key is not configured; enter it in model management")
	}
	a.deps.AIWorkflows = a.einoRuntime
	a.deps.BusinessRunTimeout = cfg.AIBusinessTimeout
	a.deps.ChatRunTimeout = cfg.AIChatTimeout
	log.Info("embedded Eino AI workflow runtime enabled", "provider", providerConfig.Provider, "model", providerConfig.Model)
}

func (a *app) startKnowledge() {
	cfg, log, postgresRepo := a.cfg, a.log, a.postgresRepo
	if postgresRepo == nil {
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
		return knowledge.NewPostgres(postgresRepo.Pool(), client, knowledge.PostgresOptions{
			Provider:       c.BaseURL,
			Dimensions:     c.Dimensions,
			Preprocessing:  client.Signature(),
			ExpectedConfig: &c,
			EncryptSecret:  postgresRepo.EncryptAISecret,
			DecryptSecret:  postgresRepo.DecryptAISecret,
			Reranker:       reranker,
		}), nil
	}
	runtime, err := core.NewKnowledgeRuntime(embeddingConfig, activeConfig, factory, postgresRepo, postgresRepo, a.stores.knowledgeStore, postgresRepo, a.engine.Archive, log)
	fatal(log, "initialize postgres knowledge index", err)
	a.knowledgeRuntime = runtime
	a.deps.KB = runtime
	a.deps.KnowledgeReindex = runtime.StatusView
	a.runBg(func() { runtime.Run(a.ctx) })
	log.Info("knowledge index enabled", "adapter", "postgres-pgvector", "embeddingModel", embeddingConfig.Model, "bundledService", embedding.IsLocal(embeddingConfig), "apiKeyConfigured", embeddingConfig.APIKey != "", "rerank", reranker != nil)
}

func (a *app) startAPI() {
	log := a.log
	cfg := a.cfg
	components := core.Components{
		Parser:        true,
		Processor:     true,
		Jobs:          true,
		OfflineScan:   cfg.OfflineScan,
		DeviceSignals: cfg.DeviceSignalInterval,
	}
	if a.cameras != nil && a.cameras.MediaConfigured() {
		a.deps.CaptureAlarmSnapshot = a.captureAlarmCameraSnapshot
	}
	fatal(log, "install engine dependencies", a.engine.Install(a.deps))
	a.api = httpapi.NewWithPlugins(cfg, a.engine, a.registry, log, a.plugins)
	a.api.SetRateLimiter(a.limits)
	if cfg.Notify.Enabled && a.plugins.Enabled("notifications") {
		var store notify.Store = notify.NewMemoryStore()
		if a.postgresRepo != nil {
			store = a.postgresRepo.NotificationStore()
		}
		cipher, err := notify.NewCipher(cfg.JWTSecret)
		fatal(log, "initialize alarm notifications", err)
		notifications := &notify.Service{Store: store, Directory: a.api.NotificationDirectory(), Cipher: cipher, Sender: notify.NewSender(cfg.Notify.AllowedCIDRs), Metrics: a.registry, Log: log, WebURL: cfg.Notify.WebURL}
		a.api.SetNotifications(notifications)
		fatal(log, "subscribe alarm notifications", a.bus.Subscribe(a.ctx, model.TopicAlarmReported, model.GroupAlarmNotifications, notifications.HandleReported))
		fatal(log, "subscribe alarm recovery notifications", a.bus.Subscribe(a.ctx, model.TopicAlarmRecovered, model.GroupAlarmRecoveryNotifications, notifications.HandleRecovered))
		a.runBg(func() { notifications.Run(a.ctx, 2*time.Second) })
	}
	if a.plugins.Enabled("ai-diagnosis") {
		if len(cfg.AIAutoDiagnosisLevels) > 0 {
			fatal(log, "subscribe auto alarm diagnosis", a.bus.Subscribe(a.ctx, model.TopicAlarmRaised, "ai-auto-diagnosis", a.api.StartAutoAlarmAnalysis))
		}
		fatal(log, "subscribe rule alarm diagnosis", a.bus.Subscribe(a.ctx, model.TopicUIAction, "ai-rule-diagnosis", a.api.HandleRuleDiagnosisAction))
	}
	fatal(log, "start engine", a.engine.StartWith(a.ctx, components))
}

func (a *app) captureAlarmCameraSnapshot(ctx context.Context, alarm model.Alarm) error {
	if a.cameras == nil || !a.cameras.MediaConfigured() || a.archive == nil {
		return nil
	}
	var floorID, buildingID, unitID string
	if alarm.Location != nil {
		floorID = alarm.Location.FloorID
		buildingID = alarm.Location.BuildingID
		unitID = alarm.Location.UnitID
	} else if st, err := sites.New(a.repo).Snapshot(ctx, alarm.TenantID); err == nil {
		if loc := sites.Locate(st, alarm.DeviceID, alarm.ComponentID); loc != nil {
			floorID, buildingID, unitID = loc.FloorID, loc.BuildingID, loc.UnitID
		}
	}
	linked, err := a.cameras.MatchAlarmCameras(ctx, alarm.TenantID, alarm.DeviceID, floorID, buildingID, unitID)
	if err != nil || len(linked) == 0 {
		return err
	}
	data, camMeta, err := a.cameras.CaptureSnapshot(ctx, alarm.TenantID, linked[0].ID)
	if err != nil {
		return err
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("invalid snapshot image: %w", err)
	}
	contentType, ext := "image/jpeg", ".jpg"
	if format == "png" {
		contentType, ext = "image/png", ".png"
	} else if format != "jpeg" {
		return fmt.Errorf("unsupported snapshot format %q", format)
	}
	digest := sha256.Sum256(data)
	camName := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(strings.TrimSpace(camMeta.Name))
	if camName == "" {
		camName = linked[0].ID
	}
	att := model.AlarmAttachment{
		ID:          core.NewAlarmAttachmentID(),
		Name:        fmt.Sprintf("自动抓拍_%s_%s%s", camName, time.Now().Format("20060102_150405"), ext),
		ContentType: contentType,
		Size:        int64(len(data)),
		SHA256:      hex.EncodeToString(digest[:]),
	}
	key := model.AlarmAttachmentKey(alarm.TenantID, alarm.ID, att.ID)
	if _, err := a.archive.PutObject(ctx, model.AlarmAttachmentBucket, key, bytes.NewReader(data), att.Size, contentType); err != nil {
		return err
	}
	if _, err := a.engine.AddAlarmAttachment(ctx, alarm.TenantID, alarm.ID, att, "rule:auto-capture"); err != nil {
		a.engine.DeleteObjectLater(ctx, model.AlarmAttachmentBucket, key)
		return err
	}
	return nil
}

func (a *app) startAccess() {
	cfg, log, engine, repo := a.cfg, a.log, a.engine, a.repo
	ingest := func(c context.Context, raw model.RawMessage) error {
		_, _, err := engine.IngestRaw(c, raw)
		return err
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
	listeners.Start(a.ctx)
	log.Info("protocol listeners enabled", "transports", []string{"TCP", "UDP"})
	if a.mqttClient != nil {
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
}

func (a *app) storageStats() {
	if a.postgresRepo != nil {
		st := a.postgresRepo.Pool().Stat()
		a.registry.Set("postgres_pool_max_conns", float64(st.MaxConns()))
		a.registry.Set("postgres_pool_total_conns", float64(st.TotalConns()))
		a.registry.Set("postgres_pool_idle_conns", float64(st.IdleConns()))
		a.registry.Set("postgres_pool_acquired_conns", float64(st.AcquiredConns()))
		a.registry.Set("postgres_pool_empty_acquire_total", float64(st.EmptyAcquireCount()))
		a.registry.Set("postgres_pool_acquire_seconds_total", st.AcquireDuration().Seconds())
	}
}

func (a *app) startJobs() {
	cfg, ctx, engine, api := a.cfg, a.ctx, a.engine, a.api
	if a.postgresRepo != nil {
		location, err := time.LoadLocation(cfg.Retention.Timezone)
		if err != nil {
			location = time.Local
		}
		purger := retention.New(cfg.Retention, a.postgresRepo, a.registry, a.log, location)
		engine.RunSingleton(ctx, "retention", 10*time.Minute, purger.Tick)
	}
	engine.RunSingleton(ctx, "credential-revocation", 30*time.Second, api.RetryCredentialRevocationsOnce)
	engine.RunSingleton(ctx, "object-cleanup", 10*time.Minute, engine.CleanupObjectsOnce)
	if a.plugins.Enabled("ai-inspection") {
		if cfg.InspectionScheduleAt != "" {
			if hour, minute, err := config.ParseDailyHHMM(cfg.InspectionScheduleAt); err == nil {
				a.log.Info("daily scheduled smart inspection enabled", "dailyAt", cfg.InspectionScheduleAt, "timezone", "Asia/Shanghai")
				a.runBg(func() { a.runDailyInspectionSchedule(ctx, hour, minute) })
			}
		} else if cfg.InspectionScheduleInterval > 0 {
			interval := cfg.InspectionScheduleInterval
			if interval < 5*time.Minute {
				interval = 5 * time.Minute
			}
			a.log.Info("scheduled smart inspection enabled", "interval", interval.String())
			engine.RunSingleton(ctx, "smart-inspection-schedule", interval, func(jobCtx context.Context) error {
				return a.runScheduledInspectionWithRetry(jobCtx, interval >= 30*time.Minute)
			})
		}
	}
	a.plugins.StartModuleJobs(appJobRunner{app: a})
	a.runBg(func() { api.RunOnboardingTasks(ctx) })
}

type appJobRunner struct {
	app *app
}

func (r appJobRunner) RunSingleton(name string, interval time.Duration, fn func(context.Context) error) {
	r.app.engine.RunSingleton(r.app.ctx, name, interval, fn)
}

func (r appJobRunner) Go(fn func(context.Context)) {
	r.app.runBg(func() { fn(r.app.ctx) })
}

// nextDailyScheduleTime returns the next firing instant in loc at hour:minute strictly after now.
func nextDailyScheduleTime(now time.Time, hour, minute int, loc *time.Location) time.Time {
	if loc == nil {
		loc = model.ReportZone
	}
	local := now.In(loc)
	next := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if !next.After(local) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func (a *app) runScheduledInspectionWithRetry(ctx context.Context, allowRetry bool) error {
	err := a.api.RunScheduledInspectionOnce(ctx)
	if err == nil || !allowRetry || ctx.Err() != nil {
		return err
	}
	a.log.Warn("scheduled smart inspection failed; retrying once in 15m", "error", err)
	timer := time.NewTimer(15 * time.Minute)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return a.api.RunScheduledInspectionOnce(ctx)
	}
}

func (a *app) runDailyInspectionSchedule(ctx context.Context, hour, minute int) {
	for {
		next := nextDailyScheduleTime(time.Now(), hour, minute, model.ReportZone)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if err := a.runScheduledInspectionWithRetry(ctx, true); err != nil && ctx.Err() == nil {
			a.log.Warn("daily scheduled smart inspection failed", "error", err)
		}
	}
}

func (a *app) wireAPI() {
	api := a.api
	if a.mqttClient != nil {
		api.SetMQTTHealth(a.mqttClient.Probe)
	}
	api.SetAIProviderRuntime(a.runtimeAI)
	if a.knowledgeRuntime != nil {
		api.SetEmbeddingRuntime(a.knowledgeRuntime)
	}
	if a.postgresRepo != nil && a.plugins.Enabled("knowledge") {
		api.SetKnowledgeJobs(a.postgresRepo)
	}
	api.SetAIProviderStore(a.stores.aiProviderStore)
	if a.einoRuntime != nil {
		api.SetAIWorkflowProvider(a.einoRuntime)
	}
	api.SetAIManifestStore(a.stores.manifestStore)
	if a.cameras != nil {
		api.SetCameras(a.cameras)
	}
	api.SetProtocolListeners(a.protocolListeners)
}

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
}

func fatal(log *slog.Logger, msg string, err error) {
	if err != nil {
		log.Error(msg, "error", err)
		os.Exit(1)
	}
}

func mqttInboxDir(cfg config.Config) string {
	if cfg.InstanceIDExplicit {
		return filepath.Join(cfg.DataDir, "mqtt-inbox", "combined", cfg.InstanceID)
	}
	return filepath.Join(cfg.DataDir, "mqtt-inbox", "combined")
}

func positiveOr(value int64, fallback int) int {
	if value > 0 {
		return int(value)
	}
	return fallback
}
