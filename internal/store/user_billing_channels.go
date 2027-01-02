package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrChannelRevoked is only for a credential already bound to a channel.
// A new selection must not distinguish unknown IDs from unauthorized ones.
var ErrChannelRevoked = errors.New("API key channel access revoked")

// k is the Key, or the identity for which a Key could be issued. A grant
// cannot make the channel public and a custom price never grants access.
const visibleBillingChannelSQL = `(c.visibility='public' OR (c.visibility='selected' AND EXISTS (
	SELECT 1 FROM billing_channel_members m WHERE m.channel_id=c.id AND m.user_id=k.user_id
)))`

const userChannelFromSQL = ` FROM billing_channels c CROSS JOIN (SELECT $1::uuid AS user_id) k `

const newKeyDefaultChannelSQL = `COALESCE(
	(SELECT d.channel_id FROM billing_channel_user_defaults d WHERE d.user_id=k.user_id),
	default_billing_channel_id())`

// Pin the administrative configuration while binding a Key. SHARE conflicts
// with the channel editor's SHARE ROW EXCLUSIVE, but permits concurrent key
// writes. Lock the user before the Key to serialize with app authorization.
// NO KEY UPDATE also permits the editor's existing actor foreign-key lock.
func lockKeyChannelOwnerTx(ctx context.Context, tx *sql.Tx, userID string, requireActive bool) error {
	if _, err := tx.ExecContext(ctx, `LOCK TABLE billing_channels IN SHARE MODE`); err != nil {
		return mapDBError("lock API key channel configuration", err)
	}
	return lockAPIKeyOwnerTx(ctx, tx, userID, requireActive)
}

func lockAPIKeyOwnerTx(ctx context.Context, tx *sql.Tx, userID string, requireActive bool) error {
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM users WHERE id=$1 FOR NO KEY UPDATE`, userID).Scan(&status); err != nil {
		return mapDBError("lock API key owner", err)
	}
	if status == StatusPending || (requireActive && status != StatusActive) {
		return fmt.Errorf("unavailable API key owner: %w", ErrConflict)
	}
	return nil
}

// Call after lockKeyChannelOwnerTx. Only an omitted ID may use a default.
func selectKeyChannelTx(ctx context.Context, tx *sql.Tx, userID, channelID string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT c.id`+userChannelFromSQL+`
		WHERE c.id=COALESCE($2::uuid,`+newKeyDefaultChannelSQL+`) AND `+visibleBillingChannelSQL,
		userID, valueOrNil(channelID)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidAPIKeyChannel
	}
	return id, mapDBError("select API key channel", err)
}

// Read grants, models, rates and overrides in the same statement. Use text
// throughout to preserve the full NUMERIC scale in the admission snapshot.
// Choose one grant per family before aggregation. Among equal prices the
// longest surviving grant gives the member the correct discount deadline.
const pricedUserChannelSQL = `, c.visibility,p.gpt::text,p.gemini::text,p.claude::text,
    (SELECT jsonb_object_agg(g.family, jsonb_build_object(
        'id',g.id,'multiplier',g.multiplier::text,'ends_at',g.ends_at))
     FROM (
       SELECT DISTINCT ON (family) family,id,multiplier,ends_at FROM channel_rate_grants
       WHERE user_id=k.user_id AND channel_id=c.id AND starts_at<=$2 AND ends_at>$2
       ORDER BY family,multiplier,ends_at DESC,id
     ) g)` +
	userChannelFromSQL + `LEFT JOIN billing_channel_user_multipliers p
	ON c.visibility='public' AND p.channel_id=c.id AND p.user_id=k.user_id
	WHERE ` + visibleBillingChannelSQL

func scanUserBillingChannel(row rowScanner) (BillingChannel, error) {
	var channel BillingChannel
	var body, grants []byte
	var prices [3]sql.NullString
	if err := row.Scan(&body, &channel.Visibility, &prices[0], &prices[1], &prices[2], &grants); err != nil {
		return BillingChannel{}, err
	}
	if err := json.Unmarshal(body, &channel); err != nil {
		return BillingChannel{}, err
	}
	for i, family := range billingChannelFamilies {
		if prices[i].Valid {
			setting := channel.Families[family]
			setting.PublicMultiplier, setting.Multiplier = setting.Multiplier, prices[i].String
			channel.Families[family] = setting
		}
	}
	if len(grants) != 0 {
		if err := channel.applyCardRates(grants); err != nil {
			return BillingChannel{}, err
		}
	}
	return channel, nil
}

// ChannelCardPrice is the member-visible price detail. The grant ID is
// internal to admission and settlement and never sent to a Key picker.
type ChannelCardPrice struct {
	Multiplier        string    `json:"multiplier"`
	RegularMultiplier string    `json:"regular_multiplier"`
	EndsAt            time.Time `json:"ends_at"`
	Applied           bool      `json:"applied"`
	grantID           string
}

func (channel *BillingChannel) applyCardRates(raw []byte) error {
	var active map[string]struct {
		ID         string    `json:"id"`
		Multiplier string    `json:"multiplier"`
		EndsAt     time.Time `json:"ends_at"`
	}
	if err := json.Unmarshal(raw, &active); err != nil {
		return err
	}
	for family, grant := range active {
		price := channel.Families[family]
		effective, applied, err := rateWithCard(price.Multiplier, grant.Multiplier)
		if err != nil {
			return err
		}
		price.RateCard = &ChannelCardPrice{
			Multiplier: grant.Multiplier, RegularMultiplier: price.Multiplier,
			EndsAt: grant.EndsAt.UTC(), Applied: applied, grantID: grant.ID,
		}
		price.Multiplier = effective
		channel.Families[family] = price
	}
	return nil
}

// The member projection deliberately omits supplier IDs and all other users'
// grants and rates. is_default is the viewer's choice for newly issued Keys.
const listUserBillingChannelsSQL = `SELECT ` + billingChannelModelsJSON +
	` || jsonb_build_object('is_default',c.id=` + newKeyDefaultChannelSQL + `)` + pricedUserChannelSQL

func (s *Store) ListUserBillingChannels(ctx context.Context, userID string) ([]BillingChannel, error) {
	if !validUUIDText(userID) {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, listUserBillingChannelsSQL+` ORDER BY c.visibility='selected' DESC,c.name,c.id`, userID, s.now().UTC())
	if err != nil {
		return nil, mapDBError("list user channels", err)
	}
	defer rows.Close()
	channels := []BillingChannel{}
	for rows.Next() {
		channel, err := scanUserBillingChannel(rows)
		if err != nil {
			return nil, mapDBError("scan user channel", err)
		}
		channels = append(channels, channel)
	}
	return channels, mapDBError("iterate user channels", rows.Err())
}

func newKeyPromotionChannelTx(ctx context.Context, tx *sql.Tx, userID string, at time.Time) (BillingChannel, error) {
	return scanUserBillingChannel(tx.QueryRowContext(ctx, listUserBillingChannelsSQL+` AND c.id=`+newKeyDefaultChannelSQL, userID, at))
}

// An internal seller-quota hop has no physical Key. It always takes the
// site-wide default with the seller's own price, never their new-Key default.
func requestUserChannelTx(ctx context.Context, tx *sql.Tx, userID, channelID string, at time.Time) (BillingChannel, error) {
	channel, err := scanUserBillingChannel(tx.QueryRowContext(ctx, `SELECT `+billingChannelDetailsJSON+
		pricedUserChannelSQL+` AND c.id=COALESCE($3::uuid,default_billing_channel_id())`, userID, at, valueOrNil(channelID)))
	if errors.Is(err, sql.ErrNoRows) && channelID != "" {
		return BillingChannel{}, ErrChannelRevoked
	}
	return channel, mapDBError("read user request channel", err)
}
