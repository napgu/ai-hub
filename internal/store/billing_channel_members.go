package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/billing"
)

// An omitted Access on an older write preserves the complete existing policy.
// An explicit selected policy with no members grants access to nobody.
type BillingChannelAccess struct {
	Visibility        string                           `json:"visibility,omitempty"`
	MemberIDs         []string                         `json:"member_ids,omitzero"`
	DefaultUserIDs    []string                         `json:"default_user_ids,omitzero"`
	MemberMultipliers []BillingChannelMemberMultiplier `json:"member_multipliers,omitzero"`
}

type BillingChannelMemberMultiplier struct {
	UserID string `json:"user_id"`
	GPT    string `json:"gpt,omitempty"`
	Gemini string `json:"gemini,omitempty"`
	Claude string `json:"claude,omitempty"`
}

// Only Owner reads and the immutable channel_write snapshot include user lists.
// Never join these projections into a member response or admission.
const adminChannelJSON = billingChannelDetailsJSON + ` || jsonb_build_object(
    'visibility',c.visibility,
    'member_ids',ARRAY(SELECT m.user_id FROM billing_channel_members m WHERE m.channel_id=c.id ORDER BY m.user_id),
    'default_user_ids',ARRAY(SELECT d.user_id FROM billing_channel_user_defaults d WHERE d.channel_id=c.id ORDER BY d.user_id),
    'member_multipliers',ARRAY(SELECT jsonb_strip_nulls(jsonb_build_object(
        'user_id',p.user_id,'gpt',trim_scale(p.gpt)::text,'gemini',trim_scale(p.gemini)::text,'claude',trim_scale(p.claude)::text))
        FROM billing_channel_user_multipliers p WHERE p.channel_id=c.id ORDER BY p.user_id))`

// Counts are a preview for revocations, separate from saved channel policy.
const channelKeyCountsJSON = `jsonb_build_object('key_counts',COALESCE((
    SELECT jsonb_object_agg(k.user_id,k.n) FROM (
        SELECT user_id, count(*) n FROM api_keys WHERE channel_id=c.id GROUP BY user_id
    ) k),'{}'::jsonb))`

func readAdminChannelTx(ctx context.Context, tx *sql.Tx, id string) (BillingChannel, error) {
	channel, err := scanBillingChannel(tx.QueryRowContext(ctx, `SELECT `+adminChannelJSON+` FROM billing_channels c WHERE c.id=$1`, id))
	return channel, mapDBError("read administrative billing channel", err)
}

func normalizeChannelAccess(a BillingChannelAccess) (BillingChannelAccess, error) {
	if (a.Visibility != "public" && a.Visibility != "selected") ||
		(a.Visibility == "public" && len(a.MemberIDs) > 0) ||
		(a.Visibility == "selected" && len(a.MemberMultipliers) > 0) {
		return a, fmt.Errorf("%w: inconsistent channel visibility and assignments", ErrInvalid)
	}
	a.MemberIDs = slices.Clone(a.MemberIDs)
	a.DefaultUserIDs = slices.Clone(a.DefaultUserIDs)
	for _, ids := range [][]string{a.MemberIDs, a.DefaultUserIDs} {
		slices.Sort(ids)
		for i, id := range ids {
			if !validUUIDText(id) || i > 0 && ids[i-1] == id {
				return a, fmt.Errorf("%w: duplicate or invalid channel user", ErrInvalid)
			}
		}
	}
	if a.Visibility == "selected" {
		for _, id := range a.DefaultUserIDs {
			if _, ok := slices.BinarySearch(a.MemberIDs, id); !ok {
				return a, fmt.Errorf("%w: default channel unavailable to user", ErrInvalid)
			}
		}
	}
	a.MemberMultipliers = slices.Clone(a.MemberMultipliers)
	slices.SortFunc(a.MemberMultipliers, func(l, r BillingChannelMemberMultiplier) int { return strings.Compare(l.UserID, r.UserID) })
	for i := range a.MemberMultipliers {
		m := &a.MemberMultipliers[i]
		if !validUUIDText(m.UserID) || i > 0 && a.MemberMultipliers[i-1].UserID == m.UserID ||
			m.GPT == "" && m.Gemini == "" && m.Claude == "" {
			return a, fmt.Errorf("%w: invalid channel multiplier assignment", ErrInvalid)
		}
		for _, value := range []*string{&m.GPT, &m.Gemini, &m.Claude} {
			if *value != "" {
				v, err := billing.ParseMultiplier(*value)
				if err != nil {
					return a, fmt.Errorf("%w: invalid member channel multiplier", ErrInvalid)
				}
				*value = v
			}
		}
	}
	return a, nil
}

// All channel writers hold lockBillingChannelsTx. Validate the union once,
// keeping the users stable across all three replacements. NO KEY UPDATE
// permits the FK locks taken by concurrent audit writes.
func saveChannelAccessTx(ctx context.Context, tx *sql.Tx, channelID string, a BillingChannelAccess) error {
	ids := slices.Concat(a.MemberIDs, a.DefaultUserIDs)
	for _, m := range a.MemberMultipliers {
		ids = append(ids, m.UserID)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > 0 {
		var found int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (
            SELECT id FROM users WHERE status<>'pending' AND id IN (SELECT unnest($1::text[])::uuid)
            ORDER BY id FOR NO KEY UPDATE
        ) locked`, ids).Scan(&found); err != nil {
			return mapDBError("lock channel users", err)
		}
		if found != len(ids) {
			return fmt.Errorf("%w: channel user unavailable", ErrConflict)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM billing_channel_members WHERE channel_id=$1`, channelID); err != nil {
		return mapDBError("clear channel members", err)
	}
	if len(a.MemberIDs) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO billing_channel_members(channel_id,user_id)
            SELECT $1,unnest($2::text[])::uuid`, channelID, a.MemberIDs); err != nil {
			return mapDBError("set channel members", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM billing_channel_user_multipliers WHERE channel_id=$1`, channelID); err != nil {
		return mapDBError("clear channel member rates", err)
	}
	if len(a.MemberMultipliers) > 0 {
		data, err := json.Marshal(a.MemberMultipliers)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO billing_channel_user_multipliers(channel_id,user_id,gpt,gemini,claude)
            SELECT $1,user_id,gpt,gemini,claude FROM jsonb_to_recordset($2::jsonb)
            AS p(user_id uuid,gpt numeric,gemini numeric,claude numeric)`, channelID, data); err != nil {
			return mapDBError("set channel member rates", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM billing_channel_user_defaults WHERE channel_id=$1`, channelID); err != nil {
		return mapDBError("clear channel defaults", err)
	}
	if len(a.DefaultUserIDs) > 0 {
		// Invalidate any open editor for a channel that loses a personal default.
		if _, err := tx.ExecContext(ctx, `UPDATE billing_channels SET revision=revision+1 WHERE id IN
            (SELECT channel_id FROM billing_channel_user_defaults WHERE user_id IN (SELECT unnest($1::text[])::uuid))`, a.DefaultUserIDs); err != nil {
			return mapDBError("invalidate previous channel defaults", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO billing_channel_user_defaults(channel_id,user_id)
            SELECT $1,unnest($2::text[])::uuid
            ON CONFLICT (user_id) DO UPDATE SET channel_id=excluded.channel_id`, channelID, a.DefaultUserIDs); err != nil {
			return mapDBError("set channel defaults", err)
		}
	}
	return nil
}

var ErrChannelRevocationsChanged = fmt.Errorf("channel revocation count changed: %w", ErrConflict)

// Members may create or move Keys while the Owner reviews an edit. Compare
// only the bindings about to lose access, under the same lock as the write.
func checkChannelRevocationsTx(ctx context.Context, tx *sql.Tx, id string, allowed []string, expected map[string]int) error {
	rows, err := tx.QueryContext(ctx, `SELECT k.user_id,count(*)
        FROM api_keys k JOIN billing_channels c ON c.id=k.channel_id
        WHERE c.id=$1 AND `+visibleBillingChannelSQL+`
        AND k.user_id NOT IN (SELECT unnest($2::text[])::uuid)
        GROUP BY k.user_id`, id, allowed)
	if err != nil {
		return mapDBError("check revoked channel bindings", err)
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var uid string
		var count int
		if err := rows.Scan(&uid, &count); err != nil {
			return mapDBError("read revoked channel bindings", err)
		}
		counts[uid] = count
	}
	if err := rows.Err(); err != nil {
		return mapDBError("list revoked channel bindings", err)
	}
	if !maps.Equal(expected, counts) {
		return ErrChannelRevocationsChanged
	}
	return nil
}
