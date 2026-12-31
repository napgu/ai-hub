package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	decimal "github.com/wsw/codex-gateway/internal/billing"
	"github.com/wsw/codex-gateway/internal/config"
)

type billingChannelCharge struct {
	fundingChannel
	AmountUSD string `json:"amount_usd"`
}

// Each hop resolves its own channel. Only the trusted seller-quota identity
// may operate without a live Key. A deleted or unknown Key must never inherit
// the default channel. Historical schema replays predate Key channels.
func requestBillingChannelTx(ctx context.Context, tx *sql.Tx, userID, keyID string, at time.Time) (*BillingChannel, bool, error) {
	var migrated bool
	if err := tx.QueryRowContext(ctx, `SELECT `+billingKeyChannelSchemaSQL).Scan(&migrated); err != nil {
		return nil, false, mapDBError("check key channel schema", err)
	}
	if !migrated {
		return nil, true, nil
	}
	var channelID string
	allowMember := true
	if keyID != "" {
		err := tx.QueryRowContext(ctx, `SELECT channel_id, allow_member_channel FROM api_keys
			WHERE id=$1 AND user_id=$2 FOR SHARE`, keyID, userID).Scan(&channelID, &allowMember)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `SELECT true FROM api_key_history
				WHERE id=$1 AND user_id=$2 AND key_prefix='plan-quota'`, keyID, userID).Scan(&allowMember)
		}
		if err != nil {
			return nil, false, mapDBError("resolve API key channel", err)
		}
	}
	c, err := requestUserChannelTx(ctx, tx, userID, channelID, at)
	if err != nil {
		return nil, false, err
	}
	return &c, allowMember, nil
}

// AllowsModel is the platform-side gate only. Tenant suppliers keep their
// own catalog and the internal governance model retains its zero price.
func (c *BillingChannel) AllowsModel(model string) bool {
	return c == nil || model == config.InternalGovernanceModel ||
		(c.Families[config.ModelFamilyOf(model)].Enabled && slices.Contains(c.ModelIDs, model))
}

// Old reservations use subscription period UUIDs as keys. New reservations
// use a single platform rate for every official source plus a separate
// member rate. The serving layer, not the first candidate, decides which
// one is applied at settlement.
func fundingChannelSnapshot(c *BillingChannel, model string, layers []fundingLayer) map[string]fundingChannel {
	channels := make(map[string]fundingChannel)
	if c == nil || model == config.InternalGovernanceModel {
		return channels
	}
	for _, layer := range layers {
		switch {
		case layer.layerKind() == FundingLayerSelf:
			continue
		case layer.tenant:
			channels["member"] = fundingChannel{ID: "member", Name: "成员渠道", Multiplier: "1"}
		default:
			family := c.Families[config.ModelFamilyOf(model)]
			price := fundingChannel{ID: c.ID, Name: c.Name, Multiplier: family.Multiplier}
			if family.RateCard != nil && family.RateCard.Applied {
				price.RateGrantID = family.RateCard.grantID
			}
			channels["platform"] = price
		}
	}
	return channels
}

func readFundingChannelSnapshot(ctx context.Context, tx *sql.Tx, requestID string) (map[string]fundingChannel, error) {
	present, err := billingChannelSchema(ctx, tx)
	if err != nil || !present {
		return nil, err
	}
	var body []byte
	if err := tx.QueryRowContext(ctx, `SELECT channel_snapshot FROM billing_reservations WHERE request_id=$1`, requestID).Scan(&body); err != nil {
		return nil, mapDBError("read billing channel snapshot", err)
	}
	var channels map[string]fundingChannel
	if err := json.Unmarshal(body, &channels); err != nil {
		return nil, fmt.Errorf("decode billing channel snapshot: %w", err)
	}
	return channels, nil
}

// debitBillingSource consumes part of the exact model-priced cost. A capped
// debit covers its allowance divided by the channel multiplier. A source
// that can pay its rounded charge covers the entire remaining cost.
func debitBillingSource(remaining *big.Rat, availableUSD string, channel fundingChannel) (string, error) {
	available, err := billingRat(availableUSD)
	if err != nil {
		return "", err
	}
	if available.Sign() == 0 {
		return available.FloatString(decimal.AmountScale), nil
	}
	multiplier := "1"
	if channel.ID != "" {
		multiplier, err = decimal.ParseMultiplier(channel.Multiplier)
		if err != nil {
			return "", fmt.Errorf("parse billing channel multiplier: %w", err)
		}
	}
	factor, _ := new(big.Rat).SetString(multiplier)
	due := new(big.Rat).Mul(remaining, factor)
	// At half the smallest ledger unit, the charge rounds up. Comparing
	// before rounding also allows a capped debit when the exact due exceeds
	// the range of a ledger amount.
	roundsAboveAvailable := new(big.Rat).Add(available, big.NewRat(1, 2_000_000_000_000))
	if due.Cmp(roundsAboveAvailable) < 0 {
		remaining.SetInt64(0)
		return decimal.RoundAmount(due)
	}
	covered := new(big.Rat).Quo(available, factor)
	remaining.Sub(remaining, covered)
	return available.FloatString(decimal.AmountScale), nil
}
