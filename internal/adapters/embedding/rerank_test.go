package embedding

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRerankerPreservesNormalizedProbabilitiesAndSendsAPIKey(t *testing.T) {
	var authHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.92},{"index":1,"relevance_score":0.15}]}`))
	}))
	defer server.Close()
	defer SetLocalHosts(getLocalHosts())
	SetLocalHosts("127.0.0.1")

	r, err := NewReranker(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.SetAPIKey("sk-rerank-test")
	scores, err := r.Rerank(context.Background(), "烟感误报", []string{"烟感处置", "水泵维修"})
	if err != nil {
		t.Fatal(err)
	}
	if authHeader != "Bearer sk-rerank-test" {
		t.Fatalf("Authorization header = %q, want Bearer token", authHeader)
	}
	if math.Abs(scores[0]-0.92) > 1e-9 || math.Abs(scores[1]-0.15) > 1e-9 {
		t.Fatalf("already-normalized probabilities were distorted: %v", scores)
	}
}

func TestRerankerNormalizesMixedLogitsMonotonically(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":1.1},{"index":1,"relevance_score":0.9}]}`))
	}))
	defer server.Close()
	defer SetLocalHosts(getLocalHosts())
	SetLocalHosts("127.0.0.1")

	r, err := NewReranker(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	scores, err := r.Rerank(context.Background(), "水压", []string{"高相关", "次相关"})
	if err != nil {
		t.Fatal(err)
	}
	if scores[0] <= scores[1] || scores[0] <= 0 || scores[0] >= 1 || scores[1] <= 0 || scores[1] >= 1 {
		t.Fatalf("mixed logits must be sigmoid-normalized monotonically, got %v", scores)
	}
}
