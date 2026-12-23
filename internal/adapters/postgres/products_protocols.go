package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"iot-platform/internal/model"
	"strings"
)

func (r *Repository) SaveProduct(ctx context.Context, v model.Product) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, saveProductSQL, v.TenantID, v.ID, v.Status, v.ProtocolPackageID, b)
	return err
}
func (r *Repository) GetProduct(ctx context.Context, tenant, id string) (model.Product, error) {
	var v model.Product
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM iot_product WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProducts(ctx context.Context, tenant string) ([]model.Product, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM iot_product WHERE tenant_id=$1 ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Product{}
	for rows.Next() {
		var b []byte
		var v model.Product
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListProductsPage(ctx context.Context, tenant, query string, limit, offset int) ([]model.Product, int, error) {
	limit, offset = normalizePage(limit, offset)
	pattern := ""
	if q := strings.TrimSpace(query); q != "" {
		pattern = "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	}
	const match = `tenant_id=$1 AND ($2='' OR id ILIKE $2 ESCAPE '\' OR COALESCE(body->>'name','') ILIKE $2 ESCAPE '\')`
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM iot_product WHERE `+match, tenant, pattern).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM iot_product WHERE `+match+` ORDER BY updated_at DESC,id DESC LIMIT $3 OFFSET $4`, tenant, pattern, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.Product, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.Product
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
func (r *Repository) SaveProtocolPackage(ctx context.Context, v model.ProtocolPackage) error {
	b, _ := json.Marshal(v)
	_, err := r.pool.Exec(ctx, saveProtocolPackageSQL, v.TenantID, v.ID, v.Status, v.ParserType, b)
	return err
}
func (r *Repository) GetProtocolPackage(ctx context.Context, tenant, id string) (model.ProtocolPackage, error) {
	var v model.ProtocolPackage
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM protocol_package WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProtocolPackages(ctx context.Context, tenant string) ([]model.ProtocolPackage, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_package WHERE tenant_id=$1 ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProtocolPackage{}
	for rows.Next() {
		var b []byte
		var v model.ProtocolPackage
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) ListProtocolPackagesPage(ctx context.Context, tenant string, limit, offset int) ([]model.ProtocolPackage, int, error) {
	limit, offset = normalizePage(limit, offset)
	var total int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM protocol_package WHERE tenant_id=$1`, tenant).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_package WHERE tenant_id=$1 ORDER BY updated_at DESC,id DESC LIMIT $2 OFFSET $3`, tenant, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]model.ProtocolPackage, 0, limit)
	for rows.Next() {
		var body []byte
		var item model.ProtocolPackage
		if err = rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		if err = json.Unmarshal(body, &item); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (r *Repository) SaveProtocolDefinition(ctx context.Context, v model.ProtocolDefinition) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO protocol_definition(tenant_id,id,body) VALUES($1,$2,$3) ON CONFLICT(tenant_id,id) DO UPDATE SET body=excluded.body,updated_at=now()`, v.TenantID, v.ID, b)
	return err
}
func (r *Repository) GetProtocolDefinition(ctx context.Context, tenant, id string) (model.ProtocolDefinition, error) {
	var v model.ProtocolDefinition
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM protocol_definition WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProtocolDefinitions(ctx context.Context, tenant string) ([]model.ProtocolDefinition, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_definition WHERE ($1='' OR tenant_id=$1) ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProtocolDefinition{}
	for rows.Next() {
		var b []byte
		var v model.ProtocolDefinition
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) CreateProtocolRelease(ctx context.Context, v model.ProtocolRelease) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO protocol_release(tenant_id,protocol_id,version,status,parser_type,body) VALUES($1,$2,$3,$4,$5,$6)`, v.TenantID, v.ProtocolID, v.Version, v.Status, v.ParserType, b)
	return err
}
func (r *Repository) GetProtocolRelease(ctx context.Context, tenant, protocolID, version string) (model.ProtocolRelease, error) {
	var v model.ProtocolRelease
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM protocol_release WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3`, tenant, protocolID, version).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListProtocolReleases(ctx context.Context, tenant, protocolID string) ([]model.ProtocolRelease, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM protocol_release WHERE ($1='' OR tenant_id=$1) AND ($2='' OR protocol_id=$2) ORDER BY created_at DESC,protocol_id,version`, tenant, protocolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ProtocolRelease{}
	for rows.Next() {
		var b []byte
		var v model.ProtocolRelease
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) UpdateProtocolReleaseStatus(ctx context.Context, tenant, protocolID, version, status string, publishedAt int64) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var b []byte
	if err = tx.QueryRow(ctx, `SELECT body FROM protocol_release WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3 FOR UPDATE`, tenant, protocolID, version).Scan(&b); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var v model.ProtocolRelease
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	v.Status = status
	v.PublishedAt = publishedAt
	b, _ = json.Marshal(v)
	if _, err = tx.Exec(ctx, `UPDATE protocol_release SET status=$4,body=$5 WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3`, tenant, protocolID, version, status, b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r *Repository) CreatePointTableRelease(ctx context.Context, v model.PointTableRelease) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO point_table_release(tenant_id,protocol_id,version,source_sha256,body) VALUES($1,$2,$3,$4,$5)`, v.TenantID, v.ProtocolID, v.Version, v.SourceSHA256, b)
	return err
}
func (r *Repository) GetPointTableRelease(ctx context.Context, tenant, protocolID, version string) (model.PointTableRelease, error) {
	var v model.PointTableRelease
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM point_table_release WHERE tenant_id=$1 AND protocol_id=$2 AND version=$3`, tenant, protocolID, version).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveProductProtocolBinding(ctx context.Context, v model.ProductProtocolBinding) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, saveBindingSQL, v.TenantID, v.ProductID, v.ProtocolID, v.Version, b)
	return err
}
func (r *Repository) GetProductProtocolBinding(ctx context.Context, tenant, productID string) (model.ProductProtocolBinding, error) {
	var v model.ProductProtocolBinding
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM product_protocol_binding WHERE tenant_id=$1 AND product_id=$2`, tenant, productID).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) SaveDeviceAccessProfile(ctx context.Context, v model.DeviceAccessProfile, options ...model.AccessProfileSaveOptions) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(options) > 0 && options[0].GuardTemplate {
		return r.saveGuardedAccessProfile(ctx, v, b)
	}
	_, err = r.pool.Exec(ctx, `INSERT INTO device_access_profile(tenant_id,id,device_id,product_id,enabled,body) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(tenant_id,id) DO UPDATE SET device_id=excluded.device_id,product_id=excluded.product_id,enabled=excluded.enabled,body=excluded.body,updated_at=now()`, v.TenantID, v.ID, v.DeviceID, v.ProductID, v.Enabled, b)
	return err
}
func (r *Repository) GetDeviceAccessProfile(ctx context.Context, tenant, id string) (model.DeviceAccessProfile, error) {
	var v model.DeviceAccessProfile
	var b []byte
	err := r.pool.QueryRow(ctx, `SELECT body FROM device_access_profile WHERE tenant_id=$1 AND id=$2`, tenant, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}
func (r *Repository) ListDeviceAccessProfiles(ctx context.Context, tenant string) ([]model.DeviceAccessProfile, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM device_access_profile WHERE ($1='' OR tenant_id=$1) ORDER BY updated_at DESC,id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DeviceAccessProfile{}
	for rows.Next() {
		var b []byte
		var v model.DeviceAccessProfile
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Repository) ListListenerProducts(ctx context.Context) ([]model.Product, error) {
	rows, err := r.pool.Query(ctx, `SELECT body FROM iot_product WHERE status='ENABLED' AND body->'listener'->>'enabled'='true' ORDER BY tenant_id,id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[model.Product])
}

func (r *Repository) DirectProductReleases(ctx context.Context, tenant string, ids []string) (map[string]model.ProtocolRelease, error) {
	out := make(map[string]model.ProtocolRelease, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.pool.Query(ctx, `SELECT b.product_id, r.body-'config'-'samples'
 FROM product_protocol_binding b JOIN protocol_release r USING(tenant_id,protocol_id,version)
 WHERE b.tenant_id=$1 AND b.product_id=ANY($2)
 AND NOT EXISTS (SELECT 1 FROM onboarding_record o WHERE o.tenant_id=b.tenant_id AND o.id='template:'||b.product_id)`, tenant, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var data []byte
		var release model.ProtocolRelease
		if err = rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &release); err != nil {
			return nil, err
		}
		out[id] = release
	}
	return out, rows.Err()
}
