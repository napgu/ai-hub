package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
)

// DrawCards commits the entire order before exposing any result. The account
// lock serializes purchases and retries for this user; the pool lock protects
// the shared stock across users and serializes with publish and pause.
func (s *Store) DrawCards(ctx context.Context, p BillingWriteParams, in DrawRequest) (DrawOrder, error) {
	total, err := billing.ParsePositivePrice(in.Total)
	if err != nil || !validUUIDText(p.OperationID) || p.OperationID == "00000000-0000-0000-0000-000000000000" ||
		!validUUIDText(p.ActorUserID) || !validUUIDText(in.Version) || (in.Count != 1 && in.Count != 10) {
		return DrawOrder{}, ErrInvalid
	}
	p.Reason = "余额抽卡"
	var order DrawOrder
	err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
		// As in card activation, acquire both catalogs before the account
		// and user row. Do not read an unlocked pool to choose which to pin.
		if _, err := tx.ExecContext(ctx, `LOCK TABLE billing_channels, model_access_defaults IN SHARE MODE`); err != nil {
			return mapDBError("lock draw catalogs", err)
		}
		// Channel editors can already hold a foreign-key share on the
		// owner before waiting on the catalog. Lock the account first,
		// then protect user status without conflicting with those shares.
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT status='active' FROM users
			WHERE id=(SELECT user_id FROM billing_accounts WHERE user_id=$1 FOR UPDATE)
			FOR NO KEY UPDATE`, p.ActorUserID).Scan(&active); err != nil {
			return mapDBError("lock draw account", err)
		}
		if !active {
			return ErrDrawUnavailable
		}
		// A receipt outlives ledger cleanup. Consult it before validating
		// the live version, eligibility, card deadlines and today's limit.
		receipts, err := readDrawOrdersTx(ctx, tx, DrawOrderFilter{UserID: p.ActorUserID, OperationID: p.OperationID}, 1, 0)
		if err != nil {
			return err
		}
		if len(receipts) > 0 {
			order = receipts[0]
			if order.Version != in.Version || order.Count != in.Count || order.Total != total {
				return ErrConflict
			}
			return nil
		}
		pool, err := liveDrawPoolTx(ctx, tx, true)
		if err != nil {
			return err
		}
		if pool == nil {
			return ErrDrawUnavailable
		}
		expected, err := billingPlanTotal(pool.Price, in.Count)
		if err != nil {
			return err
		}
		price, err := billing.ParsePositivePrice(expected)
		if err != nil || pool.Version != in.Version || total != price {
			return ErrCardQuote
		}
		p.At = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		a, err := drawAvailabilityTx(ctx, tx, p.ActorUserID, pool, p.At)
		if err != nil {
			return err
		}
		blocked := a.SingleBlocked
		if in.Count == 10 {
			blocked = a.TenBlocked
		}
		if blocked == drawLowBalance {
			return &InsufficientFundsError{}
		}
		if blocked != "" {
			return ErrDrawUnavailable
		}
		fp := billingOperationFingerprint("card_draw", p.ActorUserID, pool.Version, strconv.Itoa(in.Count), price)
		created, _, err := claimBillingOperationTx(ctx, tx, p, "card_draw", p.ActorUserID, fp)
		if err != nil {
			return err
		}
		if !created {
			// Every successful draw already has a durable receipt.
			return ErrConflict
		}
		picks, err := sampleDraw(pool, in.Count)
		if err != nil {
			return err
		}
		balance, err := debitBillingPlanCashTx(ctx, tx, p.ActorUserID, price, p.At)
		if err != nil {
			return err
		}
		order = DrawOrder{
			OperationID: p.OperationID, UserID: p.ActorUserID, Version: pool.Version, Name: pool.Name,
			Count: in.Count, Total: price, BalanceAfter: balance, CreatedAt: p.At,
			Guaranteed: picks[len(picks)-1].Forced, Highlight: drawHighlight(picks),
		}
		if err := saveDrawOrderTx(ctx, tx, &order, pool, picks); err != nil {
			return err
		}
		return recordDrawPaymentTx(ctx, tx, p, order)
	})
	if err != nil {
		return DrawOrder{}, err
	}
	return order, nil
}

// Use the first maximum, independently of whether a guarantee was forced.
func drawHighlight(picks []drawPick) int {
	best := 0
	for i, pick := range picks {
		if pick.Tier > picks[best].Tier {
			best = i
		}
	}
	return best + 1
}

func saveDrawOrderTx(ctx context.Context, tx *sql.Tx, order *DrawOrder, pool *DrawPool, picks []drawPick) error {
	err := tx.QueryRowContext(ctx, `INSERT INTO card_draw_orders
        (operation_id,user_id,version_id,pool_name,draw_count,total,balance_after,created_at,guaranteed,highlight)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		order.OperationID, order.UserID, order.Version, order.Name, order.Count, order.Total, order.BalanceAfter,
		order.CreatedAt, order.Guaranteed, order.Highlight).Scan(&order.ID)
	if err != nil {
		return mapDBError("save draw order", err)
	}
	for i, pick := range picks {
		tier := pool.Tiers[pick.Tier]
		prize := tier.Prizes[pick.Prize]
		result := DrawResult{Position: i + 1, Tier: pick.Tier, TierName: tier.Name, Card: UserCard{
			Source: "draw", UserID: order.UserID, Benefit: prize.Benefit,
			ReceivedAt: order.CreatedAt, ExpiresAt: prize.CardTerms.deadline(order.CreatedAt),
		}}
		if err := issueDrawCardTx(ctx, tx, order.ID, prize.BatchID, pick.Prize, &result); err != nil {
			return err
		}
		order.Results = append(order.Results, result)
	}
	return nil
}

// Consume an unassigned item from the exact published batch. Prepaid cards
// inherit the original per-item payment allocation, never a new CNY receipt.
func issueDrawCardTx(ctx context.Context, tx *sql.Tx, orderID, batchID string, prize int, r *DrawResult) error {
	c := &r.Card
	benefit, err := json.Marshal(c.Benefit)
	if err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `WITH next_item AS (
        SELECT i.id FROM redemption_items i JOIN redemption_batches b ON b.id=i.batch_id
        WHERE b.id=$1 AND b.delivery_mode='draw' AND b.benefit=$2::jsonb
            AND `+drawItemAvailable+`
        ORDER BY i.sequence LIMIT 1 FOR UPDATE OF i
    ), issued AS (
        UPDATE redemption_items SET status='issued',user_id=$3
        WHERE id=(SELECT id FROM next_item) AND status='pending' AND user_id IS NULL
        RETURNING id,user_id
    ), award AS (
        INSERT INTO user_cards(item_id,user_id,source,benefit,received_at,expires_at)
        SELECT id,user_id,'draw',$2::jsonb,$4,$5 FROM issued
        RETURNING id,item_id,user_id
    )
    INSERT INTO card_draw_items(order_id,user_id,position,tier,tier_name,prize,item_id,card_id)
    SELECT $6,user_id,$7,$8,$9,$10,item_id,id FROM award RETURNING card_id,item_id`,
		batchID, benefit, c.UserID, c.ReceivedAt, timeOrNil(c.ExpiresAt), orderID, r.Position, r.Tier, r.TierName, prize).Scan(&c.ID, &c.ItemID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDrawUnavailable
	}
	return mapDBError("issue draw award", err)
}

func recordDrawPaymentTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, order DrawOrder) error {
	metadata := map[string]any{
		"operation_id": order.OperationID, "draw_order_id": order.ID, "version": order.Version,
		"count": order.Count, "total": order.Total, "guaranteed": order.Guaranteed, "highlight": order.Highlight,
	}
	snapshot, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	var ledgerID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO billing_ledger_entries
        (user_id,operation_id,entry_type,amount_usd,cash_delta_usd,balance_after_usd,reason,actor_user_id,created_at,transaction_snapshot)
        VALUES ($1,$2,'card_draw',$3::numeric,-$3::numeric,$4,$5,$1,$6,$7) RETURNING id`,
		order.UserID, order.OperationID, order.Total, order.BalanceAfter, p.Reason, p.At, snapshot).Scan(&ledgerID)
	if err != nil {
		return mapDBError("record draw ledger", err)
	}
	if err := finishBillingOperationTx(ctx, tx, order.OperationID, ledgerID); err != nil {
		return err
	}
	metadata["ledger_id"] = ledgerID
	return appendBillingAuditTx(ctx, tx, p, "billing.card_draw", "card_draw_order", order.ID, metadata)
}
