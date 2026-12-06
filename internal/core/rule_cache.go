package core

import (
	"context"
	"iot-platform/internal/model"
	"time"
)

// Other replicas refresh within this TTL; local writes invalidate immediately.
const ruleCacheTTL = 2 * time.Second

type ruleCache = lookupCache[[]model.AlarmRule]

// The returned slice is shared and must be treated as read-only.
func (e *Engine) tenantRules(ctx context.Context, tenantID string) ([]model.AlarmRule, error) {
	return e.rules.get(ctx, tenantID, "", ruleCacheTTL, false, func(ctx context.Context) ([]model.AlarmRule, error) {
		return e.Repo.ListRules(ctx, tenantID)
	})
}

func (e *Engine) RulesChanged(tenantID string) { e.rules.invalidate(tenantID) }

// RuleByID finds one of the tenant's rules through the rule cache.
func (e *Engine) RuleByID(ctx context.Context, tenantID, ruleID string) (model.AlarmRule, bool) {
	rules, err := e.tenantRules(ctx, tenantID)
	if err != nil {
		return model.AlarmRule{}, false
	}
	for _, rule := range rules {
		if rule.ID == ruleID {
			return rule, true
		}
	}
	return model.AlarmRule{}, false
}
