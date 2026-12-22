package core

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/auth"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

type stubWorkflows struct {
	mu     sync.Mutex
	reqs   []ports.AIWorkflowRequest
	Answer func(req ports.AIWorkflowRequest) (string, error)
}

func (s *stubWorkflows) StreamChat(_ context.Context, req ports.AIWorkflowRequest, _ func(ports.AIWorkflowEvent) error) (ports.AIWorkflowResult, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	if s.Answer != nil {
		ans, err := s.Answer(req)
		return ports.AIWorkflowResult{RunID: req.RunID, WorkflowID: req.WorkflowID, Answer: ans, Model: "aitest-model", WorkflowVersion: "1.0.0"}, err
	}
	return ports.AIWorkflowResult{RunID: req.RunID, WorkflowID: req.WorkflowID, Answer: "{}", Model: "aitest-model", WorkflowVersion: "1.0.0"}, nil
}

func (s *stubWorkflows) ListWorkflows(context.Context) ([]ports.AIWorkflowPlugin, error) {
	return nil, nil
}
func (s *stubWorkflows) Health(context.Context) error { return nil }

func newBusinessEngine(t *testing.T, answer func(req ports.AIWorkflowRequest) (string, error)) (*Engine, *memory.Repository, *stubWorkflows) {
	t.Helper()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := New(repo, archive, local.NewBus(), local.NewRealtime(), parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	workflows := &stubWorkflows{Answer: answer}
	e.AIWorkflows, e.HarnessTokens = workflows, auth.New("test-harness-secret")
	return e, repo, workflows
}
