package einoruntime_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	einoruntime "iot-platform/internal/adapters/ai/eino"
	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/auth"
	"iot-platform/internal/core"
	"iot-platform/internal/devicescope"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

type stubChatModel struct {
	mu          sync.Mutex
	calls       int
	seenHistory [][]*schema.Message
	generateFn  func(ctx context.Context, call int, in []*schema.Message) (*schema.Message, error)
	streamFn    func(ctx context.Context, call int, in []*schema.Message) (*schema.StreamReader[*schema.Message], error)
}

func (m *stubChatModel) Generate(ctx context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.calls++
	call := m.calls
	m.seenHistory = append(m.seenHistory, append([]*schema.Message(nil), in...))
	m.mu.Unlock()
	if m.generateFn != nil {
		return m.generateFn(ctx, call, in)
	}
	return schema.AssistantMessage("ok", nil), nil
}

func (m *stubChatModel) Stream(ctx context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	m.mu.Lock()
	m.calls++
	call := m.calls
	m.seenHistory = append(m.seenHistory, append([]*schema.Message(nil), in...))
	m.mu.Unlock()
	if m.streamFn != nil {
		return m.streamFn(ctx, call, in)
	}
	sr, sw := schema.Pipe[*schema.Message](2)
	go func() {
		defer sw.Close()
		sw.Send(&schema.Message{Role: schema.Assistant, Content: "hello "}, nil)
		sw.Send(&schema.Message{
			Role:    schema.Assistant,
			Content: "world",
			ResponseMeta: &schema.ResponseMeta{
				Usage: &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
			},
		}, nil)
	}()
	return sr, nil
}

func (m *stubChatModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func newTestSetup(t *testing.T, cm *stubChatModel) (*einoruntime.Runtime, *core.Engine, *memory.Repository, *auth.Manager) {
	t.Helper()
	repo := memory.NewRepository()
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine := core.New(devicescope.Wrap(repo), archive, local.NewBus(), local.NewDiscardRealtime(), parser.NewRegistry(), nil)
	tokens := auth.New("test-secret-for-eino-runtime-unit-tests-123456")
	rt, err := einoruntime.New(einoruntime.Options{
		Engine:            engine,
		ManifestStore:     repo,
		ConversationStore: repo,
		TokenVerifier:     tokens,
		ProviderConfig: ports.AIPluginConfig{
			Provider: "deepseek",
			BaseURL:  "https://api.deepseek.com",
			Model:    "deepseek-chat",
			APIKey:   "sk-test",
		},
		ModelFactory: func(_ context.Context, _ ports.AIPluginConfig, _ int, _ bool) (einomodel.ToolCallingChatModel, error) {
			return cm, nil
		},
	})
	if err != nil {
		t.Fatalf("einoruntime.New: %v", err)
	}
	return rt, engine, repo, tokens
}

func TestBuiltinCatalogAndDynamicAgentCRUD(t *testing.T) {
	rt, _, _, _ := newTestSetup(t, &stubChatModel{})
	ctx := context.Background()

	plugins, err := rt.ListWorkflows(ctx)
	if err != nil {
		t.Fatalf("ListWorkflows: %v", err)
	}
	if len(plugins) != 5 {
		t.Fatalf("got %d builtin workflows, want 5", len(plugins))
	}

	custom := ports.AIWorkflowManifest{
		SchemaVersion: 1,
		ID:            "custom-fire-helper",
		Name:          "消防助手",
		Description:   "自定义助手",
		Version:       "1.0.0",
		Enabled:       true,
		Persona:       "你是自定义消防助手。",
		DefaultModel:  "deepseek-chat",
		MaxTokens:     2048,
		Capabilities:  []string{"问答"},
		AllowedTools:  []string{"mcp__iot__query_system_overview"},
	}
	if _, err := rt.SaveWorkflow(ctx, custom); err != nil {
		t.Fatalf("SaveWorkflow: %v", err)
	}
	all, err := rt.ListWorkflowManifests(ctx)
	if err != nil || len(all) != 6 {
		t.Fatalf("ListWorkflowManifests = %d, err = %v", len(all), err)
	}
	if err := rt.DeleteWorkflow(ctx, custom.ID); err != nil {
		t.Fatalf("DeleteWorkflow: %v", err)
	}
	all, _ = rt.ListWorkflowManifests(ctx)
	if len(all) != 5 {
		t.Fatalf("after delete got %d manifests, want 5", len(all))
	}
	if err := rt.DeleteWorkflow(ctx, "ops-assistant"); err == nil {
		t.Fatal("expected error deleting builtin workflow")
	}
}

func TestStructuredGraphRetriesValidationOnce(t *testing.T) {
	validRule := `{"name":"高温告警","alarmType":"HIGH_TEMPERATURE","level":"HIGH","match":"all","conditions":[{"field":"temp","operator":">","value":60}]}`
	cm := &stubChatModel{
		generateFn: func(_ context.Context, call int, in []*schema.Message) (*schema.Message, error) {
			if call == 1 {
				// First attempt returns invalid JSON so validate node routes back once.
				return &schema.Message{
					Role:    schema.Assistant,
					Content: `{"name":"bad"}`,
				}, nil
			}
			// Second attempt must receive the validation feedback message.
			if len(in) < 4 {
				t.Errorf("expected correction turn in messages, got %d messages", len(in))
			}
			return &schema.Message{
				Role:    schema.Assistant,
				Content: validRule,
				ResponseMeta: &schema.ResponseMeta{
					Usage: &schema.TokenUsage{PromptTokens: 20, CompletionTokens: 15, TotalTokens: 35},
				},
			}, nil
		},
	}
	rt, _, _, _ := newTestSetup(t, cm)
	ctx := context.Background()

	res, err := rt.StreamChat(ctx, ports.AIWorkflowRequest{
		TenantID:   "t1",
		Actor:      "admin",
		RunID:      "run-rule-1",
		WorkflowID: "rule-drafter",
		Question:   "温度大于 60 度告警",
		OneShot:    true,
	}, nil)
	if err != nil {
		t.Fatalf("StreamChat rule-drafter failed: %v", err)
	}
	if cm.calls != 2 {
		t.Fatalf("expected 2 model calls (1 initial + 1 self-correction), got %d", cm.calls)
	}
	if res.Answer != validRule {
		t.Fatalf("unexpected answer: %s", res.Answer)
	}
}

func TestReActConversationHistoryAndStopRun(t *testing.T) {
	started := make(chan struct{}, 1)
	cm := &stubChatModel{
		streamFn: func(ctx context.Context, _ int, _ []*schema.Message) (*schema.StreamReader[*schema.Message], error) {
			started <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	rt, _, repo, _ := newTestSetup(t, cm)
	ctx := context.Background()

	// Seed prior conversation history.
	_ = repo.AppendAIConversationTurn(ctx, model.AIConversation{
		ID: "conv-1", TenantID: "t1", Actor: "alice", WorkflowID: "ops-assistant", AccessVersion: "v1", UpdatedAt: time.Now().UnixMilli(),
	}, []model.AIConversationMessage{
		{Role: "user", Text: "之前的问题", CreatedAt: 1},
		{Role: "assistant", Text: "之前的回答", CreatedAt: 2},
	})

	var terminal ports.AIWorkflowEvent
	done := make(chan error, 1)
	go func() {
		_, err := rt.StreamChat(ctx, ports.AIWorkflowRequest{
			TenantID:          "t1",
			Actor:             "alice",
			RunID:             "run-stop-1",
			WorkflowID:        "ops-assistant",
			RawConversationID: "conv-1",
			AccessVersion:     "v1",
			Question:          "继续排查",
		}, func(event ports.AIWorkflowEvent) error {
			if event.Type == "run.failed" {
				terminal = event
			}
			return nil
		})
		done <- err
	}()

	<-started
	runs, err := rt.ListWorkflowRuns(ctx, "t1")
	if err != nil || len(runs) != 1 || runs[0].RunID != "run-stop-1" {
		t.Fatalf("ListWorkflowRuns = %+v, err = %v", runs, err)
	}
	// Hot provider swap must succeed even while a run is active (no 409 RUNS_ACTIVE).
	if err := rt.ConfigureProvider(ctx, ports.AIPluginConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com",
		Model:    "deepseek-reasoner",
		APIKey:   "sk-next",
	}); err != nil {
		t.Fatalf("hot ConfigureProvider failed while run active: %v", err)
	}

	if err := rt.StopWorkflowRun(ctx, "t1", "run-stop-1"); err != nil {
		t.Fatalf("StopWorkflowRun: %v", err)
	}
	runErr := <-done
	if !errors.Is(runErr, ports.ErrAIWorkflowStopped) {
		t.Fatalf("expected ErrAIWorkflowStopped, got %v", runErr)
	}
	if terminal.Code != "RUN_STOPPED" || terminal.Message != ports.ErrAIWorkflowStopped.Error() {
		t.Fatalf("incorrect stop event code %q", terminal.Code)
	}
	if len(cm.seenHistory) == 0 || len(cm.seenHistory[0]) != 4 {
		t.Fatalf("expected 4 messages (system + 2 history + 1 user), got %d", len(cm.seenHistory[0]))
	}
}

func TestStructuredGraphReturnsErrorWhenRetryStillInvalidAndInjectsOverview(t *testing.T) {
	cm := &stubChatModel{
		generateFn: func(_ context.Context, _ int, _ []*schema.Message) (*schema.Message, error) {
			return &schema.Message{Role: schema.Assistant, Content: `{"name":"still-bad"}`}, nil
		},
	}
	rt, _, repo, tokens := newTestSetup(t, cm)
	ctx := context.Background()
	_ = repo.SaveProduct(ctx, model.Product{ID: "p-smoke", TenantID: "t1", Name: "烟感", Category: "smoke_detector", Status: "PUBLISHED"})

	token, err := tokens.IssueBusinessRunToken("t1", ports.AIRunIdentity{
		TenantID: "t1",
		Username: "admin",
		Scopes:   []string{auth.ScopeQuerySystemOverview},
	}, "run-rule-err", "rule-drafter", []string{auth.ScopeQuerySystemOverview}, nil, time.Minute)
	if err != nil {
		t.Fatalf("IssueBusinessRunToken: %v", err)
	}

	_, err = rt.StreamChat(ctx, ports.AIWorkflowRequest{
		TenantID:   "t1",
		Actor:      "admin",
		RunID:      "run-rule-err",
		WorkflowID: "rule-drafter",
		Question:   "温度超限告警",
		MCPToken:   token,
		OneShot:    true,
	}, nil)
	if err == nil {
		t.Fatal("expected validation error when rule-drafter retry still fails")
	}
	if cm.calls != 2 {
		t.Fatalf("expected 2 attempts (initial + 1 retry), got %d", cm.calls)
	}
	if len(cm.seenHistory) == 0 || len(cm.seenHistory[0]) < 2 || !strings.Contains(cm.seenHistory[0][1].Content, "smoke_detector") {
		t.Fatalf("expected system overview injected into rule-drafter prompt, got: %+v", cm.seenHistory)
	}
}

func TestBuildMessagesMultimodalSwitch(t *testing.T) {
	cm := &stubChatModel{}
	rt, _, _, _ := newTestSetup(t, cm)
	ctx := context.Background()
	req := ports.AIWorkflowRequest{
		TenantID:   "t1",
		Actor:      "admin",
		RunID:      "run-mm-1",
		WorkflowID: "ops-assistant",
		Question:   "请结合抓拍图核实烟感告警",
		OneShot:    true,
		Images: []ports.AIImageInput{
			{AttachmentID: "att1", ContentType: "image/jpeg", Base64Data: "AAAA"},
			{AttachmentID: "att2", ContentType: "image/png", Base64Data: "BBBB"},
			{AttachmentID: "att3", ContentType: "image/jpeg", Base64Data: "CCCC"},
		},
	}

	// Default supportsVision=false must send plain text only.
	if _, err := rt.StreamChat(ctx, req, nil); err != nil {
		t.Fatalf("StreamChat plain failed: %v", err)
	}
	if len(cm.seenHistory) == 0 {
		t.Fatal("expected model call for plain run")
	}
	plainUser := cm.seenHistory[0][len(cm.seenHistory[0])-1]
	if len(plainUser.UserInputMultiContent) != 0 || plainUser.Content != req.Question {
		t.Fatalf("expected plain text message when supportsVision=false, got %+v", plainUser)
	}

	// Enabling supportsVision sends text + at most 2 image parts.
	if err := rt.ConfigureProvider(ctx, ports.AIPluginConfig{
		Provider:       "openai-compatible",
		BaseURL:        "https://api.example.com/v1",
		Model:          "qwen-vl-max",
		APIKey:         "sk-test",
		SupportsVision: true,
	}); err != nil {
		t.Fatal(err)
	}
	cm.seenHistory = nil
	req.RunID = "run-mm-2"
	if _, err := rt.StreamChat(ctx, req, nil); err != nil {
		t.Fatalf("StreamChat multimodal failed: %v", err)
	}
	if len(cm.seenHistory) == 0 {
		t.Fatal("expected model call for multimodal run")
	}
	mmUser := cm.seenHistory[0][len(cm.seenHistory[0])-1]
	if len(mmUser.UserInputMultiContent) != 3 {
		t.Fatalf("expected 1 text + 2 image parts (capped at 2), got %+v", mmUser.UserInputMultiContent)
	}
	if mmUser.UserInputMultiContent[1].Image == nil || *mmUser.UserInputMultiContent[1].Image.Base64Data != "AAAA" {
		t.Fatalf("unexpected first image part: %+v", mmUser.UserInputMultiContent[1])
	}
}

func TestAlarmHandlerRetriesStructuredJSONValidation(t *testing.T) {
	validJSON := `{"summary":"疑似粉尘误报","riskLevel":"LOW","confidence":0.85,"possibleReasons":["施工扬尘"],"suggestions":["现场核查"]}`
	cm := &stubChatModel{
		streamFn: func(_ context.Context, _ int, _ []*schema.Message) (*schema.StreamReader[*schema.Message], error) {
			sr, sw := schema.Pipe[*schema.Message](1)
			go func() {
				defer sw.Close()
				sw.Send(&schema.Message{Role: schema.Assistant, Content: "这是一段非 JSON 文本研判"}, nil)
			}()
			return sr, nil
		},
		generateFn: func(_ context.Context, _ int, in []*schema.Message) (*schema.Message, error) {
			if len(in) < 4 || !strings.Contains(in[3].Content, "未通过平台业务校验") {
				t.Errorf("expected repair correction message, got %+v", in)
			}
			return &schema.Message{Role: schema.Assistant, Content: validJSON}, nil
		},
	}
	rt, _, _, _ := newTestSetup(t, cm)
	ctx := context.Background()

	res, err := rt.StreamChat(ctx, ports.AIWorkflowRequest{
		TenantID:   "t1",
		Actor:      "admin",
		RunID:      "run-alarm-1",
		WorkflowID: model.AlarmAnalysisWorkflowID,
		Question:   "分析烟感告警",
		OneShot:    true,
	}, nil)
	if err != nil {
		t.Fatalf("alarm-handler repair retry failed: %v", err)
	}
	if res.Answer != validJSON {
		t.Fatalf("expected repaired JSON answer, got %q", res.Answer)
	}
	if cm.calls != 2 {
		t.Fatalf("expected 2 model calls (1 stream + 1 JSON repair), got %d", cm.calls)
	}
}
