package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type DrawAvailability struct {
	Balance       string `json:"balance"`
	Remaining     int    `json:"remaining"`
	SingleBlocked string `json:"single_blocked"`
	TenBlocked    string `json:"ten_blocked"`
	HasHistory    bool   `json:"has_history"`
}

// Check all possible awards, not just those ultimately drawn. An inaccessible
// channel hides the entire pool, even when another prize is also invalid.
// Existing discounts and overlapping grants are rechecked on card use, not
// at receipt: identical rate cards can be saved and used one after another.
func drawEligibleTx(ctx context.Context, tx *sql.Tx, userID string, pool *DrawPool, at time.Time) error {
	var models []string
	channels := make(map[string]BillingChannel)
	invalidFamily := false
	for _, tier := range pool.Tiers {
		for _, prize := range tier.Prizes {
			b := prize.Benefit
			switch b.Kind {
			case "SUB":
				models = append(models, b.ModelIDs...)
			case "RATE":
				channel, ok := channels[b.ChannelID]
				if !ok {
					var err error
					channel, err = requestUserChannelTx(ctx, tx, userID, b.ChannelID, at)
					if errors.Is(err, ErrChannelRevoked) {
						return ErrDrawUnavailable
					}
					if err != nil {
						return err
					}
					channels[b.ChannelID] = channel
				}
				for family := range b.Rates {
					if !rateFamilyAvailable(channel, family) {
						invalidFamily = true
					}
				}
			}
		}
	}
	if invalidFamily {
		return ErrInvalid
	}
	if len(models) > 0 {
		return validateBillingModelsTx(ctx, tx, models)
	}
	return nil
}

const drawLowBalance = "可用余额不足。"

// Daily usage covers all published versions, including earlier versions
// replaced on this same Beijing day. DrawCards holds the account lock.
func drawAvailabilityTx(ctx context.Context, tx *sql.Tx, userID string, pool *DrawPool, at time.Time) (DrawAvailability, error) {
	var a DrawAvailability
	price, tenPrice := "0", "0"
	if pool != nil {
		price, tenPrice = pool.Price, pool.TenPrice
	}
	var spent int
	var singleFunded, tenFunded bool
	err := tx.QueryRowContext(ctx, `SELECT a.balance_usd::text, a.balance_usd >= $3::numeric, a.balance_usd >= $4::numeric,
        EXISTS(SELECT 1 FROM card_draw_orders WHERE user_id=$1),
        (SELECT coalesce(sum(draw_count),0) FROM card_draw_orders WHERE user_id=$1
         AND created_at>=date_trunc('day',$2::timestamptz,'Asia/Shanghai')
         AND created_at<date_trunc('day',$2::timestamptz,'Asia/Shanghai') + interval '24 hours')
        FROM billing_accounts a JOIN users u ON u.id=a.user_id WHERE a.user_id=$1 AND u.status='active'`,
		userID, at, price, tenPrice).Scan(&a.Balance, &singleFunded, &tenFunded, &a.HasHistory, &spent)
	if err != nil {
		return a, mapDBError("read draw balance and usage", err)
	}
	if pool == nil {
		a.SingleBlocked, a.TenBlocked = "当前没有开放的奖池。", "当前没有开放的奖池。"
		return a, nil
	}
	a.Remaining = max(pool.DailyLimit-spent, 0)
	if err := drawEligibleTx(ctx, tx, userID, pool, at); err != nil {
		if !errors.Is(err, ErrInvalid) {
			return a, err
		}
		a.SingleBlocked = "奖品涉及的模型暂不可用，抽卡已暂停。"
	}
	for _, tier := range pool.Tiers {
		for _, prize := range tier.Prizes {
			if prize.CardTerms.validate("draw", at) != nil {
				a.SingleBlocked = "奖品已过期，抽卡已暂停。"
			}
		}
	}
	if a.SingleBlocked != "" {
		a.TenBlocked = a.SingleBlocked
		return a, nil
	}
	blocked := func(count int, funded bool) string {
		switch {
		case !drawStockOK(pool, count):
			return "奖品库存不足，暂不可抽取。"
		case a.Remaining < count:
			return "今日剩余次数不足。"
		case !funded:
			return drawLowBalance
		}
		return ""
	}
	a.SingleBlocked, a.TenBlocked = blocked(1, singleFunded), blocked(10, tenFunded)
	return a, nil
}
