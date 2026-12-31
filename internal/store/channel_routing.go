package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

// ModelCatalogAccess keeps the platform channel separate from the account-
// specific model scopes of member plans. A single union of all allowed models
// and all reachable accounts would let one plan advertise another's models.
type ModelCatalogAccess struct {
	Channel      *BillingChannel
	Marketplace  bool
	TenantIDs    []string
	tenantScopes map[string][]string // nil scope for the caller's own accounts
	platform     channelAccounts
}

// Allows checks one logical account, before expanding a supplier combination.
// The caller must also verify current account eligibility and provider rules.
func (a *ModelCatalogAccess) Allows(id, model string) bool {
	if a == nil {
		return true
	}
	if scope, tenant := a.tenantScopes[id]; tenant {
		return scope == nil || config.ModelScopeAllows(scope, model)
	}
	return (a.platform == nil || a.platform[id]) && a.Channel.AllowsModel(model)
}

// Consult the active entitlement even if the next billed call hasn't yet
// rolled the subscription period. Catalog and counting never move money.
type memberModelScope struct {
	restrictedSubscription
	models []string
}

func memberModelScopesTx(ctx context.Context, tx *sql.Tx, user string, at time.Time) ([]memberModelScope, error) {
	rows, err := tx.QueryContext(ctx, `SELECT s.id, p.id, p.seller_user_id, s.third_party_acknowledged_at IS NOT NULL, e.model_ids
		FROM billing_subscriptions s JOIN billing_plans p ON p.id=s.source_plan_id
		JOIN billing_subscription_periods b ON b.id=s.current_period_id
		JOIN billing_subscription_entitlements e ON e.subscription_id=s.id
		WHERE s.user_id=$1 AND s.enabled AND s.charge_enabled AND p.seller_user_id IS NOT NULL
		AND s.models_initialized AND (s.expires_at IS NULL OR s.expires_at>$2)
		AND e.superseded_at IS NULL AND e.starts_at<=$2 AND (e.ends_at IS NULL OR e.ends_at>$2)
		AND e.allowance_usd>0 AND (b.ends_at<=$2 OR (b.closed_at IS NULL AND b.remaining_usd>0))
		ORDER BY s.priority, e.period_days DESC, CASE WHEN b.ends_at<=$2 THEN e.allowance_usd ELSE b.remaining_usd END DESC, s.id`, user, at)
	if err != nil {
		return nil, mapDBError("read active member subscription scopes", err)
	}
	defer rows.Close()
	var plans []memberModelScope
	for rows.Next() {
		var plan memberModelScope
		var raw []byte
		if err := rows.Scan(&plan.source.SubscriptionID, &plan.planID, &plan.sellerUserID, &plan.thirdParty, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &plan.models); err != nil {
			return nil, err
		}
		if len(plan.models) > 0 {
			plans = append(plans, plan)
		}
	}
	return plans, rows.Err()
}

// GET /v1/models and messages.count_tokens are quota-only endpoints. Resolve
// their channel in the same transaction as quota admission. Counting still
// needs a scoped dispatch even though there's no billing reservation.
func unbilledAccessTx(ctx context.Context, tx *sql.Tx, quota ReserveQuotaParams, provider, model string, catalog bool) (*ModelCatalogAccess, []UpstreamAllocationGroup, error) {
	channel, allowMember, err := requestBillingChannelTx(ctx, tx, quota.UserID, quota.APIKeyID, quota.Now)
	if err != nil {
		return nil, nil, err
	}
	if catalog {
		provider = "" // all provider namespaces
	}
	var own []string
	var plans []memberModelScope
	marketplace, err := marketplaceEnabledTx(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	if marketplace {
		own, err = selfUsePoolTx(ctx, tx, quota.UserID, provider)
		if err != nil {
			return nil, nil, err
		}
		if allowMember {
			plans, err = memberModelScopesTx(ctx, tx, quota.UserID, quota.Now)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	if catalog {
		access := &ModelCatalogAccess{Channel: channel, Marketplace: marketplace, platform: newChannelAccounts(channel), tenantScopes: make(map[string][]string)}
		for _, id := range own {
			access.tenantScopes[id] = nil
		}
		type planPool struct {
			id      string
			consent bool
		}
		cached := make(map[planPool][]string)
		for _, plan := range plans {
			key := planPool{plan.planID, plan.thirdParty}
			ids, ok := cached[key]
			if !ok {
				ids, err = resolvePlanPoolTx(ctx, tx, plan.planID, provider, plan.thirdParty, true)
				if err != nil {
					return nil, nil, err
				}
				cached[key] = ids
			}
			for _, id := range ids {
				access.tenantScopes[id] = append(access.tenantScopes[id], plan.models...)
			}
		}
		for id := range access.tenantScopes {
			access.TenantIDs = append(access.TenantIDs, id)
		}
		return access, nil, nil
	}
	var restricted []restrictedSubscription
	for _, plan := range plans {
		if config.ModelScopeAllows(plan.models, model) {
			restricted = append(restricted, plan.restrictedSubscription)
		}
	}
	params := BillingReservationParams{UserID: quota.UserID, Channel: channel, UpstreamProvider: provider, Model: model}
	layers, _, err := fundingLayersTx(ctx, tx, params, nil, restricted, own, channel.AllowsModel(model))
	if err != nil {
		return nil, nil, err
	}
	if len(layers) == 0 {
		return nil, nil, ErrModelNotAllowed
	}
	forward, err := forwardingFundingLayers(layers, fundingRuleVersion(layers))
	if err != nil {
		return nil, nil, err
	}
	groups := make([]UpstreamAllocationGroup, 0, len(forward))
	for _, layer := range forward {
		groups = append(groups, layer.allocationGroup())
	}
	return nil, groups, nil
}

// CatalogAccessForKey is the WS handshake preflight. Each frame is admitted
// separately and never trusts a previous frame's channel authorization.
func (s *Store) CatalogAccessForKey(ctx context.Context, userID, keyID string) (*ModelCatalogAccess, error) {
	var access *ModelCatalogAccess
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		var err error
		access, _, err = unbilledAccessTx(ctx, tx, ReserveQuotaParams{UserID: userID, APIKeyID: keyID, Now: s.now().UTC()}, "", "", true)
		return err
	})
	return access, err
}
