package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/logctx"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/auth"
	"iot-platform/internal/config"
	"iot-platform/internal/core"
	"iot-platform/internal/metrics"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

func TestAIProviderURLFormat(t *testing.T) {
	tests := []struct {
		name, target string
		want         bool
	}{
		{name: "official API", target: "https://api.deepseek.com/v1", want: true},
		{name: "default HTTPS port", target: "https://api.deepseek.com:443", want: true},
		{name: "private vLLM port", target: "http://localhost:8000/v1", want: true},
		{name: "custom local port", target: "http://localhost:8080", want: true},
		{name: "remote LAN model", target: "http://192.168.10.20:9000/v1", want: true},
		{name: "custom cloud model", target: "https://models.example.com/v1", want: true},
		{name: "IPv6 model", target: "http://[::1]:8000", want: true},
		{name: "userinfo rejected", target: "https://token@api.deepseek.com", want: false},
		{name: "query rejected", target: "https://models.example.com?key=secret", want: false},
		{name: "fragment rejected", target: "https://models.example.com/#v1", want: false},
		{name: "markdown rejected", target: "[http://vllm:8000/v1](http://vllm:8000/v1)", want: false},
		{name: "unsupported scheme", target: "file:///tmp/provider", want: false},
		{name: "plain HTTP across the internet", target: "http://models.example.com/v1", want: false},
		{name: "public IP over HTTP", target: "http://8.8.8.8/v1", want: false},
		{name: "metadata address", target: "http://169.254.169.254/latest", want: false},
	}
	s := &Server{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.validateAIProviderURL(tt.target) == nil; got != tt.want {
				t.Fatalf("valid provider URL(%q)=%v want=%v", tt.target, got, tt.want)
			}
		})
	}
}

func TestBuiltinAdminCannotMintTokenForUnconfiguredTenant(t *testing.T) {
	cfg := config.Config{AdminUser: "admin", AdminPassword: "admin123", JWTSecret: "test-secret-at-least-32-characters"}
	s := &Server{cfg: cfg, auth: auth.New(cfg.JWTSecret), engine: &core.Engine{}}
	body, err := json.Marshal(map[string]string{"username": "admin", "password": "admin123", "tenantId": "tenant-attacker"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	s.login(resp, req)

	if resp.Code != http.StatusForbidden {
		t.Fatalf("unexpected status for unconfigured admin tenant: got=%d body=%s", resp.Code, resp.Body.String())
	}
	if bytes.Contains(resp.Body.Bytes(), []byte(`"accessToken"`)) {
		t.Fatal("unconfigured admin tenant response contains an access token")
	}
}

func TestBuiltinAdminCanUseConfiguredTenant(t *testing.T) {
	cfg := config.Config{AdminUser: "admin", AdminPassword: "admin123", AdminTenants: []string{"tenant-allowed"}, JWTSecret: "test-secret-at-least-32-characters"}
	s := &Server{cfg: cfg, auth: auth.New(cfg.JWTSecret), engine: &core.Engine{}}
	body, err := json.Marshal(map[string]string{"username": "admin", "password": "admin123", "tenantId": "tenant-allowed"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	s.login(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("configured admin tenant was rejected: status=%d body=%s", resp.Code, resp.Body.String())
	}
	var result struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	claims, err := s.auth.Parse(result.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TenantID != "tenant-allowed" || claims.Role != "admin" {
		t.Fatalf("unexpected configured admin claims: tenant=%q role=%q", claims.TenantID, claims.Role)
	}
}

// The login page sends no tenant: it falls back to the first configured
// admin tenant, not a fixed ID that may be missing from IOT_ADMIN_TENANTS.
func TestLoginWithoutTenantUsesFirstConfiguredTenant(t *testing.T) {
	cfg := config.Config{AdminUser: "admin", AdminPassword: "admin123", AdminTenants: []string{" ", "tenant-main", "tenant-other"}, JWTSecret: "test-secret-at-least-32-characters"}
	s := &Server{cfg: cfg, auth: auth.New(cfg.JWTSecret), engine: &core.Engine{}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"admin123"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	s.login(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("login without tenant failed: status=%d body=%s", resp.Code, resp.Body.String())
	}
	var result struct {
		AccessToken string `json:"accessToken"`
		TenantID    string `json:"tenantId"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	claims, err := s.auth.Parse(result.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if result.TenantID != "tenant-main" || claims.TenantID != "tenant-main" {
		t.Fatalf("unexpected default tenant: response=%q token=%q", result.TenantID, claims.TenantID)
	}
}

// Repeated wrong passwords lock the account for a while; a success before the
// limit clears the count, and the lock ends on its own.
func TestLoginLimiterLocksAccountAfterRepeatedFailures(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLoginLimiter(nil)
	l.now = func() time.Time { return now }
	for i := 0; i < loginMaxFailures-1; i++ {
		l.record("tenant\x00admin", false)
	}
	l.record("tenant\x00admin", true)
	for i := 0; i < loginMaxFailures-1; i++ {
		l.record("tenant\x00admin", false)
	}
	if l.retryAfter("tenant\x00admin") != 0 {
		t.Fatal("a success must reset earlier failures")
	}
	l.record("tenant\x00admin", false)
	if l.retryAfter("tenant\x00admin") <= 0 {
		t.Fatal("the account must be locked after the limit")
	}
	if l.retryAfter("tenant\x00other") != 0 {
		t.Fatal("other accounts must not be affected")
	}
	now = now.Add(loginLockout + time.Second)
	if l.retryAfter("tenant\x00admin") != 0 {
		t.Fatal("the lock must expire")
	}
}

// Routine successful requests (page polling, Prometheus scrapes) must not be
// written at the default info level; failures still are.
func TestAccessLogKeepsRoutineRequestsOutOfInfoLogs(t *testing.T) {
	var out bytes.Buffer
	// Production loggers add the request ID from the context (logctx).
	s := &Server{log: slog.New(logctx.NewHandler(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo}))), metrics: metrics.New()}
	router := newRouter()
	router.Use(requestID(), s.accessLog())
	router.GET("/metrics", func(c *routerContext) { c.String(http.StatusOK, "ok") })
	router.GET("/missing", func(c *routerContext) { c.Status(http.StatusNotFound) })
	router.GET("/broken", func(c *routerContext) { c.Status(http.StatusBadGateway) })

	for _, path := range []string{"/metrics", "/metrics", "/missing", "/broken"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Request-ID", "req"+strings.ReplaceAll(path, "/", "-"))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Header().Get("X-Request-ID") != r.Header.Get("X-Request-ID") {
			t.Fatal("request ID not echoed", w.Header())
		}
	}
	// An invalid caller ID is replaced instead of reaching logs.
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.Header.Set("X-Request-ID", "bad id\n")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if id := w.Header().Get("X-Request-ID"); len(id) != 16 {
		t.Fatal("invalid request ID kept", id)
	}
	if body := s.metrics.Prometheus(); !strings.Contains(body, `http_request_duration_seconds_count{route="/metrics",method="GET",code="200"} 3`) || !strings.Contains(body, `http_request_duration_seconds_bucket{route="/broken",method="GET",code="502",le="0.005"}`) {
		t.Fatalf("request latency not recorded: %s", body)
	}
	logged := out.String()
	if !strings.Contains(logged, `"requestId":"req-broken"`) {
		t.Fatalf("access log lacks the request ID: %s", logged)
	}
	if strings.Contains(logged, `"path":"/metrics"`) {
		t.Fatalf("successful request logged at info level: %s", logged)
	}
	if !strings.Contains(logged, `"level":"INFO","msg":"http request","method":"GET","path":"/missing"`) {
		t.Fatalf("client error not logged at info: %s", logged)
	}
	if !strings.Contains(logged, `"level":"WARN","msg":"http request","method":"GET","path":"/broken"`) {
		t.Fatalf("server error not logged at warn: %s", logged)
	}
}

func TestParseListPaginationSupportsPageAndLegacyOffset(t *testing.T) {
	tests := []struct {
		name                string
		query               string
		page, pageSize, off int
	}{
		{name: "page contract", query: "page=3&pageSize=50", page: 3, pageSize: 50, off: 100},
		{name: "legacy contract", query: "limit=7&offset=14", page: 3, pageSize: 7, off: 14},
		{name: "server cap", query: "page=2&pageSize=1000", page: 2, pageSize: maxPageSize, off: maxPageSize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/v1/products?"+tt.query, nil)
			got := parseListPagination(r)
			if got.Page != tt.page || got.PageSize != tt.pageSize || got.Offset != tt.off {
				t.Fatalf("pagination=%+v, want page=%d pageSize=%d offset=%d", got, tt.page, tt.pageSize, tt.off)
			}
		})
	}
}

func TestMemoryProductPaginationReturnsPageAndTotal(t *testing.T) {
	repo := memory.NewRepository()
	for index := 0; index < 3; index++ {
		if err := repo.SaveProduct(context.Background(), model.Product{TenantID: "tenant_001", ID: "product_" + string(rune('a'+index)), UpdatedAt: int64(index + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	items, total, err := repo.ListProductsPage(context.Background(), "tenant_001", "", 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(items) != 2 {
		t.Fatalf("page len=%d total=%d, want len=2 total=3", len(items), total)
	}
}

func TestMemoryPropertyHistoryPaginationKeepsLatestPageChronological(t *testing.T) {
	repo := memory.NewRepository()
	for index := 1; index <= 3; index++ {
		if err := repo.SaveStandardMessage(context.Background(), model.StandardMessage{
			TenantID: "tenant_001", DeviceID: "device_001", MessageID: "message_" + string(rune('0'+index)), Timestamp: int64(index),
			Properties: map[string]any{"temperature": index},
		}); err != nil {
			t.Fatal(err)
		}
	}
	items, total, err := repo.PropertyHistoryPage(context.Background(), "tenant_001", "device_001", "temperature", 0, 0, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(items) != 2 || items[0]["timestamp"] != int64(2) || items[1]["timestamp"] != int64(3) {
		t.Fatalf("history page=%#v total=%d, want timestamps 2,3 and total 3", items, total)
	}
}

func TestPropertyHistoryValidatesQuery(t *testing.T) {
	repo := memory.NewRepository()
	if err := repo.SaveManagedDevice(context.Background(), model.ManagedDevice{ID: "device_001", TenantID: "tenant-a", ProductID: "product_001"}); err != nil {
		t.Fatal(err)
	}
	api := New(config.Config{JWTSecret: "audit-only-secret-at-least-32-characters"}, &core.Engine{Repo: devicescope.Wrap(repo)}, metrics.New(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	token, err := api.auth.Issue("audit", "tenant-a", "viewer", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"property=temp-c": http.StatusOK, "property=a&start=foo": 422, "property=a&start=3&end=2": 422, "property=a&end=-1": 422, "property=x%09y": http.StatusUnprocessableEntity, "property=" + strings.Repeat("a", 257): http.StatusUnprocessableEntity} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/devices/device_001/properties/history?"+query, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		api.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: status=%d want %d", query, w.Code, want)
		}
	}
}

func TestOversizedPaginationThroughHTTP(t *testing.T) {
	repo := memory.NewRepository()
	if err := repo.SaveProduct(context.Background(), model.Product{ID: "first-product", TenantID: "tenant-a"}); err != nil {
		t.Fatal(err)
	}
	api := New(config.Config{JWTSecret: "audit-only-secret-at-least-32-characters"}, &core.Engine{Repo: devicescope.Wrap(repo)}, metrics.New(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	token, err := api.auth.Issue("audit", "tenant-a", "viewer", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/ai/providers", "/api/v1/products"} {
		for _, query := range []string{"page=1&pageSize=20", "page=9223372036854775807&pageSize=20", "page=999999999999999999999999999999&pageSize=100", "offset=9223372036854775807&limit=1"} {
			r := httptest.NewRequest(http.MethodGet, path+"?"+query, nil)
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			api.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("%s?%s: status=%d", path, query, w.Code)
			}
			var result struct {
				Items []json.RawMessage `json:"items"`
				Total int               `json:"total"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if query != "page=1&pageSize=20" && len(result.Items) != 0 {
				t.Errorf("%s?%s: oversized page returned first-page data", path, query)
			}
			if path == "/api/v1/products" && (result.Total != 1 || (query == "page=1&pageSize=20" && len(result.Items) != 1)) {
				t.Errorf("product pagination lost total or normal page: %+v", result)
			}
		}
	}
}

func TestPaginationArithmeticStaysInRange(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	for _, size := range []int{1, 20, 100} {
		for _, param := range []string{"page", "offset"} {
			r := httptest.NewRequest(http.MethodGet, "/?"+param+"="+strconv.Itoa(maxInt)+"&pageSize="+strconv.Itoa(size), nil)
			p := parseListPagination(r)
			if p.Page < 1 || p.Offset < 0 || p.Offset > maxInt-p.PageSize {
				t.Fatalf("unsafe pagination: %+v", p)
			}
		}
	}
}

func TestPageItemsHandlesInvalidAndOverflowingBounds(t *testing.T) {
	for _, p := range []listPagination{{Offset: -1, PageSize: 20}, {Offset: 0, PageSize: -1}, {Offset: 1, PageSize: int(^uint(0) >> 1)}} {
		items, total := pageItems([]int{1, 2, 3}, p)
		if total != 3 {
			t.Fatalf("total=%d", total)
		}
		if p.Offset < 0 || p.PageSize < 0 {
			if len(items) != 0 {
				t.Fatalf("invalid bounds returned data: %v", items)
			}
		} else if len(items) != 2 || items[0] != 2 {
			t.Fatalf("overflowing size lost remaining items: %v", items)
		}
	}
}

func TestMetricsEndpointRequiresTokenWhenConfigured(t *testing.T) {
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewRealtime(), parser.NewPlatformRegistry(t.TempDir()), log)
	cfg := config.Load()
	cfg.MetricsToken = strings.Repeat("m", 32)
	server := New(cfg, engine, metrics.New(), log)

	noAuth := httptest.NewRecorder()
	server.Handler().ServeHTTP(noAuth, httptest.NewRequest("GET", "/metrics", nil))
	if noAuth.Code != http.StatusUnauthorized {
		t.Fatal("metrics served without the configured token", noAuth.Code)
	}
	wrong := httptest.NewRequest("GET", "/metrics", nil)
	wrong.Header.Set("Authorization", "Bearer "+strings.Repeat("x", 32))
	if w := serve(server, wrong); w.Code != http.StatusUnauthorized {
		t.Fatal("metrics accepted wrong token", w.Code)
	}
	good := httptest.NewRequest("GET", "/metrics", nil)
	good.Header.Set("Authorization", "Bearer "+cfg.MetricsToken)
	if w := serve(server, good); w.Code != 200 {
		t.Fatal("metrics rejected the configured token", w.Code)
	}
}

// Built-in administrator tokens carry a version derived from the configured
// password, so a password change invalidates tokens issued before it.
func TestBuiltinAdminTokenRevokedByPasswordChange(t *testing.T) {
	cfg := config.Config{AdminUser: "root", AdminPassword: "first-password", JWTSecret: "admin-version-secret-at-least-32-characters"}
	api := New(cfg, &core.Engine{Repo: devicescope.Wrap(memory.NewRepository())}, metrics.New(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	stale, err := api.auth.IssueWithVersion("root", "tenant-a", "admin", api.adminSessionVersion()+1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	current, err := api.auth.IssueWithVersion("root", "tenant-a", "admin", api.adminSessionVersion(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]int{stale: http.StatusUnauthorized, current: http.StatusOK} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/products", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		api.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("status=%d want %d", w.Code, want)
		}
	}
}

// Unexpected failures answer a reference instead of the error text, which can
// carry dependency hosts or credentials; the log keeps the detail.
func TestInternalErrorHidesDetailAndLogsReference(t *testing.T) {
	var logs bytes.Buffer
	api := New(config.Config{JWTSecret: "internal-error-secret-at-least-32-characters"}, &core.Engine{Repo: devicescope.Wrap(memory.NewRepository())}, metrics.New(), slog.New(slog.NewTextHandler(&logs, nil)))
	w := httptest.NewRecorder()
	api.internalError(w, httptest.NewRequest(http.MethodGet, "/api/v1/products", nil), errors.New("dial tcp 10.0.0.5:5432: password authentication failed"))
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	reference, _ := body["traceId"].(string)
	if w.Code != http.StatusInternalServerError || reference == "" || strings.Contains(w.Body.String(), "10.0.0.5") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(logs.String(), reference) || !strings.Contains(logs.String(), "10.0.0.5") {
		t.Fatalf("log lacks reference or detail: %s", logs.String())
	}
}

func serve(server *Server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, r)
	return w
}

type healthRepository struct {
	*memory.Repository
	err  error
	slow bool
}

func (r healthRepository) Health(ctx context.Context) error {
	if r.slow {
		<-ctx.Done()
		return ctx.Err()
	}
	return r.err
}

type slowBus struct{ ports.EventBus }

func (slowBus) Health(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

// Readiness fails for required dependencies, and one slow check does not turn
// the others into failures because every check has its own timeout.
func TestReadinessChecksRequiredDependenciesConcurrently(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	type readiness struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	probe := func(repo ports.Repository, bus ports.EventBus) (int, readiness) {
		t.Helper()
		engine := core.New(devicescope.Wrap(repo), archive, bus, local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), log)
		registry := metrics.New()
		server := New(config.Config{DevMode: true}, engine, registry, log)
		w := serve(server, httptest.NewRequest("GET", "/health/ready", nil))
		var got readiness
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err, w.Body.String())
		}
		return w.Code, got
	}
	if code, got := probe(healthRepository{Repository: memory.NewRepository(), err: errors.New("postgres down")}, local.NewBus()); code != 503 || got.Checks["repository"] != "unavailable" {
		t.Fatalf("repository outage must fail readiness: %d %#v", code, got)
	}
	start := time.Now()
	code, got := probe(healthRepository{Repository: memory.NewRepository()}, slowBus{local.NewBus()})
	if code != 503 || got.Checks["eventBus"] != "unavailable" || got.Checks["repository"] != "ok" || got.Checks["realtime"] != "ok" {
		t.Fatalf("a slow check must fail alone: %d %#v", code, got)
	}
	if elapsed := time.Since(start); elapsed > readinessTimeout+2*time.Second {
		t.Fatalf("checks did not run concurrently: %s", elapsed)
	}
}
