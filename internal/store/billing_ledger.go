package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// UsageFunding reports debits as positive amounts. Wallet payments currently
// cover exactly 1 USD per Guga, independent of the CNY recharge rate.
type UsageFunding struct {
	GroupUSD        string `json:"group_usd"`
	SubscriptionUSD string `json:"subscription_usd"`
	WalletGuga      string `json:"wallet_guga"`
	WalletUSD       string `json:"wallet_usd"`
	UncoveredUSD    string `json:"uncovered_usd"`
	SelfUseUSD      string `json:"self_use_usd"`
}

func newUsageFunding(group, subscription, wallet, uncovered, selfUse string) *UsageFunding {
	return &UsageFunding{
		GroupUSD: group, SubscriptionUSD: subscription, WalletGuga: wallet, WalletUSD: wallet,
		UncoveredUSD: uncovered, SelfUseUSD: selfUse,
	}
}

// The ledger guarantees group + personal = charged, with nonnegative shares
// when charged is known. A negative cash delta is the wallet debit (including
// any overdraft). The rest of the personal charge consumed subscriptions.
func usageChargeFunding(actual, charged, group, personal, cashDelta, uncovered *string) *UsageFunding {
	if actual == nil || charged == nil || group == nil || personal == nil || cashDelta == nil || uncovered == nil {
		return nil
	}
	subscription, err := billingAdd(*personal, *cashDelta)
	if err != nil || billingPositive(*cashDelta) || strings.HasPrefix(subscription, "-") {
		return nil
	}
	selfUse := "0.000000000000"
	if settledAsSelfUse(actual, charged, uncovered) {
		selfUse = *actual
	} else if total, err := billingAdd(*charged, *uncovered); err != nil || total != *actual {
		return nil
	}
	return newUsageFunding(*group, subscription, strings.TrimPrefix(*cashDelta, "-"), *uncovered, selfUse)
}

// Aggregate the same immutable shares as usageChargeFunding in the existing
// ledger scan. Unsettled requests have no matching ledger row and contribute
// nothing to charged_usd. Omit the split if any matched charge is incomplete.
const usageFundingTotalsSQL = `
	coalesce(sum(l.personal_charged_usd + l.cash_delta_usd), 0)::text AS subscription,
	coalesce(-sum(l.cash_delta_usd), 0)::text AS cash,
	coalesce(sum(l.group_charged_usd), 0)::text AS group_paid,
	coalesce(sum(l.uncovered_usd), 0)::text AS uncovered,
	coalesce(sum(l.actual_cost_usd) FILTER (WHERE l.charged_usd = 0 AND l.uncovered_usd = 0), 0.000000000000)::text AS self_use,
	coalesce(bool_and(l.charged_usd IS NOT NULL AND l.actual_cost_usd IS NOT NULL AND l.uncovered_usd IS NOT NULL
		AND l.cash_delta_usd <= 0 AND -l.cash_delta_usd <= l.personal_charged_usd
		AND (l.actual_cost_usd = l.charged_usd + l.uncovered_usd OR (l.charged_usd = 0 AND l.uncovered_usd = 0)))
		FILTER (WHERE l.id IS NOT NULL), false) AS funding_known`

type UsageChargeSummary struct {
	FirstAt         time.Time     `json:"first_at"`
	LastAt          time.Time     `json:"last_at"`
	Requests        int64         `json:"requests"`
	ChargedUSD      string        `json:"charged_usd"`
	SubscriptionUSD string        `json:"subscription_usd"`
	CashUSD         string        `json:"cash_usd"`
	GroupUSD        string        `json:"group_usd"`
	UncoveredUSD    string        `json:"uncovered_usd"`
	Funding         *UsageFunding `json:"funding,omitempty"`
}

type BillingLedgerRow struct {
	*BillingLedgerEntry
	Summary *UsageChargeSummary `json:"summary,omitempty"`
}

// Each non-request operation starts a new section. Within it the operation
// sorts first, followed by the run of older charges (if present). Section
// zero contains any charges newer than the first operation.
const billingLedgerSectionsSQL = `WITH marked AS (
	SELECT id, created_at, entry_type = 'usage_charge' AS is_charge,
		count(*) FILTER (WHERE entry_type <> 'usage_charge') OVER (
			ORDER BY created_at DESC, id DESC ROWS UNBOUNDED PRECEDING) AS section,
		charged_usd, personal_charged_usd, cash_delta_usd, group_charged_usd, uncovered_usd, actual_cost_usd
	FROM billing_ledger_entries WHERE user_id = $1
)`

const foldedBillingLedgerSQL = billingLedgerSectionsSQL + `, page AS (
	SELECT count(*) OVER () AS total, section, is_charge, max(id) AS sample_id, min(created_at) AS first_at,
		max(created_at) AS last_at, count(*) AS requests,
		coalesce(sum(charged_usd), 0) AS charged,` + usageFundingTotalsSQL + `
	FROM marked l GROUP BY section, is_charge
	ORDER BY section, is_charge LIMIT $2 OFFSET $3
)
SELECT ` + billingLedgerColumns + `, total, is_charge, first_at, last_at, requests,
	charged::text, subscription, cash, group_paid, uncovered, self_use, funding_known
FROM page JOIN billing_ledger_entries ON id = sample_id ORDER BY section, is_charge`

func foldedBillingLedgerTx(ctx context.Context, tx *sql.Tx, userID string, limit, offset int) ([]BillingLedgerRow, int64, error) {
	rows, err := tx.QueryContext(ctx, foldedBillingLedgerSQL, userID, limit, offset)
	if err != nil {
		return nil, 0, mapDBError("list folded billing ledger", err)
	}
	defer rows.Close()
	page := []BillingLedgerRow{}
	var total int64
	for rows.Next() {
		var summary UsageChargeSummary
		var isCharge, fundingKnown bool
		var selfUse string
		entry, err := scanBillingLedgerEntry(rows, &total, &isCharge, &summary.FirstAt, &summary.LastAt, &summary.Requests,
			&summary.ChargedUSD, &summary.SubscriptionUSD, &summary.CashUSD, &summary.GroupUSD, &summary.UncoveredUSD,
			&selfUse, &fundingKnown)
		if err != nil {
			return nil, 0, fmt.Errorf("scan folded billing ledger: %w", err)
		}
		if isCharge {
			if fundingKnown {
				summary.Funding = newUsageFunding(summary.GroupUSD, summary.SubscriptionUSD, summary.CashUSD, summary.UncoveredUSD, selfUse)
			}
			page = append(page, BillingLedgerRow{Summary: &summary})
		} else {
			page = append(page, BillingLedgerRow{BillingLedgerEntry: &entry})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, mapDBError("iterate folded billing ledger", err)
	}
	// A page beyond the end has no row carrying the window count.
	if offset > 0 && len(page) == 0 {
		err = tx.QueryRowContext(ctx, billingLedgerSectionsSQL+`
			SELECT count(*) FROM (SELECT 1 FROM marked GROUP BY section, is_charge) AS groups`, userID).Scan(&total)
		if err != nil {
			return nil, 0, mapDBError("count folded billing ledger", err)
		}
	}
	return page, total, nil
}
