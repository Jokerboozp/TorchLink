package core

import (
	"context"
	"time"

	"iot-platform/internal/model"
)

// protocolCacheTTL bounds how long another replica may keep using a product's
// previous protocol binding or a release's previous status; changes made
// through this process take effect immediately via ProtocolsChanged.
const protocolCacheTTL = 2 * time.Second

type protocolCache struct {
	bindings lookupCache[model.ProductProtocolBinding]
	releases lookupCache[model.ProtocolRelease]
	products lookupCache[model.Product]
	packages lookupCache[model.ProtocolPackage]
}

// Missing bindings, products and packages are cached briefly; other repository
// failures are retried. Releases only cache successful lookups.
func (e *Engine) productBinding(ctx context.Context, tenantID, productID string) (model.ProductProtocolBinding, error) {
	return e.protocols.bindings.get(ctx, tenantID, productID, protocolCacheTTL, true, func(ctx context.Context) (model.ProductProtocolBinding, error) {
		return e.Repo.GetProductProtocolBinding(ctx, tenantID, productID)
	})
}

func (e *Engine) protocolRelease(ctx context.Context, tenantID, protocolID, version string) (model.ProtocolRelease, error) {
	return e.protocols.releases.get(ctx, tenantID, protocolID+"@"+version, protocolCacheTTL, false, func(ctx context.Context) (model.ProtocolRelease, error) {
		return e.Repo.GetProtocolRelease(ctx, tenantID, protocolID, version)
	})
}

func (e *Engine) cachedProduct(ctx context.Context, tenantID, productID string) (model.Product, error) {
	return e.protocols.products.get(ctx, tenantID, productID, protocolCacheTTL, true, func(ctx context.Context) (model.Product, error) {
		return e.Repo.GetProduct(ctx, tenantID, productID)
	})
}

func (e *Engine) cachedProtocolPackage(ctx context.Context, tenantID, packageID string) (model.ProtocolPackage, error) {
	return e.protocols.packages.get(ctx, tenantID, packageID, protocolCacheTTL, true, func(ctx context.Context) (model.ProtocolPackage, error) {
		return e.Repo.GetProtocolPackage(ctx, tenantID, packageID)
	})
}

// ProtocolsChanged must be called after a tenant's product bindings or protocol
// releases are switched, published, revoked or deleted.
func (e *Engine) ProtocolsChanged(tenantID string) {
	e.protocols.bindings.invalidate(tenantID)
	e.protocols.releases.invalidate(tenantID)
	e.protocols.products.invalidate(tenantID)
	e.protocols.packages.invalidate(tenantID)
}
