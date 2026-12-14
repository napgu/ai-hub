package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
)

// AlphaSearchPrice is the site-wide price of one successful search, in USD.
type AlphaSearchPrice struct {
	USDPerRequest string    `json:"usd_per_request"`
	Revision      int64     `json:"revision"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type AlphaSearchPriceWriteParams struct {
	BillingWriteParams
	USDPerRequest string
	Revision      int64
}

const alphaSearchPriceColumns = `usd_per_request::text, revision, updated_at`
const alphaSearchPriceQuery = `SELECT ` + alphaSearchPriceColumns + ` FROM alpha_search_price_settings WHERE singleton`

func scanAlphaSearchPrice(row rowScanner) (AlphaSearchPrice, error) {
	var value AlphaSearchPrice
	if err := row.Scan(&value.USDPerRequest, &value.Revision, &value.UpdatedAt); err != nil {
		return value, mapDBError("read alpha search price", err)
	}
	price, err := billing.ParsePrice(value.USDPerRequest)
	if err != nil {
		return AlphaSearchPrice{}, fmt.Errorf("invalid stored alpha search price: %w", err)
	}
	value.USDPerRequest, value.UpdatedAt = price, value.UpdatedAt.UTC()
	return value, nil
}

func (s *Store) AlphaSearchPrice(ctx context.Context) (AlphaSearchPrice, error) {
	return scanAlphaSearchPrice(s.db.QueryRowContext(ctx, alphaSearchPriceQuery))
}

// Admission holds the shared lock until the reservation is durable. Only the
// persisted zero setting makes a search free. A failed read aborts admission.
func snapshotAlphaSearchPriceTx(ctx context.Context, tx *sql.Tx) (string, error) {
	value, err := scanAlphaSearchPrice(tx.QueryRowContext(ctx, alphaSearchPriceQuery+` FOR SHARE`))
	return value.USDPerRequest, err
}

func (s *Store) SetAlphaSearchPrice(ctx context.Context, params AlphaSearchPriceWriteParams) (AlphaSearchPrice, error) {
	var result AlphaSearchPrice
	if err := validateBillingWrite(params.BillingWriteParams); err != nil {
		return result, err
	}
	price, err := billing.ParsePrice(params.USDPerRequest)
	if err != nil || params.Revision < 1 {
		return result, fmt.Errorf("%w: invalid alpha search price or revision", ErrInvalid)
	}
	params.At = normalizedBillingTime(params.At, s.now)
	params.Reason = strings.TrimSpace(params.Reason)
	fingerprint := billingOperationFingerprint("alpha_search_price", params.ActorUserID, params.Reason,
		price, strconv.FormatInt(params.Revision, 10))
	err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
		created, replayID, err := claimBillingOperationTx(ctx, tx, params.BillingWriteParams, "alpha_search_price", "", fingerprint)
		if err != nil {
			return err
		}
		if !created {
			entry, err := replayBillingLedgerTx(ctx, tx, *replayID)
			if err != nil {
				return err
			}
			return json.Unmarshal(entry.TransactionSnapshot, &result)
		}
		previous, err := scanAlphaSearchPrice(tx.QueryRowContext(ctx, alphaSearchPriceQuery+` FOR UPDATE`))
		if err != nil {
			return err
		}
		if previous.Revision != params.Revision {
			return fmt.Errorf("alpha search price revision changed: %w", ErrConflict)
		}
		result, err = scanAlphaSearchPrice(tx.QueryRowContext(ctx, `UPDATE alpha_search_price_settings
			SET usd_per_request=$1::numeric, revision=revision+1, updated_at=$2
			WHERE singleton RETURNING `+alphaSearchPriceColumns, price, params.At))
		if err != nil {
			return err
		}
		snapshot, err := json.Marshal(result)
		if err != nil {
			return err
		}
		var ledgerID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO billing_ledger_entries
			(operation_id,entry_type,reason,actor_user_id,created_at,transaction_snapshot)
			VALUES($1,'alpha_search_price',$2,$3,$4,$5::jsonb) RETURNING id`,
			params.OperationID, params.Reason, params.ActorUserID, params.At, snapshot).Scan(&ledgerID); err != nil {
			return mapDBError("record alpha search price change", err)
		}
		if err := finishBillingOperationTx(ctx, tx, params.OperationID, ledgerID); err != nil {
			return err
		}
		return appendBillingAuditTx(ctx, tx, params.BillingWriteParams, "billing.alpha_search_price_updated", "billing_settings", "alpha_search_price",
			map[string]any{"operation_id": params.OperationID, "reason": params.Reason,
				"previous": map[string]any{"usd_per_request": previous.USDPerRequest, "revision": previous.Revision},
				"current":  map[string]any{"usd_per_request": result.USDPerRequest, "revision": result.Revision}})
	})
	return result, err
}
