package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/externaldata"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

var ErrNotFound = model.ErrNotFound

type Repository struct {
	objectCleanups      []model.ObjectRef
	externalData        map[string]externaldata.Entry
	onboardingRecords   map[string]model.OnboardingRecord
	opsItems            map[string]model.OpsUserItem
	accessStates        map[string][]byte
	messageTopicConfigs map[string][]byte
	fireSafetyStates    map[string][]byte
	siteStates          map[string][]byte
	componentAlarms     map[string]model.ComponentAlarmState
	outbox              []model.OutboxEvent
	outboxSeq           int64
	rawReservations     map[string]rawReservation
	leases              map[string]model.ExecutionLease
	revocations         map[string]model.CredentialRevocation
	commands            map[string]model.DeviceCommand
	mu                  sync.RWMutex
	raw                 map[string]model.RawArchiveIndex
	rawMessages         map[string]model.RawMessage
	standard            map[string]model.StandardMessage
	standardProcessed   map[string]bool
	claims              map[string]memoryClaim
	rulePending         map[string]int64
	states              map[string]model.DeviceState
	stateEvents         []model.DeviceStateEvent
	rules               map[string]model.AlarmRule
	alarms              map[string]model.Alarm
	video               map[string]model.VideoAlarmEvent
	videoMappings       map[string]model.VideoCameraMapping
	videoRelations      map[string][]model.VideoCameraRelation
	ai                  map[string]model.AIAnalysis
	inspectionJobs      map[string][]model.HealthInspectionJob
	analysisJobs        map[string]model.AlarmAnalysisJob
	knowledge           map[string]model.KnowledgeDoc
	workflowKnowledge   map[string]model.WorkflowKnowledgeBinding
	replays             map[string]model.ReplayRequest
	audits              []model.AuditLog
	aiToolCalls         []model.AIToolCallLog
	aiRuns              []model.AIRunRecord
	aiConversations     map[string]*memoryConversation
	deviceSignals       map[string][]model.DeviceSignal
	aiProviderConfig    *ports.AIPluginConfig
	aiWorkflowManifests map[string]ports.StoredAIWorkflowManifest
	products            map[string]model.Product
	protocols           map[string]model.ProtocolPackage
	protocolDefinitions map[string]model.ProtocolDefinition
	protocolReleases    map[string]model.ProtocolRelease
	pointTables         map[string]model.PointTableRelease
	protocolBindings    map[string]model.ProductProtocolBinding
	accessProfiles      map[string]model.DeviceAccessProfile
	devices             map[string]model.ManagedDevice
	live                videoLiveState
}

func NewRepository() *Repository {
	return &Repository{raw: map[string]model.RawArchiveIndex{}, rawMessages: map[string]model.RawMessage{}, standard: map[string]model.StandardMessage{}, standardProcessed: map[string]bool{}, claims: map[string]memoryClaim{}, rulePending: map[string]int64{}, states: map[string]model.DeviceState{}, rules: map[string]model.AlarmRule{}, alarms: map[string]model.Alarm{}, video: map[string]model.VideoAlarmEvent{}, videoMappings: map[string]model.VideoCameraMapping{}, videoRelations: map[string][]model.VideoCameraRelation{}, ai: map[string]model.AIAnalysis{}, knowledge: map[string]model.KnowledgeDoc{}, workflowKnowledge: map[string]model.WorkflowKnowledgeBinding{}, replays: map[string]model.ReplayRequest{}, products: map[string]model.Product{}, protocols: map[string]model.ProtocolPackage{}, protocolDefinitions: map[string]model.ProtocolDefinition{}, protocolReleases: map[string]model.ProtocolRelease{}, pointTables: map[string]model.PointTableRelease{}, protocolBindings: map[string]model.ProductProtocolBinding{}, accessProfiles: map[string]model.DeviceAccessProfile{}, devices: map[string]model.ManagedDevice{}}
}

func key(parts ...string) string { return strings.Join(parts, "\x00") }

func (r *Repository) SaveProduct(_ context.Context, v model.Product) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.products[key(v.TenantID, v.ID)] = clone(v)
	return nil
}
func (r *Repository) GetProduct(_ context.Context, tenant, id string) (model.Product, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.products[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListProducts(_ context.Context, tenant string) ([]model.Product, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.Product{}
	for _, v := range r.products {
		if v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool { return newerFirst(out[i].UpdatedAt, out[j].UpdatedAt, out[i].ID, out[j].ID) })
	return out, nil
}
func (r *Repository) ListProductsPage(ctx context.Context, tenant, query string, limit, offset int) ([]model.Product, int, error) {
	items, err := r.ListProducts(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	if q := strings.ToLower(strings.TrimSpace(query)); q != "" {
		matched := items[:0]
		for _, item := range items {
			if strings.Contains(strings.ToLower(item.ID), q) || strings.Contains(strings.ToLower(item.Name), q) {
				matched = append(matched, item)
			}
		}
		items = matched
	}
	limit, offset = normalizePage(limit, offset)
	return page(items, offset, limit), len(items), nil
}
func (r *Repository) SaveProtocolPackage(_ context.Context, v model.ProtocolPackage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.protocols[key(v.TenantID, v.ID)] = clone(v)
	return nil
}
func (r *Repository) GetProtocolPackage(_ context.Context, tenant, id string) (model.ProtocolPackage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.protocols[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListProtocolPackages(_ context.Context, tenant string) ([]model.ProtocolPackage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.ProtocolPackage{}
	for _, v := range r.protocols {
		if v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool { return newerFirst(out[i].UpdatedAt, out[j].UpdatedAt, out[i].ID, out[j].ID) })
	return out, nil
}
func (r *Repository) ListProtocolPackagesPage(ctx context.Context, tenant string, limit, offset int) ([]model.ProtocolPackage, int, error) {
	items, err := r.ListProtocolPackages(ctx, tenant)
	if err != nil {
		return nil, 0, err
	}
	return page(items, offset, limit), len(items), nil
}

func (r *Repository) SaveProtocolDefinition(_ context.Context, v model.ProtocolDefinition) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.protocolDefinitions[key(v.TenantID, v.ID)] = clone(v)
	return nil
}
func (r *Repository) GetProtocolDefinition(_ context.Context, tenant, id string) (model.ProtocolDefinition, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.protocolDefinitions[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListProtocolDefinitions(_ context.Context, tenant string) ([]model.ProtocolDefinition, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.ProtocolDefinition{}
	for _, v := range r.protocolDefinitions {
		if tenant == "" || v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool { return newerFirst(out[i].UpdatedAt, out[j].UpdatedAt, out[i].ID, out[j].ID) })
	return out, nil
}
func (r *Repository) CreateProtocolRelease(_ context.Context, v model.ProtocolRelease) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.ProtocolID, v.Version)
	if _, exists := r.protocolReleases[k]; exists {
		return errors.New("protocol release already exists")
	}
	r.protocolReleases[k] = clone(v)
	return nil
}
func (r *Repository) GetProtocolRelease(_ context.Context, tenant, protocolID, version string) (model.ProtocolRelease, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.protocolReleases[key(tenant, protocolID, version)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListProtocolReleases(_ context.Context, tenant, protocolID string) ([]model.ProtocolRelease, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.ProtocolRelease{}
	for _, v := range r.protocolReleases {
		if (tenant == "" || v.TenantID == tenant) && (protocolID == "" || v.ProtocolID == protocolID) {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProtocolID == out[j].ProtocolID {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ProtocolID < out[j].ProtocolID
	})
	return out, nil
}
func (r *Repository) UpdateProtocolReleaseStatus(_ context.Context, tenant, protocolID, version, status string, publishedAt int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(tenant, protocolID, version)
	v, ok := r.protocolReleases[k]
	if !ok {
		return ErrNotFound
	}
	v.Status, v.PublishedAt = status, publishedAt
	r.protocolReleases[k] = clone(v)
	return nil
}
func (r *Repository) CreatePointTableRelease(_ context.Context, v model.PointTableRelease) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key(v.TenantID, v.ProtocolID, v.Version)
	if _, exists := r.pointTables[k]; exists {
		return errors.New("point table release already exists")
	}
	r.pointTables[k] = clone(v)
	return nil
}
func (r *Repository) GetPointTableRelease(_ context.Context, tenant, protocolID, version string) (model.PointTableRelease, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.pointTables[key(tenant, protocolID, version)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) SaveProductProtocolBinding(_ context.Context, v model.ProductProtocolBinding) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.protocolBindings[key(v.TenantID, v.ProductID)] = clone(v)
	return nil
}
func (r *Repository) GetProductProtocolBinding(_ context.Context, tenant, productID string) (model.ProductProtocolBinding, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.protocolBindings[key(tenant, productID)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) SaveDeviceAccessProfile(_ context.Context, v model.DeviceAccessProfile, options ...model.AccessProfileSaveOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(options) > 0 && options[0].GuardTemplate {
		previous := r.accessProfiles[key(v.TenantID, v.ID)]
		binding, ok := r.protocolBindings[key(v.TenantID, v.ProductID)]
		if !ok || binding.ProtocolID != v.ProtocolID || binding.Version != v.ProtocolVersion {
			return model.ErrBindingChanged
		}
		if old, ok := r.accessProfiles[key(v.TenantID, v.ID)]; ok && (old.ProductID != v.ProductID || old.DeviceID != v.DeviceID) {
			return model.ErrOnboardingChanged
		}
		if v.DeviceID == "" {
			for _, d := range r.devices {
				if d.TenantID == v.TenantID && d.ProductID == v.ProductID && !model.AccessProfileDisable(previous, v) {
					return model.ErrOnboardingChanged
				}
			}
		}
		if v.Enabled && v.Mode == "listener" && v.ConnectionMode != "dial" {
			for _, p := range r.accessProfiles {
				if p.Enabled && p.Mode == "listener" && p.ConnectionMode != "dial" && p.Network == v.Network && p.Port == v.Port && (p.TenantID != v.TenantID || p.ID != v.ID) {
					return model.ErrBindingChanged
				}
			}
		}
	}
	r.accessProfiles[key(v.TenantID, v.ID)] = clone(v)
	return nil
}
func (r *Repository) GetDeviceAccessProfile(_ context.Context, tenant, id string) (model.DeviceAccessProfile, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.accessProfiles[key(tenant, id)]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (r *Repository) ListDeviceAccessProfiles(_ context.Context, tenant string) ([]model.DeviceAccessProfile, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []model.DeviceAccessProfile{}
	for _, v := range r.accessProfiles {
		if tenant == "" || v.TenantID == tenant {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool { return newerFirst(out[i].UpdatedAt, out[j].UpdatedAt, out[i].ID, out[j].ID) })
	return out, nil
}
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
// 20 rows by default and at most 100.
func normalizePage(limit, offset int) (int, int) {
	if limit <= 0 {
		limit = 20
	}
	return min(limit, 100), max(offset, 0)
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
	sort.Slice(out, func(i, j int) bool { return out[i]["timestamp"].(int64) < out[j]["timestamp"].(int64) })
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
		(len(f.AlarmTypes) == 0 || slices.Contains(f.AlarmTypes, v.AlarmType))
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
		if job.ID == v.ID && job.Status == "running" {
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
		case model.VideoAlarmEvent:
			dst[k] = cloneVideoEvent(typed)
		default:
			dst[k] = value
		}
	}
	return dst
}

func cloneVideoEvent(v model.VideoAlarmEvent) model.VideoAlarmEvent {
	v.Raw = cloneAnyMap(v.Raw)
	return v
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
