package aiadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"iot-platform/internal/ports"
)

type openAIChatRequest struct {
	Model    string              `json:"model"`
	Messages []map[string]string `json:"messages"`
	Stream   bool                `json:"stream"`
}

func TestOpenAICompatibleProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Fatalf("unexpected authorization header %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/chat/completions":
			var request openAIChatRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			if request.Model != "test-model" || len(request.Messages) != 2 {
				t.Fatalf("unexpected request %#v", request)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "chat_test", "choices": []any{map[string]any{"message": map[string]any{"content": "插件连接成功"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := NewOpenAICompatible("test", "Test Provider", server.URL, "test-model", "test-key")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	answer, err := client.Chat(context.Background(), "tenant", "hello")
	if err != nil || answer != "插件连接成功" {
		t.Fatalf("answer=%q err=%v", answer, err)
	}
}

func TestOpenAICompatibleBoundsAndSanitizesProviderErrors(t *testing.T) {
	leaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "Authorization: Bearer super-secret-key")
	}))
	defer leaky.Close()
	client, err := NewOpenAICompatible("test", "Test", leaky.URL, "model", "super-secret-key")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Chat(context.Background(), "tenant", "hello")
	if err == nil || strings.Contains(err.Error(), "super-secret-key") {
		t.Fatalf("provider error was not sanitized: %v", err)
	}

	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"`)
		_, _ = io.WriteString(w, strings.Repeat("x", maxAIProviderResponseBytes+1))
		_, _ = io.WriteString(w, `"}}]}`)
	}))
	defer oversized.Close()
	client, err = NewOpenAICompatible("test", "Test", oversized.URL, "model", "key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Chat(context.Background(), "tenant", "hello"); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("oversized provider response was accepted: %v", err)
	}
}

func TestOpenAICompatibleRejectsUserinfoAndCrossOriginRedirect(t *testing.T) {
	if _, err := NewOpenAICompatible("test", "Test", "https://secret@example.com", "model", "key"); err == nil {
		t.Fatal("provider URL with userinfo was accepted")
	}
	if _, err := NewOpenAICompatible("test", "Test", "https://example.com?token=secret", "model", "key"); err == nil {
		t.Fatal("provider URL with query credentials was accepted")
	}

	var redirectedRequests atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirectedRequests.Add(1)
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	client, err := NewOpenAICompatible("test", "Test", redirector.URL, "model", "key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Chat(context.Background(), "tenant", "hello"); err == nil {
		t.Fatal("cross-origin redirect was followed")
	}
	if redirectedRequests.Load() != 0 {
		t.Fatalf("redirect target received %d requests", redirectedRequests.Load())
	}
}

func TestOpenAICompatibleLimitsSameOriginRedirects(t *testing.T) {
	var requests atomic.Int32
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, serverURL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	serverURL = server.URL
	defer server.Close()
	client, err := NewOpenAICompatible("test", "Test", server.URL, "model", "key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Chat(context.Background(), "tenant", "hello"); err == nil {
		t.Fatal("same-origin redirect loop was not rejected")
	}
	if got := requests.Load(); got > 10 {
		t.Fatalf("redirect loop made %d requests", got)
	}
}

func TestProviderRegistry(t *testing.T) {
	registry := NewProviderRegistry()
	items := registry.List()
	ids := []string{}
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	if strings.Join(ids, ",") != "deepseek,disabled,openai-compatible" {
		t.Fatalf("expected DeepSeek, disabled and OpenAI-compatible providers only, got %v", ids)
	}
	if _, err := registry.Create(ports.AIPluginConfig{Provider: "ollama", BaseURL: "http://localhost:11434", Model: "qwen3"}); err == nil {
		t.Fatal("removed Ollama provider must not be creatable")
	}
	if _, err := registry.Create(ports.AIPluginConfig{Provider: "openai-compatible", BaseURL: "https://api.example/v1", Model: "remote-model"}); err != nil {
		t.Fatalf("keyless external OpenAI-compatible provider rejected: %v", err)
	}
	for _, item := range items {
		if item.ID != "disabled" && !item.Enabled {
			t.Fatalf("provider %q is not selectable in the test sandbox: %#v", item.ID, item)
		}
	}
	if _, err := registry.Create(ports.AIPluginConfig{Provider: "deepseek"}); err == nil {
		t.Fatal("DeepSeek plugin accepted a missing API key")
	}
	client, err := registry.Create(ports.AIPluginConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if info := client.(ports.AIInspectable).ProviderInfo(); info.ID != "disabled" || info.Enabled {
		t.Fatalf("unexpected fallback plugin %#v", info)
	}
}

func TestRuntimeAllowsInitialDeepSeekWithoutKeyButRejectsActivation(t *testing.T) {
	registry := NewProviderRegistry()
	cfg := ports.AIPluginConfig{Provider: "deepseek", Model: "deepseek-flash"}
	runtime, err := NewRuntimeProvider(registry, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.ProviderInfo().Enabled || runtime.CurrentConfig().Provider != "deepseek" {
		t.Fatal("missing-key provider must remain selected but unavailable")
	}
	if !errors.Is(runtime.Health(context.Background()), errDeepSeekKeyRequired) {
		t.Fatal("health should explain that a DeepSeek key is required")
	}
	if _, err := runtime.Chat(context.Background(), "tenant", "hello"); !errors.Is(err, errDeepSeekKeyRequired) {
		t.Fatal("missing-key chat should fail without contacting a provider")
	}
	if err := runtime.Configure(context.Background(), cfg); err == nil {
		t.Fatal("activation without a key must still be rejected")
	}
	if runtime.ProviderInfo().Enabled {
		t.Fatal("failed activation changed the pending provider")
	}
}

func TestSetLocalHostsConcurrentWithNewOpenAICompatible(t *testing.T) {
	defer SetLocalHosts(getLocalHosts())
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				SetLocalHosts("embedding,reranker,model.internal")
				_, _ = NewOpenAICompatible("custom", "Custom", "http://model.internal:8000/v1", "m", "")
			}
		}()
	}
	wg.Wait()
}
