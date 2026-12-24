package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"iot-platform/internal/adapters/local"
	"iot-platform/internal/adapters/memory"
	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

func TestMatchRuleAll(t *testing.T) {
	rule := model.AlarmRule{TenantID: "t", Enabled: true, Match: "all", Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}, {Field: "smoke", Operator: "eq", Value: true}}}
	msg := model.StandardMessage{TenantID: "t", Properties: map[string]any{"temperature": 81.2, "smoke": true}}
	if !MatchRule(rule, msg) {
		t.Fatal("expected match")
	}
	msg.Properties["smoke"] = false
	if MatchRule(rule, msg) {
		t.Fatal("unexpected match")
	}
}

func TestMatchRuleEventPath(t *testing.T) {
	rule := model.AlarmRule{TenantID: "t", Enabled: true, Conditions: []model.RuleCondition{{Field: "event.smoke", Operator: "eq", Value: true}}}
	msg := model.StandardMessage{TenantID: "t", Event: map[string]any{"smoke": true}}
	if !MatchRule(rule, msg) {
		t.Fatal("event-prefixed condition should match the event field")
	}
}

func TestAlarmTopicSanitizesSegments(t *testing.T) {
	a := model.Alarm{CityCode: "city", DistrictCode: "district/escape", BuildingID: "A", DeviceType: "smoke", DeviceID: "d"}
	if got := a.MQTTTopic("raised"); got != "/iot/alarm/raised/city/district_escape/A/smoke/d" {
		t.Fatalf("unexpected topic %s", got)
	}
}

func TestTenantRulesAreCachedUntilChanged(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	e := &Engine{Repo: repo}
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "r1", TenantID: "t1", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if rules, err := e.tenantRules(ctx, "t1"); err != nil || len(rules) != 1 {
		t.Fatalf("first load: %v %v", rules, err)
	}
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "r2", TenantID: "t1", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if rules, _ := e.tenantRules(ctx, "t1"); len(rules) != 1 {
		t.Fatalf("rules must come from the cache within the TTL, got %d", len(rules))
	}
	e.RulesChanged("t1")
	if rules, _ := e.tenantRules(ctx, "t1"); len(rules) != 2 {
		t.Fatalf("a change must be visible immediately after RulesChanged, got %d", len(rules))
	}
	if rules, _ := e.tenantRules(ctx, "t2"); len(rules) != 0 {
		t.Fatalf("tenants must not share cached rules: %v", rules)
	}
}

type ruleTestClock struct{ now time.Time }

func (c *ruleTestClock) Now() time.Time { return c.now }

type failFirstStateRepository struct {
	ports.Repository
	fail bool
}

func (r *failFirstStateRepository) UpsertDeviceStateIf(ctx context.Context, state model.DeviceState) (bool, error) {
	if r.fail {
		r.fail = false
		return false, errors.New("simulated state write failure")
	}
	return r.Repository.UpsertDeviceStateIf(ctx, state)
}

// The final state of a processed message is written together with its
// processed mark; failing that write must leave the message to be retried.
func (r *failFirstStateRepository) CompleteStandardMessage(ctx context.Context, state *model.DeviceState, tenant, messageID string, token int64) (bool, error) {
	if r.fail {
		r.fail = false
		return false, errors.New("simulated state write failure")
	}
	return r.Repository.CompleteStandardMessage(ctx, state, tenant, messageID, token)
}

func newRuleTestEngine(t *testing.T, repo ports.Repository, clock *ruleTestClock, publishers ...ports.RealtimePublisher) *Engine {
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var realtime ports.RealtimePublisher = local.NewRealtime()
	if len(publishers) > 0 {
		realtime = publishers[0]
	}
	e := New(repo, archive, local.NewBus(), realtime, parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Clock = clock
	return e
}

func standardRuleMessage(id string, ts int64) []byte {
	b, _ := json.Marshal(model.StandardMessage{MessageID: id, RawMessageID: "raw-" + id, TenantID: "tenant-a", ProductID: "sensor", DeviceID: "device-a", MessageType: model.PropertyReport, Timestamp: ts, Properties: map[string]any{"temperature": 90}})
	return b
}

func TestDurationRuleSurvivesEngineRestart(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "rule-duration", TenantID: "tenant-a", ProductID: "sensor", Name: "持续高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, DurationSeconds: 10, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}); err != nil {
		t.Fatal(err)
	}
	clock := &ruleTestClock{now: time.Unix(1000, 0)}
	first := newRuleTestEngine(t, repo, clock)
	if err := first.handleStandard(ctx, standardRuleMessage("message-1", 1000000)); err != nil {
		t.Fatal(err)
	}
	if alarms, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"}); len(alarms) != 0 {
		t.Fatalf("alarm triggered before duration: %#v", alarms)
	}

	clock.now = time.Unix(1011, 0)
	second := newRuleTestEngine(t, repo, clock)
	if err := second.handleStandard(ctx, standardRuleMessage("message-2", 1011000)); err != nil {
		t.Fatal(err)
	}
	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"})
	if err != nil || len(alarms) != 1 {
		t.Fatalf("persisted duration did not trigger: alarms=%#v err=%v", alarms, err)
	}
}

func TestDuplicateStandardMessageDoesNotRetriggerAlarm(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "rule-duplicate", TenantID: "tenant-a", ProductID: "sensor", Name: "高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}, Actions: []model.RuleAction{{Type: "OPEN_PAGE", Page: "alarms"}}}); err != nil {
		t.Fatal(err)
	}
	realtime := local.NewRealtime()
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)}, realtime)
	payload := standardRuleMessage("same-message", 1000000)
	if err := e.handleStandard(ctx, payload); err != nil {
		t.Fatal(err)
	}
	if err := e.handleStandard(ctx, payload); err != nil {
		t.Fatal(err)
	}
	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"})
	if err != nil || len(alarms) != 1 || alarms[0].TriggerCount != 1 {
		t.Fatalf("duplicate retriggered alarm: alarms=%#v err=%v", alarms, err)
	}
	var actionCount int
	for _, published := range realtime.Messages {
		if published.Topic == "/iot/ui-action/tenant-a" {
			actionCount++
		}
	}
	if actionCount != 1 {
		t.Fatalf("duplicate message executed rule action %d times, want 1", actionCount)
	}
}

func TestMatchingAlarmRuleActionsRunForEachNewAlarmMessage(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveRule(ctx, model.AlarmRule{
		ID: "rule-actions", TenantID: "tenant-a", ProductID: "sensor", Name: "高温动作",
		AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
		Actions:    []model.RuleAction{{Type: "OPEN_PAGE", Page: "alarms"}},
	}); err != nil {
		t.Fatal(err)
	}
	archive, err := local.NewArchive(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realtime := local.NewRealtime()
	e := New(repo, archive, local.NewBus(), realtime, parser.NewRegistry(parser.JSONParser{}), slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Clock = &ruleTestClock{now: time.Unix(1000, 0)}

	for _, messageID := range []string{"alarm-message-1", "alarm-message-2"} {
		if err := e.handleStandard(ctx, standardRuleMessage(messageID, e.Clock.Now().UnixMilli())); err != nil {
			t.Fatal(err)
		}
		e.Clock = &ruleTestClock{now: e.Clock.Now().Add(time.Second)}
	}

	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", DeviceID: "device-a", Status: "ACTIVE"})
	if err != nil || len(alarms) != 1 || alarms[0].TriggerCount != 2 {
		t.Fatalf("unexpected deduplicated alarm: alarms=%#v err=%v", alarms, err)
	}
	var actionCount int
	for _, published := range realtime.Messages {
		if published.Topic == "/iot/ui-action/tenant-a" {
			actionCount++
		}
	}
	if actionCount != 2 {
		t.Fatalf("matching alarm rule action count = %d, want 2", actionCount)
	}
}

func TestUnprocessedStandardMessageIsRetriedAfterDownstreamFailure(t *testing.T) {
	ctx := context.Background()
	base := memory.NewRepository()
	repo := &failFirstStateRepository{Repository: base, fail: true}
	if err := base.SaveRule(ctx, model.AlarmRule{ID: "rule-retry", TenantID: "tenant-a", ProductID: "sensor", Name: "高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}); err != nil {
		t.Fatal(err)
	}
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)})
	payload := standardRuleMessage("retry-message", 1000000)
	if err := e.handleStandard(ctx, payload); err == nil {
		t.Fatal("expected first downstream failure")
	}
	if err := e.handleStandard(ctx, payload); err != nil {
		t.Fatal(err)
	}
	alarms, err := base.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"})
	if err != nil || len(alarms) != 1 {
		t.Fatalf("unprocessed message was not retried: alarms=%#v err=%v", alarms, err)
	}
}

func TestDeleteRuleRecoversActiveAlarmsAndClearsPending(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "rule-delete", TenantID: "tenant-a", ProductID: "sensor", Name: "高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}); err != nil {
		t.Fatal(err)
	}
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)})
	if err := e.handleStandard(ctx, standardRuleMessage("delete-message", 1000000)); err != nil {
		t.Fatal(err)
	}
	if err := e.DeleteRule(ctx, "tenant-a", "rule-delete"); err != nil {
		t.Fatal(err)
	}
	if active, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"}); len(active) != 0 {
		t.Fatalf("deleted rule left active alarms: %#v", active)
	}
	recovered, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "RECOVERED"})
	if err != nil || len(recovered) != 1 {
		t.Fatalf("deleted rule did not retain recovered history: alarms=%#v err=%v", recovered, err)
	}
}

func TestDisableRuleRecoversActiveAlarmsAndClearsPending(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "rule-disable", TenantID: "tenant-a", ProductID: "sensor", Name: "高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}); err != nil {
		t.Fatal(err)
	}
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)})
	if err := e.handleStandard(ctx, standardRuleMessage("disable-message", 1000000)); err != nil {
		t.Fatal(err)
	}
	if err := e.DisableRule(ctx, "tenant-a", "rule-disable"); err != nil {
		t.Fatal(err)
	}
	if active, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"}); len(active) != 0 {
		t.Fatalf("disabled rule left active alarms: %#v", active)
	}
	recovered, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "RECOVERED"})
	if err != nil || len(recovered) != 1 {
		t.Fatalf("disabled rule did not retain recovered history: alarms=%#v err=%v", recovered, err)
	}
}

type ruleQueryCountingRepository struct {
	ports.Repository
	pendingDeletes, alarmLists int
}

func (r *ruleQueryCountingRepository) DeleteRulePending(ctx context.Context, tenant, rule, device string) error {
	r.pendingDeletes++
	return r.Repository.DeleteRulePending(ctx, tenant, rule, device)
}

func (r *ruleQueryCountingRepository) ListAlarms(ctx context.Context, f ports.AlarmFilter) ([]model.Alarm, error) {
	r.alarmLists++
	return r.Repository.ListAlarms(ctx, f)
}

// A message pays no rule queries for other products' rules or for pending
// durations that only duration rules create.
func TestRulesOfOtherProductsCostNoQueries(t *testing.T) {
	ctx := context.Background()
	repo := &ruleQueryCountingRepository{Repository: memory.NewRepository()}
	for _, product := range []string{"other-a", "other-b"} {
		if err := repo.SaveRule(ctx, model.AlarmRule{ID: "rule-" + product, TenantID: "tenant-a", ProductID: product, Name: product, AlarmType: "FIRE", Level: "HIGH", Enabled: true, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}, Recovery: []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 100}}}); err != nil {
			t.Fatal(err)
		}
	}
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)})
	baseline := repo.alarmLists
	if err := e.handleStandard(ctx, standardRuleMessage("message-1", 1000000)); err != nil {
		t.Fatal(err)
	}
	// Business-state reconciliation uses EXISTS; unrelated rules load no alarm rows.
	if repo.pendingDeletes != 0 || repo.alarmLists-baseline != 0 {
		t.Fatalf("unexpected rule queries: pendingDeletes=%d alarmLists=%d", repo.pendingDeletes, repo.alarmLists-baseline)
	}
}

func TestPresentRuleKeepsJSONExecutableAndGengineCommentedByDefault(t *testing.T) {
	rule := model.AlarmRule{
		Name:        "高温烟雾",
		Description: "温度过高且烟雾信号出现时告警。",
		AlarmType:   "FIRE_RISK",
		Level:       "HIGH",
		Match:       "all",
		Conditions: []model.RuleCondition{
			{Field: "temperature", Operator: ">", Value: 80},
			{Field: "smoke", Operator: "eq", Value: true},
		},
		Enabled: false,
	}
	presentation, err := PresentRule(rule)
	if err != nil {
		t.Fatal(err)
	}
	var executable map[string]any
	if err = json.Unmarshal([]byte(presentation.JSON), &executable); err != nil {
		t.Fatal(err)
	}
	if executable["description"] != rule.Description || strings.Contains(presentation.JSON, "_comment") {
		t.Fatalf("unexpected JSON presentation: %s", presentation.JSON)
	}
	if presentation.Gengine != `Properties["temperature"] > 80 && Properties["smoke"] == true` {
		t.Fatalf("unexpected Gengine: %q", presentation.Gengine)
	}
	if !strings.HasPrefix(presentation.GenginePlaceholder, "//") || !strings.Contains(presentation.GenginePlaceholder, presentation.Gengine) {
		t.Fatalf("Gengine is not commented in placeholder: %q", presentation.GenginePlaceholder)
	}
	for _, required := range []string{"conditions", "recovery[].field", "recovery[].operator", "recovery[].value", "actions[].type", "actions[].page"} {
		found := false
		for _, description := range presentation.FieldDescriptions {
			if description.Field == required && strings.TrimSpace(description.Meaning) != "" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing field description for %q", required)
		}
	}
}

func TestGeneratedGengineSpecialOperatorsValidateAndEvaluate(t *testing.T) {
	rule := model.AlarmRule{Conditions: []model.RuleCondition{
		{Field: "smokeText", Operator: "contains", Value: "smoke"},
		{Field: "temperature", Operator: "in", Value: []any{70, 80}},
		{Field: "properties.temperature", Operator: "exists"},
	}}
	// Validate each generated condition separately so the test also documents
	// the supported expression snippets exposed by the rule editor.
	for _, condition := range rule.Conditions {
		expression := RenderGengine(model.AlarmRule{Conditions: []model.RuleCondition{condition}})
		if err := ValidateGengineExpression(expression); err != nil {
			t.Fatalf("generated expression %q did not compile: %v", expression, err)
		}
	}
	if matched, err := EvaluateGengineExpression(`Contains(Properties["smokeText"], "smoke")`, model.StandardMessage{Properties: map[string]any{"smokeText": "smoke detected"}}); err != nil || !matched {
		t.Fatalf("contains expression matched=%v err=%v", matched, err)
	}
	if matched, err := EvaluateGengineExpression(`Exists("properties.temperature")`, model.StandardMessage{Properties: map[string]any{"temperature": 80}}); err != nil || !matched {
		t.Fatalf("exists expression matched=%v err=%v", matched, err)
	}
}

func TestGengineFieldNamesAndStringLiterals(t *testing.T) {
	msg := model.StandardMessage{TenantID: "t", Properties: map[string]any{"a-b": 90.0, "a_b": 20.0, "a.b": 5.0}, Tags: map[string]string{"a-b": "weekend"}, Event: map[string]any{"system-status": "weekend", "text": "Properties['a-b']"}}
	for _, tc := range []struct {
		expression string
		want       bool
	}{
		{`Properties["a-b"] > 80 && Properties["a_b"] < 30 && Properties["a.b"] == 5`, true},
		{`Properties["a_b"] > 80 || Properties["a-b"] < 30`, false},
		{`Properties['a-b'] == 90 && Properties["a-b"] > Properties["a_b"]`, true},
		{`Tags["a-b"] == "weekend" && Event["system-status"] == "weekend"`, true},
		{`Contains(Event["text"], "Properties['a-b']")`, true},
		{`Contains("weekend; system { begin }", "end")`, true},
		{`Properties [ "a-b" ] == 90`, true},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			if err := ValidateGengineExpression(tc.expression); err != nil {
				t.Fatal(err)
			}
			got, err := EvaluateGengineExpression(tc.expression, msg)
			if err != nil || got != tc.want {
				t.Fatalf("match=%v want=%v err=%v", got, tc.want, err)
			}
			if got := MatchRule(model.AlarmRule{TenantID: "t", Enabled: true, Expression: tc.expression}, msg); got != tc.want {
				t.Fatalf("rule match=%v want=%v", got, tc.want)
			}
		})
	}
	for _, expression := range []string{
		`system("x")`,
		`true { MarkMatched() } end`,
		`true; false`,
		`"unterminated`,
		`Contains("escaped\" end", "end") { MarkMatched() }`,
		`Properties["a-b"] + 10`,
		`42`,
		`"hello"`,
		`Properties["a-b"] > 80 && 1`,
		`!(1 + 2)`,
	} {
		if err := ValidateGengineExpression(expression); err == nil {
			t.Errorf("invalid expression accepted: %s", expression)
		}
	}

	// Missing fields must not default to 0 and trigger false alarms on low-threshold
	// or inequality rules when partial payloads (such as heartbeats) arrive.
	heartbeat := model.StandardMessage{TenantID: "t", Properties: map[string]any{"battery": 95.0}, Tags: map[string]string{}, Event: map[string]any{}}
	for _, tc := range []struct {
		expression string
		want       bool
	}{
		{`Properties["waterPressure"] < 0.2`, false},
		{`Properties["waterPressure"] == 0`, false},
		{`Properties["status"] != "ok"`, false},
		{`(Properties["waterPressure"] + 1) < 5`, false},
		{`!Properties["online"]`, false},
		{`Contains(Properties["smokeText"], "smoke")`, false},
		{`Properties["waterPressure"] < 0.2 || Properties["battery"] > 90`, true},
		{`!Exists("properties.waterPressure") && Properties["battery"] > 90`, true},
	} {
		got, err := EvaluateGengineExpression(tc.expression, heartbeat)
		if err != nil || got != tc.want {
			t.Errorf("missing-field expression %q: got=%v want=%v err=%v", tc.expression, got, tc.want, err)
		}
	}
}

// A rule expression is parsed once and its rule tree is shared by concurrent
// messages; each evaluation still sees only its own message.
func TestGengineExpressionCompiledOnceAndSharedConcurrently(t *testing.T) {
	expression := `Properties["cache-test-temperature"] > 80 && Tags["zone"] == "A"`
	// Start from an empty cache: repeated test runs share the package cache.
	compiledExpressions.Lock()
	compiledExpressions.items = map[string]*expressionCacheEntry{}
	compiledExpressions.Unlock()
	before := expressionCompiles.Load()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 1250; i++ {
				hot := (worker+i)%2 == 0
				temperature := 20.0
				if hot {
					temperature = 90
				}
				msg := model.StandardMessage{Properties: map[string]any{"cache-test-temperature": temperature}, Tags: map[string]string{"zone": "A"}}
				matched, err := EvaluateGengineExpression(expression, msg)
				if err != nil || matched != hot {
					errs <- fmt.Errorf("worker %d message %d: matched=%v want=%v err=%v", worker, i, matched, hot, err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if compiles := expressionCompiles.Load() - before; compiles != 1 {
		t.Fatalf("expression compiled %d times for 10000 messages, want 1", compiles)
	}
	// An invalid expression is rejected from cache without reparsing.
	broken := `Properties["cache-test"] >`
	_ = ValidateGengineExpression(broken)
	before = expressionCompiles.Load()
	for i := 0; i < 100; i++ {
		if err := ValidateGengineExpression(broken); err == nil {
			t.Fatal("broken expression accepted")
		}
	}
	if compiles := expressionCompiles.Load() - before; compiles != 0 {
		t.Fatalf("broken expression reparsed %d times", compiles)
	}
}

func TestAcknowledgedRuleAlarmRecoversAndReleasesDevice(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveRule(ctx, model.AlarmRule{ID: "rule-ack-recover", TenantID: "tenant-a", ProductID: "sensor", Name: "高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}, Recovery: []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 50}}}); err != nil {
		t.Fatal(err)
	}
	e := newRuleTestEngine(t, repo, &ruleTestClock{now: time.Unix(1000, 0)})
	if err := e.handleStandard(ctx, standardRuleMessage("ack-raise", 1000000)); err != nil {
		t.Fatal(err)
	}
	active, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", Status: "ACTIVE"})
	if err != nil || len(active) != 1 {
		t.Fatalf("rule did not raise an alarm: %#v err=%v", active, err)
	}
	if _, err = e.SetAlarmStatus(ctx, "tenant-a", active[0].ID, "ACKED", "operator"); err != nil {
		t.Fatal(err)
	}
	cool, _ := json.Marshal(model.StandardMessage{MessageID: "ack-recover", RawMessageID: "raw-ack-recover", TenantID: "tenant-a", ProductID: "sensor", DeviceID: "device-a", MessageType: model.PropertyReport, Timestamp: 1001000, Properties: map[string]any{"temperature": 30}})
	if err = e.handleStandard(ctx, cool); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetAlarm(ctx, "tenant-a", active[0].ID)
	if err != nil || got.Status != "RECOVERED" {
		t.Fatalf("acknowledged rule alarm was not recovered: %#v err=%v", got, err)
	}
	state, err := repo.GetDeviceState(ctx, "tenant-a", "device-a")
	if err != nil || state.BusinessStatus == "ALARM" {
		t.Fatalf("device stayed in ALARM after its only alarm recovered: %#v err=%v", state, err)
	}
}

func TestDurationRuleResetsAcrossReplicas(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	rule := model.AlarmRule{ID: "duration", TenantID: "tenant-a", ProductID: "sensor", Name: "持续高温", AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true, DurationSeconds: 10, Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}}}
	if err := repo.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	clock := &ruleTestClock{now: time.Unix(1000, 0)}
	a, b := newRuleTestEngine(t, repo, clock), newRuleTestEngine(t, repo, clock)
	send := func(e *Engine, id string, seconds int64, temperature int) {
		clock.now = time.Unix(1000+seconds, 0)
		data, _ := json.Marshal(model.StandardMessage{MessageID: id, RawMessageID: "raw-" + id, TenantID: "tenant-a", ProductID: "sensor", DeviceID: "device-a", MessageType: model.PropertyReport, Timestamp: clock.now.UnixMilli(), Properties: map[string]any{"temperature": temperature}})
		if err := e.handleStandard(ctx, data); err != nil {
			t.Fatal(err)
		}
	}
	send(a, "normal-a", 0, 20)
	send(b, "hot-b", 1, 90)
	send(a, "normal-a-again", 5, 20)
	send(b, "hot-b-again", 12, 90)
	alarms, err := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "tenant-a", DeviceID: "device-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(alarms) > 0 {
		t.Fatalf("false alarm: normal report at t=5 must reset duration; new high report at t=12 raised %d alarm(s)", len(alarms))
	}
}

func TestOfflineAutoAlarmMaintenanceAndCooldown(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	if err := repo.SaveProduct(ctx, model.Product{
		ID:                  "smoke-p",
		TenantID:            "t1",
		Name:                "烟感",
		Status:              "ENABLED",
		ReportIntervalSec:   60,
		OfflineToleranceSec: 30,
		OfflineAlarmEnabled: true,
		OfflineAlarmLevel:   "HIGH",
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{ID: "d1", TenantID: "t1", ProductID: "smoke-p", Name: "一号烟感", Status: "ENABLED"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveRule(ctx, model.AlarmRule{
		ID:              "r-cool",
		TenantID:        "t1",
		ProductID:       "smoke-p",
		Name:            "高温冷却",
		AlarmType:       "HIGH_TEMPERATURE",
		Level:           "HIGH",
		Enabled:         true,
		CooldownSeconds: 300,
		Conditions:      []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
		Recovery:        []model.RuleCondition{{Field: "temperature", Operator: "<", Value: 50}},
	}); err != nil {
		t.Fatal(err)
	}
	clock := &ruleTestClock{now: time.Unix(2000, 0)}
	eng := newRuleTestEngine(t, repo, clock)
	send := func(id string, sec int64, temp int) {
		clock.now = time.Unix(2000+sec, 0)
		data, _ := json.Marshal(model.StandardMessage{MessageID: id, RawMessageID: "raw-" + id, TenantID: "t1", ProductID: "smoke-p", DeviceID: "d1", MessageType: model.PropertyReport, Timestamp: clock.now.UnixMilli(), Properties: map[string]any{"temperature": temp}})
		if err := eng.handleStandard(ctx, data); err != nil {
			t.Fatal(err)
		}
	}
	// 1. Online report -> timeout offline auto-alarm -> report again auto-recovers.
	send("m1", 0, 25)
	clock.now = time.Unix(2200, 0)
	if err := eng.ScanOffline(ctx); err != nil {
		t.Fatal(err)
	}
	alarms, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "d1", RuleID: OfflineTimeoutRuleID})
	if len(alarms) != 1 || alarms[0].Status != "ACTIVE" || alarms[0].AlarmLevel != "HIGH" {
		t.Fatalf("expected active HIGH offline auto-alarm, got %+v", alarms)
	}
	late, _ := json.Marshal(model.StandardMessage{TenantID: "t1", DeviceID: "d1", ProductID: "smoke-p", MessageID: "late", RawMessageID: "raw-late", MessageType: model.PropertyReport, Timestamp: 1999000})
	if err := eng.handleStandard(ctx, late); err != nil {
		t.Fatal(err)
	}
	if a, _ := repo.GetAlarm(ctx, "t1", alarms[0].ID); a.Status != "ACTIVE" {
		t.Fatal("late message recovered offline alarm")
	}
	send("m2", 250, 25)
	alarms, _ = repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "d1", RuleID: OfflineTimeoutRuleID})
	if len(alarms) != 1 || alarms[0].Status != "RECOVERED" {
		t.Fatalf("expected offline auto-alarm recovered on fresh message, got %+v", alarms)
	}

	// 2. Cooldown prevents immediate re-trigger after recovery.
	send("m3", 300, 90)
	send("m4", 610, 30)
	send("m5", 611, 95)
	ruleAlarms, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "d1", RuleID: "r-cool"})
	if len(ruleAlarms) != 1 || ruleAlarms[0].Status != "RECOVERED" {
		t.Fatalf("expected cooldown to suppress re-trigger at t=611, got %+v", ruleAlarms)
	}

	// 3. Maintenance window silences new rule alarms after cooldown expires.
	dev, _ := repo.GetManagedDevice(ctx, "t1", "d1")
	dev.MaintenanceUntil = time.Unix(2000+1100, 0).UnixMilli()
	_ = repo.SaveManagedDevice(ctx, dev)
	send("m6", 920, 99)
	for _, sec := range []int64{3050, 3100, 3300} {
		clock.now = time.Unix(sec, 0)
		if err := eng.ScanOffline(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if list, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", RuleID: OfflineTimeoutRuleID, Status: "ACTIVE"}); len(list) != 1 {
		t.Fatal("expected offline alarm after maintenance")
	}
	ruleAlarms, _ = repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t1", DeviceID: "d1", RuleID: "r-cool"})
	if len(ruleAlarms) != 1 {
		t.Fatalf("expected maintenance window to silence alarm at t=920, got %+v", ruleAlarms)
	}
}

func TestRuleActiveWindowAndDurationPendingReset(t *testing.T) {
	ctx := context.Background()
	repo := memory.NewRepository()
	// ReportZone (CST) 03:00 is outside [08:00, 18:00], 10:00 is inside.
	outside := time.Date(2026, 6, 1, 3, 0, 0, 0, model.ReportZone)
	inside := time.Date(2026, 6, 1, 10, 0, 0, 0, model.ReportZone)
	clk := &ruleTestClock{now: outside}
	eng := newRuleTestEngine(t, repo, clk)

	rule := model.AlarmRule{
		ID: "r-window", TenantID: "t", ProductID: "sensor", Name: "白天高温",
		AlarmType: "HIGH_TEMPERATURE", Level: "HIGH", Enabled: true,
		ActiveStart: "08:00", ActiveEnd: "18:00", DurationSeconds: 10,
		Conditions: []model.RuleCondition{{Field: "temperature", Operator: ">", Value: 80}},
	}
	if err := repo.SaveRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	send := func(id string, tsMs int64) {
		t.Helper()
		b, _ := json.Marshal(model.StandardMessage{
			MessageID: id, RawMessageID: "raw-" + id, TenantID: "t", ProductID: "sensor", DeviceID: "d1",
			MessageType: model.PropertyReport, Timestamp: tsMs, Properties: map[string]any{"temperature": 95},
		})
		if err := eng.handleStandard(ctx, b); err != nil {
			t.Fatal(err)
		}
	}

	// Outside active window: skipped.
	send("out-1", outside.UnixMilli())
	send("out-2", outside.Add(20*time.Second).UnixMilli())
	if alarms, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "d1"}); len(alarms) != 0 {
		t.Fatalf("rule fired outside active window: %+v", alarms)
	}

	// Inside active window: duration uses msg.Timestamp (even while clock is fixed) and clears pending on fire.
	clk.now = inside
	send("in-1", inside.UnixMilli())
	if _, found, err := repo.GetRulePending(ctx, "t", "r-window", "d1"); err != nil || !found {
		t.Fatalf("expected pending duration row, found=%v err=%v", found, err)
	}
	send("in-2", inside.Add(12*time.Second).UnixMilli())
	if alarms, _ := repo.ListAlarms(ctx, ports.AlarmFilter{TenantID: "t", DeviceID: "d1"}); len(alarms) != 1 {
		t.Fatalf("expected 1 alarm after msg.Timestamp duration elapsed, got %+v", alarms)
	}
	if _, found, err := repo.GetRulePending(ctx, "t", "r-window", "d1"); err != nil || found {
		t.Fatalf("expected pending duration cleared after firing, found=%v err=%v", found, err)
	}

	// Maintenance clears pending duration state.
	send("in-3", inside.Add(20*time.Second).UnixMilli())
	if _, found, _ := repo.GetRulePending(ctx, "t", "r-window", "d1"); !found {
		t.Fatal("expected pending duration before maintenance")
	}
	if err := repo.SaveManagedDevice(ctx, model.ManagedDevice{
		ID: "d1", TenantID: "t", ProductID: "sensor", Status: "ENABLED",
		AccessKey: "k-d1", MaintenanceUntil: inside.Add(time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	send("in-4", inside.Add(25*time.Second).UnixMilli())
	if _, found, err := repo.GetRulePending(ctx, "t", "r-window", "d1"); err != nil || found {
		t.Fatalf("expected pending duration cleared during maintenance, found=%v err=%v", found, err)
	}
}
