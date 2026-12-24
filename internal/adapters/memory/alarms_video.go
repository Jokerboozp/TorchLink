package memory

import (
	"context"
	"slices"
	"sort"
	"strings"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

func (r *Repository) SaveRule(_ context.Context, v model.AlarmRule) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules[key(v.TenantID, v.ID)] = v
	return nil
}
func (r *Repository) ListRules(_ context.Context, tenant string) ([]model.AlarmRule, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.AlarmRule{}
	for _, v := range r.rules {
		if tenant == "" || v.TenantID == tenant {
			out = append(out, v)
		}
	}
	// Same order as PostgreSQL: newest first, then by ID descending.
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt || out[i].UpdatedAt == out[j].UpdatedAt && out[i].ID > out[j].ID
	})
	return out, nil
}
func (r *Repository) ListRulesPage(ctx context.Context, tenant string, limit, offset int) ([]model.AlarmRule, int, error) {
	items, err := r.ListRules(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	return page(items, offset, limit), len(items), nil
}
func (r *Repository) DeleteRule(_ context.Context, tenant, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(tenant, id)
	if _, ok := r.rules[k]; !ok {
		return ErrNotFound
	}
	delete(r.rules, k)
	prefix := key(tenant, id) + "\x00"
	for pendingKey := range r.rulePending {
		if strings.HasPrefix(pendingKey, prefix) {
			delete(r.rulePending, pendingKey)
		}
	}
	return nil
}
func (r *Repository) SaveRulePending(_ context.Context, tenant, ruleID, deviceID string, since int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(tenant, ruleID, deviceID)
	if current, ok := r.rulePending[k]; ok && current <= since {
		return nil
	}
	r.rulePending[k] = since
	return nil
}
func (r *Repository) GetRulePending(_ context.Context, tenant, ruleID, deviceID string) (int64, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	since, ok := r.rulePending[key(tenant, ruleID, deviceID)]
	return since, ok, nil
}
func (r *Repository) DeleteRulePending(_ context.Context, tenant, ruleID, deviceID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rulePending, key(tenant, ruleID, deviceID))
	return nil
}
func (r *Repository) DeleteRulePendings(_ context.Context, tenant, ruleID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	prefix := key(tenant, ruleID) + "\x00"
	for pendingKey := range r.rulePending {
		if strings.HasPrefix(pendingKey, prefix) {
			delete(r.rulePending, pendingKey)
		}
	}
	return nil
}
func (r *Repository) UpsertAlarm(_ context.Context, v model.Alarm) (model.Alarm, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, a := range r.alarms {
		if a.TenantID == v.TenantID && a.DeviceID == v.DeviceID && a.RuleID == v.RuleID && (a.Status == "ACTIVE" || a.Status == "ACKED") {
			if v.TriggerID != "" && a.TriggerID == v.TriggerID {
				return cloneAlarm(a), false, nil
			}
			a.LastTriggeredAt = v.LastTriggeredAt
			if v.TriggerID != "" {
				a.TriggerID = v.TriggerID
			}
			a.TriggerCount++
			if v.Confidence > a.Confidence {
				a.Confidence = v.Confidence
			}
			a.Version++
			r.alarms[k] = cloneAlarm(a)
			r.addOutbox(model.AlarmReportEvent(a, v))
			return cloneAlarm(a), false, nil
		}
	}
	v.Version = 1
	r.alarms[key(v.TenantID, v.ID)] = cloneAlarm(v)
	r.addOutbox(model.AlarmReportEvent(v, v))
	return cloneAlarm(v), true, nil
}

// Caller holds r.mu.
func (r *Repository) addOutbox(v model.OutboxEvent) {
	r.outboxSeq++
	v.Seq = r.outboxSeq
	v.Payload = append([]byte(nil), v.Payload...)
	r.outbox = append(r.outbox, v)
}

// DrainOutbox publishes without holding r.mu, because in-process bus handlers
// may call back into the repository.
func (r *Repository) DrainOutbox(_ context.Context, limit int, publish func(model.OutboxEvent) error) (int, error) {
	r.mu.RLock()
	batch := append([]model.OutboxEvent(nil), r.outbox[:min(limit, len(r.outbox))]...)
	r.mu.RUnlock()
	sent := map[int64]bool{}
	var err error
	for _, v := range batch {
		if err = publish(v); err != nil {
			break
		}
		sent[v.Seq] = true
	}
	r.mu.Lock()
	r.outbox = slices.DeleteFunc(r.outbox, func(v model.OutboxEvent) bool { return sent[v.Seq] })
	r.mu.Unlock()
	return len(sent), err
}
func (r *Repository) GetAlarm(_ context.Context, tenant, id string) (model.Alarm, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.alarms[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return cloneAlarm(v), nil
}
func (r *Repository) OpenPointAlarms(_ context.Context, tenant string, ids []string) ([]ports.PointAlarms, error) {
	wanted := idSet(ids)
	r.mu.RLock()
	defer r.mu.RUnlock()
	groups := map[[2]string]ports.PointAlarms{}
	for _, a := range r.alarms {
		if a.TenantID != tenant || !wanted[a.DeviceID] || (a.Status != "ACTIVE" && a.Status != "ACKED") {
			continue
		}
		key := [2]string{a.DeviceID, a.ComponentID}
		g := groups[key]
		if g.Count == 0 || a.HigherPriorityThan(g.Top) {
			a.Details = nil
			g.Top = a
		}
		g.Count++
		groups[key] = g
	}
	out := make([]ports.PointAlarms, 0, len(groups))
	for _, g := range groups {
		g.Top = cloneAlarm(g.Top)
		out = append(out, g)
	}
	return out, nil
}

func (r *Repository) ListAlarms(_ context.Context, f ports.AlarmFilter) ([]model.Alarm, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.Alarm{}
	for _, v := range r.alarms {
		if !matchesAlarmFilter(v, f) {
			continue
		}
		if f.Summary {
			v.Details = nil
		}
		out = append(out, cloneAlarm(v))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastTriggeredAt != out[j].LastTriggeredAt {
			return out[i].LastTriggeredAt > out[j].LastTriggeredAt
		}
		return out[i].ID > out[j].ID
	})
	return page(out, f.Offset, f.Limit), nil
}
func (r *Repository) CountAlarms(_ context.Context, f ports.AlarmFilter) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	count := 0
	for _, v := range r.alarms {
		if !matchesAlarmFilter(v, f) {
			continue
		}
		count++
	}
	return count, nil
}
func matchesAlarmFilter(v model.Alarm, f ports.AlarmFilter) bool {
	return (f.TenantID == "" || v.TenantID == f.TenantID) &&
		(f.DeviceID == "" || v.DeviceID == f.DeviceID) &&
		(f.DeviceIDs == nil || slices.Contains(f.DeviceIDs, v.DeviceID)) &&
		(f.Status == "" || v.Status == f.Status) &&
		(f.Level == "" || v.AlarmLevel == f.Level) &&
		(f.Source == "" || v.Source == f.Source) &&
		(f.RuleID == "" || v.RuleID == f.RuleID) &&
		(f.RuleIDPrefix == "" || strings.HasPrefix(v.RuleID, f.RuleIDPrefix)) &&
		(!f.ExcludeComponent || v.ComponentID == "") &&
		(f.Start <= 0 || v.LastTriggeredAt >= f.Start) &&
		(f.End <= 0 || v.LastTriggeredAt <= f.End) &&
		(f.AlarmType == "" || v.AlarmType == f.AlarmType) &&
		(len(f.AlarmTypes) == 0 || slices.Contains(f.AlarmTypes, v.AlarmType)) &&
		(f.RootCauseCategory == "" || (v.Disposition != nil && v.Disposition.RootCauseCategory == f.RootCauseCategory))
}
func (r *Repository) UpdateAlarm(_ context.Context, v model.Alarm) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.alarms[key(v.TenantID, v.ID)]
	if !ok {
		return ErrNotFound
	}
	v.Version = old.Version + 1
	r.alarms[key(v.TenantID, v.ID)] = cloneAlarm(v)
	return nil
}
func (r *Repository) UpdateAlarmIf(ctx context.Context, v model.Alarm) (bool, error) {
	return r.UpdateAlarmIfWithOutbox(ctx, v)
}
func (r *Repository) UpdateAlarmIfWithOutbox(_ context.Context, v model.Alarm, events ...model.OutboxEvent) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.alarms[key(v.TenantID, v.ID)]
	if !ok {
		return false, ErrNotFound
	}
	if old.Version != v.Version {
		return false, nil
	}
	v.Version++
	r.alarms[key(v.TenantID, v.ID)] = cloneAlarm(v)
	for _, ev := range events {
		r.addOutbox(ev)
	}
	return true, nil
}
