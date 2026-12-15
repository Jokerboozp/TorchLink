package aiadapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino-ext/components/model/deepseek"
	"github.com/cloudwego/eino-ext/components/model/openai"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"iot-platform/internal/netguard"
	"iot-platform/internal/ports"
)

const maxAIProviderResponseBytes = 4 << 20

var errProviderResponseTooLarge = errors.New("response exceeded the size limit")

// OpenAICompatible wraps CloudWeGo Eino's DeepSeek and OpenAI ChatModel
// components behind the platform's netguard HTTP client for model management
// health checks and connection tests.
type OpenAICompatible struct {
	providerID, providerName, baseURL, model, apiKey string
	http                                             *http.Client
	chatModel                                        einomodel.ToolCallingChatModel
}

// openAIChatRequest is retained for internal provider tests.
type openAIChatRequest struct {
	Model    string              `json:"model"`
	Messages []map[string]string `json:"messages"`
	Stream   bool                `json:"stream"`
}

// localHosts lists the model services the deployment runs itself
// (IOT_LOCAL_AI_HOSTS); set once at startup.
var (
	localHostsMu sync.RWMutex
	localHosts   = ports.DefaultLocalAIHosts
)

// SetLocalHosts replaces the list of self-hosted model services.
func SetLocalHosts(hosts string) {
	localHostsMu.Lock()
	localHosts = hosts
	localHostsMu.Unlock()
}

func getLocalHosts() string {
	localHostsMu.RLock()
	hosts := localHosts
	localHostsMu.RUnlock()
	return hosts
}

// boundedResponseTransport enforces maxAIProviderResponseBytes on every
// provider HTTP response body and strips placeholder Authorization headers
// when a keyless local OpenAI-compatible provider is configured.
type boundedResponseTransport struct {
	base      http.RoundTripper
	stripAuth bool
}

func (t boundedResponseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.stripAuth && req.Header.Get("Authorization") != "" {
		req = req.Clone(req.Context())
		req.Header.Del("Authorization")
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.Body != nil {
		resp.Body = &sizeLimitedReadCloser{rc: resp.Body, remaining: maxAIProviderResponseBytes}
	}
	return resp, nil
}

type sizeLimitedReadCloser struct {
	rc        io.ReadCloser
	remaining int64
}

func (r *sizeLimitedReadCloser) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		var probe [1]byte
		n, err := r.rc.Read(probe[:])
		if n > 0 {
			return 0, errProviderResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.rc.Read(p)
	r.remaining -= int64(n)
	return n, err
}

func (r *sizeLimitedReadCloser) Close() error { return r.rc.Close() }

func NewOpenAICompatible(providerID, providerName, baseURL, modelName, apiKey string) (*OpenAICompatible, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("AI provider base URL must be an absolute HTTP(S) URL")
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, fmt.Errorf("AI provider model is required")
	}
	// The API key travels with every request, so a provider across the
	// internet must use HTTPS; plain HTTP is for models on the local network
	// (vLLM, Ollama, IOT_LOCAL_AI_HOSTS). Cloud metadata stays unreachable.
	if u.Scheme != "https" && !netguard.LocalHost(u.Hostname()) && !ports.LocalAIEndpoint(baseURL, getLocalHosts()) {
		return nil, fmt.Errorf("AI provider base URL must use HTTPS unless it is on the local network")
	}
	trimmedKey := strings.TrimSpace(apiKey)
	client := &http.Client{
		Timeout:   2 * time.Minute,
		Transport: boundedResponseTransport{base: netguard.PrivateNetworks.Transport(), stripAuth: trimmedKey == ""},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many AI provider redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, u.Scheme) || !strings.EqualFold(req.URL.Host, u.Host) {
				return fmt.Errorf("cross-origin AI provider redirect rejected")
			}
			return nil
		},
	}

	ctx := context.Background()
	var cm einomodel.ToolCallingChatModel
	if strings.EqualFold(strings.TrimSpace(providerID), "deepseek") {
		cm, err = deepseek.NewChatModel(ctx, &deepseek.ChatModelConfig{
			APIKey:     trimmedKey,
			BaseURL:    baseURL + "/",
			Path:       "chat/completions",
			Model:      modelName,
			Timeout:    2 * time.Minute,
			HTTPClient: client,
		})
	} else {
		keyForSDK := trimmedKey
		if keyForSDK == "" {
			keyForSDK = "not-required"
		}
		cm, err = openai.NewChatModel(ctx, &openai.ChatModelConfig{
			APIKey:     keyForSDK,
			BaseURL:    baseURL,
			Model:      modelName,
			HTTPClient: client,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("initialize %s client: %w", providerName, err)
	}
	return &OpenAICompatible{
		providerID:   providerID,
		providerName: providerName,
		baseURL:      baseURL,
		model:        modelName,
		apiKey:       trimmedKey,
		http:         client,
		chatModel:    cm,
	}, nil
}

func (o *OpenAICompatible) call(ctx context.Context, system, user string) (string, error) {
	msg, err := o.chatModel.Generate(ctx, []*schema.Message{
		schema.SystemMessage(system),
		schema.UserMessage(user),
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if errors.Is(err, errProviderResponseTooLarge) {
			return "", fmt.Errorf("%s response exceeded the size limit", o.providerName)
		}
		return "", fmt.Errorf("%s request failed", o.providerName)
	}
	if msg == nil || strings.TrimSpace(msg.Content) == "" {
		return "", fmt.Errorf("%s returned an empty response", o.providerName)
	}
	return msg.Content, nil
}

func (o *OpenAICompatible) Chat(ctx context.Context, tenant, question string) (string, error) {
	return o.call(ctx, "你是消防物联网运维助手。仅依据受控平台数据回答，缺少数据时明确说明，不能直接控制设备。租户："+tenant, question)
}

func (o *OpenAICompatible) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.baseURL+"/models", nil)
	if err != nil {
		return fmt.Errorf("%s health check could not be created", o.providerName)
	}
	if o.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.apiKey)
	}
	resp, err := o.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s health check failed", o.providerName)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s", o.providerName, resp.Status)
	}
	return nil
}

func (o *OpenAICompatible) ProviderInfo() ports.AIPluginInfo {
	return ports.AIPluginInfo{ID: o.providerID, Name: o.providerName, Description: "OpenAI-compatible model provider plugin", DefaultBaseURL: o.baseURL, DefaultModel: o.model, Model: o.model, RequiresAPIKey: o.providerID == "deepseek", Enabled: true, Capabilities: []string{"chat", "alarm-analysis", "rule-draft", "json-output"}}
}

var _ ports.AIClient = (*OpenAICompatible)(nil)
var _ ports.AIInspectable = (*OpenAICompatible)(nil)
