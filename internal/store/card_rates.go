package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
	"github.com/wsw/codex-gateway/internal/config"
)

// Issuance, redemption and activation must all serialize with deletion
// and access edits. Acquire before locking user rows, as in Key creation.
func lockCardChannelsTx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `LOCK TABLE billing_channels IN SHARE MODE`)
	return mapDBError("lock channels for rate card", err)
}

func validateCardChannelTx(ctx context.Context, tx *sql.Tx, userID, channelID string) error {
	if !validUUIDText(userID) || !validUUIDText(channelID) {
		return ErrInvalid
	}
	if err := lockCardChannelsTx(ctx, tx); err != nil {
		return err
	}
	if _, err := selectKeyChannelTx(ctx, tx, userID, channelID); err != nil {
		if errors.Is(err, ErrInvalidAPIKeyChannel) {
			return ErrInvalid
		}
		return err
	}
	return nil
}

func normalizeCardRates(b CardBenefit) (CardBenefit, error) {
	if b.Kind != "RATE" || !validUUIDText(b.ChannelID) || b.DurationDays < 1 || b.DurationDays > 36500 ||
		len(b.Rates) == 0 || len(b.Rates) > len(billingChannelFamilies) {
		return CardBenefit{}, ErrInvalid
	}
	rates := make(map[string]string, len(b.Rates))
	for family, rate := range b.Rates {
		value, err := billing.ParseMultiplier(rate)
		if err != nil || !slices.Contains(billingChannelFamilies[:], family) {
			return CardBenefit{}, ErrInvalid
		}
		rates[family] = value
	}
	return CardBenefit{Kind: "RATE", ChannelID: b.ChannelID, DurationDays: b.DurationDays, Rates: rates}, nil
}

func rateFamilyAvailable(channel BillingChannel, family string) bool {
	return channel.Families[family].Enabled && slices.ContainsFunc(channel.ModelIDs, func(model string) bool {
		return config.ModelFamilyOf(model) == family
	})
}

func normalizeRateBenefitTx(ctx context.Context, tx *sql.Tx, b CardBenefit) (CardBenefit, error) {
	normalized, err := normalizeCardRates(b)
	if err != nil {
		return CardBenefit{}, err
	}
	if err := lockCardChannelsTx(ctx, tx); err != nil {
		return CardBenefit{}, err
	}
	channel, err := scanBillingChannel(tx.QueryRowContext(ctx, `SELECT `+billingChannelModelsJSON+` FROM billing_channels c WHERE c.id=$1`, normalized.ChannelID))
	if errors.Is(err, sql.ErrNoRows) {
		return CardBenefit{}, ErrInvalid
	}
	if err != nil {
		return CardBenefit{}, mapDBError("read channel for rate card", err)
	}
	for family := range normalized.Rates {
		if !rateFamilyAvailable(channel, family) {
			return CardBenefit{}, ErrInvalid
		}
	}
	normalized.ChannelID, normalized.ChannelName = channel.ID, channel.Name
	return normalized, nil
}

// Compare exact multipliers without converting to floating point. A tie
// stays with the regular price so we don't attribute it to a card.
func rateWithCard(regular, offered string) (string, bool, error) {
	base, err := billingRat(regular)
	if err != nil || base.Sign() <= 0 {
		return "", false, ErrInvalid
	}
	card, err := billingRat(offered)
	if err != nil || card.Sign() <= 0 {
		return "", false, ErrInvalid
	}
	if card.Cmp(base) < 0 {
		return offered, true, nil
	}
	return regular, false, nil
}

// Called under the channel and billing account locks when previewing and immediately
// before applying. Check the entire proposed window: a concurrent activation
// might already have committed with a slightly later request timestamp.
func previewRateBenefitTx(ctx context.Context, tx *sql.Tx, userID string, preview *CardPreview, at time.Time) error {
	benefit, err := normalizeCardRates(preview.Card.Benefit)
	if err != nil {
		return err
	}
	channel, err := requestUserChannelTx(ctx, tx, userID, benefit.ChannelID, at)
	if errors.Is(err, ErrChannelRevoked) {
		preview.Blocked = "当前没有此渠道的使用权限，倍率卡不会授予访问权。"
		return nil
	}
	if err != nil {
		return err
	}
	currentRates := make(map[string]string, len(benefit.Rates))
	offeredRates := make(map[string]string, len(benefit.Rates))
	var families []string
	improved := false
	for _, f := range config.ModelFamilies() {
		offer, ok := benefit.Rates[f.ID]
		if !ok {
			continue
		}
		if !rateFamilyAvailable(channel, f.ID) {
			preview.Blocked = fmt.Sprintf("该渠道暂未开放 %s 模型，请稍后再使用。", f.Group)
			return nil
		}
		current := channel.Families[f.ID].Multiplier
		effective, lower, err := rateWithCard(current, offer)
		if err != nil {
			return err
		}
		currentRates[f.ID], offeredRates[f.ID] = current, effective
		improved = improved || lower
		families = append(families, f.ID)
	}
	preview.CurrentRates, preview.Rates = currentRates, offeredRates
	endsAt := at.UTC().AddDate(0, 0, benefit.DurationDays)
	var conflict sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT max(ends_at) FROM channel_rate_grants
        WHERE user_id=$1 AND channel_id=$2 AND family=ANY($3::text[])
        AND ends_at>$4 AND starts_at<$5`, userID, benefit.ChannelID, families, at, endsAt).Scan(&conflict); err != nil {
		return mapDBError("check overlapping channel rates", err)
	}
	if conflict.Valid {
		until := conflict.Time.UTC()
		preview.ConflictUntil = &until
		preview.Blocked = "已有倍率卡覆盖所选模型，请在现有权益到期后再使用。"
	} else if !improved {
		preview.Blocked = "当前倍率已等于或低于卡面倍率，建议保留此卡。"
	}
	return nil
}

func applyRateBenefitTx(ctx context.Context, tx *sql.Tx, userID string, preview CardPreview, at time.Time) (CardResult, error) {
	benefit := preview.Card.Benefit
	if preview.Blocked != "" || preview.ConflictUntil != nil || len(preview.Rates) == 0 || len(preview.Rates) != len(benefit.Rates) {
		return CardResult{}, ErrConflict
	}
	endsAt := at.UTC().AddDate(0, 0, benefit.DurationDays)
	// Store the promised rates, including any temporarily superseded by a
	// lower personal rate. Admission always compares against the live price.
	rates, err := json.Marshal(benefit.Rates)
	if err != nil {
		return CardResult{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO channel_rate_grants(card_id,user_id,channel_id,family,multiplier,starts_at,ends_at)
        SELECT $1,$2,$3,key,value::numeric,$4,$5 FROM jsonb_each_text($6::jsonb)`,
		preview.Card.ID, userID, benefit.ChannelID, at, endsAt, rates); err != nil {
		return CardResult{}, mapDBError("activate channel rate card", err)
	}
	return CardResult{EndsAt: &endsAt, Rates: preview.Rates}, nil
}

// ChannelCardUsage is an Owner-only deletion preview. The same projection
// must be checked again under the channel editor's lock on DELETE.
type ChannelCardUsage struct {
	Codes   int `json:"codes"`
	Cards   int `json:"cards"`
	Pending int `json:"pending"`
	Active  int `json:"active"`
}

func (usage ChannelCardUsage) HasOutstanding() bool {
	return usage.Codes+usage.Cards+usage.Pending+usage.Active > 0
}

const channelCardUsageSQL = `(SELECT jsonb_build_object(
    'codes', count(rc.id) FILTER (WHERE rc.claimed_at IS NULL AND rc.revoked_at IS NULL
        AND (rc.expires_at IS NULL OR rc.expires_at>$1)),
    'cards', count(uc.id) FILTER (WHERE uc.used_at IS NULL AND (uc.expires_at IS NULL OR uc.expires_at>$1)),
    'pending', count(*) FILTER (WHERE b.delivery_mode='direct' AND i.status='pending'
        AND (b.card_expires_at IS NULL OR b.card_expires_at>$1)),
    'active', (SELECT count(DISTINCT g.card_id) FROM channel_rate_grants g
        WHERE g.channel_id=c.id AND g.ends_at>$1)
    )
    FROM redemption_batches b JOIN redemption_items i ON i.batch_id=b.id
    LEFT JOIN redemption_codes rc ON rc.item_id=i.id AND rc.replaced_at IS NULL
    LEFT JOIN user_cards uc ON uc.item_id=i.id AND uc.replaced_at IS NULL
    WHERE b.benefit->>'kind'='RATE' AND b.benefit->>'channel_id'=c.id::text)`

var ErrChannelCardsInUse = fmt.Errorf("outstanding channel rate cards: %w", ErrBillingChannelInUse)

func checkChannelCardUsageTx(ctx context.Context, tx *sql.Tx, channelID string, at time.Time) error {
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT `+channelCardUsageSQL+` FROM billing_channels c WHERE c.id=$2`, at, channelID).Scan(&raw); err != nil {
		return mapDBError("check outstanding channel rate cards", err)
	}
	var usage ChannelCardUsage
	if err := json.Unmarshal(raw, &usage); err != nil {
		return err
	}
	if usage.HasOutstanding() {
		return ErrChannelCardsInUse
	}
	return nil
}
