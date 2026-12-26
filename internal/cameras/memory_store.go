package cameras

import (
	"context"
	"sort"
	"strings"
	"sync"
)

// MemoryStore is an in-memory Store implementation used in dev mode without
// PostgreSQL and in unit tests.
type MemoryStore struct {
	mu       sync.RWMutex
	gb       map[string]GBDevice
	cameras  map[string]Camera
	bindings map[string][]CameraBinding // cameraID -> bindings
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		gb:       map[string]GBDevice{},
		cameras:  map[string]Camera{},
		bindings: map[string][]CameraBinding{},
	}
}

func (m *MemoryStore) ListGBDevices(_ context.Context, tenantID string) ([]GBDevice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]GBDevice, 0)
	for _, dev := range m.gb {
		if dev.TenantID == tenantID {
			out = append(out, dev)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

func (m *MemoryStore) GetGBDevice(_ context.Context, tenantID, id string) (GBDevice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	dev, ok := m.gb[id]
	if !ok || dev.TenantID != tenantID {
		return GBDevice{}, ErrNotFound
	}
	return dev, nil
}

func (m *MemoryStore) FindGBDeviceByCode(_ context.Context, gbDeviceID string) (GBDevice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, dev := range m.gb {
		if dev.GBDeviceID == gbDeviceID {
			return dev, nil
		}
	}
	return GBDevice{}, ErrNotFound
}

func (m *MemoryStore) SaveGBDevice(_ context.Context, dev GBDevice) (GBDevice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, existing := range m.gb {
		if existing.GBDeviceID == dev.GBDeviceID && id != dev.ID {
			return GBDevice{}, ErrConflict
		}
	}
	m.gb[dev.ID] = dev
	return dev, nil
}

func (m *MemoryStore) UpdateGBDeviceRuntime(_ context.Context, id, remoteIP string, remotePort int, status string, heartbeatAt int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dev, ok := m.gb[id]
	if !ok {
		return ErrNotFound
	}
	if remoteIP != "" {
		dev.RemoteIP = remoteIP
	}
	if remotePort > 0 {
		dev.RemotePort = remotePort
	}
	dev.Status = status
	if heartbeatAt > 0 {
		dev.LastHeartbeatAt = heartbeatAt
	}
	m.gb[id] = dev
	return nil
}

func (m *MemoryStore) MarkExpiredGBDevicesOffline(_ context.Context, cutoff int64) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var expired []string
	for id, dev := range m.gb {
		if dev.Status == StatusOnline && dev.LastHeartbeatAt > 0 && dev.LastHeartbeatAt < cutoff {
			dev.Status = StatusOffline
			m.gb[id] = dev
			expired = append(expired, dev.GBDeviceID)
		}
	}
	return expired, nil
}

func (m *MemoryStore) DeleteGBDevice(_ context.Context, tenantID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dev, ok := m.gb[id]
	if !ok || dev.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.gb, id)
	return nil
}

func (m *MemoryStore) ListCameras(_ context.Context, filter CameraFilter) ([]Camera, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	kw := strings.ToLower(strings.TrimSpace(filter.Keyword))
	out := make([]Camera, 0)
	for _, cam := range m.cameras {
		if cam.TenantID != filter.TenantID {
			continue
		}
		if filter.SiteID != "" && cam.SiteID != filter.SiteID {
			continue
		}
		if filter.BuildingID != "" && cam.BuildingID != filter.BuildingID {
			continue
		}
		if filter.FloorID != "" && cam.FloorID != filter.FloorID {
			continue
		}
		if filter.AccessType != "" && cam.AccessType != filter.AccessType {
			continue
		}
		if filter.GBDeviceID != "" && cam.GBDeviceID != filter.GBDeviceID {
			continue
		}
		if kw != "" {
			hay := strings.ToLower(cam.Name + " " + cam.Code + " " + cam.GBDeviceID + " " + cam.GBChannelID + " " + cam.Vendor)
			if !strings.Contains(hay, kw) {
				continue
			}
		}
		out = append(out, cam)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out, nil
}

func (m *MemoryStore) GetCamera(_ context.Context, tenantID, id string) (Camera, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cam, ok := m.cameras[id]
	if !ok || cam.TenantID != tenantID {
		return Camera{}, ErrNotFound
	}
	return cam, nil
}

func (m *MemoryStore) SaveCamera(_ context.Context, cam Camera) (Camera, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cam.AccessType == AccessTypeGB28181 && cam.GBDeviceID != "" && cam.GBChannelID != "" {
		for id, existing := range m.cameras {
			if id != cam.ID && existing.TenantID == cam.TenantID && existing.AccessType == AccessTypeGB28181 && existing.GBDeviceID == cam.GBDeviceID && existing.GBChannelID == cam.GBChannelID {
				return Camera{}, ErrConflict
			}
		}
	}
	m.cameras[cam.ID] = cam
	return cam, nil
}

func (m *MemoryStore) UpsertGBChannel(_ context.Context, cam Camera) (Camera, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, existing := range m.cameras {
		if existing.TenantID == cam.TenantID && existing.AccessType == AccessTypeGB28181 && existing.GBDeviceID == cam.GBDeviceID && existing.GBChannelID == cam.GBChannelID {
			existing.Name = cam.Name
			existing.Status = cam.Status
			existing.LastCheckedAt = cam.LastCheckedAt
			existing.UpdatedAt = cam.UpdatedAt
			if existing.Vendor == "" {
				existing.Vendor = cam.Vendor
			}
			if existing.SiteID == "" {
				existing.SiteID = cam.SiteID
			}
			if existing.BuildingID == "" {
				existing.BuildingID = cam.BuildingID
			}
			m.cameras[id] = existing
			return existing, nil
		}
	}
	m.cameras[cam.ID] = cam
	return cam, nil
}

func (m *MemoryStore) UpdateCameraStatus(_ context.Context, tenantID, id, status string, checkedAt int64, lastErr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cam, ok := m.cameras[id]
	if !ok || cam.TenantID != tenantID {
		return ErrNotFound
	}
	cam.Status = status
	cam.LastCheckedAt = checkedAt
	cam.LastError = lastErr
	m.cameras[id] = cam
	return nil
}

func (m *MemoryStore) UpdateGBDeviceCamerasStatus(_ context.Context, gbDeviceID, status string, checkedAt int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, cam := range m.cameras {
		if cam.AccessType == AccessTypeGB28181 && cam.GBDeviceID == gbDeviceID {
			cam.Status = status
			cam.LastCheckedAt = checkedAt
			m.cameras[id] = cam
		}
	}
	return nil
}

func (m *MemoryStore) DeleteCamera(_ context.Context, tenantID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cam, ok := m.cameras[id]
	if !ok || cam.TenantID != tenantID {
		return ErrNotFound
	}
	delete(m.cameras, id)
	delete(m.bindings, id)
	return nil
}

func (m *MemoryStore) ListCameraBindings(_ context.Context, tenantID, cameraID string) ([]CameraBinding, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.bindings[cameraID]
	out := make([]CameraBinding, 0, len(list))
	for _, b := range list {
		if b.TenantID == tenantID {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Priority < out[j].Priority })
	return out, nil
}

func (m *MemoryStore) ListTenantBindings(_ context.Context, tenantID string) ([]CameraBinding, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]CameraBinding, 0)
	for _, list := range m.bindings {
		for _, b := range list {
			if b.TenantID == tenantID {
				out = append(out, b)
			}
		}
	}
	return out, nil
}

func (m *MemoryStore) ReplaceCameraBindings(_ context.Context, tenantID, cameraID string, bindings []CameraBinding) ([]CameraBinding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cam, ok := m.cameras[cameraID]
	if !ok || cam.TenantID != tenantID {
		return nil, ErrNotFound
	}
	copied := append([]CameraBinding(nil), bindings...)
	sort.Slice(copied, func(i, j int) bool { return copied[i].Priority < copied[j].Priority })
	m.bindings[cameraID] = copied
	return copied, nil
}

func (m *MemoryStore) FindBindingsByTarget(_ context.Context, tenantID, targetType, targetID string) ([]CameraBinding, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]CameraBinding, 0)
	for _, list := range m.bindings {
		for _, b := range list {
			if b.TenantID == tenantID && b.TargetType == targetType && b.TargetID == targetID {
				out = append(out, b)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Priority < out[j].Priority })
	return out, nil
}
