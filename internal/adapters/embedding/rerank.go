package embedding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"iot-platform/internal/netguard"
	"iot-platform/internal/ports"
)

// Reranker scores passages against a question with a cross-encoder behind a
// /v1/rerank endpoint (the bundled llama.cpp reranker, or a Jina / Cohere
// compatible API).
type Reranker struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

var _ ports.Reranker = (*Reranker)(nil)

// NewReranker accepts the bundled service (IOT_LOCAL_AI_HOSTS) or an HTTPS API.
func NewReranker(baseURL string, timeout time.Duration) (*Reranker, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(baseURL)
	local := ports.LocalAIEndpoint(baseURL, getLocalHosts())
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && !local) || (!local && !validExternalAIURL(baseURL)) {
		return nil, errors.New("rerank URL must be the bundled rerank service or an HTTPS API")
	}
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	var transport http.RoundTripper = externalEmbeddingTransport
	if local {
		transport = netguard.Direct()
	}
	return &Reranker{baseURL: baseURL, http: &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("rerank service redirects are not followed")
	}}}, nil
}

// NewRerankerWithKey configures a reranker with an optional Bearer API key.
func NewRerankerWithKey(baseURL, apiKey string, timeout time.Duration) (*Reranker, error) {
	r, err := NewReranker(baseURL, timeout)
	if err != nil {
		return nil, err
	}
	r.SetAPIKey(apiKey)
	return r, nil
}

// SetAPIKey configures an optional Bearer token sent to external rerank APIs.
func (r *Reranker) SetAPIKey(apiKey string) {
	r.apiKey = strings.TrimSpace(apiKey)
}

// Rerank returns one relevance in [0, 1] per document, in document order.
func (r *Reranker) Rerank(ctx context.Context, query string, documents []string) ([]float64, error) {
	body, err := json.Marshal(map[string]any{"model": "reranker", "query": query, "documents": documents})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/v1/rerank", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, errors.New("rerank service unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("rerank service returned HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Results []struct {
			Index int     `json:"index"`
			Score float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed); err != nil {
		return nil, errors.New("rerank service returned invalid JSON")
	}
	scores := make([]float64, len(documents))
	seen := make([]bool, len(documents))
	needsSigmoid := false
	for _, item := range parsed.Results {
		if item.Index < 0 || item.Index >= len(documents) || seen[item.Index] || math.IsNaN(item.Score) || math.IsInf(item.Score, 0) {
			return nil, errors.New("rerank service returned invalid results")
		}
		if item.Score < 0 || item.Score > 1 {
			needsSigmoid = true
		}
		scores[item.Index], seen[item.Index] = item.Score, true
	}
	for _, ok := range seen {
		if !ok {
			return nil, errors.New("rerank service did not score every document")
		}
	}
	if needsSigmoid {
		// Cross-encoders that return raw logits are normalized batch-wide so
		// relative ordering is preserved without distorting already-normalized
		// [0, 1] probabilities from Jina/Cohere/SiliconFlow/BGE APIs.
		for i, score := range scores {
			scores[i] = 1 / (1 + math.Exp(-score))
		}
	}
	return scores, nil
}
