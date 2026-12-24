package memory

import (
	"context"

	"iot-platform/internal/model"
)

func (r *Repository) SwitchProductProtocol(ctx context.Context, v model.ProtocolSwitch) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	pk := key(v.Product.TenantID, v.Product.ID)
	product, exists := r.products[pk]
	if v.Create && exists {
		return model.ErrOnboardingChanged
	}
	if !v.Create && !exists {
		return ErrNotFound
	}
	if v.Create {
		product = v.Product
	}
	if v.ExpectedProduct != nil && !model.SameTemplateSnapshot(product, *v.ExpectedProduct, nil, nil) {
		return model.ErrBindingChanged
	}
	if next, ok := v.Product.ListenerProfile(); ok {
		for k, other := range r.products {
			if prev, on := other.ListenerProfile(); on && k != pk && prev.Network == next.Network && prev.Port == next.Port {
				return model.Conflict("监听端口已占用")
			}
		}
		for _, other := range r.accessProfiles {
			if other.Enabled && other.Mode == "listener" && other.ConnectionMode != "dial" && other.Network == next.Network && other.Port == next.Port {
				return model.Conflict("监听端口已占用")
			}
		}
	}
	if v.RequireUnused {
		for _, device := range r.devices {
			if device.TenantID == v.Product.TenantID && device.ProductID == v.Product.ID {
				return model.ErrOnboardingChanged
			}
		}
	}
	current, ok := r.protocolBindings[pk]
	if ok != (v.Expected != nil) || ok && (current.ProtocolID != v.Expected.ProtocolID || current.Version != v.Expected.Version) {
		return model.ErrBindingChanged
	}
	r.protocols[key(v.Package.TenantID, v.Package.ID)] = clone(v.Package)
	r.products[pk] = clone(v.Product)
	r.protocolBindings[pk] = clone(v.Binding)
	return nil
}
