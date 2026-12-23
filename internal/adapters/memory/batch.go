package memory

import (
	"context"
	"sort"

	"iot-platform/internal/model"
)

func idSet(ids []string) map[string]bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func (r *Repository) GetProductsByIDs(_ context.Context, tenant string, ids []string) (map[string]model.Product, error) {
	out := make(map[string]model.Product, len(ids))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range ids {
		if value, ok := r.products[key(tenant, id)]; ok {
			out[id] = clone(value)
		}
	}
	return out, nil
}

func (r *Repository) GetDeviceStatesByIDs(_ context.Context, tenant string, ids []string) (map[string]model.DeviceState, error) {
	out := make(map[string]model.DeviceState, len(ids))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range ids {
		if value, ok := r.states[key(tenant, id)]; ok {
			out[id] = clone(value)
		}
	}
	return out, nil
}

func (r *Repository) GetProductProtocolBindingsByIDs(_ context.Context, tenant string, ids []string) (map[string]model.ProductProtocolBinding, error) {
	out := make(map[string]model.ProductProtocolBinding, len(ids))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, id := range ids {
		if value, ok := r.protocolBindings[key(tenant, id)]; ok {
			out[id] = clone(value)
		}
	}
	return out, nil
}

func (r *Repository) GetStandardMessagesByRawIDs(_ context.Context, tenant string, ids []string) (map[string]model.StandardMessage, error) {
	wanted := idSet(ids)
	out := make(map[string]model.StandardMessage, len(ids))
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, value := range r.standard {
		if value.TenantID != tenant || !wanted[value.RawMessageID] {
			continue
		}
		if previous, ok := out[value.RawMessageID]; !ok || value.Timestamp > previous.Timestamp || value.Timestamp == previous.Timestamp && value.MessageID > previous.MessageID {
			out[value.RawMessageID] = clone(value)
		}
	}
	return out, nil
}

func (r *Repository) ListRecentDeviceMessages(_ context.Context, tenant string, deviceIDs []string, perDeviceLimit int) (map[string][]model.StandardMessage, error) {
	out := make(map[string][]model.StandardMessage, len(deviceIDs))
	if len(deviceIDs) == 0 || perDeviceLimit <= 0 {
		return out, nil
	}
	wanted := idSet(deviceIDs)
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, value := range r.standard {
		if value.TenantID == tenant && wanted[value.DeviceID] {
			out[value.DeviceID] = append(out[value.DeviceID], clone(value))
		}
	}
	for id, items := range out {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Timestamp == items[j].Timestamp {
				return items[i].MessageID > items[j].MessageID
			}
			return items[i].Timestamp > items[j].Timestamp
		})
		if len(items) > perDeviceLimit {
			items = items[:perDeviceLimit]
		}
		out[id] = items
	}
	return out, nil
}

func (r *Repository) InspectionSamples(ctx context.Context, tenant string, ids []string, now int64, telemetry, communication bool) (map[string]model.InspectionSamples, error) {
	out := map[string]model.InspectionSamples{}
	if len(ids) == 0 {
		return out, nil
	}
	const day = 86400000
	wanted := idSet(ids)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if telemetry {
		for _, m := range r.standard {
			if m.TenantID != tenant || !wanted[m.DeviceID] || m.Timestamp < now-7*day || m.Timestamp > now || len(m.Properties) == 0 {
				continue
			}
			v := out[m.DeviceID]
			v.Messages = append(v.Messages, m)
			out[m.DeviceID] = v
		}
		for id, v := range out {
			ms := v.Messages
			sort.Slice(ms, func(i, j int) bool {
				if ms[i].Timestamp == ms[j].Timestamp {
					return ms[i].MessageID < ms[j].MessageID
				}
				return ms[i].Timestamp < ms[j].Timestamp
			})
			v.Messages = nil
			prior := int64(-1)
			for i, m := range ms {
				bucket := (m.Timestamp - now + 7*day) / day
				if bucket != prior || i >= len(ms)-20 {
					v.Messages = append(v.Messages, clone(m))
				}
				prior = bucket
			}
			out[id] = v
		}
	}
	if communication {
		last := map[string]string{}
		for _, event := range r.stateEvents {
			st := event.State
			if st.TenantID != tenant || !wanted[st.DeviceID] || event.RecordedAt < now-day || event.RecordedAt > now || (st.BusinessStatus != "ONLINE" && st.BusinessStatus != "OFFLINE") {
				continue
			}
			if prev := last[st.DeviceID]; prev != "" && prev != st.BusinessStatus {
				v := out[st.DeviceID]
				v.Switches++
				out[st.DeviceID] = v
			}
			last[st.DeviceID] = st.BusinessStatus
		}
	}
	return out, ctx.Err()
}
