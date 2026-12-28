package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/wsw/codex-gateway/internal/config"
)

// All callers join the plan p to an account a of its owner, with scope sc.
// The built-in route is available in both scope modes, only on opted-in
// plans. A historical schema replay has no such accounts.
const planScopeAccountSQL = `(CASE WHEN a.credential_kind='plan_quota'
	THEN COALESCE((to_jsonb(p)->>'use_own_quota')::boolean,false)
	ELSE COALESCE(sc.mode,'all')='all' OR EXISTS (SELECT 1 FROM billing_plan_provider_accounts pa
		WHERE pa.plan_id=p.id AND pa.account_id=a.id) END)`

// The plan write holds the seller's billing lock. Provision the identity and
// the per-protocol account IDs once, in that same transaction. All plans of
// the seller use the same supplier ID for a protocol, including in loop checks.
func saveSellerQuotaSettingTx(ctx context.Context, tx *sql.Tx, seller string, plan *BillingPlan, oldVersion int64, enabled bool) error {
	var previous sql.NullBool
	if err := tx.QueryRowContext(ctx, `SELECT (to_jsonb(p)->>'use_own_quota')::boolean
		FROM billing_plans p WHERE id=$1`, plan.ID).Scan(&previous); err != nil {
		return mapDBError("read seller quota setting", err)
	}
	if !previous.Valid || previous.Bool == enabled {
		return nil
	}
	if enabled {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_key_history
			WHERE user_id=$1 AND key_prefix='plan-quota')`, seller).Scan(&exists); err != nil {
			return mapDBError("check seller quota identity", err)
		}
		if !exists {
			_, err := tx.ExecContext(ctx, `INSERT INTO api_key_history(id,user_id,key_prefix,created_at)
				VALUES (gen_random_uuid(),$1,'plan-quota',now())`, seller)
			if err != nil {
				return mapDBError("create seller quota identity", err)
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO upstream_accounts
				(id,provider,owner_user_id,credential_kind,display_name,alias,status,concurrent_limit)
				SELECT left(replace(gen_random_uuid()::text,'-',''),16),provider,$1,'plan_quota','seller-quota','商家自己的额度','available',$2
				FROM unnest(ARRAY['codex','anthropic','antigravity']) AS provider`, seller, MaxUpstreamConcurrentLimit)
			if err != nil {
				return mapDBError("create seller quota routes", err)
			}
		}
	}
	return mapDBError("save seller quota setting", tx.QueryRowContext(ctx, `UPDATE billing_plans SET
		use_own_quota=$2,version=GREATEST(version,$3::bigint+1) WHERE id=$1 RETURNING version`,
		plan.ID, enabled, oldVersion).Scan(&plan.Version))
}

// SellerQuotaKey resolves a trusted, process-local hop from the buying
// subscription. Recheck the same live authorization even if the plan's
// settings changed since admission. HTTP headers never select this identity.
func (s *Store) SellerQuotaKey(ctx context.Context, buyer, subscription, account string) (APIKey, error) {
	var key APIKey
	err := s.db.QueryRowContext(ctx, `SELECT h.id,h.key_prefix,h.user_id,u.status
		FROM billing_subscriptions sub JOIN billing_plans p ON p.id=sub.source_plan_id
		JOIN users u ON u.id=p.seller_user_id
		JOIN upstream_accounts a ON a.owner_user_id=u.id AND a.provider=$4 AND a.credential_kind='plan_quota'
		JOIN api_key_history h ON h.user_id=u.id AND h.key_prefix='plan-quota'
		WHERE sub.user_id=$1 AND sub.id=$2 AND a.id=$3 AND p.use_own_quota AND sub.enabled AND sub.charge_enabled
		  AND sub.third_party_acknowledged_at IS NOT NULL AND (sub.expires_at IS NULL OR sub.expires_at>now())
		  AND a.credential_removed_at IS NULL AND NOT a.admin_suspended AND `+marketplaceTenantSQL,
		buyer, subscription, account, s.upstreamProviderName()).Scan(&key.ID, &key.KeyPrefix, &key.UserID, &key.UserStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	return key, mapDBError("resolve seller quota identity", err)
}

// SellerQuotaIdentity identifies one internal seller hop. The history
// identity authorizes a channel lookup without borrowing any live API Key.
type SellerQuotaIdentity struct {
	UserID, KeyID string
}

// SellerQuotaCatalog keeps scopes separate by seller. A model must be
// available through the same seller whose plan and permissions allow it.
func (s *Store) SellerQuotaCatalog(ctx context.Context, buyer string, quotaIDs []string) (map[SellerQuotaIdentity][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT u.id,h.id,e.model_ids,access.model
        FROM billing_subscriptions sub JOIN billing_plans p ON p.id=sub.source_plan_id AND p.use_own_quota
        JOIN billing_subscription_periods b ON b.id=sub.current_period_id
        JOIN billing_subscription_entitlements e ON e.subscription_id=sub.id
        JOIN users u ON u.id=p.seller_user_id AND u.status='active'
        JOIN upstream_accounts a ON a.owner_user_id=u.id AND a.credential_kind='plan_quota'
            AND a.provider=$2 AND a.id=ANY($3::text[]) AND NOT a.admin_suspended AND a.credential_removed_at IS NULL
        JOIN user_model_access access ON access.user_id=u.id AND access.enabled
        JOIN model_access_defaults catalog ON catalog.model=access.model AND catalog.catalog_active
        JOIN api_key_history h ON h.user_id=u.id AND h.key_prefix='plan-quota'
        WHERE sub.user_id=$1 AND sub.enabled AND sub.charge_enabled AND sub.third_party_acknowledged_at IS NOT NULL
        AND (sub.expires_at IS NULL OR sub.expires_at>now())
        AND e.superseded_at IS NULL AND e.starts_at<=now() AND (e.ends_at IS NULL OR e.ends_at>now())
        AND e.allowance_usd>0 AND (b.ends_at<=now() OR (b.closed_at IS NULL AND b.remaining_usd>0))
        AND `+marketplaceTenantSQL, buyer, s.upstreamProviderName(), quotaIDs)
	if err != nil {
		return nil, mapDBError("list seller quota models", err)
	}
	defer rows.Close()
	models := make(map[SellerQuotaIdentity][]string)
	for rows.Next() {
		var seller SellerQuotaIdentity
		var scopeJSON []byte
		var model string
		if err := rows.Scan(&seller.UserID, &seller.KeyID, &scopeJSON, &model); err != nil {
			return nil, err
		}
		var scope []string
		if err := json.Unmarshal(scopeJSON, &scope); err != nil {
			return nil, err
		}
		if config.ModelScopeAllows(scope, model) {
			models[seller] = append(models[seller], model)
		}
	}
	return models, rows.Err()
}
