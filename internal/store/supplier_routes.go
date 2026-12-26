package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/wsw/codex-gateway/internal/feature"
)

// Management views are scoped to a single owner. Data-plane queries may
// additionally include accounts from a tenant layer of this request. Neither
// path copies credentials to a combination.
func (s *Store) ModelSuppliers(ctx context.Context) ([]ModelSupplier, error) {
	return s.routingAccounts(ctx, nil, "supplier")
}

func (s *Store) OAuthRules(ctx context.Context) ([]ModelSupplier, error) {
	return s.routingAccounts(ctx, nil, "oauth")
}

func (s *Store) RoutableModelSuppliers(ctx context.Context, memberIDs []string) ([]ModelSupplier, error) {
	return s.routingAccounts(ctx, memberIDs, "mixed")
}

func (s *Store) RoutableOAuthRules(ctx context.Context, memberIDs []string) ([]ModelSupplier, error) {
	return s.routingAccounts(ctx, memberIDs, "official")
}

func (s *Store) routingAccounts(ctx context.Context, ids []string, mode string) ([]ModelSupplier, error) {
	scope := accountScopeSQL("a", "$2")
	args := []any{s.upstreamProviderName(), s.upstreamOwnerArg()}
	switch mode {
	case "oauth":
		scope += " AND a.credential_kind='oauth'"
	case "supplier":
		scope += " AND m.account_id IS NOT NULL"
	case "mixed", "official":
		for _, id := range ids {
			if !upstreamAccountIDPattern.MatchString(id) {
				return nil, ErrInvalid
			}
		}
		args[1] = ids
		scope = `(a.owner_user_id IS NULL OR a.id=ANY($2::text[]) OR a.combination_id=ANY($2::text[])) AND
    ((a.credential_kind='oauth' AND a.oauth_rule<>'{}'::jsonb)`
		if mode == "mixed" {
			scope += " OR m.account_id IS NOT NULL OR a.credential_kind='plan_quota'"
		}
		scope += ")"
	default:
		return nil, ErrInvalid
	}
	// #nosec G202 -- scope contains only fixed SQL fragments. IDs are bound.
	rows, err := s.db.QueryContext(ctx, `SELECT a.id,a.provider,COALESCE(m.base_url,''),m.key_ciphertext,m.models,
   a.status='available' AND NOT a.admin_suspended,COALESCE(m.revision,a.routing_revision), a.credential_kind='plan_quota',
   COALESCE(m.feature_rule,a.oauth_rule),a.credential_kind='oauth',COALESCE(a.combination_id,''),
   COALESCE(c.alias,''),COALESCE(c.routing_revision,0),COALESCE(c.status='available' AND NOT c.admin_suspended,false),
   COALESCE(m.responses_ws_enabled,false)
   FROM upstream_accounts a LEFT JOIN model_suppliers m ON m.account_id=a.id
   LEFT JOIN upstream_accounts c ON c.id=a.combination_id
   WHERE a.provider=$1 AND a.credential_removed_at IS NULL AND
    (a.combination_id IS NULL OR (c.credential_kind='combination' AND c.credential_removed_at IS NULL
      AND c.owner_user_id IS NOT DISTINCT FROM a.owner_user_id))
    AND `+scope+` ORDER BY a.id`, args...)
	if err != nil {
		return nil, mapDBError("list routing accounts", err)
	}
	defer rows.Close()
	var result []ModelSupplier
	for rows.Next() {
		var v ModelSupplier
		var models, rule []byte
		if err := rows.Scan(&v.ID, &v.Provider, &v.BaseURL, &v.Ciphertext, &models, &v.Enabled, &v.Revision, &v.OwnQuota, &rule, &v.OAuth,
			&v.CombinationID, &v.CombinationName, &v.CombinationRevision, &v.CombinationEnabled, &v.ResponsesWSEnabled); err != nil {
			return nil, fmt.Errorf("scan routing account: %w", err)
		}
		if err := v.decodeConfig(models, rule); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func (s *Store) ReplaceOAuthRule(ctx context.Context, id string, revision int64, rule feature.Rule, actor EgressActor) error {
	if revision < 1 || actor.UserID == "" || rule.Validate(s.upstreamProviderName()) != nil {
		return ErrInvalid
	}
	if !rule.Configured() {
		rule = feature.Rule{}
	}
	raw, err := json.Marshal(rule)
	if err != nil {
		return err
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		var current int64
		// #nosec G202 -- only fixed owner-scope SQL is interpolated.
		err := tx.QueryRowContext(ctx, `SELECT routing_revision FROM upstream_accounts a WHERE id=$1 AND provider=$2 AND
   credential_kind='oauth' AND credential_removed_at IS NULL AND `+accountScopeSQL("a", "$3")+` FOR UPDATE`, id, s.upstreamProviderName(), s.upstreamOwnerArg()).Scan(&current)
		if err != nil {
			return mapDBError("lock OAuth routing rule", err)
		}
		if current != revision {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE upstream_accounts SET oauth_rule=$1::jsonb,routing_revision=routing_revision+1 WHERE id=$2`, string(raw), id); err != nil {
			return mapDBError("save OAuth routing rule", err)
		}
		return auditSupplierRule(ctx, tx, actor, s.upstreamProviderName(), id, revision+1, rule)
	})
}

// A revision identifies one membership and rule snapshot. Recheck it before
// dispatch. In-flight requests retain their original funding identity.
// The same snapshot detects whether an OAuth route can constrain this
// request. Without one, CPA-only forwarding needs no discovery or rule scan.
func routingSnapshot(ctx context.Context, tx *sql.Tx, provider, user string, billing *BillingReservation) (map[string]int64, bool, error) {
	var ids []string
	allPlatform := billing == nil
	if billing != nil {
		for _, layer := range billing.AllocationGroups {
			allPlatform = allPlatform || layer.AllAccounts
			ids = append(ids, layer.AccountIDs...)
		}
	}
	// Funding snapshots already narrow non-personal layers to their
	// authorized IDs. For a personal layer also honor the user's grants.
	// #nosec G202 -- userUpstreamAccessPredicate uses only fixed identifiers.
	rows, err := tx.QueryContext(ctx, `SELECT a.id, a.routing_revision, a.credential_kind='oauth'
		FROM upstream_accounts a WHERE a.provider=$1 AND a.credential_removed_at IS NULL
		  AND (a.credential_kind='combination' OR (a.credential_kind='oauth' AND a.oauth_rule<>'{}'::jsonb))
		  AND (a.id=ANY($2::text[]) OR ($3 AND a.owner_user_id IS NULL
		   AND (a.access_mode='shared' OR EXISTS (SELECT 1 FROM upstream_account_users au
		       WHERE au.upstream_account_id=a.id AND au.user_id=$4::uuid))
		   AND `+userUpstreamAccessPredicate("$4", "$1", "a.id")+`))`, provider, ids, allPlatform, user)
	if err != nil {
		return nil, false, mapDBError("snapshot upstream routes", err)
	}
	defer rows.Close()
	result := make(map[string]int64)
	var oauth bool
	for rows.Next() {
		var id string
		var rev int64
		var official bool
		if err := rows.Scan(&id, &rev, &official); err != nil {
			return nil, false, err
		}
		if official {
			oauth = true
		} else {
			result[id] = rev
		}
	}
	return result, oauth, rows.Err()
}
