package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type UserCardList struct {
	Cards  []UserCard     `json:"cards"`
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts"`
}

const userCardSelect = `SELECT c.id,c.item_id,c.user_id,c.source,c.benefit,c.received_at,c.expires_at,c.used_at,u.result
 FROM user_cards c LEFT JOIN card_uses u ON u.card_id=c.id `

func scanUserCard(row rowScanner) (UserCard, error) {
	var c UserCard
	var benefit, result []byte
	if err := row.Scan(&c.ID, &c.ItemID, &c.UserID, &c.Source, &benefit, &c.ReceivedAt, &c.ExpiresAt, &c.UsedAt, &result); err != nil {
		return c, mapDBError("read user card", err)
	}
	if err := json.Unmarshal(benefit, &c.Benefit); err != nil {
		return c, err
	}
	if len(result) != 0 {
		if err := json.Unmarshal(result, &c.Result); err != nil {
			return c, err
		}
	}
	return c, nil
}

// Lock allocations in deterministic order before the cards, matching
// reissue. A subsequent statement sees any newly committed receipts.
func lockUserCardsTx(ctx context.Context, tx *sql.Tx, userID string, ids []string) (map[string]UserCard, error) {
	if _, err := tx.ExecContext(ctx, `SELECT i.id FROM redemption_items i JOIN user_cards c ON c.item_id=i.id
 WHERE c.id=ANY($1::uuid[]) AND c.user_id=$2 ORDER BY i.id FOR UPDATE OF i`, ids, userID); err != nil {
		return nil, mapDBError("lock card items", err)
	}
	rows, err := tx.QueryContext(ctx, userCardSelect+`WHERE c.id=ANY($1::uuid[]) AND c.user_id=$2
 AND c.replaced_at IS NULL AND c.wallet_deleted_at IS NULL ORDER BY c.id FOR UPDATE OF c`, ids, userID)
	if err != nil {
		return nil, mapDBError("lock cards", err)
	}
	defer rows.Close()
	cards := make(map[string]UserCard, len(ids))
	for rows.Next() {
		c, err := scanUserCard(rows)
		if err != nil {
			return nil, err
		}
		cards[c.ID] = c
	}
	return cards, mapDBError("read locked cards", rows.Err())
}

func validCardPage(limit, offset int) bool { return limit >= 1 && limit <= 100 && offset >= 0 }

type CardFilter struct {
	Status string
	Kind   string
	Sort   string
	Order  string
}

// Always use fixed expressions and directions. Money is numeric within a
// currency and incomparable values (including permanent terms) sort last.
func (f CardFilter) orderBy() (string, error) {
	direction := " ASC NULLS LAST"
	switch f.Order {
	case "", "asc":
	case "desc":
		direction = " DESC NULLS LAST"
	default:
		return "", ErrInvalid
	}
	var expr string
	switch f.Sort {
	case "":
		return `CASE WHEN $4='available' THEN c.expires_at END ASC NULLS LAST,
 CASE WHEN $4='expired' THEN c.expires_at END DESC, c.used_at DESC,c.received_at DESC,c.id`, nil
	case "amount":
		expr = `CASE WHEN c.benefit ? 'guga_amount' THEN 0 WHEN c.benefit ? 'allowance_usd' THEN 1 ELSE 2 END,
 COALESCE(c.benefit->>'guga_amount', c.benefit->>'allowance_usd')::numeric`
	case "duration":
		expr = `COALESCE(c.benefit->>'period_days', c.benefit->>'duration_days')::integer`
	case "expiry":
		expr = `CASE WHEN c.used_at IS NULL THEN c.expires_at ELSE (u.result->>'ends_at')::timestamptz END`
	case "received":
		expr = "c.received_at"
	default:
		return "", ErrInvalid
	}
	return expr + direction + ", c.id", nil
}

func (s *Store) ListUserCards(ctx context.Context, userID, status string, limit, offset int) (UserCardList, error) {
	return s.FilterUserCards(ctx, userID, CardFilter{Status: status}, limit, offset)
}

func (s *Store) FilterUserCards(ctx context.Context, userID string, filter CardFilter, limit, offset int) (UserCardList, error) {
	out := UserCardList{Cards: []UserCard{}, Counts: map[string]int{"available": 0, "used": 0, "expired": 0}}
	if filter.Status == "" {
		filter.Status = "available"
	}
	if _, ok := out.Counts[filter.Status]; !ok || !validUUIDText(userID) || !validCardPage(limit, offset) {
		return out, ErrInvalid
	}
	switch filter.Kind {
	case "", "GIFT", "TOPUP", "SUB", "RATE":
	default:
		return out, ErrInvalid
	}
	order, err := filter.orderBy()
	if err != nil {
		return out, err
	}
	const where = ` WHERE c.user_id=$1 AND c.replaced_at IS NULL AND c.wallet_deleted_at IS NULL
 AND ($3='' OR c.benefit->>'kind'=$3) `
	const state = ` CASE WHEN c.used_at IS NOT NULL THEN 'used' WHEN c.expires_at<=$2 THEN 'expired' ELSE 'available' END `
	now := s.now().UTC()
	err = s.withTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		var available, used, expired int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE state='available'),count(*) FILTER(WHERE state='used'),count(*) FILTER(WHERE state='expired')
 FROM (SELECT `+state+` AS state FROM user_cards c `+where+`) AS counts`, userID, now, filter.Kind).Scan(&available, &used, &expired)
		if err != nil {
			return mapDBError("count user cards", err)
		}
		out.Counts["available"], out.Counts["used"], out.Counts["expired"] = available, used, expired
		out.Total = out.Counts[filter.Status]
		rows, err := tx.QueryContext(ctx, userCardSelect+where+`AND `+state+`=$4
 ORDER BY `+order+` LIMIT $5 OFFSET $6`, userID, now, filter.Kind, filter.Status, limit, offset)
		if err != nil {
			return mapDBError("list user cards", err)
		}
		defer rows.Close()
		for rows.Next() {
			card, err := scanUserCard(rows)
			if err != nil {
				return err
			}
			out.Cards = append(out.Cards, card)
		}
		return rows.Err()
	})
	return out, err
}

type RedemptionBatch struct {
	ID           string      `json:"id"`
	OperationID  string      `json:"operation_id"`
	Reason       string      `json:"reason"`
	DeliveryMode string      `json:"delivery_mode"`
	Total        int         `json:"total"`
	CardsPerUser int         `json:"cards_per_user"`
	ReceiptRef   string      `json:"receipt_ref,omitempty"`
	Benefit      CardBenefit `json:"benefit"`
	CardTerms
	CreatedAt      time.Time      `json:"created_at"`
	Counts         map[string]int `json:"counts"`
	TotalCNY       string         `json:"total_cny,omitempty"`
	CreditedCNY    string         `json:"credited_cny,omitempty"`
	OutstandingCNY string         `json:"outstanding_cny,omitempty"`
}

type RedemptionItem struct {
	ID            string     `json:"id"`
	Sequence      int        `json:"sequence"`
	Status        string     `json:"status"`
	Username      string     `json:"username,omitempty"`
	CardID        string     `json:"card_id,omitempty"`
	CardExpiresAt *time.Time `json:"card_expires_at,omitempty"`
	CardValidDays int        `json:"card_valid_days,omitempty"`
	CodeID        string     `json:"code_id,omitempty"`
	CodeHint      string     `json:"code_hint,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	UsedAt        *time.Time `json:"used_at,omitempty"`
	Failure       string     `json:"failure,omitempty"`
}

type RedemptionBatchList struct {
	Batches []RedemptionBatch `json:"batches"`
	Total   int               `json:"total"`
}
type RedemptionItemList struct {
	Batch RedemptionBatch  `json:"batch"`
	Items []RedemptionItem `json:"items"`
	Total int              `json:"total"`
}

// Counts and detail use the same projection. Expiry is evaluated at read
// time and doesn't depend on a maintenance job or a browser clock.
const itemState = ` CASE WHEN i.status<>'issued' THEN i.status
 WHEN c.used_at IS NOT NULL THEN 'used'
 WHEN c.expires_at<=$1 THEN 'expired'
 WHEN c.id IS NOT NULL THEN 'available'
 WHEN k.revoked_at IS NOT NULL THEN 'revoked'
 WHEN k.expires_at<=$1 THEN 'code_expired' ELSE 'unclaimed' END `
const itemJoin = ` FROM redemption_items i
 LEFT JOIN redemption_codes k ON k.item_id=i.id AND k.replaced_at IS NULL
 LEFT JOIN user_cards c ON c.item_id=i.id AND c.replaced_at IS NULL `

const batchSelect = `SELECT b.id,b.operation_id,b.reason,b.delivery_mode,b.total,b.cards_per_user,coalesce(b.receipt_ref,''),b.benefit,
 b.code_expires_at,b.card_expires_at,b.card_valid_days,b.created_at,coalesce(b.total_cny::text,''),
 (SELECT jsonb_object_agg(name,n) FROM (SELECT ` + itemState + ` AS name,count(*) AS n ` + itemJoin + ` WHERE i.batch_id=b.id GROUP BY 1) v),
 COALESCE((SELECT sum(a.cny_amount) FROM recharge_allocations a JOIN redemption_items it ON it.id=a.item_id
 JOIN card_uses u ON u.item_id=it.id WHERE it.batch_id=b.id),0)::text
 FROM redemption_batches b `

func scanCardBatch(row rowScanner) (RedemptionBatch, error) {
	var b RedemptionBatch
	var benefit, counts []byte
	err := row.Scan(&b.ID, &b.OperationID, &b.Reason, &b.DeliveryMode, &b.Total, &b.CardsPerUser, &b.ReceiptRef, &benefit,
		&b.CodeExpiresAt, &b.CardExpiresAt, &b.CardValidDays, &b.CreatedAt, &b.TotalCNY, &counts, &b.CreditedCNY)
	if err != nil {
		return b, mapDBError("read redemption batch", err)
	}
	if err = json.Unmarshal(benefit, &b.Benefit); err != nil {
		return b, err
	}
	b.Counts = map[string]int{"pending": 0, "failed": 0, "unclaimed": 0, "revoked": 0, "code_expired": 0, "available": 0, "used": 0, "expired": 0}
	if err = json.Unmarshal(counts, &b.Counts); err != nil {
		return b, err
	}
	if b.TotalCNY != "" {
		b.OutstandingCNY, err = billingSubtract(b.TotalCNY, b.CreditedCNY)
	} else {
		b.CreditedCNY = ""
	}
	return b, err
}

func (s *Store) redemptionBatch(ctx context.Context, id string) (RedemptionBatch, error) {
	return scanCardBatch(s.db.QueryRowContext(ctx, batchSelect+` WHERE b.id=$2 AND b.delivery_mode<>'draw'`, s.now().UTC(), id))
}

func (s *Store) ListRedemptionBatches(ctx context.Context, op string, limit, offset int) (RedemptionBatchList, error) {
	out := RedemptionBatchList{Batches: []RedemptionBatch{}}
	if (op != "" && !validUUIDText(op)) || !validCardPage(limit, offset) {
		return out, ErrInvalid
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM redemption_batches WHERE delivery_mode<>'draw' AND ($1::uuid IS NULL OR operation_id=$1)`, valueOrNil(op)).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := s.db.QueryContext(ctx, batchSelect+` WHERE b.delivery_mode<>'draw' AND ($2::uuid IS NULL OR b.operation_id=$2) ORDER BY b.created_at DESC,b.id LIMIT $3 OFFSET $4`, s.now().UTC(), valueOrNil(op), limit, offset)
	if err != nil {
		return out, mapDBError("list redemption batches", err)
	}
	defer rows.Close()
	for rows.Next() {
		b, err := scanCardBatch(rows)
		if err != nil {
			return out, err
		}
		out.Batches = append(out.Batches, b)
	}
	return out, rows.Err()
}

func (s *Store) ListRedemptionItems(ctx context.Context, id string, limit, offset int) (RedemptionItemList, error) {
	out := RedemptionItemList{Items: []RedemptionItem{}}
	if !validUUIDText(id) || !validCardPage(limit, offset) {
		return out, ErrInvalid
	}
	at := s.now().UTC()
	err := s.withTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		b, err := scanCardBatch(tx.QueryRowContext(ctx, batchSelect+` WHERE b.id=$2 AND b.delivery_mode<>'draw'`, at, id))
		if err != nil {
			return err
		}
		out.Batch, out.Total = b, b.Total
		rows, err := tx.QueryContext(ctx, `SELECT i.id,i.sequence,`+itemState+`,coalesce(u.username,''),coalesce(k.id::text,''),coalesce(k.hint,''),
 CASE WHEN c.id IS NULL THEN k.expires_at ELSE c.expires_at END,c.used_at,i.failure,coalesce(c.id::text,''),k.card_expires_at,coalesce(k.card_valid_days,0) `+itemJoin+` LEFT JOIN users u ON u.id=i.user_id
 WHERE i.batch_id=$2 ORDER BY i.sequence LIMIT $3 OFFSET $4`, at, id, limit, offset)
		if err != nil {
			return mapDBError("list redemption items", err)
		}
		defer rows.Close()
		for rows.Next() {
			var v RedemptionItem
			if err = rows.Scan(&v.ID, &v.Sequence, &v.Status, &v.Username, &v.CodeID, &v.CodeHint, &v.ExpiresAt, &v.UsedAt, &v.Failure, &v.CardID, &v.CardExpiresAt, &v.CardValidDays); err != nil {
				return err
			}
			out.Items = append(out.Items, v)
		}
		return rows.Err()
	})
	return out, err
}
