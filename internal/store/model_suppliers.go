package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/wsw/codex-gateway/internal/feature"
)

const modelSupplierDefaultConcurrentLimit = 10000

type ModelSupplier struct {
	OwnQuota   bool         `json:"-"`
	ID         string       `json:"id"`
	Provider   string       `json:"-"`
	BaseURL    string       `json:"-"`
	Ciphertext []byte       `json:"-"`
	Models     []string     `json:"models"`
	Enabled    bool         `json:"enabled"`
	Revision   int64        `json:"-"`
	Rule       feature.Rule `json:"-"`
}

// Keep management and live routing on the same validation path. A malformed
// saved rule must never silently degrade into unrestricted dispatch.
func (v *ModelSupplier) decodeConfig(models, rule []byte) error {
	if v.OwnQuota {
		return nil
	}
	if json.Unmarshal(models, &v.Models) != nil {
		return fmt.Errorf("invalid stored supplier catalog")
	}
	if json.Unmarshal(rule, &v.Rule) != nil || v.Rule.Validate(v.Provider) != nil {
		return fmt.Errorf("invalid stored supplier feature rule")
	}
	return nil
}

func (s *Store) ModelSuppliers(ctx context.Context) ([]ModelSupplier, error) {
	// #nosec G202 -- accountScopeSQL is fixed SQL over a placeholder name; the owner and every other value are bound parameters.
	rows, err := s.db.QueryContext(ctx, `SELECT a.id, a.provider, m.base_url, m.key_ciphertext, m.models, a.status='available', m.revision, m.feature_rule
		FROM model_suppliers m JOIN upstream_accounts a ON a.id=m.account_id WHERE a.provider=$1 AND `+accountScopeSQL("a", "$2")+` ORDER BY a.id`, s.upstreamProviderName(), s.upstreamOwnerArg())
	if err != nil {
		return nil, mapDBError("list model suppliers", err)
	}
	defer rows.Close()
	var values []ModelSupplier
	for rows.Next() {
		var value ModelSupplier
		var models, rule []byte
		if err := rows.Scan(&value.ID, &value.Provider, &value.BaseURL, &value.Ciphertext, &models, &value.Enabled, &value.Revision, &rule); err != nil {
			return nil, mapDBError("read model supplier", err)
		}
		if err := value.decodeConfig(models, rule); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// CreateModelSupplier adds an API key supplier owned by the store's scope: a
// tenant's supplier counts towards its account limit.
func (s *Store) CreateModelSupplier(ctx context.Context, value ModelSupplier, nodeID string, actor EgressActor) error {
	if value.Rule.Validate(s.upstreamProviderName()) != nil {
		return ErrInvalid
	}
	rule, err := json.Marshal(value.Rule)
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
		if _, err := tx.ExecContext(ctx, `INSERT INTO upstream_accounts(id, provider, display_name, masked_email, plan, status, created_at, updated_at, last_synced_at, credential_kind, owner_user_id, concurrent_limit)
			VALUES($1,$2,$3,'','unknown','available',now(),now(),now(),'supplier',$4::uuid,$5)`, value.ID, s.upstreamProviderName(), "supplier-"+value.ID, s.upstreamOwnerArg(), modelSupplierDefaultConcurrentLimit); err != nil {
			return mapDBError("create model supplier account", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_suppliers(account_id, base_url, key_ciphertext, models, feature_rule)
			VALUES($1,$2,$3,$4::jsonb,$5::jsonb)`, value.ID, value.BaseURL, value.Ciphertext, string(models), string(rule)); err != nil {
			return mapDBError("store model supplier", err)
		}
		if len(value.Rule.Only)+len(value.Rule.Exclude) != 0 {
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

// ReplaceModelSupplierRule locks both rows so an ownership transfer cannot
// race a detached editor. The caller must provide the revision it displayed.
func (s *Store) ReplaceModelSupplierRule(ctx context.Context, id string, revision int64, rule feature.Rule, actor EgressActor) error {
	if revision <= 0 || actor.UserID == "" || rule.Validate(s.upstreamProviderName()) != nil {
		return ErrInvalid
	}
	raw, err := json.Marshal(rule)
	if err != nil {
		return err
	}
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		var current int64
		// #nosec G202 -- accountScopeSQL is fixed SQL. All request values are bound.
		err := tx.QueryRowContext(ctx, `SELECT m.revision FROM model_suppliers m
			JOIN upstream_accounts a ON a.id=m.account_id
			WHERE a.id=$1 AND a.provider=$2 AND a.credential_kind='supplier'
			  AND a.credential_removed_at IS NULL AND `+accountScopeSQL("a", "$3")+`
			FOR UPDATE OF m,a`, id, s.upstreamProviderName(), s.upstreamOwnerArg()).Scan(&current)
		if err != nil {
			return mapDBError("lock supplier feature rule", err)
		}
		if current != revision {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE model_suppliers SET feature_rule=$1::jsonb, revision=revision+1 WHERE account_id=$2`, string(raw), id); err != nil {
			return mapDBError("update supplier feature rule", err)
		}
		return auditSupplierRule(ctx, tx, actor, s.upstreamProviderName(), id, revision+1, rule)
	})
}

// The audit record intentionally omits custom tool names and the credential.
func auditSupplierRule(ctx context.Context, tx *sql.Tx, actor EgressActor, provider, id string, revision int64, rule feature.Rule) error {
	metadata, err := marshalSafeMetadata(map[string]any{
		"provider": provider, "revision": revision, "match": rule.Match, "policy": rule.Policy,
		"only_count": len(rule.Only), "exclude_count": len(rule.Exclude),
	})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_events
		(occurred_at, actor_user_id, actor_session_id, event_type, severity, success, source_ip, subject_type, subject_id, request_id, metadata)
		VALUES(now(),$1::uuid,$2::uuid,'upstream_account.supplier_rule_updated','info',true,$3::inet,'upstream_account',$4,$5,$6::jsonb)`,
		valueOrNil(actor.UserID), valueOrNil(actor.SessionID), valueOrNil(actor.SourceIP), id, valueOrNil(actor.RequestID), metadata)
	return mapDBError("audit supplier feature rule", err)
}

func (s *Store) ReplaceModelSupplierKey(ctx context.Context, value ModelSupplier) error {
	models, err := json.Marshal(value.Models)
	if err != nil {
		return err
	}
	// #nosec G202 -- accountScopeSQL is fixed SQL over a placeholder name; the owner and every other value are bound parameters.
	result, err := s.db.ExecContext(ctx, `UPDATE model_suppliers m SET key_ciphertext=$1, models=$2::jsonb, revision=revision+1
		FROM upstream_accounts a WHERE m.account_id=a.id AND a.id=$3 AND a.provider=$4 AND `+accountScopeSQL("a", "$6")+` AND m.revision=$5`, value.Ciphertext, string(models), value.ID, s.upstreamProviderName(), value.Revision, s.upstreamOwnerArg())
	return supplierWriteResult(result, err)
}

// ReplaceModelSupplierModels updates a discovered catalog only if neither the
// saved key nor the model list changed while discovery was in flight.
func (s *Store) ReplaceModelSupplierModels(ctx context.Context, value ModelSupplier) error {
	if value.Revision < 1 || len(value.Models) == 0 {
		return fmt.Errorf("%w: supplier model refresh requires a revision and non-empty catalog", ErrInvalid)
	}
	models, err := json.Marshal(value.Models)
	if err != nil {
		return err
	}
	// #nosec G202 -- accountScopeSQL is fixed SQL over a placeholder name; values are bound parameters.
	result, err := s.db.ExecContext(ctx, `UPDATE model_suppliers m SET models=$1::jsonb, revision=revision+1
		FROM upstream_accounts a WHERE m.account_id=a.id AND a.id=$2 AND a.provider=$3 AND `+accountScopeSQL("a", "$5")+` AND m.revision=$4`,
		string(models), value.ID, s.upstreamProviderName(), value.Revision, s.upstreamOwnerArg())
	if err != nil {
		return mapDBError("refresh model supplier catalog", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) SetModelSupplierEnabled(ctx context.Context, id string, enabled bool) error {
	status := UpstreamAccountStatusUnavailable
	if enabled {
		status = UpstreamAccountStatusAvailable
	}
	// #nosec G202 -- accountScopeSQL is fixed SQL over a placeholder name; the owner and every other value are bound parameters.
	result, err := s.db.ExecContext(ctx, `UPDATE upstream_accounts SET status=$1, updated_at=now()
		WHERE id=$2 AND provider=$3 AND credential_kind='supplier' AND `+accountScopeSQL("", "$4")+` AND EXISTS(SELECT 1 FROM model_suppliers WHERE account_id=$2)`, status, id, s.upstreamProviderName(), s.upstreamOwnerArg())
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
			WHERE m.account_id=a.id AND a.id=$1 AND a.provider=$2 AND `+accountScopeSQL("a", "$3")+` AND a.status='unavailable'`, id, s.upstreamProviderName(), s.upstreamOwnerArg())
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
