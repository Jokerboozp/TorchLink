package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

func (r *Repository) SaveManagedDevice(_ context.Context, v model.ManagedDevice) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, current := range r.devices {
		if current.AccessKey == v.AccessKey && (current.TenantID != v.TenantID || current.ID != v.ID) {
			return fmt.Errorf("access key already exists")
		}
	}
	r.devices[key(v.TenantID, v.ID)] = cloneManaged(v)
	return nil
}
func (r *Repository) GetManagedDevice(_ context.Context, tenant, id string) (model.ManagedDevice, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.devices[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return cloneManaged(v), nil
}
func (r *Repository) GetManagedDeviceByAccessKey(_ context.Context, accessKey string) (model.ManagedDevice, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, v := range r.devices {
		if v.AccessKey == accessKey {
			return cloneManaged(v), nil
		}
	}
	return model.ManagedDevice{}, ErrNotFound
}
func (r *Repository) ListManagedDevices(_ context.Context, tenant string) ([]model.ManagedDevice, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.ManagedDevice{}
	for _, v := range r.devices {
		if v.TenantID == tenant {
			out = append(out, cloneManaged(v))
		}
	}
	// Same order as PostgreSQL: newest first, then by ID, so pages never overlap.
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt || out[i].UpdatedAt == out[j].UpdatedAt && out[i].ID > out[j].ID
	})
	return out, nil
}
func (r *Repository) ListManagedDevicesPage(ctx context.Context, tenant string, limit, offset int) ([]model.ManagedDevice, int, error) {
	items, err := r.ListManagedDevices(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	limit, offset = normalizePage(limit, offset)
	return page(items, offset, limit), len(items), nil
}
func (r *Repository) CountManagedDeviceChildren(ctx context.Context, tenant string, ids []string) (map[string]int, error) {
	return r.CountManagedDeviceChildrenForDevices(ctx, tenant, ids, nil)
}
func (r *Repository) CountManagedDeviceChildrenForDevices(_ context.Context, tenant string, ids, children []string) (map[string]int, error) {
	allowed := make(map[string]bool, len(children))
	for _, child := range children {
		allowed[child] = true
	}
	counts := make(map[string]int, len(ids))
	if len(ids) == 0 {
		return counts, nil
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, device := range r.devices {
		if device.TenantID == tenant && device.GatewayID != "" && (children == nil || allowed[device.ID]) {
			if _, ok := wanted[device.GatewayID]; ok {
				counts[device.GatewayID]++
			}
		}
	}
	return counts, nil
}

func (r *Repository) SaveRawIndex(_ context.Context, v model.RawArchiveIndex) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.raw[key(v.TenantID, v.MessageID)]; ok {
		return false, nil
	}
	r.raw[key(v.TenantID, v.MessageID)] = v
	return true, nil
}

func (r *Repository) SaveRawMessage(_ context.Context, v model.RawMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := key(v.TenantID, v.MessageID)
	if old, exists := r.rawMessages[key]; exists {
		if old.PayloadHash() != v.PayloadHash() || old.DeviceID != v.DeviceID || old.ProductID != v.ProductID {
			return model.ErrRawConflict
		}
	} else {
		r.rawMessages[key] = clone(v)
	}
	return nil
}

func (r *Repository) GetRawMessage(_ context.Context, tenant, messageID string) (model.RawMessage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.rawMessages[key(tenant, messageID)]
	if !ok {
		return model.RawMessage{}, ErrNotFound
	}
	return clone(v), nil
}

func (r *Repository) MarkRawPublished(_ context.Context, tenant, messageID string, _, publishedAt int64, lastError string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(tenant, messageID)
	v, ok := r.raw[k]
	if !ok {
		return ErrNotFound
	}
	v.PublishAttempts++
	v.LastPublishError = lastError
	if lastError == "" {
		v.PublishedAt = publishedAt
	}
	r.raw[k] = v
	return nil
}
func (r *Repository) ListPendingRawIndexes(_ context.Context, limit int) ([]model.RawArchiveIndex, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.RawArchiveIndex{}
	for _, v := range r.raw {
		if v.PublishedAt == 0 && v.PublishAttempts < model.MaxRawPublishAttempts {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].PublishAttempts != out[j].PublishAttempts {
			return out[i].PublishAttempts < out[j].PublishAttempts
		}
		return out[i].ArchivedAt < out[j].ArchivedAt
	})
	return page(out, 0, limit), nil
}
func (r *Repository) CountStalledRawIndexes(context.Context) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, v := range r.raw {
		if v.PublishedAt == 0 && v.PublishAttempts >= model.MaxRawPublishAttempts {
			n++
		}
	}
	return n, nil
}
func (r *Repository) GetRawIndex(_ context.Context, tenant, messageID string) (model.RawArchiveIndex, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.raw[key(tenant, messageID)]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}
func (r *Repository) GetRawIndexAt(ctx context.Context, tenant, messageID string, _ int64) (model.RawArchiveIndex, error) {
	return r.GetRawIndex(ctx, tenant, messageID)
}
func (r *Repository) ListRawIndexes(_ context.Context, f ports.RawFilter) ([]model.RawArchiveIndex, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	standards := r.rawFilterStandards(f)
	out := make([]model.RawArchiveIndex, 0)
	for _, v := range r.raw {
		if !matchesRawFilter(v, standards[key(v.TenantID, v.MessageID)], f) {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ReceivedAt == out[j].ReceivedAt {
			return out[i].MessageID > out[j].MessageID
		}
		return out[i].ReceivedAt > out[j].ReceivedAt
	})
	if a := f.After; a != nil {
		start := sort.Search(len(out), func(i int) bool {
			return out[i].ReceivedAt < a.ReceivedAt || out[i].ReceivedAt == a.ReceivedAt && out[i].MessageID < a.MessageID
		})
		return page(out[start:], 0, f.Limit), nil
	}
	return page(out, f.Offset, f.Limit), nil
}
func (r *Repository) ListRawIndexesAsc(_ context.Context, f ports.RawFilter) ([]model.RawArchiveIndex, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	standards := r.rawFilterStandards(f)
	out := []model.RawArchiveIndex{}
	for _, v := range r.raw {
		if !matchesRawFilter(v, standards[key(v.TenantID, v.MessageID)], f) {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ReceivedAt == out[j].ReceivedAt {
			return out[i].MessageID < out[j].MessageID
		}
		return out[i].ReceivedAt < out[j].ReceivedAt
	})
	if a := f.After; a != nil {
		start := sort.Search(len(out), func(i int) bool {
			return out[i].ReceivedAt > a.ReceivedAt || out[i].ReceivedAt == a.ReceivedAt && out[i].MessageID > a.MessageID
		})
		return page(out[start:], 0, f.Limit), nil
	}
	return page(out, f.Offset, f.Limit), nil
}

func (r *Repository) ResetStandardMessagesByRaw(_ context.Context, tenant, rawID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.standard {
		if v.TenantID == tenant && v.RawMessageID == rawID {
			delete(r.standard, k)
			delete(r.standardProcessed, k)
			delete(r.claims, k)
		}
	}
	return nil
}

func (r *Repository) CountRawIndexes(_ context.Context, f ports.RawFilter) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	standards := r.rawFilterStandards(f)
	count := 0
	for _, v := range r.raw {
		if !matchesRawFilter(v, standards[key(v.TenantID, v.MessageID)], f) {
			continue
		}
		count++
	}
	if f.CountLimit > 0 {
		count = min(count, f.CountLimit)
	}
	return count, nil
}

// newerFirst orders by update time, newest first, then by ID ascending, as
// PostgreSQL's "ORDER BY updated_at DESC,id" does.
func newerFirst(a, b int64, idA, idB string) bool {
	return a > b || a == b && idA < idB
}

// normalizePage applies the device list page bounds of the PostgreSQL store:
// 20 rows by default and at most 1000.
func normalizePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 20
	}
	return min(limit, 1000), max(offset, 0)
}

func page[T any](v []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(v) {
		return []T{}
	}
	if limit <= 0 {
		limit = 100
	}
	end := offset + limit
	if end > len(v) {
		end = len(v)
	}
	return v[offset:end]
}
func (r *Repository) SaveStandardMessage(ctx context.Context, v model.StandardMessage) error {
	_, err := r.SaveStandardMessageIfAbsent(ctx, v)
	return err
}
func (r *Repository) SaveStandardMessageIfAbsent(_ context.Context, v model.StandardMessage) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.MessageID)
	if _, exists := r.standard[k]; exists {
		return false, nil
	}
	r.standard[k] = v
	r.standardProcessed[k] = false
	return true, nil
}

type memoryClaim struct {
	owner   string
	token   int64
	expires time.Time
}

func (r *Repository) ClaimStandardMessage(_ context.Context, v model.StandardMessage, owner string, lease time.Duration) (model.StandardClaim, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.MessageID)
	created := false
	if _, exists := r.standard[k]; !exists {
		r.standard[k] = v
		r.standardProcessed[k] = false
		created = true
	}
	if r.standardProcessed[k] {
		return model.StandardClaim{Created: created}, nil
	}
	c, now := r.claims[k], time.Now()
	if c.owner != "" && c.owner != owner && now.Before(c.expires) {
		return model.StandardClaim{Created: created, Busy: true, HeldBy: c.owner, RetryAfter: c.expires.Sub(now)}, nil
	}
	c = memoryClaim{owner: owner, token: c.token + 1, expires: now.Add(lease)}
	r.claims[k] = c
	return model.StandardClaim{ShouldProcess: true, Created: created, Token: c.token}, nil
}
func (r *Repository) MarkStandardMessageProcessed(_ context.Context, tenant, messageID string, token int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(tenant, messageID)
	if _, exists := r.standard[k]; !exists {
		return ErrNotFound
	}
	if r.standardProcessed[k] || r.claims[k].token != token {
		return model.ErrStaleClaim
	}
	r.standardProcessed[k] = true
	return nil
}
func (r *Repository) GetStandardMessageByRaw(_ context.Context, tenant, rawID string) (model.StandardMessage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, v := range r.standard {
		if v.TenantID == tenant && v.RawMessageID == rawID {
			return clone(v), nil
		}
	}
	return model.StandardMessage{}, ErrNotFound
}
func (r *Repository) GetLatestMessage(_ context.Context, tenant, device string) (model.StandardMessage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out model.StandardMessage
	found := false
	for _, v := range r.standard {
		if v.TenantID == tenant && v.DeviceID == device && (!found || v.Timestamp > out.Timestamp) {
			out, found = clone(v), true
		}
	}
	if !found {
		return out, ErrNotFound
	}
	return out, nil
}
func (r *Repository) PropertyHistory(_ context.Context, tenant, device, property string, start, end int64, limit int) ([]map[string]any, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []map[string]any{}
	for _, v := range r.standard {
		if v.TenantID != tenant || v.DeviceID != device || v.Timestamp < start || (end > 0 && v.Timestamp > end) {
			continue
		}
		value, ok := v.Properties[property]
		if !ok {
			continue
		}
		out = append(out, map[string]any{"timestamp": v.Timestamp, "value": value, "messageId": v.MessageID})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i]["timestamp"] == out[j]["timestamp"] {
			return out[i]["messageId"].(string) < out[j]["messageId"].(string)
		}
		return out[i]["timestamp"].(int64) < out[j]["timestamp"].(int64)
	})
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}
func (r *Repository) PropertyHistoryPage(ctx context.Context, tenant, device, property string, start, end int64, limit, offset int) ([]map[string]any, int, error) {
	items, err := r.PropertyHistory(ctx, tenant, device, property, start, end, 0)
	if err != nil {
		return nil, 0, err
	}
	total := len(items)
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	endIndex := total - offset
	if endIndex <= 0 {
		return []map[string]any{}, total, nil
	}
	startIndex := endIndex - limit
	if startIndex < 0 {
		startIndex = 0
	}
	return items[startIndex:endIndex], total, nil
}
func (r *Repository) UpsertDeviceState(_ context.Context, v model.DeviceState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.DeviceID)
	v.Version = r.states[k].Version + 1
	r.states[k] = v
	return nil
}
func (r *Repository) UpsertDeviceStateIf(_ context.Context, v model.DeviceState) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.DeviceID)
	old, exists := r.states[k]
	if (v.Version == 0 && exists) || (v.Version != 0 && (!exists || old.Version != v.Version)) {
		return false, nil
	}
	v.Version++
	r.states[k] = v
	return true, nil
}
func (r *Repository) GetDeviceStateFresh(ctx context.Context, tenant, device string) (model.DeviceState, error) {
	return r.GetDeviceState(ctx, tenant, device)
}
func (r *Repository) GetDeviceState(_ context.Context, tenant, device string) (model.DeviceState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.states[key(tenant, device)]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}
func (r *Repository) ListDeviceStates(_ context.Context, tenant string) ([]model.DeviceState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.DeviceState{}
	for _, v := range r.states {
		if tenant == "" || v.TenantID == tenant {
			out = append(out, v)
		}
	}
	return out, nil
}
func (r *Repository) ListOfflineDue(_ context.Context, now int64, limit int) ([]model.DeviceState, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.DeviceState{}
	for _, v := range r.states {
		if check := v.OfflineCheckAt(); check > 0 && check < now && len(out) < limit {
			out = append(out, v)
		}
	}
	return out, nil
}
func (r *Repository) ListDeviceStatesPage(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceState, int, error) {
	items, err := r.ListDeviceStates(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].LastSeenAt > items[j].LastSeenAt })
	return page(items, offset, limit), len(items), nil
}
func (r *Repository) ListUnregisteredDeviceStatesPage(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceState, int, error) {
	items, err := r.ListDeviceStates(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	r.mu.RLock()
	registered := make(map[string]struct{})
	for _, device := range r.devices {
		if device.TenantID == tenant {
			registered[device.ID] = struct{}{}
		}
	}
	r.mu.RUnlock()
	unregistered := make([]model.DeviceState, 0, len(items))
	for _, item := range items {
		if _, ok := registered[item.DeviceID]; !ok {
			unregistered = append(unregistered, item)
		}
	}
	sort.Slice(unregistered, func(i, j int) bool { return unregistered[i].LastSeenAt > unregistered[j].LastSeenAt })
	return page(unregistered, offset, limit), len(unregistered), nil
}
func (r *Repository) CountDeviceStates(_ context.Context, tenant string, unregisteredOnly bool) (int, int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	registered := make(map[string]struct{})
	if unregisteredOnly {
		for _, device := range r.devices {
			if device.TenantID == tenant {
				registered[device.ID] = struct{}{}
			}
		}
	}
	total, online := 0, 0
	for _, state := range r.states {
		if state.TenantID != tenant {
			continue
		}
		if unregisteredOnly {
			if _, ok := registered[state.DeviceID]; ok {
				continue
			}
		}
		total++
		if state.BusinessStatus == "ONLINE" || state.BusinessStatus == "ALARM" {
			online++
		}
	}
	return total, online, nil
}
func (r *Repository) SaveDeviceStateEvent(_ context.Context, v model.DeviceState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stateEvents = append(r.stateEvents, model.DeviceStateEvent{State: clone(v), RecordedAt: time.Now().UnixMilli()})
	return nil
}
