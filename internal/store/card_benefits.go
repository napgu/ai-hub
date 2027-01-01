package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	decimal "github.com/wsw/codex-gateway/internal/billing"
)

func validateCardBenefitFields(b CardBenefit) error {
	sub := b.Name != "" || b.PeriodDays != 0 || b.PeriodCount != 0 || b.AllowanceUSD != "" || b.ModelIDs != nil
	rate := b.ChannelID != "" || b.Rates != nil || b.DurationDays != 0
	if b.GugaPerCNY != "" || b.ChannelName != "" || (b.Kind != "GIFT" && b.GugaAmount != "") ||
		(b.Kind != "TOPUP" && b.CNYAmount != "") || (b.Kind != "SUB" && sub) || (b.Kind != "RATE" && rate) {
		return fmt.Errorf("%w: unexpected fields for card kind", ErrInvalid)
	}
	return nil
}

// normalizeCardBenefitTx takes Owner input only. Calculated amounts, exchange
// rates and channel names come from the locked configuration at issuance.
// Never normalize a stored TOPUP against the current rate when using the card.
func normalizeCardBenefitTx(ctx context.Context, tx *sql.Tx, b CardBenefit) (CardBenefit, error) {
	var empty CardBenefit
	if err := validateCardBenefitFields(b); err != nil {
		return empty, err
	}

	var err error
	switch b.Kind {
	case "GIFT":
		b.GugaAmount, err = decimal.ParseInput(b.GugaAmount, false, false)
		if err != nil {
			return empty, fmt.Errorf("%w: invalid gift amount", ErrInvalid)
		}
	case "TOPUP":
		b.CNYAmount, err = decimal.ParseInput(b.CNYAmount, false, false)
		if err != nil {
			return empty, fmt.Errorf("%w: invalid prepaid amount", ErrInvalid)
		}
		if err := tx.QueryRowContext(ctx, `SELECT usd_per_cny::text FROM billing_settings WHERE singleton FOR SHARE`).Scan(&b.GugaPerCNY); err != nil {
			return empty, mapDBError("snapshot prepaid card conversion", err)
		}
		b.GugaAmount, err = decimal.MultiplyToAmount(b.CNYAmount, b.GugaPerCNY)
		if err != nil || !billingPositive(b.GugaAmount) {
			return empty, fmt.Errorf("%w: converted prepaid amount out of range", ErrInvalid)
		}
	case "SUB":
		b.Name = strings.TrimSpace(b.Name)
		if b.Name == "" || len([]rune(b.Name)) > 100 {
			return empty, fmt.Errorf("%w: invalid card subscription name", ErrInvalid)
		}
		if _, err = normalizeBillingPeriodDays(BillingTierCustom, b.PeriodDays); err != nil {
			return empty, err
		}
		if err = validateBillingPeriodCount(b.PeriodCount); err != nil {
			return empty, err
		}
		if b.AllowanceUSD, err = decimal.ParseInput(b.AllowanceUSD, false, false); err != nil {
			return empty, fmt.Errorf("%w: invalid card subscription allowance", ErrInvalid)
		}
		if b.ModelIDs, err = normalizeBillingModels(b.ModelIDs); err != nil {
			return empty, err
		}
		if err = validateBillingModelsTx(ctx, tx, b.ModelIDs); err != nil {
			return empty, err
		}
	case "RATE":
		return normalizeRateBenefitTx(ctx, tx, b)
	default:
		return empty, fmt.Errorf("%w: unknown card kind", ErrInvalid)
	}
	return b, nil
}

// Match the lock order of the draw and channel editors, then account,
// user, issuance items and cards. The first lookup only reads immutable
// card kinds to avoid blocking unrelated catalog edits.
func lockBenefitCardsTx(ctx context.Context, tx *sql.Tx, userID string, ids []string) (map[string]UserCard, error) {
	if !validUUIDText(userID) || !validCardSelection(ids) {
		return nil, ErrInvalid
	}
	var rate, sub bool
	if err := tx.QueryRowContext(ctx, `SELECT
		coalesce(bool_or(benefit->>'kind'='RATE'),false),
		coalesce(bool_or(benefit->>'kind'='SUB'),false)
        FROM user_cards WHERE id=ANY($1::uuid[]) AND user_id=$2`, ids, userID).Scan(&rate, &sub); err != nil {
		return nil, mapDBError("find cards", err)
	}
	if rate {
		if err := lockCardChannelsTx(ctx, tx); err != nil {
			return nil, err
		}
	}
	if sub {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE model_access_defaults IN SHARE MODE`); err != nil {
			return nil, mapDBError("lock subscription card models", err)
		}
	}
	if err := lockBillingAccountTx(ctx, tx, userID); err != nil {
		return nil, err
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT status='active' FROM users WHERE id=$1`, userID).Scan(&active); err != nil {
		return nil, mapDBError("check card owner", err)
	}
	if !active {
		return nil, ErrConflict
	}
	return lockUserCardsTx(ctx, tx, userID, ids)
}

func lockBenefitCardTx(ctx context.Context, tx *sql.Tx, userID, cardID string) (UserCard, error) {
	cards, err := lockBenefitCardsTx(ctx, tx, userID, []string{cardID})
	if err != nil {
		return UserCard{}, err
	}
	if len(cards) == 0 {
		return UserCard{}, ErrNotFound
	}
	return cards[cardID], nil
}

func (s *Store) PreviewCard(ctx context.Context, userID, cardID string) (CardPreview, error) {
	var preview CardPreview
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		card, err := lockBenefitCardTx(ctx, tx, userID, cardID)
		if err != nil {
			return err
		}
		preview, err = previewCardTx(ctx, tx, card, s.now().UTC())
		return err
	})
	return preview, err
}

// The quote describes only the visible state. It is not an authorization
// credential. Eligibility is recomputed after locking on every use.
func previewCardTx(ctx context.Context, tx *sql.Tx, card UserCard, at time.Time) (CardPreview, error) {
	q := CardPreview{Card: card}
	switch {
	case card.UsedAt != nil:
		q.Blocked = "该卡已使用。"
	case card.ExpiresAt != nil && !at.Before(*card.ExpiresAt):
		q.Blocked = "该卡已过期。"
	case at.Before(card.ReceivedAt):
		q.Blocked = "尚未到卡片生效时间。"
	}
	if q.Blocked != "" {
		return q, nil
	}

	b := card.Benefit
	switch b.Kind {
	case "GIFT", "TOPUP":
		if _, err := decimal.ParseRate(b.GugaAmount); err != nil {
			return q, ErrInvalid
		}
		if b.Kind == "TOPUP" {
			var funded bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recharge_allocations
				WHERE item_id=$1 AND cny_amount=$2 AND guga_per_cny=$3 AND guga_amount=$4)`,
				card.ItemID, b.CNYAmount, b.GugaPerCNY, b.GugaAmount).Scan(&funded)
			if err != nil {
				return q, mapDBError("check prepaid card allocation", err)
			}
			if !funded {
				q.Blocked = "充值记录需要核对，请联系管理员。"
				return q, nil
			}
		}
		err := tx.QueryRowContext(ctx, `SELECT balance_usd::text,(balance_usd+$2::numeric)::text
			FROM billing_accounts WHERE user_id=$1`, card.UserID, b.GugaAmount).Scan(&q.BalanceBefore, &q.BalanceAfter)
		if err != nil {
			return q, mapDBError("preview card balance", err)
		}
		// The sum may exceed the account's NUMERIC(30,12) column.
		if _, err := decimal.ParsePrice(strings.TrimPrefix(q.BalanceAfter, "-")); err != nil {
			q.Blocked = "使用后余额超过上限，请稍后再试。"
		}
	case "SUB":
		if err := validateBillingModelsTx(ctx, tx, b.ModelIDs); err != nil {
			if !errors.Is(err, ErrInvalid) {
				return q, err
			}
			q.Blocked = "订阅包含当前不可用的模型，暂时无法开通。"
		}
	case "RATE":
		if err := previewRateBenefitTx(ctx, tx, card.UserID, &q, at); err != nil {
			return q, err
		}
	default:
		return q, ErrInvalid
	}
	if q.Blocked == "" {
		body, err := json.Marshal(q)
		if err != nil {
			return q, err
		}
		q.QuoteToken = hex.EncodeToString(billingOperationFingerprint("card.preview", card.UserID, string(body)))
	}
	return q, nil
}

func (s *Store) UseCard(ctx context.Context, p BillingWriteParams, cardID, quoteToken string) (UserCard, error) {
	var used UserCard
	if !validUUIDText(p.OperationID) || p.OperationID == "00000000-0000-0000-0000-000000000000" || quoteToken == "" {
		return used, ErrInvalid
	}
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		card, err := lockBenefitCardTx(ctx, tx, p.ActorUserID, cardID)
		if err != nil {
			return err
		}
		// Durable receipts outlive both expiring benefits and ledger cleanup.
		// Resolve retries before consulting today's balance or model catalog.
		if card.UsedAt != nil {
			var replay bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM card_uses
				WHERE card_id=$1 AND user_id=$2 AND operation_id=$3 AND quote_token=$4 AND batch_operation_id IS NULL)`,
				card.ID, p.ActorUserID, p.OperationID, quoteToken).Scan(&replay); err != nil {
				return mapDBError("check card use replay", err)
			}
			if !replay {
				return ErrConflict
			}
			used = card
			return nil
		}
		p.At = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		q, err := previewCardTx(ctx, tx, card, p.At)
		if err != nil {
			return err
		}
		if q.Blocked != "" || quoteToken != q.QuoteToken {
			return ErrCardQuote
		}
		result, err := applyCardBenefitTx(ctx, tx, p, q)
		if err != nil {
			return err
		}
		if err := recordCardUseTx(ctx, tx, p, q, result, ""); err != nil {
			return err
		}
		card.UsedAt, card.Result = &p.At, &result
		used = card
		return nil
	})
	if err != nil {
		return UserCard{}, err
	}
	return used, nil
}

func applyCardBenefitTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, q CardPreview) (CardResult, error) {
	card := q.Card
	b := card.Benefit
	var result CardResult
	op := "recharge"
	switch b.Kind {
	case "GIFT":
		p.Reason = "使用余额赠送卡"
	case "TOPUP":
		p.Reason = "使用余额充值卡"
	case "SUB":
		op, p.Reason = "subscription_set", "使用订阅卡"
	case "RATE":
		return applyRateBenefitTx(ctx, tx, card.UserID, q, p.At)
	default:
		return result, ErrInvalid
	}
	fp := billingOperationFingerprint("card.use", card.UserID, card.ID, q.QuoteToken)
	created, _, err := claimBillingOperationTx(ctx, tx, p, op, card.UserID, fp)
	if err != nil {
		return result, err
	}
	if !created {
		// A legitimate replay already has a card_uses receipt.
		return result, ErrConflict
	}
	details := billingTransactionSnapshot{CardID: card.ID, CardKind: b.Kind}
	if b.Kind == "SUB" {
		tier := BillingTierCustom
		switch b.PeriodDays {
		case 1:
			tier = BillingTierDay
		case 7:
			tier = BillingTierWeek
		case 31:
			tier = BillingTierMonth
		}
		state, entry, err := applyBillingSubscriptionSetTx(ctx, tx, PutSubscriptionParams{
			BillingWriteParams: p, UserID: card.UserID, Name: b.Name, Tier: tier, PeriodDays: b.PeriodDays,
			PeriodCount: b.PeriodCount, ModelIDs: b.ModelIDs, AllowanceUSD: b.AllowanceUSD,
		}, b.AllowanceUSD, details)
		if err != nil {
			return result, err
		}
		return CardResult{SubscriptionID: state.ID, EndsAt: state.ExpiresAt, LedgerID: entry.ID}, nil
	}
	// TOPUP receipts are already accounted for at issuance. Credit the exact
	// Guga snapshot without registering a second CNY payment at use time.
	snapshot, err := json.Marshal(details)
	if err != nil {
		return result, err
	}
	entry, err := applyBillingRechargeTx(ctx, tx, RechargeUserParams{BillingWriteParams: p, UserID: card.UserID}, b.GugaAmount, "", "", snapshot)
	if err != nil {
		return result, err
	}
	return CardResult{LedgerID: entry.ID, BalanceAfter: *entry.BalanceAfterUSD}, nil
}

func recordCardUseTx(ctx context.Context, tx *sql.Tx, p BillingWriteParams, q CardPreview, result CardResult, batchOperationID string) error {
	c := q.Card
	body, err := json.Marshal(result)
	if err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `UPDATE user_cards SET used_at=$3 WHERE id=$1 AND user_id=$2 AND used_at IS NULL AND replaced_at IS NULL AND wallet_deleted_at IS NULL
		AND (expires_at IS NULL OR expires_at>$3)`, c.ID, c.UserID, p.At)
	if err != nil {
		return mapDBError("mark card used", err)
	}
	if err := requireAffectedAs("consume card", r, ErrConflict); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO card_uses(card_id,item_id,operation_id,user_id,result,used_at,quote_token,batch_operation_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, c.ID, c.ItemID, p.OperationID, c.UserID, body, p.At, q.QuoteToken, valueOrNil(batchOperationID))
	if err != nil {
		return mapDBError("record card use", err)
	}
	metadata := map[string]any{"operation_id": p.OperationID, "item_id": c.ItemID, "kind": c.Benefit.Kind, "source": c.Source}
	if batchOperationID != "" {
		metadata["batch_operation_id"] = batchOperationID
	}
	if result.LedgerID != 0 {
		metadata["ledger_id"] = result.LedgerID
	}
	switch c.Benefit.Kind {
	case "GIFT", "TOPUP":
		metadata["guga_amount"] = c.Benefit.GugaAmount
	case "SUB":
		metadata["subscription_id"] = result.SubscriptionID
	case "RATE":
		metadata["channel_id"] = c.Benefit.ChannelID
	}
	return appendBillingAuditTx(ctx, tx, p, "billing.card_used", "user_card", c.ID, metadata)
}
