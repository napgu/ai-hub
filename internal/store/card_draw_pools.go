package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
)

func (s *Store) DrawPoolAdmin(ctx context.Context) (DrawAdmin, error) {
	var state DrawAdmin
	err := s.withTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		var draft []byte
		var version sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT revision,draft,live_id,paused FROM card_draw_settings WHERE singleton`).
			Scan(&state.Revision, &draft, &version, &state.Paused); err != nil {
			return mapDBError("get draw settings", err)
		}
		if len(draft) != 0 {
			if err := json.Unmarshal(draft, &state.Draft); err != nil {
				return err
			}
		}
		if !version.Valid {
			return nil
		}
		var err error
		state.Live, err = loadDrawVersionTx(ctx, tx, version.String)
		return err
	})
	return state, err
}

func liveDrawPoolTx(ctx context.Context, tx *sql.Tx, lock bool) (*DrawPool, error) {
	q := `SELECT live_id FROM card_draw_settings WHERE singleton AND NOT paused`
	if lock {
		q += " FOR UPDATE"
	}
	var version string
	err := tx.QueryRowContext(ctx, q).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapDBError("read active draw pool", err)
	}
	// At READ COMMITTED a new statement sees all inventory taken by any draw
	// that held the settings lock before this one.
	return loadDrawVersionTx(ctx, tx, version)
}

// Both the stock check and issuance must use exactly the same set of
// allocatable copies. In particular a missing funding row cannot turn
// into a lower probability of winning a prepaid prize.
const drawItemAvailable = `i.status='pending' AND i.user_id IS NULL
 AND (b.benefit->>'kind'<>'TOPUP' OR EXISTS (
 SELECT 1 FROM recharge_allocations a WHERE a.item_id=i.id
 AND a.cny_amount=(b.benefit->>'cny_amount')::numeric
 AND a.guga_per_cny=(b.benefit->>'guga_per_cny')::numeric
 AND a.guga_amount=(b.benefit->>'guga_amount')::numeric))`

func loadDrawVersionTx(ctx context.Context, tx *sql.Tx, version string) (*DrawPool, error) {
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT pool FROM card_draw_versions WHERE id=$1`, version).Scan(&raw); err != nil {
		return nil, mapDBError("read draw version", err)
	}
	var pool DrawPool
	if err := json.Unmarshal(raw, &pool); err != nil {
		return nil, err
	}
	ids := []string{}
	byID := map[string]*DrawPrize{}
	for _, t := range pool.Tiers {
		for i := range t.Prizes {
			pr := &t.Prizes[i]
			pr.Remaining = 0
			byID[pr.BatchID] = pr
			ids = append(ids, pr.BatchID)
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT i.batch_id,count(*) FROM redemption_items i
 JOIN redemption_batches b ON b.id=i.batch_id AND b.delivery_mode='draw'
 WHERE i.batch_id=ANY($1::text[]::uuid[]) AND `+drawItemAvailable+` GROUP BY i.batch_id`, ids)
	if err != nil {
		return nil, mapDBError("count draw stock", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		byID[id].Remaining = n
	}
	return &pool, rows.Err()
}

type DrawOffer struct {
	Pool *DrawPool `json:"pool"`
	DrawAvailability
}

func (s *Store) MemberDrawPool(ctx context.Context, userID string) (DrawOffer, error) {
	var v DrawOffer
	if !validUUIDText(userID) {
		return v, ErrInvalid
	}
	err := s.withTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		pool, err := liveDrawPoolTx(ctx, tx, false)
		if err != nil {
			return err
		}
		at := s.now().UTC()
		v.DrawAvailability, err = drawAvailabilityTx(ctx, tx, userID, pool, at)
		if errors.Is(err, ErrDrawUnavailable) {
			// Don't disclose a private channel, even through an error or a pool name.
			pool = nil
			v.DrawAvailability, err = drawAvailabilityTx(ctx, tx, userID, nil, at)
		}
		if err != nil || pool == nil {
			return err
		}
		for _, t := range pool.Tiers {
			for i := range t.Prizes {
				pr := &t.Prizes[i]
				pr.ReceiptRef, pr.BatchID, pr.Stock, pr.Remaining = "", "", 0, 0
				pr.Benefit.CNYAmount, pr.Benefit.GugaPerCNY = "", ""
			}
		}
		v.Pool = pool
		return nil
	})
	return v, err
}

// A receipt identifies an existing inventory only if it was originally
// reserved for draws at this exact per-copy cost and quantity. Do not
// reconvert its balance at today's rate or replenish its spent items.
func reuseDrawStockTx(ctx context.Context, tx *sql.Tx, pr *DrawPrize) error {
	var raw []byte
	var mode string
	var total int
	err := tx.QueryRowContext(ctx, `SELECT id,delivery_mode,total,benefit,
 (SELECT count(*) FROM redemption_items i WHERE i.batch_id=b.id AND `+drawItemAvailable+`)
 FROM redemption_batches b WHERE receipt_ref=$1`, pr.ReceiptRef).Scan(&pr.BatchID, &mode, &total, &raw, &pr.Remaining)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return mapDBError("lookup draw receipt", err)
	}
	var old CardBenefit
	if err := json.Unmarshal(raw, &old); err != nil {
		return err
	}
	cny, err := billing.ParseInput(pr.Benefit.CNYAmount, false, false)
	if err != nil || validateCardBenefitFields(pr.Benefit) != nil {
		return ErrInvalid
	}
	if mode != "draw" || total != pr.Stock || old.Kind != "TOPUP" || old.CNYAmount != cny {
		return ErrReceiptUsed
	}
	pr.Benefit = old
	return nil
}

func previewDrawTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, in DrawPoolChange) (DrawPreview, error) {
	var result DrawPreview
	if in.Pool == nil || in.Pool.validate(p.At) != nil {
		return result, ErrInvalid
	}
	pool := *in.Pool
	pool.Price, _ = billing.ParsePositivePrice(pool.Price)
	var err error
	pool.TenPrice, err = billing.MultiplyToAmount("10", pool.Price)
	if err != nil {
		return result, ErrInvalid
	}
	pool.Tiers = slices.Clone(pool.Tiers)
	for j := range pool.Tiers {
		t := &pool.Tiers[j]
		t.Prizes = slices.Clone(t.Prizes)
		for i := range t.Prizes {
			pr := &t.Prizes[i]
			if pr.CardExpiresAt != nil {
				until := pr.CardExpiresAt.UTC().Truncate(time.Microsecond)
				if !until.After(p.At) {
					return result, ErrInvalid
				}
				pr.CardExpiresAt = &until
			}
			if pr.ReceiptRef != "" {
				if err = reuseDrawStockTx(ctx, tx, pr); err != nil {
					return result, err
				}
				if pr.BatchID != "" {
					continue
				}
			}
			pr.Remaining = pr.Stock
			pr.Benefit, err = normalizeCardBenefitTx(ctx, tx, pr.Benefit)
			if err != nil {
				return result, err
			}
			if pr.ReceiptRef != "" {
				if _, err = billing.MultiplyToAmount(strconv.Itoa(pr.Stock), pr.Benefit.CNYAmount); err != nil {
					return result, ErrInvalid
				}
			}
		}
	}
	data, err := json.Marshal(pool)
	if err != nil {
		return result, err
	}
	result.Pool = pool
	result.QuoteToken = hex.EncodeToString(billingOperationFingerprint("draw_pool", p.ActorUserID, strings.TrimSpace(p.Reason), strconv.FormatInt(in.Revision, 10), string(data)))
	return result, nil
}

func (s *Store) PreviewDrawPool(ctx context.Context, p BillingWriteParams, in DrawPoolChange) (DrawPreview, error) {
	var out DrawPreview
	if validateBillingWrite(p) != nil || !validUUIDText(p.ActorUserID) || !validUUIDText(p.OperationID) || in.QuoteToken != "" {
		return out, ErrInvalid
	}
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		if err := cardOwnerTx(ctx, tx, p.ActorUserID); err != nil {
			return err
		}
		var revision int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM card_draw_settings WHERE singleton`).Scan(&revision); err != nil {
			return err
		}
		if revision != in.Revision {
			return ErrCardQuote
		}
		p.At = normalizedBillingTime(p.At, s.now)
		var err error
		out, err = previewDrawTx(ctx, tx, p, in)
		return err
	})
	return out, err
}

func createDrawStockTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, pr *DrawPrize) error {
	benefit, err := json.Marshal(pr.Benefit)
	if err != nil {
		return err
	}
	var cny string
	if pr.Benefit.Kind == "TOPUP" {
		cny, err = billing.MultiplyToAmount(strconv.Itoa(pr.Stock), pr.Benefit.CNYAmount)
		if err != nil {
			return ErrInvalid
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO redemption_batches
 (operation_id,actor_user_id,reason,delivery_mode,total,benefit,receipt_ref,total_cny,created_at)
 VALUES(gen_random_uuid(),$1,$2,'draw',$3,$4,$5,$6,$7) ON CONFLICT(receipt_ref) DO NOTHING RETURNING id`,
		p.ActorUserID, strings.TrimSpace(p.Reason), pr.Stock, benefit, valueOrNil(pr.ReceiptRef), valueOrNil(cny), p.At).Scan(&pr.BatchID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrReceiptUsed
	}
	if err != nil {
		return mapDBError("reserve draw inventory", err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO redemption_items(batch_id,sequence,status)
 SELECT $1,n,'pending' FROM generate_series(1,$2::int) AS copies(n)`, pr.BatchID, pr.Stock); err != nil {
		return mapDBError("reserve draw items", err)
	}
	if pr.Benefit.Kind == "TOPUP" {
		_, err = tx.ExecContext(ctx, `INSERT INTO recharge_allocations(item_id,cny_amount,guga_per_cny,guga_amount)
 SELECT id,$2,$3,$4 FROM redemption_items WHERE batch_id=$1`, pr.BatchID, pr.Benefit.CNYAmount, pr.Benefit.GugaPerCNY, pr.Benefit.GugaAmount)
		if err != nil {
			return mapDBError("prepay draw items", err)
		}
	}
	return nil
}

func publishDrawTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, pool DrawPool) (string, error) {
	if !drawStockOK(&pool, 1) {
		return "", ErrDrawUnavailable
	}
	id, err := newUUID()
	if err != nil {
		return "", err
	}
	pool.Version = id
	for _, tier := range pool.Tiers {
		for i := range tier.Prizes {
			pr := &tier.Prizes[i]
			if pr.BatchID == "" {
				if err = createDrawStockTx(ctx, tx, p, pr); err != nil {
					return "", err
				}
			}
			pr.Remaining = 0 // Derived from the unassigned items, never the snapshot.
		}
	}
	data, err := json.Marshal(pool)
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO card_draw_versions(id,pool,actor_user_id,created_at) VALUES($1,$2,$3,$4)`, id, data, p.ActorUserID, p.At); err != nil {
		return "", mapDBError("publish draw pool", err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE card_draw_settings SET live_id=$1,paused=false,draft=NULL,revision=revision+1 WHERE singleton`, id)
	return id, mapDBError("activate draw version", err)
}

func checkDrawResumeTx(ctx context.Context, tx *sql.Tx, pool *DrawPool, at time.Time) error {
	if !drawStockOK(pool, 1) {
		return ErrDrawUnavailable
	}
	for _, t := range pool.Tiers {
		for _, pr := range t.Prizes {
			if pr.CardTerms.validate("draw", at) != nil {
				return ErrDrawUnavailable
			}
			// Catalog changes while paused can invalidate an entire pool.
			// Check the channel itself, independent of the Owner's access.
			var err error
			switch pr.Benefit.Kind {
			case "SUB":
				err = validateBillingModelsTx(ctx, tx, pr.Benefit.ModelIDs)
			case "RATE":
				_, err = normalizeRateBenefitTx(ctx, tx, pr.Benefit)
			}
			if errors.Is(err, ErrInvalid) {
				return ErrDrawUnavailable
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) ChangeDrawPool(ctx context.Context, p BillingWriteParams, action string, in DrawPoolChange) (DrawAdmin, error) {
	if (action != "save" && action != "publish" && action != "pause" && action != "resume") ||
		(action == "publish") != (in.QuoteToken != "") || (action == "save" || action == "publish") != (in.Pool != nil) {
		return DrawAdmin{}, ErrInvalid
	}
	_, _, err := s.cardOperation(ctx, p, "draw_pool_"+action, in, func(tx *sql.Tx, _ time.Time) (string, error) {
		// Take catalog locks before the settings lock, as the draw path does.
		if in.Pool != nil || action == "resume" {
			if _, err := tx.ExecContext(ctx, `LOCK TABLE billing_channels, model_access_defaults IN SHARE MODE`); err != nil {
				return "", mapDBError("lock prize catalogs", err)
			}
		}
		var revision int64
		var live sql.NullString
		var paused bool
		err := tx.QueryRowContext(ctx, `SELECT revision,live_id,paused FROM card_draw_settings WHERE singleton FOR UPDATE`).Scan(&revision, &live, &paused)
		if err != nil {
			return "", mapDBError("lock draw settings", err)
		}
		if revision != in.Revision {
			return "", ErrCardQuote
		}
		p.At = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		if in.Pool == nil {
			if !live.Valid || paused == (action == "pause") {
				return "", ErrConflict
			}
			if action == "resume" {
				pool, err := loadDrawVersionTx(ctx, tx, live.String)
				if err != nil {
					return "", err
				}
				if err := checkDrawResumeTx(ctx, tx, pool, p.At); err != nil {
					return "", err
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE card_draw_settings SET paused=$1,revision=revision+1 WHERE singleton`, action == "pause")
			return live.String, mapDBError("change draw status", err)
		}
		preview, err := previewDrawTx(ctx, tx, p, in)
		if err != nil {
			return "", err
		}
		if action == "publish" {
			if preview.QuoteToken != in.QuoteToken {
				return "", ErrCardQuote
			}
			return publishDrawTx(ctx, tx, p, preview.Pool)
		}
		data, err := json.Marshal(in.Pool)
		if err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, `UPDATE card_draw_settings SET draft=$1,revision=revision+1 WHERE singleton`, data)
		return p.OperationID, mapDBError("save draw draft", err)
	})
	if err != nil {
		return DrawAdmin{}, err
	}
	return s.DrawPoolAdmin(ctx)
}
