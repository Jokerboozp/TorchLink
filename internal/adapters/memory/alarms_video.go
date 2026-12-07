package memory

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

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
			v.Cameras = nil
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
		(!f.ExcludeExternal || !strings.Contains(v.RuleID, ":external:")) &&
		(f.Start <= 0 || v.LastTriggeredAt >= f.Start) &&
		(f.End <= 0 || v.LastTriggeredAt <= f.End) &&
		(f.AlarmType == "" || v.AlarmType == f.AlarmType) &&
		(len(f.AlarmTypes) == 0 || slices.Contains(f.AlarmTypes, v.AlarmType)) &&
		(f.VideoEventID == "" || alarmHasVideoEventID(v, f.VideoEventID))
}

func alarmHasVideoEventID(v model.Alarm, eventID string) bool {
	if eventID == "" || len(v.Details) == 0 {
		return false
	}
	for _, slot := range []string{"videoEvent", "latestVideoEvent", "videoConfirmation"} {
		if slotVideoEventID(v.Details[slot]) == eventID {
			return true
		}
	}
	return false
}

func slotVideoEventID(raw any) string {
	switch ev := raw.(type) {
	case nil:
		return ""
	case model.VideoAlarmEvent:
		return ev.EventID
	case *model.VideoAlarmEvent:
		if ev != nil {
			return ev.EventID
		}
	case map[string]any:
		if id, ok := ev["eventId"].(string); ok {
			return id
		}
	default:
		if data, err := json.Marshal(raw); err == nil {
			var decoded struct {
				EventID string `json:"eventId"`
			}
			if json.Unmarshal(data, &decoded) == nil {
				return decoded.EventID
			}
		}
	}
	return ""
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
func (r *Repository) SaveVideoEvent(_ context.Context, v model.VideoAlarmEvent) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.video[key(v.TenantID, v.EventID)]; ok {
		return false, nil
	}
	r.video[key(v.TenantID, v.EventID)] = cloneVideoEvent(v)
	return true, nil
}
func (r *Repository) UpdateVideoEvent(_ context.Context, v model.VideoAlarmEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.video[key(v.TenantID, v.EventID)] = cloneVideoEvent(v)
	return nil
}
func (r *Repository) GetVideoEvent(_ context.Context, tenant, id string) (model.VideoAlarmEvent, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.video[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return cloneVideoEvent(v), nil
}

func videoMediaTime(v model.VideoAlarmEvent, field string) int64 {
	switch value := v.Raw[field].(type) {
	case int64:
		return value
	case int:
		return int64(value)
	case float64:
		return int64(value)
	case json.Number:
		n, _ := value.Int64()
		return n
	}
	return 0
}
func (r *Repository) ListPendingVideoEvents(_ context.Context, limit int) ([]model.VideoAlarmEvent, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.VideoAlarmEvent{}
	now := time.Now().UnixMilli()
	if limit <= 0 {
		limit = 100
	}
	for _, v := range r.video {
		status, _ := v.Raw["mediaTransferStatus"].(string)
		if (status == "PENDING" || status == "FAILED") && videoMediaTime(v, "mediaRetryAt") <= now {
			out = append(out, cloneVideoEvent(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := videoMediaTime(out[i], "mediaLastAttemptAt"), videoMediaTime(out[j], "mediaLastAttemptAt")
		if a != b {
			return a < b
		}
		if out[i].EventTime != out[j].EventTime {
			return out[i].EventTime < out[j].EventTime
		}
		return key(out[i].TenantID, out[i].EventID) < key(out[j].TenantID, out[j].EventID)
	})
	return out[:min(limit, len(out))], nil
}
func (r *Repository) SaveVideoCameraMapping(_ context.Context, v model.VideoCameraMapping) error {
	legacyDeviceIDs := uniqueStrings(v.RelatedDeviceIDs)
	if v.DeviceID == "" && len(legacyDeviceIDs) == 1 {
		v.DeviceID = legacyDeviceIDs[0]
	}
	if len(legacyDeviceIDs) > 1 || v.DeviceID != "" && len(legacyDeviceIDs) == 1 && legacyDeviceIDs[0] != v.DeviceID {
		return errors.New("a camera can be associated with at most one device")
	}
	v.RelatedDeviceIDs, v.RelatedFloorIDs, v.RelatedRoomIDs = nil, nil, nil
	r.mu.Lock()
	defer r.mu.Unlock()
	r.videoMappings[key(v.TenantID, v.CameraID)] = clone(v)
	relations := make([]model.VideoCameraRelation, 0, 1)
	if v.DeviceID != "" {
		relations = append(relations, model.VideoCameraRelation{TenantID: v.TenantID, CameraID: v.CameraID, RelationType: "device", TargetID: v.DeviceID})
	}
	r.videoRelations[key(v.TenantID, v.CameraID)] = clone(relations)
	return nil
}
func (r *Repository) GetVideoCameraMapping(_ context.Context, tenant, camera string) (model.VideoCameraMapping, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.videoMappings[key(tenant, camera)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListVideoCameraMappings(_ context.Context, tenant string) ([]model.VideoCameraMapping, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.VideoCameraMapping{}
	for _, v := range r.videoMappings {
		if v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CameraID < out[j].CameraID })
	return out, nil
}
func (r *Repository) ListVideoCameraMappingsPage(ctx context.Context, tenant string, limit, offset int) ([]model.VideoCameraMapping, int, error) {
	items, err := r.ListVideoCameraMappings(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	return page(items, offset, limit), len(items), nil
}
func (r *Repository) ReplaceVideoCameraRelations(_ context.Context, tenant, camera string, relations []model.VideoCameraRelation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	copyRelations := make([]model.VideoCameraRelation, 0, len(relations))
	deviceID := ""
	for _, relation := range relations {
		if relation.RelationType != "device" || strings.TrimSpace(relation.TargetID) == "" {
			continue
		}
		if deviceID != "" && deviceID != relation.TargetID {
			return errors.New("a camera can be associated with at most one device")
		}
		deviceID = relation.TargetID
		relation.TenantID, relation.CameraID = tenant, camera
		copyRelations = append(copyRelations, relation)
	}
	r.videoRelations[key(tenant, camera)] = clone(copyRelations)
	if mapping, ok := r.videoMappings[key(tenant, camera)]; ok {
		mapping.DeviceID = deviceID
		mapping.RelatedDeviceIDs, mapping.RelatedFloorIDs, mapping.RelatedRoomIDs = nil, nil, nil
		r.videoMappings[key(tenant, camera)] = clone(mapping)
	}
	return nil
}
func (r *Repository) ListVideoCameraRelations(_ context.Context, tenant, camera string) ([]model.VideoCameraRelation, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return clone(r.videoRelations[key(tenant, camera)]), nil
}
func (r *Repository) ListVideoCameraRelationsByTarget(_ context.Context, tenant, relationType, targetID string) ([]model.VideoCameraRelation, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.VideoCameraRelation{}
	for _, relations := range r.videoRelations {
		for _, relation := range relations {
			if relation.TenantID == tenant && relation.RelationType == relationType && relation.TargetID == targetID {
				out = append(out, clone(relation))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CameraID < out[j].CameraID })
	return out, nil
}
