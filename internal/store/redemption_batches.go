package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
	"github.com/wsw/codex-gateway/internal/security"
)

var (
	ErrCardUnavailable = errors.New("redemption code unavailable")
	ErrCardQuote       = fmt.Errorf("redemption preview changed: %w", ErrConflict)
	ErrReceiptUsed     = fmt.Errorf("receipt already allocated: %w", ErrConflict)
)

type CardTerms struct {
	CodeExpiresAt *time.Time `json:"code_expires_at,omitempty"`
	CardExpiresAt *time.Time `json:"card_expires_at,omitempty"`
	CardValidDays int        `json:"card_valid_days"`
}

func (t CardTerms) validate(mode string, at time.Time) error {
	if t.CardValidDays < 0 || t.CardValidDays > 3650 || t.CardExpiresAt != nil && (t.CardValidDays != 0 || !t.CardExpiresAt.After(at)) {
		return ErrInvalid
	}
	if t.CodeExpiresAt != nil && (mode != "code" || !t.CodeExpiresAt.After(at)) {
		return ErrInvalid
	}
	if mode == "code" && t.CardExpiresAt != nil && (t.CodeExpiresAt == nil || t.CodeExpiresAt.After(*t.CardExpiresAt)) {
		return ErrInvalid
	}
	return nil
}

func (t CardTerms) deadline(at time.Time) *time.Time {
	if t.CardValidDays != 0 {
		end := at.UTC().AddDate(0, 0, t.CardValidDays)
		return &end
	}
	return t.CardExpiresAt
}

type RedemptionDraft struct {
	DeliveryMode string      `json:"delivery_mode"`
	UserIDs      []string    `json:"user_ids,omitempty"`
	CardsPerUser int         `json:"cards_per_user,omitempty"`
	Quantity     int         `json:"quantity,omitempty"`
	ReceiptRef   string      `json:"receipt_ref,omitempty"`
	Benefit      CardBenefit `json:"benefit"`
	CardTerms
}
type RedemptionPreview struct {
	QuoteToken        string      `json:"quote_token"`
	Benefit           CardBenefit `json:"benefit"`
	Total             int         `json:"total"`
	TotalGuga         string      `json:"total_guga,omitempty"`
	TotalCNY          string      `json:"total_cny,omitempty"`
	TotalAllowanceUSD string      `json:"total_allowance_usd,omitempty"`
	InvalidUserIDs    []string    `json:"invalid_user_ids"`
}
type IssuedCode struct {
	ID       string `json:"id"`
	Sequence int    `json:"sequence"`
	Code     string `json:"code"`
}
type RedemptionResult struct {
	Batch    RedemptionBatch `json:"batch"`
	Codes    []IssuedCode    `json:"codes,omitempty"`
	Replayed bool            `json:"replayed"`
}

func (d *RedemptionDraft) normalize() error {
	d.ReceiptRef = strings.TrimSpace(d.ReceiptRef)
	if (d.Benefit.Kind == "TOPUP") != (d.ReceiptRef != "") || len([]rune(d.ReceiptRef)) > 128 {
		return ErrInvalid
	}
	switch d.DeliveryMode {
	case "code":
		if d.Quantity < 1 || d.Quantity > 1000 || d.CardsPerUser != 0 || d.UserIDs != nil {
			return ErrInvalid
		}
	case "direct":
		if d.Quantity != 0 || len(d.UserIDs) == 0 || len(d.UserIDs) > 1000 || d.CardsPerUser < 1 || d.CardsPerUser > 100 {
			return ErrInvalid
		}
		d.UserIDs = slices.Clone(d.UserIDs)
		slices.Sort(d.UserIDs)
		d.UserIDs = slices.Compact(d.UserIDs)
		if len(d.UserIDs)*d.CardsPerUser > 1000 {
			return ErrInvalid
		}
		for _, id := range d.UserIDs {
			if !validUUIDText(id) {
				return ErrInvalid
			}
		}
	default:
		return ErrInvalid
	}
	return nil
}

func cardOwnerTx(ctx context.Context, tx *sql.Tx, actor string) error {
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND status='active' AND role='owner' FOR KEY SHARE)`, actor).Scan(&active); err != nil {
		return mapDBError("check batch owner", err)
	}
	if !active {
		return ErrInvalid
	}
	return nil
}

func previewBatchTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, d RedemptionDraft) (RedemptionPreview, error) {
	v := RedemptionPreview{InvalidUserIDs: []string{}, Total: d.Quantity}
	if err := d.validate(d.DeliveryMode, p.At); err != nil {
		return v, err
	}
	b, err := normalizeCardBenefitTx(ctx, tx, d.Benefit)
	if err != nil {
		return v, err
	}
	v.Benefit = b
	if d.ReceiptRef != "" {
		var used bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM redemption_batches WHERE receipt_ref=$1)`, d.ReceiptRef).Scan(&used); err != nil {
			return v, err
		}
		if used {
			return v, ErrReceiptUsed
		}
	}
	if d.DeliveryMode == "direct" {
		v.Total = len(d.UserIDs) * d.CardsPerUser
		rows, err := tx.QueryContext(ctx, `SELECT requested.id FROM unnest($1::text[]) AS requested(id)
 WHERE NOT EXISTS(SELECT 1 FROM users u WHERE u.id=requested.id::uuid AND u.status='active')
 OR ($2::uuid IS NOT NULL AND NOT EXISTS(
 SELECT 1 FROM billing_channels c CROSS JOIN (SELECT requested.id::uuid AS user_id) k
 WHERE c.id=$2 AND `+visibleBillingChannelSQL+`)) ORDER BY requested.id`, d.UserIDs, valueOrNil(b.ChannelID))
		if err != nil {
			return v, mapDBError("validate card recipients", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return v, err
			}
			v.InvalidUserIDs = append(v.InvalidUserIDs, id)
		}
		if err = rows.Err(); err != nil {
			return v, err
		}
	}
	for _, amount := range []struct {
		input string
		dest  *string
	}{{b.GugaAmount, &v.TotalGuga}, {b.CNYAmount, &v.TotalCNY}, {b.AllowanceUSD, &v.TotalAllowanceUSD}} {
		if amount.input != "" {
			*amount.dest, err = billing.MultiplyToAmount(strconv.Itoa(v.Total), amount.input)
			if err != nil {
				return v, ErrInvalid
			}
		}
	}
	body, err := json.Marshal([]any{d, v})
	if err != nil {
		return v, ErrInvalid
	}
	v.QuoteToken = hex.EncodeToString(billingOperationFingerprint("card_batch", p.ActorUserID, strings.TrimSpace(p.Reason), string(body)))
	return v, nil
}

func (s *Store) PreviewRedemptionBatch(ctx context.Context, p BillingWriteParams, d RedemptionDraft) (RedemptionPreview, error) {
	var v RedemptionPreview
	if !validUUIDText(p.ActorUserID) || d.normalize() != nil || validateBillingWrite(p) != nil {
		return v, ErrInvalid
	}
	p.At = normalizedBillingTime(p.At, s.now)
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := cardOwnerTx(ctx, tx, p.ActorUserID); err != nil {
			return err
		}
		var err error
		v, err = previewBatchTx(ctx, tx, p, d)
		return err
	})
	return v, err
}

// The receipt and the effect commit together. In particular, no response
// replay can disclose an already issued secret, even to the original Owner.
func (s *Store) cardOperation(ctx context.Context, p BillingWriteParams, action string, input any,
	apply func(*sql.Tx, time.Time) (string, error)) (string, bool, error) {
	p.Reason = strings.TrimSpace(p.Reason)
	if validateBillingWrite(p) != nil || !validUUIDText(p.ActorUserID) || !validUUIDText(p.OperationID) || p.OperationID == "00000000-0000-0000-0000-000000000000" {
		return "", false, ErrInvalid
	}
	data, err := json.Marshal(input)
	if err != nil {
		return "", false, ErrInvalid
	}
	fingerprint := billingOperationFingerprint(action, p.ActorUserID, p.Reason, string(data))
	var id string
	var replay bool
	err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if action != "redeem" && action != "delete_expired" && action != "batch_use" {
			if err := cardOwnerTx(ctx, tx, p.ActorUserID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('redemption.'||$1::text,0))`, p.OperationID); err != nil {
			return err
		}
		var prev []byte
		err := tx.QueryRowContext(ctx, `SELECT result_id,fingerprint FROM redemption_operations WHERE operation_id=$1`, p.OperationID).Scan(&id, &prev)
		if err == nil {
			if !bytes.Equal(prev, fingerprint) {
				return ErrConflict
			}
			replay = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapDBError("read card operation", err)
		}
		p.At = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		id, err = apply(tx, p.At)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO redemption_operations(operation_id,actor_user_id,action,fingerprint,result_id,reason,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, p.OperationID, p.ActorUserID, action, fingerprint, id, p.Reason, p.At); err != nil {
			return mapDBError("save card operation", err)
		}
		subject := "redemption_batch"
		if action == "redeem" || action == "delete_expired" {
			subject = "user_card"
		} else if action == "batch_use" {
			subject = "card_use_batch"
		} else if strings.HasPrefix(action, "draw_pool_") {
			subject = "card_draw_pool"
		}
		return appendBillingAuditTx(ctx, tx, p, "billing.card_"+action, subject, id, map[string]any{"operation_id": p.OperationID})
	})
	return id, replay, err
}

// Issue a contiguous range, including a single replacement, in one round
// trip. Only IDs, digests and masked suffixes cross the database connection.
func issueCodesTx(ctx context.Context, tx *sql.Tx, batch, kind string, first, count int, t CardTerms, at time.Time) ([]IssuedCode, error) {
	ids, hashes, hints := make([]string, count), make([]string, count), make([]string, count)
	codes := make([]IssuedCode, count)
	for i := range count {
		code, err := security.GenerateRedemptionCode(kind)
		if err != nil {
			return nil, err
		}
		_, digest, err := security.RedemptionDigest(code)
		if err != nil {
			return nil, err
		}
		if ids[i], err = newUUID(); err != nil {
			return nil, err
		}
		hashes[i] = hex.EncodeToString(digest)
		hints[i] = kind + "-••••-" + code[len(code)-4:]
		codes[i] = IssuedCode{ID: ids[i], Sequence: first + i, Code: code}
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO redemption_codes(id,item_id,digest,hint,created_at,expires_at,card_expires_at,card_valid_days)
 SELECT code.id::uuid,i.id,decode(code.digest,'hex'),code.hint,$6,$7,$8,$9
 FROM unnest($1::text[],$2::text[],$3::text[]) WITH ORDINALITY AS code(id,digest,hint,n)
 JOIN redemption_items i ON i.sequence=$4::int+code.n-1 AND i.batch_id=$5`,
		ids, hashes, hints, first, batch, at, timeOrNil(t.CodeExpiresAt), timeOrNil(t.CardExpiresAt), t.CardValidDays)
	if err != nil {
		return nil, mapDBError("issue redemption codes", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != int64(count) {
		return nil, ErrConflict
	}
	return codes, nil
}

func (s *Store) CreateRedemptionBatch(ctx context.Context, p BillingWriteParams, d RedemptionDraft, quote string) (RedemptionResult, error) {
	if d.normalize() != nil || quote == "" {
		return RedemptionResult{}, ErrInvalid
	}
	var codes []IssuedCode
	id, replay, err := s.cardOperation(ctx, p, "batch_created", []any{d, quote}, func(tx *sql.Tx, at time.Time) (string, error) {
		p.At = at
		v, err := previewBatchTx(ctx, tx, p, d)
		if err != nil {
			return "", err
		}
		if quote != v.QuoteToken || len(v.InvalidUserIDs) != 0 {
			return "", ErrCardQuote
		}
		body, err := json.Marshal(v.Benefit)
		if err != nil {
			return "", err
		}
		var batch string
		err = tx.QueryRowContext(ctx, `INSERT INTO redemption_batches(operation_id,actor_user_id,reason,delivery_mode,total,cards_per_user,
 benefit,receipt_ref,total_cny,code_expires_at,card_expires_at,card_valid_days,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`,
			p.OperationID, p.ActorUserID, strings.TrimSpace(p.Reason), d.DeliveryMode, v.Total, d.CardsPerUser, body, valueOrNil(d.ReceiptRef), valueOrNil(v.TotalCNY),
			timeOrNil(d.CodeExpiresAt), timeOrNil(d.CardExpiresAt), d.CardValidDays, at).Scan(&batch)
		if err != nil {
			return "", mapDBError("create redemption batch", err)
		}
		// For direct delivery consecutive groups of copies share a recipient.
		// A zero copy count denotes codes, with no recipient until claim.
		_, err = tx.ExecContext(ctx, `INSERT INTO redemption_items(batch_id,sequence,user_id,ordinal,status)
 SELECT $1,n,($2::text[])[1+(n-1)/NULLIF($3::int,0)]::uuid,1+(n-1)%NULLIF($3,0),
 CASE WHEN $3=0 THEN 'issued' ELSE 'pending' END
 FROM generate_series(1,$4::int) AS numbers(n)`, batch, d.UserIDs, d.CardsPerUser, v.Total)
		if err != nil {
			return "", mapDBError("create card items", err)
		}
		if v.Benefit.Kind == "TOPUP" {
			_, err = tx.ExecContext(ctx, `INSERT INTO recharge_allocations(item_id,cny_amount,guga_per_cny,guga_amount)
 SELECT id,$2,$3,$4 FROM redemption_items WHERE batch_id=$1`, batch, v.Benefit.CNYAmount, v.Benefit.GugaPerCNY, v.Benefit.GugaAmount)
			if err != nil {
				return "", mapDBError("allocate card receipt", err)
			}
		}
		if d.DeliveryMode == "code" {
			codes, err = issueCodesTx(ctx, tx, batch, d.Benefit.Kind, 1, v.Total, d.CardTerms, at)
			if err != nil {
				return "", err
			}
		}
		return batch, nil
	})
	if err != nil {
		return RedemptionResult{}, err
	}
	if d.DeliveryMode == "direct" {
		if err = s.DeliverPendingCards(ctx, id); err != nil {
			return RedemptionResult{}, err
		}
	}
	return s.batchResult(ctx, id, replay, codes)
}

func (s *Store) batchResult(ctx context.Context, id string, replay bool, codes []IssuedCode) (RedemptionResult, error) {
	b, err := s.redemptionBatch(ctx, id)
	return RedemptionResult{Batch: b, Replayed: replay, Codes: codes}, err
}
