package core

import (
	"context"
	"strings"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
)

// UnboundProduct is a device template whose raw messages have no protocol to
// parse them unless they arrive in the platform's standard format.
type UnboundProduct struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	ProtocolPackageID string `json:"protocolPackageId,omitempty"`
	Reason            string `json:"reason"`
}

// UnboundProducts lists the tenant's templates that resolve no protocol the
// way the parser stage does: a usable protocol release binding, else a
// published protocol package. Templates of the standard protocol are bound by
// definition.
func (e *Engine) UnboundProducts(ctx context.Context, tenant string) ([]UnboundProduct, error) {
	products, err := e.Repo.ListProducts(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := []UnboundProduct{}
	productIDs := make([]string, 0, len(products))
	for _, p := range products {
		if !strings.HasPrefix(p.ProtocolPackageID, parser.StandardProtocolID+"@") {
			productIDs = append(productIDs, p.ID)
		}
	}
	if len(productIDs) == 0 {
		return out, nil
	}
	bindings, err := e.Repo.GetProductProtocolBindingsByIDs(ctx, tenant, productIDs)
	if err != nil {
		return nil, err
	}
	releasesByKey := map[string]model.ProtocolRelease{}
	if len(bindings) > 0 {
		releases, releaseErr := e.Repo.ListProtocolReleases(ctx, tenant, "")
		if releaseErr != nil {
			return nil, releaseErr
		}
		for _, r := range releases {
			releasesByKey[r.ProtocolID+"\x00"+r.Version] = r
		}
	}
	var packagesByID map[string]model.ProtocolPackage
	for _, p := range products {
		if strings.HasPrefix(p.ProtocolPackageID, parser.StandardProtocolID+"@") {
			continue
		}
		if binding, ok := bindings[p.ID]; ok {
			if release, found := releasesByKey[binding.ProtocolID+"\x00"+binding.Version]; found && release.Status != "REVOKED" {
				continue
			}
		}
		reason := "未绑定协议版本"
		if p.ProtocolPackageID != "" {
			if packagesByID == nil {
				packages, pkgErr := e.Repo.ListProtocolPackages(ctx, tenant)
				if pkgErr != nil {
					return nil, pkgErr
				}
				packagesByID = make(map[string]model.ProtocolPackage, len(packages))
				for _, pkg := range packages {
					packagesByID[pkg.ID] = pkg
				}
			}
			if pkg, ok := packagesByID[p.ProtocolPackageID]; ok && pkg.Status == "PUBLISHED" {
				continue
			}
			reason = "协议包不存在或未发布"
		}
		out = append(out, UnboundProduct{ID: p.ID, Name: p.Name, ProtocolPackageID: p.ProtocolPackageID, Reason: reason})
	}
	return out, nil
}
