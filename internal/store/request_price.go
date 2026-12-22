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

// RequestPrice is the site-wide USD price of a successful request.
type RequestPrice struct {
	USDPerRequest string    `json:"usd_per_request"`
	Revision      int64     `json:"revision"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type RequestPriceWriteParams struct {
	BillingWriteParams
	USDPerRequest string
	Revision      int64
}

type AlphaSearchPrice = RequestPrice
type AlphaSearchPriceWriteParams = RequestPriceWriteParams
type ImagesPrice = RequestPrice
type ImagesPriceWriteParams = RequestPriceWriteParams

// Price settings use independent row locks and revisions. Only constant SQL
// and fixed snapshot keys from these definitions reach the billing ledger.
type requestPriceSetting struct {
	operation     string
	snapshotKey   string
	read          string
	readShared    string
	readExclusive string
	update        string
}

const requestPriceColumns = `usd_per_request::text, revision, updated_at`
const alphaSearchPriceQuery = `SELECT ` + requestPriceColumns + ` FROM alpha_search_price_settings WHERE singleton`
const imagesPriceQuery = `SELECT ` + requestPriceColumns + ` FROM images_price_settings WHERE singleton`
const updateRequestPrice = `
    SET usd_per_request=$1::numeric, revision=revision+1, updated_at=$2
    WHERE singleton RETURNING ` + requestPriceColumns

var alphaSearchSetting = requestPriceSetting{
	operation:     "alpha_search_price",
	snapshotKey:   "alpha_search_usd_per_request",
	read:          alphaSearchPriceQuery,
	readShared:    alphaSearchPriceQuery + ` FOR SHARE`,
	readExclusive: alphaSearchPriceQuery + ` FOR UPDATE`,
	update:        `UPDATE alpha_search_price_settings` + updateRequestPrice,
}
var imagesSetting = requestPriceSetting{
	operation:     "images_price",
	snapshotKey:   "images_usd_per_request",
	read:          imagesPriceQuery,
	readShared:    imagesPriceQuery + ` FOR SHARE`,
	readExclusive: imagesPriceQuery + ` FOR UPDATE`,
	update:        `UPDATE images_price_settings` + updateRequestPrice,
}

func requestPriceForMode(mode string) *requestPriceSetting {
	switch mode {
	case BillingModeAlphaSearch:
		return &alphaSearchSetting
	case BillingModeImages:
		return &imagesSetting
	default:
		return nil
	}
}

func requestPriceMode(endpoint string) string {
	switch endpoint {
	case "alpha.search":
		return BillingModeAlphaSearch
	case "images.generations", "images.edits":
		return BillingModeImages
	default:
		return ""
	}
}

func scanRequestPrice(row rowScanner) (RequestPrice, error) {
	var value RequestPrice
	if err := row.Scan(&value.USDPerRequest, &value.Revision, &value.UpdatedAt); err != nil {
		return value, mapDBError("read request price", err)
	}
	price, err := billing.ParsePrice(value.USDPerRequest)
	if err != nil {
		return RequestPrice{}, fmt.Errorf("invalid stored request price: %w", err)
	}
	value.USDPerRequest, value.UpdatedAt = price, value.UpdatedAt.UTC()
	return value, nil
}

func (s *Store) AlphaSearchPrice(ctx context.Context) (AlphaSearchPrice, error) {
	return scanRequestPrice(s.db.QueryRowContext(ctx, alphaSearchSetting.read))
}

func (s *Store) ImagesPrice(ctx context.Context) (ImagesPrice, error) {
	return scanRequestPrice(s.db.QueryRowContext(ctx, imagesSetting.read))
}

// Admission holds a shared lock until the reservation is durable. Only the
// persisted zero setting makes the request free. A failed read aborts admission.
func (setting requestPriceSetting) snapshot(ctx context.Context, tx *sql.Tx) (string, error) {
	value, err := scanRequestPrice(tx.QueryRowContext(ctx, setting.readShared))
	return value.USDPerRequest, err
}

func (s *Store) SetAlphaSearchPrice(ctx context.Context, params AlphaSearchPriceWriteParams) (AlphaSearchPrice, error) {
	return s.setRequestPrice(ctx, alphaSearchSetting, params)
}

func (s *Store) SetImagesPrice(ctx context.Context, params ImagesPriceWriteParams) (ImagesPrice, error) {
	return s.setRequestPrice(ctx, imagesSetting, params)
}

func (s *Store) setRequestPrice(ctx context.Context, setting requestPriceSetting, params RequestPriceWriteParams) (RequestPrice, error) {
	var result RequestPrice
	if err := validateBillingWrite(params.BillingWriteParams); err != nil {
		return result, err
	}
	price, err := billing.ParsePrice(params.USDPerRequest)
	if err != nil || params.Revision < 1 {
		return result, fmt.Errorf("%w: invalid request price or revision", ErrInvalid)
	}
	params.At = normalizedBillingTime(params.At, s.now)
	params.Reason = strings.TrimSpace(params.Reason)
	fingerprint := billingOperationFingerprint(setting.operation, params.ActorUserID, params.Reason,
		price, strconv.FormatInt(params.Revision, 10))
	err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
		created, replayID, err := claimBillingOperationTx(ctx, tx, params.BillingWriteParams, setting.operation, "", fingerprint)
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
		previous, err := scanRequestPrice(tx.QueryRowContext(ctx, setting.readExclusive))
		if err != nil {
			return err
		}
		if previous.Revision != params.Revision {
			return fmt.Errorf("request price revision changed: %w", ErrConflict)
		}
		result, err = scanRequestPrice(tx.QueryRowContext(ctx, setting.update, price, params.At))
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
			VALUES($1,$2,$3,$4,$5,$6::jsonb) RETURNING id`,
			params.OperationID, setting.operation, params.Reason, params.ActorUserID, params.At, snapshot).Scan(&ledgerID); err != nil {
			return mapDBError("record request price change", err)
		}
		if err := finishBillingOperationTx(ctx, tx, params.OperationID, ledgerID); err != nil {
			return err
		}
		return appendBillingAuditTx(ctx, tx, params.BillingWriteParams, "billing."+setting.operation+"_updated", "billing_settings", setting.operation,
			map[string]any{"operation_id": params.OperationID, "reason": params.Reason,
				"previous": map[string]any{"usd_per_request": previous.USDPerRequest, "revision": previous.Revision},
				"current":  map[string]any{"usd_per_request": result.USDPerRequest, "revision": result.Revision}})
	})
	return result, err
}
