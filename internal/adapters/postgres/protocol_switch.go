package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"iot-platform/internal/model"
)

const (
	saveProductSQL         = `INSERT INTO iot_product(tenant_id,id,status,protocol_package_id,body) VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,id) DO UPDATE SET status=excluded.status,protocol_package_id=excluded.protocol_package_id,body=excluded.body,updated_at=now()`
	saveProtocolPackageSQL = `INSERT INTO protocol_package(tenant_id,id,status,parser_type,body) VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,id) DO UPDATE SET status=excluded.status,parser_type=excluded.parser_type,body=excluded.body,updated_at=now()`
	saveBindingSQL         = `INSERT INTO product_protocol_binding(tenant_id,product_id,protocol_id,version,body) VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,product_id) DO UPDATE SET protocol_id=excluded.protocol_id,version=excluded.version,body=excluded.body,updated_at=now()`
)

func (r *Repository) SwitchProductProtocol(ctx context.Context, v model.ProtocolSwitch) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if v.Create || v.Product.Listener != nil || v.Preparation != nil {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(728194601)`); err != nil {
			return err
		}
		if v.Create || v.Preparation != nil && v.Preparation.CreateProduct {
			body, e := json.Marshal(v.Product)
			if e != nil {
				return e
			}
			result, e := tx.Exec(ctx, `INSERT INTO iot_product(tenant_id,id,status,protocol_package_id,body) VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,id) DO NOTHING`, v.Product.TenantID, v.Product.ID, v.Product.Status, v.Product.ProtocolPackageID, body)
			if e != nil {
				return e
			}
			if result.RowsAffected() != 1 {
				return model.ErrOnboardingChanged
			}
		}
	}
	// Lock the template so concurrent switches compare against the same binding.
	var exists []byte
	if err = tx.QueryRow(ctx, `SELECT body FROM iot_product WHERE tenant_id=$1 AND id=$2 FOR UPDATE`, v.Product.TenantID, v.Product.ID).Scan(&exists); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if v.ExpectedProduct != nil {
		var old model.Product
		if err = json.Unmarshal(exists, &old); err != nil {
			return err
		}
		if !model.SameTemplateSnapshot(old, *v.ExpectedProduct, nil, nil) {
			return model.ErrBindingChanged
		}
	}
	if next, ok := v.Product.ListenerProfile(); ok {
		var used bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM iot_product WHERE (tenant_id,id)<>($1,$2) AND status='ENABLED' AND body->'listener'->>'enabled'='true' AND LOWER(COALESCE(NULLIF(BTRIM(body->'listener'->>'network'),''), CASE WHEN UPPER(COALESCE(body->>'transport',''))='UDP' THEN 'udp' ELSE 'tcp' END))=$3 AND body->'listener'->>'port'=$4 UNION ALL SELECT 1 FROM device_access_profile WHERE enabled AND body->>'mode'='listener' AND COALESCE(body->>'connectionMode','')!='dial' AND LOWER(COALESCE(body->>'network',''))=$3 AND body->>'port'=$4)`, next.TenantID, next.ProductID, next.Network, strconv.Itoa(next.Port)).Scan(&used); err != nil {
			return err
		}
		if used {
			return model.Conflict("监听端口已占用")
		}
	}
	if v.RequireUnused {
		var used bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_registry WHERE tenant_id=$1 AND product_id=$2)`, v.Product.TenantID, v.Product.ID).Scan(&used); err != nil {
			return err
		}
		if used {
			return model.ErrOnboardingChanged
		}
	}
	var protocol, version string
	err = tx.QueryRow(ctx, `SELECT protocol_id,version FROM product_protocol_binding WHERE tenant_id=$1 AND product_id=$2`, v.Product.TenantID, v.Product.ID).Scan(&protocol, &version)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if found != (v.Expected != nil) || found && (protocol != v.Expected.ProtocolID || version != v.Expected.Version) {
		return model.ErrBindingChanged
	}
	if v.Preparation != nil {
		if err = applyTemplateConfiguration(ctx, tx, v); err != nil {
			return err
		}
	}
	body := func(value any) []byte { data, _ := json.Marshal(value); return data }
	if _, err = tx.Exec(ctx, saveProtocolPackageSQL, v.Package.TenantID, v.Package.ID, v.Package.Status, v.Package.ParserType, body(v.Package)); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, saveProductSQL, v.Product.TenantID, v.Product.ID, v.Product.Status, v.Product.ProtocolPackageID, body(v.Product)); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, saveBindingSQL, v.Binding.TenantID, v.Binding.ProductID, v.Binding.ProtocolID, v.Binding.Version, body(v.Binding)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
