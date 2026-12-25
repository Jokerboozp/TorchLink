package httpapi

import (
	"context"
	"iot-platform/internal/logkey"
	"net/http"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/ports"
)

func (s *Server) products(w http.ResponseWriter, r *http.Request) {
	pagination := parseListPagination(r)
	items, total, err := s.engine.Repo.ListProductsPage(r.Context(), claims(r).TenantID, r.URL.Query().Get("q"), pagination.PageSize, pagination.Offset)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	if err = s.onboarding.PopulateReadiness(r.Context(), claims(r).TenantID, items); err != nil {
		s.fail(w, r, err, "读取模板准备状态失败")
		return
	}
	writeList(w, 200, items, total, pagination, nil)
}

// productBindingCheck lists templates without a usable protocol; their raw
// messages fail to parse unless they use the platform's standard format.
func (s *Server) productBindingCheck(w http.ResponseWriter, r *http.Request) {
	items, err := s.engine.UnboundProducts(r.Context(), claims(r).TenantID)
	if err != nil {
		s.fail(w, r, err, "检查设备模板协议绑定失败")
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) saveProduct(w http.ResponseWriter, r *http.Request) {
	var v model.Product
	if decode(w, r, &v) != nil {
		return
	}
	c := claims(r)
	v.TenantID = c.TenantID
	if id := r.PathValue("id"); id != "" {
		v.ID = id
	}
	saved, err := s.onboarding.PrepareProduct(r.Context(), v, s.productProtocol)
	if err != nil {
		s.fail(w, r, err, "保存设备模板失败")
		return
	}
	if r.Method == "POST" && !saved.Created || r.Method == "PUT" && saved.Created {
		problem(w, 409, "产品已存在或已被删除，请刷新后重试")
		return
	}
	if saved.Previous != nil && saved.Previous.ProtocolPackageID != v.ProtocolPackageID && !requestAllows(r, "POST", "/api/v2/products/:id/protocol-binding") {
		problem(w, 403, "没有切换协议的权限")
		return
	}
	if saved.Protocol.Protocol != "" {
		if _, err = s.switchProduct(r, saved.Protocol.Protocol, saved.Protocol.Version, saved.Product.ID, &saved, nil); err != nil {
			s.fail(w, r, err, "保存产品及协议失败")
			return
		}
	} else if err = s.engine.Repo.SaveProduct(r.Context(), saved.Product); err != nil {
		s.fail(w, r, err, "保存产品失败")
		return
	}
	v = saved.Product
	if strings.EqualFold(v.Status, "DISABLED") {
		if _, disErr := s.disableProductDevices(r.Context(), c.TenantID, v.ID, time.Now().UnixMilli()); disErr != nil {
			s.log.ErrorContext(r.Context(), "cascade disable product devices failed", logkey.Tenant, c.TenantID, "product", v.ID, "error", disErr)
		}
	}
	if saved.TimingChanged {
		s.applyTemplateTiming(c.TenantID, v.ID)
	}
	s.audit(r, "product.save", "product", v.ID, map[string]any{"status": v.Status, "reportIntervalSec": v.ReportIntervalSec, "offlineToleranceSec": v.OfflineToleranceSec})
	write(w, 201, v)
}

// disableProductDevices disables all devices bound to a disabled template and
// immediately marks them (and their children if gateways) offline.
func (s *Server) disableProductDevices(ctx context.Context, tenantID, productID string, now int64) (int, error) {
	if s.engine == nil || s.engine.Repo == nil || tenantID == "" || productID == "" {
		return 0, nil
	}
	filter := ports.DeviceFilter{
		TenantID:         tenantID,
		RestrictProducts: true,
		ProductIDs:       []string{productID},
	}
	// Collect all devices first before mutating updated_at so pagination over
	// ORDER BY updated_at DESC never skips or duplicates rows.
	var all []model.ManagedDevice
	for offset := 0; ; {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		devices, total, err := s.engine.Repo.ListManagedDevicesFiltered(ctx, filter, 100, offset)
		if err != nil {
			return 0, err
		}
		all = append(all, devices...)
		offset += len(devices)
		if len(devices) == 0 || offset >= total {
			break
		}
	}
	disabled := 0
	for _, dev := range all {
		if err := ctx.Err(); err != nil {
			return disabled, err
		}
		if !strings.EqualFold(dev.Status, "DISABLED") {
			dev.Status = "DISABLED"
			dev.UpdatedAt = now
			if err := s.engine.Repo.SaveManagedDevice(ctx, dev); err != nil {
				return disabled, err
			}
			disabled++
		}
		if stateErr := s.engine.MarkGatewayAndChildrenDisabled(ctx, dev); stateErr != nil {
			s.log.ErrorContext(ctx, "mark disabled product device offline failed", logkey.Device, dev.ID, "error", stateErr)
		}
	}
	return disabled, nil
}

// applyTemplateTiming moves existing device states of a template to its new
// reporting timing in the background; a large template must not hold the
// request open.
func (s *Server) applyTemplateTiming(tenant, productID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if changed, err := s.engine.ApplyDeviceTiming(ctx, tenant, productID, ""); err != nil {
			s.log.Error("apply template reporting timing failed", logkey.Tenant, tenant, "product", productID, "updated", changed, "error", err)
		}
	}()
}

const maxBatchProductOps = 100

// batchProductOperations executes batch enable/disable/delete on device templates
// within the caller's tenant while enforcing per-action permissions.
func (s *Server) batchProductOperations(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action     string   `json:"action"`
		ProductIDs []string `json:"productIds"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "enable", "disable", "delete":
	default:
		problem(w, http.StatusUnprocessableEntity, "批量操作仅支持 enable、disable 或 delete")
		return
	}
	if action == "delete" {
		if !requestAllows(r, "DELETE", "/api/v1/products/:id") {
			problem(w, http.StatusForbidden, "无权批量删除设备模板")
			return
		}
	} else if !requestAllows(r, "PUT", "/api/v1/products/:id") {
		problem(w, http.StatusForbidden, "无权批量编辑设备模板")
		return
	}
	seen := make(map[string]struct{}, len(in.ProductIDs))
	ids := make([]string, 0, len(in.ProductIDs))
	for _, raw := range in.ProductIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		problem(w, http.StatusUnprocessableEntity, "请至少选择一个设备模板")
		return
	}
	if len(ids) > maxBatchProductOps {
		problem(w, http.StatusUnprocessableEntity, "单次批量操作最多支持 100 个设备模板")
		return
	}
	type batchProductError struct {
		ProductID string `json:"productId"`
		Error     string `json:"error"`
	}
	tenantID := claims(r).TenantID
	now := time.Now().UnixMilli()
	succeeded := 0
	disabledDevices := 0
	errs := make([]batchProductError, 0)
	for _, prodID := range ids {
		var opErr error
		switch action {
		case "enable", "disable":
			prod, err := s.engine.Repo.GetProduct(r.Context(), tenantID, prodID)
			if err != nil {
				opErr = err
				break
			}
			if action == "enable" {
				prod.Status = "ENABLED"
			} else {
				prod.Status = "DISABLED"
			}
			prod.UpdatedAt = now
			opErr = s.engine.Repo.SaveProduct(r.Context(), prod)
			if opErr == nil && action == "disable" {
				if cnt, disErr := s.disableProductDevices(r.Context(), tenantID, prodID, now); disErr != nil {
					s.log.ErrorContext(r.Context(), "cascade disable product devices failed", logkey.Tenant, tenantID, "product", prodID, "error", disErr)
				} else {
					disabledDevices += cnt
				}
			}
		case "delete":
			opErr = s.engine.Repo.DeleteResource(r.Context(), tenantID, "product", prodID)
		}
		if opErr != nil {
			errs = append(errs, batchProductError{ProductID: prodID, Error: opErr.Error()})
			continue
		}
		succeeded++
	}
	s.audit(r, "product.batch."+action, "product", "batch", map[string]any{
		"action":          action,
		"total":           len(ids),
		"succeeded":       succeeded,
		"failed":          len(errs),
		"disabledDevices": disabledDevices,
	})
	write(w, http.StatusOK, map[string]any{
		"succeeded":       succeeded,
		"failed":          len(errs),
		"disabledDevices": disabledDevices,
		"errors":          errs,
	})
}

// Products can be created before any devices or access instances exist.
// Resolve only immutable, published releases; uploaded drafts remain unusable.
func (s *Server) productProtocol(ctx context.Context, tenant, id string) (model.ProtocolPackage, error) {
	if id == parser.StandardProtocolID+"@1.0.0" {
		if err := s.onboarding.EnsureStandardRelease(ctx, tenant); err != nil {
			return model.ProtocolPackage{}, err
		}
	}
	key, version, ok := strings.Cut(id, "@")
	if !ok {
		return model.ProtocolPackage{}, model.ErrNotFound
	}
	release, err := s.engine.Repo.GetProtocolRelease(ctx, tenant, key, version)
	if err != nil {
		return model.ProtocolPackage{}, err
	}
	if release.Status != "PUBLISHED" || !(release.ParserType == parser.GoProtocolParserName || release.ParserType == parser.StandardParserName && id == parser.StandardProtocolID+"@1.0.0") {
		return model.ProtocolPackage{}, model.ErrNotFound
	}
	return legacyProtocolShim(release), nil
}
