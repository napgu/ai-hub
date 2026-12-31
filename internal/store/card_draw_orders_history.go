package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

type DrawResult struct {
	Position int      `json:"position"`
	Tier     int      `json:"tier"`
	TierName string   `json:"tier_name"`
	Card     UserCard `json:"card"`
}

type DrawOrder struct {
	ID           string       `json:"id"`
	OperationID  string       `json:"operation_id"`
	Version      string       `json:"version"`
	UserID       string       `json:"user_id"`
	Username     string       `json:"username,omitempty"`
	Name         string       `json:"name"`
	Count        int          `json:"count"`
	Total        string       `json:"total"`
	BalanceAfter string       `json:"balance_after"`
	CreatedAt    time.Time    `json:"created_at"`
	Guaranteed   bool         `json:"guaranteed"`
	Highlight    int          `json:"highlight"`
	Results      []DrawResult `json:"results"`
}

type DrawOrderList struct {
	Orders     []DrawOrder `json:"orders"`
	Total      int         `json:"total"`
	Draws      int         `json:"draws"`
	Guarantees int         `json:"guarantees"`
	Spent      string      `json:"spent"`
}

// DrawOrderFilter always includes the authenticated user ID for personal
// queries. Only the Owner's history handler may request all users.
type DrawOrderFilter struct {
	UserID      string
	OperationID string
	Version     string
}

const drawOrderFilter = ` FROM card_draw_orders
    WHERE ($1::uuid IS NULL OR user_id=$1) AND ($2::uuid IS NULL OR operation_id=$2)
      AND ($3::uuid IS NULL OR version_id=$3)`

// A receipt always shows the original card and expiry. The wallet alone
// reflects later use, expiry and replacement. Page orders before joining
// their items so a ten-draw never straddles pages.
func readDrawOrdersTx(ctx context.Context, tx *sql.Tx, filter DrawOrderFilter, limit, offset int) ([]DrawOrder, error) {
	rows, err := tx.QueryContext(ctx, `WITH page AS (
        SELECT *`+drawOrderFilter+` ORDER BY created_at DESC,id DESC LIMIT $4 OFFSET $5
    )
    SELECT o.id,o.operation_id,o.version_id,o.user_id,CASE WHEN $1::uuid IS NULL THEN u.username ELSE '' END,
        o.pool_name,o.draw_count,trim_scale(o.total)::text,o.balance_after::text,o.created_at,o.guaranteed,o.highlight,
        i.position,i.tier,i.tier_name,c.id,c.item_id,c.source,c.benefit,c.received_at,c.expires_at
    FROM page o JOIN users u ON u.id=o.user_id
    JOIN card_draw_items i ON i.order_id=o.id JOIN user_cards c ON c.id=i.card_id
    ORDER BY o.created_at DESC,o.id DESC,i.position`, valueOrNil(filter.UserID), valueOrNil(filter.OperationID), valueOrNil(filter.Version), limit, offset)
	if err != nil {
		return nil, mapDBError("list draw orders", err)
	}
	defer rows.Close()
	out := []DrawOrder{}
	for rows.Next() {
		var o DrawOrder
		var result DrawResult
		card := &result.Card
		var body []byte
		if err := rows.Scan(&o.ID, &o.OperationID, &o.Version, &o.UserID, &o.Username,
			&o.Name, &o.Count, &o.Total, &o.BalanceAfter, &o.CreatedAt, &o.Guaranteed, &o.Highlight,
			&result.Position, &result.Tier, &result.TierName, &card.ID, &card.ItemID, &card.Source, &body, &card.ReceivedAt, &card.ExpiresAt); err != nil {
			return nil, mapDBError("read draw receipt", err)
		}
		card.UserID = o.UserID
		// pgx returns timestamptz in the process timezone. The initial
		// response and every replay must serialize exactly the same instants.
		o.CreatedAt = o.CreatedAt.UTC()
		card.ReceivedAt = card.ReceivedAt.UTC()
		if card.ExpiresAt != nil {
			expires := card.ExpiresAt.UTC()
			card.ExpiresAt = &expires
		}
		if err := json.Unmarshal(body, &card.Benefit); err != nil {
			return nil, fmt.Errorf("read draw award: %w", err)
		}
		if len(out) == 0 || out[len(out)-1].ID != o.ID {
			out = append(out, o)
		}
		current := &out[len(out)-1]
		current.Results = append(current.Results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError("iterate draw receipts", err)
	}
	for _, order := range out {
		if len(order.Results) != order.Count {
			return nil, fmt.Errorf("incomplete draw receipt: %w", ErrConflict)
		}
	}
	return out, nil
}

func (s *Store) ListDrawOrders(ctx context.Context, filter DrawOrderFilter, limit, offset int) (DrawOrderList, error) {
	var out DrawOrderList
	if !validCardPage(limit, offset) {
		return out, ErrInvalid
	}
	for _, id := range []string{filter.UserID, filter.OperationID, filter.Version} {
		if id != "" && !validUUIDText(id) {
			return out, ErrInvalid
		}
	}
	err := s.withTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(draw_count),0),
			count(*) FILTER (WHERE guaranteed),trim_scale(coalesce(sum(total),0))::text`+drawOrderFilter,
			valueOrNil(filter.UserID), valueOrNil(filter.OperationID), valueOrNil(filter.Version)).
			Scan(&out.Total, &out.Draws, &out.Guarantees, &out.Spent); err != nil {
			return mapDBError("count draw orders", err)
		}
		var err error
		out.Orders, err = readDrawOrdersTx(ctx, tx, filter, limit, offset)
		return err
	})
	return out, err
}
