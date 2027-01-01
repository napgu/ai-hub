package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/wsw/codex-gateway/internal/feature"
)

const modelSupplierDefaultConcurrentLimit = 10000

type ModelSupplier struct {
	Alias               string       `json:"-"` // Initial dashboard name, never part of routing.
	CombinationID       string       `json:"-"`
	CombinationName     string       `json:"-"`
	CombinationRevision int64        `json:"-"`
	CombinationEnabled  bool         `json:"-"`
	OAuth               bool         `json:"-"`
	OwnQuota            bool         `json:"-"`
	ID                  string       `json:"id"`
	Provider            string       `json:"-"`
	BaseURL             string       `json:"-"`
	Ciphertext          []byte       `json:"-"`
	Models              []string     `json:"models"`
	GeminiModels        GeminiModels `json:"gemini_models,omitempty"`
	Enabled             bool         `json:"enabled"`
	ResponsesWSEnabled  bool         `json:"responses_ws_enabled"`
	Revision            int64        `json:"-"`
	Rule                feature.Rule `json:"-"`
}

// Keep management and live routing on the same validation path. A malformed
// saved rule must never silently degrade into unrestricted dispatch.
func (v *ModelSupplier) decodeConfig(models, rule, gemini []byte) error {
	if v.OwnQuota {
		return nil
	}
	if !v.OAuth && json.Unmarshal(models, &v.Models) != nil {
		return fmt.Errorf("invalid stored supplier catalog")
	}
	if !v.OAuth && string(gemini) != "{}" && (json.Unmarshal(gemini, &v.GeminiModels) != nil || !v.GeminiModels.ValidFor(v.Provider, v.Models)) {
		return fmt.Errorf("invalid stored Gemini supplier models")
	}
	if json.Unmarshal(rule, &v.Rule) != nil || v.Rule.Validate(v.Provider) != nil {
		return fmt.Errorf("invalid stored supplier feature rule")
	}
	return nil
}

// CreateModelSupplier adds an API key supplier owned by the store's scope: a
// tenant's supplier counts towards its account limit.
func (s *Store) CreateModelSupplier(ctx context.Context, value ModelSupplier, nodeID string, actor EgressActor) error {
	if value.Rule.Validate(s.upstreamProviderName()) != nil {
		return ErrInvalid
	}
	alias, err := NormalizeUpstreamAccountAlias(value.Alias)
	if err != nil {
		return err
	}
	rule, err := json.Marshal(value.Rule)
	if err != nil {
		return err
	}
	gemini, err := value.GeminiModels.encode(s.upstreamProviderName(), value.Models)
	if err != nil {
		return err
	}
	models, err := json.Marshal(value.Models)
	if err != nil {
		return err
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		var bindingRevision int64
		if nodeID != "" {
			var err error
			bindingRevision, err = nextEgressVersion(ctx, tx)
			if err != nil {
				return err
			}
		}
		if s.upstreamOwner != "" {
			if err := checkTenantAccountLimitTx(ctx, tx, s.upstreamOwner); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO upstream_accounts(id, provider, display_name, masked_email, plan, status, created_at, updated_at, last_synced_at, credential_kind, owner_user_id, concurrent_limit, alias)
			VALUES($1,$2,$3,'','unknown','available',now(),now(),now(),'supplier',$4::uuid,$5,$6)`, value.ID, s.upstreamProviderName(), "supplier-"+value.ID, s.upstreamOwnerArg(), modelSupplierDefaultConcurrentLimit, alias); err != nil {
			return mapDBError("create model supplier account", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_suppliers(account_id, base_url, key_ciphertext, models, feature_rule, gemini_models)
			VALUES($1,$2,$3,$4::jsonb,$5::jsonb,$6::jsonb)`, value.ID, value.BaseURL, value.Ciphertext, string(models), string(rule), gemini); err != nil {
			return mapDBError("store model supplier", err)
		}
		if value.Rule.Configured() {
			if err := auditSupplierRule(ctx, tx, actor, s.upstreamProviderName(), value.ID, 1, value.Rule); err != nil {
				return err
			}
		}
		if nodeID != "" {
			if err := setEgressBinding(ctx, tx, s.upstreamProviderName(), value.ID, nodeID, bindingRevision); err != nil {
				return err
			}
			return egressAudit(ctx, tx, actor, "upstream_account.egress_changed", value.ID, map[string]any{"provider": s.upstreamProviderName(), "node_id": nodeID, "revision": bindingRevision})
		}
		return nil
	})
}

// Serialize edits with the combination and credential owners. A detached
// editor must provide the revision it displayed before either row can change.
func (s *Store) lockSupplierRevision(ctx context.Context, tx *sql.Tx, id string, revision int64) (string, error) {
	parent, err := s.lockSupplierParent(ctx, tx, id)
	if err != nil {
		return "", err
	}
	var current int64
	// #nosec G202 -- accountScopeSQL is fixed SQL. All request values are bound.
	err = tx.QueryRowContext(ctx, `SELECT m.revision FROM model_suppliers m
		JOIN upstream_accounts a ON a.id=m.account_id
		WHERE a.id=$1 AND a.provider=$2 AND a.credential_kind='supplier'
		  AND a.credential_removed_at IS NULL AND `+accountScopeSQL("a", "$3")+`
		FOR UPDATE OF m,a`, id, s.upstreamProviderName(), s.upstreamOwnerArg()).Scan(&current)
	if err != nil {
		return "", mapDBError("lock supplier revision", err)
	}
	if current != revision {
		return "", ErrConflict
	}
	return parent, nil
}

// UpdateSupplierWebSocket changes the transport capability independently of
// the feature rule. A combination still has to match a unique member.
func (s *Store) UpdateSupplierWebSocket(ctx context.Context, id string, revision int64, enabled bool, actor EgressActor) error {
	if revision <= 0 || actor.UserID == "" || s.upstreamProviderName() != UpstreamProviderCodex {
		return ErrInvalid
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if _, err := s.lockSupplierRevision(ctx, tx, id, revision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE model_suppliers SET responses_ws_enabled=$1, revision=revision+1 WHERE account_id=$2`, enabled, id); err != nil {
			return mapDBError("update supplier WebSocket capability", err)
		}
		return auditSupplierChange(ctx, tx, actor, id, "upstream_account.supplier_websocket_updated", map[string]any{
			"provider": UpstreamProviderCodex, "revision": revision + 1, "responses_ws_enabled": enabled,
		})
	})
}

func (s *Store) ReplaceModelSupplierRule(ctx context.Context, id string, revision int64, rule feature.Rule, actor EgressActor) error {
	if revision <= 0 || actor.UserID == "" || rule.Validate(s.upstreamProviderName()) != nil {
		return ErrInvalid
	}
	raw, err := json.Marshal(rule)
	if err != nil {
		return err
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		parent, err := s.lockSupplierRevision(ctx, tx, id, revision)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE model_suppliers SET feature_rule=$1::jsonb, revision=revision+1 WHERE account_id=$2`, string(raw), id); err != nil {
			return mapDBError("update supplier feature rule", err)
		}
		if err := validateSavedMembers(ctx, tx, s.upstreamProviderName(), parent); err != nil {
			return err
		}
		return auditSupplierRule(ctx, tx, actor, s.upstreamProviderName(), id, revision+1, rule)
	})
}

// The audit record intentionally omits custom tool names and the credential.
func auditSupplierRule(ctx context.Context, tx *sql.Tx, actor EgressActor, provider, id string, revision int64, rule feature.Rule) error {
	routes := rule.Rules()
	var only, exclude, onlyModels, excludeModels int
	for _, route := range routes {
		only += len(route.Only)
		exclude += len(route.Exclude)
		onlyModels += len(route.OnlyModels)
		excludeModels += len(route.ExcludeModels)
	}
	return auditSupplierChange(ctx, tx, actor, id, "upstream_account.supplier_rule_updated", map[string]any{
		"provider": provider, "revision": revision, "match": rule.Match, "policy": rule.Policy,
		"route_count": len(routes), "only_count": only, "exclude_count": exclude,
		"only_model_count": onlyModels, "exclude_model_count": excludeModels,
	})
}

func auditSupplierChange(ctx context.Context, tx *sql.Tx, actor EgressActor, id, event string, fields map[string]any) error {
	metadata, err := marshalSafeMetadata(fields)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_events
		(occurred_at, actor_user_id, actor_session_id, event_type, severity, success, source_ip, subject_type, subject_id, request_id, metadata)
		VALUES(now(),$1::uuid,$2::uuid,$3,'info',true,$4::inet,'upstream_account',$5,$6,$7::jsonb)`,
		valueOrNil(actor.UserID), valueOrNil(actor.SessionID), event, valueOrNil(actor.SourceIP), id, valueOrNil(actor.RequestID), metadata)
	return mapDBError("audit supplier change", err)
}

func (s *Store) ReplaceModelSupplierKey(ctx context.Context, value ModelSupplier) error {
	return s.updateSupplierCatalog(ctx, value, true)
}

func (s *Store) ReplaceModelSupplierModels(ctx context.Context, value ModelSupplier) error {
	return s.updateSupplierCatalog(ctx, value, false)
}

// A key/catalog refresh shares the same optimistic revision as rule edits.
func (s *Store) updateSupplierCatalog(ctx context.Context, value ModelSupplier, replaceKey bool) error {
	if value.Revision < 1 || len(value.Models) == 0 {
		return ErrInvalid
	}
	gemini, err := value.GeminiModels.encode(s.upstreamProviderName(), value.Models)
	if err != nil {
		return err
	}
	models, err := json.Marshal(value.Models)
	if err != nil {
		return err
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		parent, err := s.lockSupplierParent(ctx, tx, value.ID)
		if err != nil {
			return err
		}
		// An older dashboard only submits the union of model IDs. Overwriting
		// a per-format catalog with that union would grant new capabilities
		// and lose aliases. Require a format-aware edit once mappings exist.
		// #nosec G202 -- scoped to the account owner at write time.
		result, err := tx.ExecContext(ctx, `UPDATE model_suppliers m SET models=$1::jsonb, gemini_models=$8::jsonb, revision=revision+1,
    key_ciphertext=CASE WHEN $6 THEN $7 ELSE m.key_ciphertext END FROM upstream_accounts a
    WHERE m.account_id=a.id AND a.id=$2 AND a.provider=$3 AND m.revision=$4
      AND (m.gemini_models='{}'::jsonb OR $8::jsonb<>'{}'::jsonb) AND `+accountScopeSQL("a", "$5"),
			string(models), value.ID, s.upstreamProviderName(), value.Revision, s.upstreamOwnerArg(), replaceKey, value.Ciphertext, gemini)
		if err := supplierWriteResult(result, err); err != nil {
			if (!replaceKey || s.upstreamProviderName() == UpstreamProviderAntigravity) && errors.Is(err, ErrNotFound) {
				return ErrConflict
			}
			return err
		}
		return validateSavedMembers(ctx, tx, s.upstreamProviderName(), parent)
	})
}

func (s *Store) SetModelSupplierEnabled(ctx context.Context, id string, enabled bool) error {
	status := UpstreamAccountStatusUnavailable
	if enabled {
		status = UpstreamAccountStatusAvailable
	}
	// #nosec G202 -- accountScopeSQL is fixed SQL over a placeholder name; the owner and every other value are bound parameters.
	result, err := s.db.ExecContext(ctx, `UPDATE upstream_accounts SET status=$1, updated_at=now()
		WHERE id=$2 AND provider=$3 AND combination_id IS NULL AND credential_removed_at IS NULL AND `+accountScopeSQL("", "$4")+` AND (credential_kind='combination' OR EXISTS(SELECT 1 FROM model_suppliers WHERE account_id=$2))`, status, id, s.upstreamProviderName(), s.upstreamOwnerArg())
	return supplierWriteResult(result, err)
}

// DeleteModelSupplier removes a disabled supplier and releases its account
// row, which stays for usage history.
func (s *Store) DeleteModelSupplier(ctx context.Context, id string) error {
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if _, err := nextEgressVersion(ctx, tx); err != nil {
			return err
		}
		// #nosec G202 -- accountScopeSQL is fixed SQL over a placeholder name; the owner and every other value are bound parameters.
		result, err := tx.ExecContext(ctx, `DELETE FROM model_suppliers m USING upstream_accounts a
			WHERE m.account_id=a.id AND a.id=$1 AND a.provider=$2 AND `+accountScopeSQL("a", "$3")+` AND a.combination_id IS NULL AND a.status='unavailable'`, id, s.upstreamProviderName(), s.upstreamOwnerArg())
		if err := supplierWriteResult(result, err); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM upstream_account_egress WHERE account_id=$1`, id); err != nil {
			return mapDBError("release supplier egress", err)
		}
		_, err = tx.ExecContext(ctx, `UPDATE upstream_accounts SET credential_removed_at=now() WHERE id=$1`, id)
		return mapDBError("release supplier account", err)
	})
}

func supplierWriteResult(result sql.Result, err error) error {
	if err != nil {
		return mapDBError("write model supplier", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrNotFound
	}
	return nil
}
