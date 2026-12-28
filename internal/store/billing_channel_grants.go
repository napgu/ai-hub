package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
)

// Acquire share locks before editing any grants. An account being added to
// a combination can no longer be authorized directly after that commit.
func checkChannelAccountsTx(ctx context.Context, tx *sql.Tx, ids []string) error {
	rows, err := tx.QueryContext(ctx, `SELECT provider FROM upstream_accounts
		WHERE id=ANY($1::text[]) AND owner_user_id IS NULL AND combination_id IS NULL
		AND credential_removed_at IS NULL AND credential_kind<>'plan_quota'
		ORDER BY id FOR SHARE`, ids)
	if err != nil {
		return mapDBError("lock billing channel accounts", err)
	}
	defer rows.Close()
	counts := map[string]int{}
	total := 0
	for rows.Next() {
		var provider string
		if err := rows.Scan(&provider); err != nil {
			return mapDBError("scan billing channel account", err)
		}
		total++
		counts[provider]++
		if counts[provider] > MaxUpstreamAllocationCandidates {
			return fmt.Errorf("%w: too many channel accounts for provider", ErrInvalid)
		}
	}
	if err := rows.Err(); err != nil {
		return mapDBError("read billing channel accounts", err)
	}
	if total != len(ids) {
		return fmt.Errorf("%w: unavailable channel account", ErrInvalid)
	}
	return nil
}

func saveChannelGrantsTx(ctx context.Context, tx *sql.Tx, p BillingChannelWriteParams, create bool) error {
	if p.ProviderMode != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM billing_channel_accounts WHERE channel_id=$1`, p.ChannelID); err != nil {
			return mapDBError("remove previous channel accounts", err)
		}
		if len(p.AccountIDs) > 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO billing_channel_accounts(channel_id,account_id)
				SELECT $1::uuid,unnest($2::text[])`, p.ChannelID, p.AccountIDs); err != nil {
				return mapDBError("save billing channel accounts", err)
			}
		}
	}
	// Omission on create selects every current model. On update it leaves
	// the selection unchanged. An explicit empty array revokes every grant.
	if !create && p.ModelIDs == nil {
		return nil
	}
	if !create {
		if _, err := tx.ExecContext(ctx, `DELETE FROM billing_channel_models cm USING model_access_defaults d
			WHERE cm.channel_id=$1 AND cm.model=d.model AND d.catalog_active`, p.ChannelID); err != nil {
			return mapDBError("remove previous channel models", err)
		}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO billing_channel_models(channel_id,model)
		SELECT $1::uuid,d.model FROM model_access_defaults d
		WHERE d.catalog_active AND ($2::boolean OR d.model=ANY($3::text[]))`, p.ChannelID, p.ModelIDs == nil, p.ModelIDs)
	if err != nil {
		return mapDBError("save billing channel models", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return mapDBError("count billing channel models", err)
	}
	if p.ModelIDs != nil && count != int64(len(p.ModelIDs)) {
		return fmt.Errorf("%w: unknown channel model", ErrInvalid)
	}
	return nil
}

func (s *Store) BillingChannelModels(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT model FROM model_access_defaults WHERE catalog_active ORDER BY model`)
	if err != nil {
		return nil, mapDBError("list billing channel models", err)
	}
	defer rows.Close()
	models := []string{}
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return nil, mapDBError("scan billing channel model", err)
		}
		models = append(models, model)
	}
	return models, mapDBError("read billing channel models", rows.Err())
}

type ModelChannelWriteParams struct {
	BillingWriteParams
	Model      string
	ChannelIDs []string
	Revisions  map[string]int64
}

// SetModelChannels replaces a single model's grants atomically. Checking the
// entire set of revisions also detects a concurrently added or removed channel.
func (s *Store) SetModelChannels(ctx context.Context, p ModelChannelWriteParams) error {
	if err := validateBillingWrite(p.BillingWriteParams); err != nil {
		return err
	}
	if !validModelAccessModel(p.Model) || len(p.Revisions) == 0 || p.ChannelIDs == nil {
		return ErrInvalid
	}
	p.ChannelIDs = slices.Clone(p.ChannelIDs)
	slices.Sort(p.ChannelIDs)
	for i, id := range p.ChannelIDs {
		if !validUUIDText(id) || p.Revisions[id] < 1 || i > 0 && id == p.ChannelIDs[i-1] {
			return ErrInvalid
		}
	}
	p.At = normalizedBillingTime(p.At, s.now)
	body, err := json.Marshal(map[string]any{"model": p.Model, "channel_ids": p.ChannelIDs, "revisions": p.Revisions})
	if err != nil {
		return err
	}
	fingerprint := billingOperationFingerprint("channel_write", "model", p.ActorUserID, p.Reason, string(body))
	return s.withTx(ctx, nil, func(tx *sql.Tx) error {
		created, _, err := claimBillingOperationTx(ctx, tx, p.BillingWriteParams, "channel_write", "", fingerprint)
		if err != nil || !created {
			return err
		}
		if err := lockBillingChannelsTx(ctx, tx); err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM model_access_defaults WHERE model=$1 AND catalog_active)`, p.Model).Scan(&active); err != nil {
			return mapDBError("check channel model", err)
		}
		if !active {
			return ErrInvalid
		}
		var revisions []byte
		if err := tx.QueryRowContext(ctx, `SELECT jsonb_object_agg(id,revision) FROM billing_channels`).Scan(&revisions); err != nil {
			return mapDBError("read channel revisions", err)
		}
		var current map[string]int64
		if err := json.Unmarshal(revisions, &current); err != nil {
			return err
		}
		if len(current) != len(p.Revisions) {
			return ErrConflict
		}
		for id, revision := range current {
			if p.Revisions[id] != revision {
				return ErrConflict
			}
		}
		if _, err := tx.ExecContext(ctx, `WITH removed AS (
			DELETE FROM billing_channel_models WHERE model=$1 AND NOT(channel_id::text=ANY($2::text[])) RETURNING channel_id
		), added AS (
			INSERT INTO billing_channel_models(channel_id,model) SELECT id,$1 FROM billing_channels WHERE id::text=ANY($2::text[])
			ON CONFLICT DO NOTHING RETURNING channel_id
		) UPDATE billing_channels SET revision=revision+1 WHERE id IN (SELECT channel_id FROM added UNION SELECT channel_id FROM removed)`, p.Model, p.ChannelIDs); err != nil {
			return mapDBError("save model channel selection", err)
		}
		if err := recordChannelWriteTx(ctx, tx, p.BillingWriteParams, json.RawMessage(body)); err != nil {
			return err
		}
		return appendBillingAuditTx(ctx, tx, p.BillingWriteParams, "billing.model_channels_changed", "model", p.Model, map[string]any{
			"operation_id": p.OperationID, "reason": p.Reason, "channel_count": len(p.ChannelIDs),
		})
	})
}
