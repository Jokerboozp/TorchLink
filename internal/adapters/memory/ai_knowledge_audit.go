package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"math"
	"slices"
	"sort"
	"strings"
)

func (r *Repository) SaveAIAnalysis(_ context.Context, v model.AIAnalysis) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ai[key(v.TenantID, v.AlarmID, v.KnowledgeScope)] = v /* 每个知识范围单独保存。 */
	return nil
}
func (r *Repository) GetAIAnalysis(_ context.Context, tenant, id, knowledgeScope string) (model.AIAnalysis, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.ai[key(tenant, id, knowledgeScope)]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}
func (r *Repository) CreateHealthInspectionJob(_ context.Context, v model.HealthInspectionJob) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, job := range r.inspectionJobs[v.TenantID] {
		if job.ID == v.ID || v.Status == "running" && job.Status == "running" {
			return false, nil
		}
	}
	if r.inspectionJobs == nil {
		r.inspectionJobs = map[string][]model.HealthInspectionJob{}
	}
	r.inspectionJobs[v.TenantID] = append(r.inspectionJobs[v.TenantID], v)
	return true, nil
}
func (r *Repository) UpdateRunningHealthInspectionJob(_ context.Context, v model.HealthInspectionJob) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for index, job := range r.inspectionJobs[v.TenantID] {
		if job.ID == v.ID && job.Status == "running" && job.Attempt == v.Attempt {
			if v.Status == "running" {
				v.Report = job.Report
			}
			r.inspectionJobs[v.TenantID][index] = v
			return true, nil
		}
	}
	return false, nil
}
func (r *Repository) LatestHealthInspectionJob(_ context.Context, tenant, status string) (model.HealthInspectionJob, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var latest model.HealthInspectionJob
	found := false
	for _, job := range r.inspectionJobs[tenant] {
		if (status == "" || job.Status == status) && (!found || job.StartedAt >= latest.StartedAt) {
			latest, found = job, true
		}
	}
	if !found {
		return latest, ErrNotFound
	}
	return latest, nil
}
func (r *Repository) CreateAlarmAnalysisJob(_ context.Context, v model.AlarmAnalysisJob) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.AlarmID, v.KnowledgeScope)
	if current, ok := r.analysisJobs[k]; ok && current.Status == "running" {
		return false, nil
	}
	if r.analysisJobs == nil {
		r.analysisJobs = map[string]model.AlarmAnalysisJob{}
	}
	r.analysisJobs[k] = v
	return true, nil
}
func (r *Repository) UpdateRunningAlarmAnalysisJob(_ context.Context, v model.AlarmAnalysisJob) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.AlarmID, v.KnowledgeScope)
	if current, ok := r.analysisJobs[k]; !ok || current.ID != v.ID || current.Status != "running" {
		return false, nil
	}
	r.analysisJobs[k] = v
	return true, nil
}
func (r *Repository) LatestAlarmAnalysisJob(_ context.Context, tenant, alarmID, knowledgeScope string) (model.AlarmAnalysisJob, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.analysisJobs[key(tenant, alarmID, knowledgeScope)]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}
func (r *Repository) SaveKnowledgeDoc(_ context.Context, v model.KnowledgeDoc) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.knowledge[key(v.TenantID, v.ID)] = v
	return nil
}

func uniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
func (r *Repository) ListKnowledgeDocs(_ context.Context, tenant string) ([]model.KnowledgeDoc, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.KnowledgeDoc{}
	for _, v := range r.knowledge {
		if v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}
func (r *Repository) GetKnowledgeDoc(_ context.Context, tenant, id string) (model.KnowledgeDoc, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, v := range r.knowledge {
		if v.TenantID == tenant && v.ID == id {
			return clone(v), nil
		}
	}
	return model.KnowledgeDoc{}, ErrNotFound
}
func (r *Repository) ListAllKnowledgeDocs(_ context.Context) ([]model.KnowledgeDoc, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]model.KnowledgeDoc, 0, len(r.knowledge))
	for _, v := range r.knowledge {
		out = append(out, clone(v))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out, nil
}

// TryKnowledgeReindexLock always succeeds: the memory repository serves a
// single process.
func (r *Repository) TryKnowledgeReindexLock(context.Context) (func(), bool, error) {
	return func() {}, true, nil
}

// TryKnowledgeDocumentLock always succeeds for the same reason.
func (r *Repository) TryKnowledgeDocumentLock(context.Context) (func(), bool, error) {
	return func() {}, true, nil
}
func (r *Repository) ListKnowledgeDocsPage(ctx context.Context, tenant string, limit, offset int) ([]model.KnowledgeDoc, int, error) {
	items, err := r.ListKnowledgeDocs(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	return page(items, offset, limit), len(items), nil
}

func (r *Repository) KnowledgeDocSummary(ctx context.Context, tenant string) (model.KnowledgeSummary, error) {
	items, err := r.ListKnowledgeDocs(ctx, tenant)
	if err != nil {
		return model.KnowledgeSummary{}, err
	}
	number := func(v any) int64 {
		switch n := v.(type) {
		case int:
			return int64(n)
		case int64:
			return n
		case float64:
			return int64(n)
		}
		return 0
	}
	v := model.KnowledgeSummary{Documents: len(items)}
	for _, item := range items {
		switch item.Status {
		case "INDEXED":
			v.Indexed++
			v.Chunks += number(item.Metadata["chunks"])
		case "INDEX_FAILED":
			v.Failed++
		}
		v.Bytes += number(item.Metadata["size"])
	}
	return v, nil
}

func (r *Repository) SaveWorkflowKnowledgeBinding(_ context.Context, v model.WorkflowKnowledgeBinding) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workflowKnowledge[key(v.TenantID, v.WorkflowID)] = clone(v)
	return nil
}

func (r *Repository) GetWorkflowKnowledgeBinding(_ context.Context, tenant, workflowID string) (model.WorkflowKnowledgeBinding, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.workflowKnowledge[key(tenant, workflowID)]
	if !ok {
		return model.WorkflowKnowledgeBinding{}, nil
	}
	return clone(v), nil
}
func replayActive(status string) bool {
	return status == "PENDING" || status == "RUNNING"
}

func (r *Repository) SaveReplay(_ context.Context, v model.ReplayRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replays[v.ID] = clone(v)
	return nil
}
func (r *Repository) UpdateReplay(ctx context.Context, v model.ReplayRequest) error {
	return r.SaveReplay(ctx, v)
}
func (r *Repository) ReserveReplay(_ context.Context, req model.ReplayRequest, maxPerTenant, maxTotal int, now, staleBefore int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	totalActive, tenantActive := 0, 0
	for id, existing := range r.replays {
		if !replayActive(existing.Status) {
			continue
		}
		if max(existing.HeartbeatAt, existing.CreatedAt) < staleBefore {
			if existing.CancelRequested {
				existing.Status = "CANCELLED"
			} else {
				existing.Status = "INTERRUPTED"
			}
			existing.CompletedAt = now
			r.replays[id] = existing
			continue
		}
		totalActive++
		if existing.TenantID == req.TenantID {
			tenantActive++
		}
	}
	if (maxPerTenant > 0 && tenantActive >= maxPerTenant) || (maxTotal > 0 && totalActive >= maxTotal) {
		return model.ErrReplayBusy
	}
	r.replays[req.ID] = clone(req)
	return nil
}
func (r *Repository) UpdateReplayProgress(_ context.Context, req model.ReplayRequest) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.replays[req.ID]
	if !ok {
		return false, ErrNotFound
	}
	if existing.Status == "INTERRUPTED" || existing.Status == "CANCELLED" {
		return true, nil
	}
	next := clone(req)
	if existing.CancelRequested {
		next.CancelRequested = true
		if next.CancelRequestedAt == 0 {
			next.CancelRequestedAt = existing.CancelRequestedAt
		}
	}
	r.replays[req.ID] = next
	return next.CancelRequested, nil
}
func (r *Repository) RequestReplayCancel(_ context.Context, tenant, id string, now, staleBefore int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.replays[id]
	if !ok || existing.TenantID != tenant {
		return ErrNotFound
	}
	if !replayActive(existing.Status) {
		return model.ErrReplayNotRunning
	}
	existing.CancelRequested = true
	if existing.CancelRequestedAt == 0 {
		existing.CancelRequestedAt = now
	}
	if max(existing.HeartbeatAt, existing.CreatedAt) < staleBefore {
		existing.Status = "CANCELLED"
		existing.CompletedAt = now
	}
	r.replays[id] = existing
	return nil
}
func (r *Repository) ExpireStaleReplay(_ context.Context, id string, now, staleBefore int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing, ok := r.replays[id]
	if !ok || !replayActive(existing.Status) {
		return nil
	}
	if max(existing.HeartbeatAt, existing.CreatedAt) < staleBefore {
		if existing.CancelRequested {
			existing.Status = "CANCELLED"
		} else {
			existing.Status = "INTERRUPTED"
		}
		existing.CompletedAt = now
		r.replays[id] = existing
	}
	return nil
}
func (r *Repository) GetReplay(_ context.Context, id string) (model.ReplayRequest, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.replays[id]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListReplays(_ context.Context, tenant string, limit int) ([]model.ReplayRequest, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]model.ReplayRequest, 0)
	for _, v := range r.replays {
		if v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (r *Repository) SaveAudit(_ context.Context, v model.AuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.audits = append(r.audits, clone(v))
	return nil
}
func (r *Repository) ListAudits(_ context.Context, f ports.AuditFilter) ([]model.AuditLog, int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var matched []model.AuditLog
	for _, v := range r.audits {
		if v.TenantID != f.TenantID {
			continue
		}
		if f.Actor != "" && v.Actor != f.Actor {
			continue
		}
		if f.Action != "" && v.Action != f.Action {
			continue
		}
		if f.TargetType != "" && v.TargetType != f.TargetType {
			continue
		}
		if f.TargetID != "" && v.TargetID != f.TargetID {
			continue
		}
		if f.Start > 0 && v.CreatedAt < f.Start {
			continue
		}
		if f.End > 0 && v.CreatedAt > f.End {
			continue
		}
		matched = append(matched, clone(v))
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].CreatedAt != matched[j].CreatedAt {
			return matched[i].CreatedAt > matched[j].CreatedAt
		}
		return matched[i].ID > matched[j].ID
	})
	total := len(matched)
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(f.Offset, 0)
	if offset >= total {
		return []model.AuditLog{}, total, nil
	}
	end := min(offset+limit, total)
	return matched[offset:end], total, nil
}
func (r *Repository) SaveAIToolCall(_ context.Context, v model.AIToolCallLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.aiToolCalls = append(r.aiToolCalls, clone(v))
	return nil
}
func (r *Repository) LoadAIProviderConfig(_ context.Context) (ports.AIPluginConfig, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.aiProviderConfig == nil {
		return ports.AIPluginConfig{}, false, nil
	}
	return *r.aiProviderConfig, true, nil
}
func (r *Repository) SaveAIProviderConfig(_ context.Context, v ports.AIPluginConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	copy := v
	r.aiProviderConfig = &copy
	return nil
}
func (r *Repository) ListAIWorkflowManifests(_ context.Context) ([]ports.StoredAIWorkflowManifest, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ports.StoredAIWorkflowManifest, 0, len(r.aiWorkflowManifests))
	for _, v := range r.aiWorkflowManifests {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func (r *Repository) SaveAIWorkflowManifest(_ context.Context, v ports.StoredAIWorkflowManifest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.aiWorkflowManifests == nil {
		r.aiWorkflowManifests = map[string]ports.StoredAIWorkflowManifest{}
	}
	v.Manifest.Capabilities = append([]string(nil), v.Manifest.Capabilities...)
	v.Manifest.AllowedTools = append([]string(nil), v.Manifest.AllowedTools...)
	r.aiWorkflowManifests[v.ID] = v
	return nil
}
func (r *Repository) Health(context.Context) error { return nil }
func (r *Repository) Close() error                 { return nil }

func cloneAnyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, value := range src {
		switch typed := value.(type) {
		case map[string]any:
			dst[k] = cloneAnyMap(typed)
		case []any:
			items := make([]any, len(typed))
			for i, item := range typed {
				if nested, ok := item.(map[string]any); ok {
					items[i] = cloneAnyMap(nested)
				} else {
					items[i] = item
				}
			}
			dst[k] = items
		default:
			dst[k] = value
		}
	}
	return dst
}

func cloneAlarm(v model.Alarm) model.Alarm {
	v.Details = cloneAnyMap(v.Details)
	if v.Location != nil {
		l := *v.Location
		v.Location = &l
	}
	if v.Disposition != nil {
		d := *v.Disposition
		v.Disposition = &d
	}
	v.Attachments = slices.Clone(v.Attachments)
	return v
}

func clone[T any](v T) T { b, _ := json.Marshal(v); var out T; _ = json.Unmarshal(b, &out); return out }
func cloneManaged(v model.ManagedDevice) model.ManagedDevice {
	if v.Tags != nil {
		v.Tags = clone(v.Tags)
	}
	return v
}

var _ = fmt.Sprintf

func (r *Repository) MarkRawParseResult(_ context.Context, tenant, id string, _, at int64, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(tenant, id)
	v, ok := r.raw[k]
	if !ok {
		return nil
	}
	v.ParseAttemptedAt = at
	v.ParseError = message
	r.raw[k] = v
	return nil
}

// UpdateDeviceAccessStatus never writes back a stale configuration snapshot.
func (r *Repository) UpdateDeviceAccessStatus(_ context.Context, expected model.DeviceAccessProfile, status, message string, at int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(expected.TenantID, expected.ID)
	current, ok := r.accessProfiles[k]
	if !ok || current.Configuration() != expected.Configuration() {
		return false, nil
	}
	current.RuntimeStatus, current.LastError = status, message
	if status == "ONLINE" || (status == "LISTENING" && at > 0) {
		current.LastSuccessAt = at
	} else if status == "ERROR" {
		current.LastErrorAt = at
	}
	r.accessProfiles[k] = current
	return true, nil
}

func (r *Repository) ListDeviceStatesForDevicesPage(ctx context.Context, tenant string, ids []string, limit, offset int) ([]model.DeviceState, int, error) {
	rows, err := r.ListDeviceStates(ctx, tenant)
	allowed := map[string]bool{}
	for _, id := range ids {
		allowed[id] = true
	}
	out := []model.DeviceState{}
	for _, v := range rows {
		if ids == nil || allowed[v.DeviceID] {
			out = append(out, v)
		}
	}
	return page(out, offset, limit), len(out), err
}

func (r *Repository) LoadDeviceStateWithAlarms(ctx context.Context, tenant, device string) (model.DeviceState, bool, error) {
	open, err := r.HasOpenAlarm(ctx, tenant, device)
	if err != nil {
		return model.DeviceState{}, false, err
	}
	state, err := r.GetDeviceStateFresh(ctx, tenant, device)
	return state, open, err
}

func (r *Repository) CompleteStandardMessage(ctx context.Context, state *model.DeviceState, tenant, messageID string, token int64) (bool, error) {
	if state != nil {
		if ok, err := r.UpsertDeviceStateIf(ctx, *state); err != nil || !ok {
			return ok, err
		}
	}
	return true, r.MarkStandardMessageProcessed(ctx, tenant, messageID, token)
}

func (r *Repository) HasOpenAlarm(_ context.Context, tenant, device string) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, v := range r.alarms {
		if v.TenantID == tenant && v.DeviceID == device && (v.Status == "ACTIVE" || v.Status == "ACKED") {
			return true, nil
		}
	}
	return false, nil
}

func (r *Repository) AlarmDispositionStats(ctx context.Context, f ports.AlarmFilter) (model.AlarmDispositionStats, error) {
	var alarms []model.Alarm
	err := r.EachAlarm(ctx, f, func(a model.Alarm) error { alarms = append(alarms, a); return nil })
	return model.SummarizeAlarms(alarms), err
}

func (r *Repository) EachAlarm(ctx context.Context, f ports.AlarmFilter, fn func(model.Alarm) error) error {
	f.Limit, f.Offset = math.MaxInt32, 0
	alarms, err := r.ListAlarms(ctx, f)
	if err != nil {
		return err
	}
	for _, a := range alarms {
		if err = fn(a); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) EnqueueObjectCleanup(_ context.Context, bucket, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ref := model.ObjectRef{Bucket: bucket, Key: key}
	if !slices.Contains(r.objectCleanups, ref) {
		r.objectCleanups = append(r.objectCleanups, ref)
	}
	return nil
}

func (r *Repository) PendingObjectCleanups(_ context.Context, limit int) ([]model.ObjectRef, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.objectCleanups[:min(limit, len(r.objectCleanups))]), nil
}

func (r *Repository) FinishObjectCleanup(_ context.Context, bucket, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.objectCleanups = slices.DeleteFunc(r.objectCleanups, func(v model.ObjectRef) bool { return v == model.ObjectRef{Bucket: bucket, Key: key} })
	return nil
}

func (r *Repository) AlarmBreakdown(ctx context.Context, f ports.AlarmFilter) (model.AlarmBreakdown, error) {
	var alarms []model.Alarm
	err := r.EachAlarm(ctx, f, func(a model.Alarm) error { alarms = append(alarms, a); return nil })
	return model.BreakdownAlarms(alarms), err
}
