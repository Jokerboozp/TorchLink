package memory

import (
	"context"
	"errors"
	"iot-platform/internal/model"
	"sort"
	"strings"
)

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

func (r *Repository) ListListenerProducts(ctx context.Context) ([]model.Product, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []model.Product
	for _, p := range r.products {
		if p.Listener != nil && p.Listener.Enabled && p.Status == "ENABLED" {
			out = append(out, clone(p))
		}
	}
	return out, ctx.Err()
}

func (r *Repository) DirectProductReleases(ctx context.Context, tenant string, ids []string) (map[string]model.ProtocolRelease, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]model.ProtocolRelease, len(ids))
	for _, id := range ids {
		if _, ok := r.onboardingRecords[key(tenant, "template:"+id)]; ok {
			continue
		}
		b, ok := r.protocolBindings[key(tenant, id)]
		if !ok {
			continue
		}
		if v, ok := r.protocolReleases[key(tenant, b.ProtocolID, b.Version)]; ok {
			out[id] = clone(v)
		}
	}
	return out, ctx.Err()
}
