package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"iot-platform/internal/model"
)

// protocolCacheTTL bounds how long another replica may keep using a product's
// previous protocol binding or a release's previous status; changes made
// through this process take effect immediately via ProtocolsChanged.
const protocolCacheTTL = 2 * time.Second

// protocolCache keeps product bindings and protocol releases briefly so every
// raw message does not read them from the database at ingest and again at parse.
type protocolCache struct {
	mu      sync.RWMutex
	tenants map[string]*tenantProtocols
	group   singleflight.Group
}

type tenantProtocols struct {
	bindings map[string]cachedBinding
	releases map[string]cachedRelease
	products map[string]cachedProduct
	packages map[string]cachedPackage
}

type cachedProduct struct {
	product  model.Product
	err      error
	loadedAt time.Time
}

type cachedBinding struct {
	binding  model.ProductProtocolBinding
	err      error
	loadedAt time.Time
}

type cachedRelease struct {
	release  model.ProtocolRelease
	loadedAt time.Time
}

type cachedPackage struct {
	pkg      model.ProtocolPackage
	err      error
	loadedAt time.Time
}

func (c *protocolCache) tenantLocked(tenantID string) *tenantProtocols {
	if c.tenants == nil {
		c.tenants = map[string]*tenantProtocols{}
	}
	t := c.tenants[tenantID]
	if t == nil {
		t = &tenantProtocols{
			bindings: map[string]cachedBinding{},
			releases: map[string]cachedRelease{},
			products: map[string]cachedProduct{},
			packages: map[string]cachedPackage{},
		}
		c.tenants[tenantID] = t
	}
	return t
}

// productBinding returns the product's protocol binding. A missing binding is
// cached too, so products parsed without a Go protocol skip the lookup.
func (e *Engine) productBinding(ctx context.Context, tenantID, productID string) (model.ProductProtocolBinding, error) {
	e.protocols.mu.RLock()
	var entry cachedBinding
	var ok bool
	if t := e.protocols.tenants[tenantID]; t != nil {
		entry, ok = t.bindings[productID]
	}
	e.protocols.mu.RUnlock()
	if ok && time.Since(entry.loadedAt) < protocolCacheTTL {
		return entry.binding, entry.err
	}
	v, err, _ := e.protocols.group.Do("b\x00"+tenantID+"\x00"+productID, func() (any, error) {
		binding, err := e.Repo.GetProductProtocolBinding(ctx, tenantID, productID)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return binding, err
		}
		e.protocols.mu.Lock()
		e.protocols.tenantLocked(tenantID).bindings[productID] = cachedBinding{binding: binding, err: err, loadedAt: time.Now()}
		e.protocols.mu.Unlock()
		return cachedBinding{binding: binding, err: err}, nil
	})
	if err != nil {
		return model.ProductProtocolBinding{}, err
	}
	res := v.(cachedBinding)
	return res.binding, res.err
}

// protocolRelease returns a release. Only found releases are cached; the
// returned value shares its Config and must be treated as read-only.
func (e *Engine) protocolRelease(ctx context.Context, tenantID, protocolID, version string) (model.ProtocolRelease, error) {
	key := protocolID + "@" + version
	e.protocols.mu.RLock()
	var entry cachedRelease
	var ok bool
	if t := e.protocols.tenants[tenantID]; t != nil {
		entry, ok = t.releases[key]
	}
	e.protocols.mu.RUnlock()
	if ok && time.Since(entry.loadedAt) < protocolCacheTTL {
		return entry.release, nil
	}
	v, err, _ := e.protocols.group.Do("r\x00"+tenantID+"\x00"+key, func() (any, error) {
		release, err := e.Repo.GetProtocolRelease(ctx, tenantID, protocolID, version)
		if err != nil {
			return release, err
		}
		e.protocols.mu.Lock()
		e.protocols.tenantLocked(tenantID).releases[key] = cachedRelease{release: release, loadedAt: time.Now()}
		e.protocols.mu.Unlock()
		return release, nil
	})
	if err != nil {
		return model.ProtocolRelease{}, err
	}
	return v.(model.ProtocolRelease), nil
}

// cachedProduct returns the product used by the parser; a missing product is
// cached too. Repository errors are not cached.
func (e *Engine) cachedProduct(ctx context.Context, tenantID, productID string) (model.Product, error) {
	e.protocols.mu.RLock()
	var entry cachedProduct
	var ok bool
	if t := e.protocols.tenants[tenantID]; t != nil {
		entry, ok = t.products[productID]
	}
	e.protocols.mu.RUnlock()
	if ok && time.Since(entry.loadedAt) < protocolCacheTTL {
		return entry.product, entry.err
	}
	v, err, _ := e.protocols.group.Do("p\x00"+tenantID+"\x00"+productID, func() (any, error) {
		product, err := e.Repo.GetProduct(ctx, tenantID, productID)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return product, err
		}
		e.protocols.mu.Lock()
		e.protocols.tenantLocked(tenantID).products[productID] = cachedProduct{product: product, err: err, loadedAt: time.Now()}
		e.protocols.mu.Unlock()
		return cachedProduct{product: product, err: err}, nil
	})
	if err != nil {
		return model.Product{}, err
	}
	res := v.(cachedProduct)
	return res.product, res.err
}

// cachedProtocolPackage returns a protocol package briefly so products using
// ProtocolPackageID do not query the database on every raw message.
func (e *Engine) cachedProtocolPackage(ctx context.Context, tenantID, packageID string) (model.ProtocolPackage, error) {
	e.protocols.mu.RLock()
	var entry cachedPackage
	var ok bool
	if t := e.protocols.tenants[tenantID]; t != nil {
		entry, ok = t.packages[packageID]
	}
	e.protocols.mu.RUnlock()
	if ok && time.Since(entry.loadedAt) < protocolCacheTTL {
		return entry.pkg, entry.err
	}
	v, err, _ := e.protocols.group.Do("k\x00"+tenantID+"\x00"+packageID, func() (any, error) {
		pkg, err := e.Repo.GetProtocolPackage(ctx, tenantID, packageID)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return pkg, err
		}
		e.protocols.mu.Lock()
		e.protocols.tenantLocked(tenantID).packages[packageID] = cachedPackage{pkg: pkg, err: err, loadedAt: time.Now()}
		e.protocols.mu.Unlock()
		return cachedPackage{pkg: pkg, err: err}, nil
	})
	if err != nil {
		return model.ProtocolPackage{}, err
	}
	res := v.(cachedPackage)
	return res.pkg, res.err
}

// ProtocolsChanged must be called after a tenant's product bindings or protocol
// releases are switched, published, revoked or deleted.
func (e *Engine) ProtocolsChanged(tenantID string) {
	e.protocols.mu.Lock()
	delete(e.protocols.tenants, tenantID)
	e.protocols.mu.Unlock()
}
