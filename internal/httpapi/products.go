package httpapi

import (
	"context"
	"iot-platform/internal/logkey"
	"net/http"
	"strings"
	"time"

	"iot-platform/internal/model"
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
	if saved.TimingChanged {
		s.applyTemplateTiming(c.TenantID, v.ID)
	}
	s.audit(r, "product.save", "product", v.ID, map[string]any{"status": v.Status, "reportIntervalSec": v.ReportIntervalSec, "offlineToleranceSec": v.OfflineToleranceSec})
	write(w, 201, v)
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
		"action":    action,
		"total":     len(ids),
		"succeeded": succeeded,
		"failed":    len(errs),
	})
	write(w, http.StatusOK, map[string]any{
		"succeeded": succeeded,
		"failed":    len(errs),
		"errors":    errs,
	})
}
