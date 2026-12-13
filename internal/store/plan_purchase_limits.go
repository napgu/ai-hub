package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Per-plan purchase limits (migration 0062). PurchasedCount counts each new
// subscription and each limited-plan renewal until the merchant resets it.

// MaxPlanPurchaseLimit bounds a plan's purchase limit. 0 means no limit.
const MaxPlanPurchaseLimit = 1000000

// ErrPlanSoldOut refuses a purchase or limited-plan renewal exceeding the plan's limit.
var ErrPlanSoldOut = fmt.Errorf("plan purchase limit reached: %w", ErrConflict)

// planPurchaseState is a plan's limit row. A plan without one has no limit
// and nothing counted.
type planPurchaseState struct {
	limit        int
	purchased    int64
	countedSince *time.Time
}

// applyPurchaseState sets the plan's limit fields. PurchasesRemaining is set
// only for a limited plan.
func (p *BillingPlan) applyPurchaseState(state planPurchaseState) {
	p.PurchaseLimit, p.PurchasedCount, p.PurchasesCountedSince, p.PurchasesRemaining = state.limit, state.purchased, state.countedSince, nil
	if state.limit > 0 {
		remaining := max(int64(state.limit)-state.purchased, 0)
		p.PurchasesRemaining = &remaining
	}
}

// HidePurchasedCount removes what only the plan's merchant sees: how many
// were bought and since when. A buyer still sees the limit and what is left.
func (p *BillingPlan) HidePurchasedCount() {
	p.PurchasedCount, p.PurchasesCountedSince = 0, nil
}

// planPurchaseLimitSchema reports whether migration 0062 is applied. Upgrade
// checks also read and write plans on historical schemas.
func planPurchaseLimitSchema(ctx context.Context, db queryRower) (bool, error) {
	var present bool
	err := db.QueryRowContext(ctx, `SELECT to_regclass('billing_plan_purchase_limits') IS NOT NULL`).Scan(&present)
	return present, mapDBError("check plan purchase limit schema", err)
}

// planPurchaseStates reads the limit rows of the given plans.
func (s *Store) planPurchaseStates(ctx context.Context, planIDs []string) (map[string]planPurchaseState, error) {
	return readPlanPurchaseStates(ctx, s.db, planIDs)
}

type planPurchaseQuerier interface {
	queryRower
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readPlanPurchaseStates(ctx context.Context, db planPurchaseQuerier, planIDs []string) (map[string]planPurchaseState, error) {
	result := make(map[string]planPurchaseState, len(planIDs))
	if len(planIDs) == 0 {
		return result, nil
	}
	present, err := planPurchaseLimitSchema(ctx, db)
	if err != nil || !present {
		return result, err
	}
	rows, err := db.QueryContext(ctx, `SELECT plan_id::text,purchase_limit,purchased_count,counted_since
		FROM billing_plan_purchase_limits WHERE plan_id=ANY($1::uuid[])`, planIDs)
	if err != nil {
		return nil, mapDBError("read plan purchase limits", err)
	}
	defer rows.Close()
	for rows.Next() {
		var planID string
		var state planPurchaseState
		var since time.Time
		if err := rows.Scan(&planID, &state.limit, &state.purchased, &since); err != nil {
			return nil, fmt.Errorf("scan plan purchase limit: %w", err)
		}
		state.countedSince = &since
		result[planID] = state
	}
	return result, mapDBError("iterate plan purchase limits", rows.Err())
}

func scanPlanPurchaseState(row *sql.Row) (planPurchaseState, error) {
	var state planPurchaseState
	var since time.Time
	err := row.Scan(&state.limit, &state.purchased, &since)
	if err == nil {
		state.countedSince = &since
	}
	return state, err
}

// savePlanPurchaseLimitTx writes a plan's limit during a plan write, which
// holds the plan row FOR UPDATE. A nil limit keeps the current one. A limit
// below the count is allowed: the plan is then sold out until a reset.
func savePlanPurchaseLimitTx(ctx context.Context, tx *sql.Tx, planID string, limit *int, at time.Time) (planPurchaseState, error) {
	present, err := planPurchaseLimitSchema(ctx, tx)
	if err != nil {
		return planPurchaseState{}, err
	}
	if !present {
		if limit != nil && *limit != 0 {
			return planPurchaseState{}, fmt.Errorf("%w: plan purchase limits need migration 0062", ErrInvalid)
		}
		return planPurchaseState{}, nil
	}
	if limit == nil {
		state, err := scanPlanPurchaseState(tx.QueryRowContext(ctx, `SELECT purchase_limit,purchased_count,counted_since
			FROM billing_plan_purchase_limits WHERE plan_id=$1`, planID))
		if errors.Is(err, sql.ErrNoRows) {
			return planPurchaseState{}, nil
		}
		return state, mapDBError("read plan purchase limit", err)
	}
	if *limit < 0 || *limit > MaxPlanPurchaseLimit {
		return planPurchaseState{}, fmt.Errorf("%w: purchase limit must be between 0 and %d", ErrInvalid, MaxPlanPurchaseLimit)
	}
	state, err := scanPlanPurchaseState(tx.QueryRowContext(ctx, `INSERT INTO billing_plan_purchase_limits
		(plan_id,purchase_limit,counted_since,updated_at) VALUES ($1,$2,$3,$3)
		ON CONFLICT (plan_id) DO UPDATE SET purchase_limit=EXCLUDED.purchase_limit,
			updated_at=CASE WHEN billing_plan_purchase_limits.purchase_limit=EXCLUDED.purchase_limit
				THEN billing_plan_purchase_limits.updated_at ELSE EXCLUDED.updated_at END
		RETURNING purchase_limit,purchased_count,counted_since`, planID, *limit, at))
	return state, mapDBError("save plan purchase limit", err)
}

// countPlanPurchasesTx counts each new subscription or limited-plan renewal
// against the plan's limit. The caller holds the plan row FOR SHARE and the
// counter row lock serializes concurrent transactions for the plan.
func countPlanPurchasesTx(ctx context.Context, tx *sql.Tx, planID string, quantity int, at time.Time) (planPurchaseState, error) {
	present, err := planPurchaseLimitSchema(ctx, tx)
	if err != nil || !present {
		return planPurchaseState{}, err
	}
	state, err := scanPlanPurchaseState(tx.QueryRowContext(ctx, `INSERT INTO billing_plan_purchase_limits
		(plan_id,purchased_count,counted_since,updated_at) VALUES ($1,$2,$3,$3)
		ON CONFLICT (plan_id) DO UPDATE SET purchased_count=billing_plan_purchase_limits.purchased_count+EXCLUDED.purchased_count
		WHERE billing_plan_purchase_limits.purchase_limit=0
			OR billing_plan_purchase_limits.purchased_count+EXCLUDED.purchased_count<=billing_plan_purchase_limits.purchase_limit
		RETURNING purchase_limit,purchased_count,counted_since`, planID, quantity, at))
	if errors.Is(err, sql.ErrNoRows) {
		return planPurchaseState{}, ErrPlanSoldOut
	}
	return state, mapDBError("count plan purchases", err)
}

// releasePlanPurchaseSlotForRefundTx returns at most one limited-plan slot for
// a refunded subscription. A slot is returned only while the plan can still
// be sold, and the counter never drops below zero.
func releasePlanPurchaseSlotForRefundTx(ctx context.Context, tx *sql.Tx, planID string, at time.Time) (bool, error) {
	if planID == "" {
		return false, nil
	}
	present, err := planPurchaseLimitSchema(ctx, tx)
	if err != nil || !present {
		return false, err
	}
	var seller sql.NullString
	var active bool
	var deleted sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT seller_user_id,active,deleted_at FROM billing_plans WHERE id=$1 FOR SHARE`, planID).
		Scan(&seller, &active, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, mapDBError("lock refunded plan for slot return", err)
	}
	if !active || deleted.Valid {
		return false, nil
	}
	if seller.Valid {
		state, err := readPlanSaleStateTx(ctx, tx, planID)
		if err != nil {
			return false, err
		}
		if !state.marketplace || state.status != PlanReviewApproved || state.suspended || !state.sellerOK {
			return false, nil
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE billing_plan_purchase_limits
		SET purchased_count=purchased_count-1,updated_at=$2
		WHERE plan_id=$1 AND purchase_limit>0 AND purchased_count>0`, planID, at)
	if err != nil {
		return false, mapDBError("return refunded plan purchase slot", err)
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// ResetPlanPurchasesParams resets a plan's purchased count. SellerUserID
// names the seller for a member plan and is empty for an official plan.
type ResetPlanPurchasesParams struct {
	BillingWriteParams
	PlanID       string
	SellerUserID string
}

// PlanPurchaseCounter is a plan's purchase limit and count after a reset.
type PlanPurchaseCounter struct {
	PlanID                string     `json:"plan_id"`
	PurchaseLimit         int        `json:"purchase_limit"`
	PurchasedCount        int64      `json:"purchased_count"`
	PurchasesCountedSince *time.Time `json:"purchases_counted_since,omitempty"`
	PurchasesRemaining    *int64     `json:"purchases_remaining,omitempty"`
}

// ResetPlanPurchases sets a plan's purchased count to 0 and keeps its limit.
// Only the plan's merchant resets it: the Owner for an official plan, the
// seller for a member plan; any other plan reads as not found.
func (s *Store) ResetPlanPurchases(ctx context.Context, params ResetPlanPurchasesParams) (PlanPurchaseCounter, error) {
	var result PlanPurchaseCounter
	if !validUUIDText(params.PlanID) || params.ActorUserID == "" || (params.SellerUserID != "" && params.SellerUserID != params.ActorUserID) {
		return result, ErrNotFound
	}
	params.At = normalizedBillingTime(params.At, s.now)
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		present, err := planPurchaseLimitSchema(ctx, tx)
		if err != nil {
			return err
		}
		if !present {
			return fmt.Errorf("%w: plan purchase limits need migration 0062", ErrInvalid)
		}
		// The plan lock orders this reset with plan edits and purchases, which
		// also lock the plan before its counter.
		var seller sql.NullString
		var deleted *time.Time
		if err := tx.QueryRowContext(ctx, `SELECT seller_user_id::text,deleted_at FROM billing_plans WHERE id=$1 FOR SHARE`, params.PlanID).Scan(&seller, &deleted); err != nil {
			return mapDBError("lock plan for purchase reset", err)
		}
		if deleted != nil || seller.Valid != (params.SellerUserID != "") || (seller.Valid && seller.String != params.SellerUserID) {
			return ErrNotFound
		}
		if seller.Valid {
			if enabled, err := marketplaceEnabledTx(ctx, tx); err != nil {
				return err
			} else if !enabled {
				return ErrMarketplaceDisabled
			}
		}
		var previous int64
		err = tx.QueryRowContext(ctx, `SELECT purchased_count FROM billing_plan_purchase_limits WHERE plan_id=$1 FOR UPDATE`, params.PlanID).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return mapDBError("lock plan purchase count", err)
		}
		state, err := scanPlanPurchaseState(tx.QueryRowContext(ctx, `INSERT INTO billing_plan_purchase_limits
			(plan_id,purchased_count,counted_since,updated_at) VALUES ($1,0,$2,$2)
			ON CONFLICT (plan_id) DO UPDATE SET purchased_count=0,counted_since=EXCLUDED.counted_since,updated_at=EXCLUDED.updated_at
			RETURNING purchase_limit,purchased_count,counted_since`, params.PlanID, params.At))
		if err != nil {
			return mapDBError("reset plan purchase count", err)
		}
		var plan BillingPlan
		plan.applyPurchaseState(state)
		result = PlanPurchaseCounter{PlanID: params.PlanID, PurchaseLimit: plan.PurchaseLimit, PurchasedCount: plan.PurchasedCount,
			PurchasesCountedSince: plan.PurchasesCountedSince, PurchasesRemaining: plan.PurchasesRemaining}
		return appendBillingAuditTx(ctx, tx, params.BillingWriteParams, "billing.plan_purchases_reset", "billing_plan", params.PlanID,
			map[string]any{"previous_purchased_count": previous, "purchase_limit": state.limit, "seller_plan": seller.Valid})
	})
	return result, err
}
