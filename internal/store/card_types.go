package store

import "time"

type CardBenefit struct {
	Kind         string            `json:"kind"` // GIFT, TOPUP, SUB, RATE
	GugaAmount   string            `json:"guga_amount,omitempty"`
	CNYAmount    string            `json:"cny_amount,omitempty"`
	GugaPerCNY   string            `json:"guga_per_cny,omitempty"`
	Name         string            `json:"name,omitempty"`
	PeriodDays   int               `json:"period_days,omitempty"`
	PeriodCount  int               `json:"period_count,omitempty"`
	AllowanceUSD string            `json:"allowance_usd,omitempty"`
	ModelIDs     []string          `json:"model_ids,omitempty"`
	ChannelID    string            `json:"channel_id,omitempty"`
	ChannelName  string            `json:"channel_name,omitempty"`
	Rates        map[string]string `json:"rates,omitempty"`
	DurationDays int               `json:"duration_days,omitempty"`
}

type UserCard struct {
	ID         string      `json:"id"`
	ItemID     string      `json:"-"`
	UserID     string      `json:"-"`
	Source     string      `json:"source"` // code, direct, draw
	Benefit    CardBenefit `json:"benefit"`
	ReceivedAt time.Time   `json:"received_at"`
	ExpiresAt  *time.Time  `json:"expires_at"`
	UsedAt     *time.Time  `json:"used_at,omitempty"`
	Result     *CardResult `json:"result,omitempty"`
}

type CardResult struct {
	LedgerID       int64             `json:"ledger_id,omitempty"`
	BalanceAfter   string            `json:"balance_after,omitempty"`
	SubscriptionID string            `json:"subscription_id,omitempty"`
	EndsAt         *time.Time        `json:"ends_at,omitempty"`
	Rates          map[string]string `json:"rates,omitempty"`
}
type CardPreview struct {
	Card          UserCard          `json:"card"`
	QuoteToken    string            `json:"quote_token"`
	BalanceBefore string            `json:"balance_before,omitempty"`
	BalanceAfter  string            `json:"balance_after,omitempty"`
	CurrentRates  map[string]string `json:"current_rates,omitempty"`
	Rates         map[string]string `json:"rates,omitempty"`
	ConflictUntil *time.Time        `json:"conflict_until,omitempty"`
	Warnings      []string          `json:"warnings,omitempty"`
	Blocked       string            `json:"blocked,omitempty"` // user-facing Chinese
}
