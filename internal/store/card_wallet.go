package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
)

type CardBatchPreview struct {
	Previews      []CardPreview `json:"previews"`
	BalanceBefore string        `json:"balance_before,omitempty"`
	BalanceAfter  string        `json:"balance_after,omitempty"`
	QuoteToken    string        `json:"quote_token,omitempty"`
}

func validCardSelection(ids []string) bool {
	if len(ids) == 0 || len(ids) > 100 {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validUUIDText(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (s *Store) PreviewCards(ctx context.Context, userID string, ids []string) (CardBatchPreview, error) {
	var preview CardBatchPreview
	err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		cards, err := lockBenefitCardsTx(ctx, tx, userID, ids)
		if err != nil {
			return err
		}
		preview, err = previewCardsTx(ctx, tx, userID, ids, cards, s.now().UTC())
		return err
	})
	return preview, err
}

// Compute all effects against one pre-activation state in the user's chosen
// order. A blocked selection has no quote, but includes every problem card.
func previewCardsTx(ctx context.Context, tx *sql.Tx, userID string, ids []string, cards map[string]UserCard, at time.Time) (CardBatchPreview, error) {
	var batch CardBatchPreview
	blocked := false
	for _, id := range ids {
		card, ok := cards[id]
		if !ok {
			batch.Previews = append(batch.Previews, CardPreview{Card: UserCard{ID: id}, Blocked: "卡片不存在或已失效，请移除后重试。"})
			blocked = true
			continue
		}
		q, err := previewCardTx(ctx, tx, card, at)
		if err != nil {
			return CardBatchPreview{}, err
		}
		// The individual quote is not valid for the combined effects.
		q.QuoteToken = ""
		if q.BalanceBefore != "" && q.Blocked == "" {
			if batch.BalanceBefore == "" {
				batch.BalanceBefore, batch.BalanceAfter = q.BalanceBefore, q.BalanceBefore
			}
			q.BalanceBefore = batch.BalanceAfter
			q.BalanceAfter, err = billingAdd(q.BalanceBefore, card.Benefit.GugaAmount)
			if err != nil {
				return CardBatchPreview{}, err
			}
			if _, err := billing.ParsePrice(strings.TrimPrefix(q.BalanceAfter, "-")); err != nil {
				q.Blocked = "本批使用后余额超过上限，请移除部分余额卡。"
			} else {
				batch.BalanceAfter = q.BalanceAfter
			}
		}
		blocked = blocked || q.Blocked != ""
		batch.Previews = append(batch.Previews, q)
	}
	if err := combineSelectedRates(batch.Previews); err != nil {
		return CardBatchPreview{}, err
	}
	if !blocked {
		body, err := json.Marshal(batch)
		if err != nil {
			return CardBatchPreview{}, err
		}
		batch.QuoteToken = hex.EncodeToString(billingOperationFingerprint("card.batch.preview", userID, string(body)))
	}
	return batch, nil
}

func (s *Store) UseCards(ctx context.Context, p BillingWriteParams, ids []string, quoteToken string) ([]UserCard, error) {
	if !validCardSelection(ids) || quoteToken == "" {
		return nil, ErrInvalid
	}
	p.Reason = "批量使用卡片"
	// The outer receipt authenticates the exact ordered selection and quote
	// on retries, even after grants expire and ledgers are cleaned up.
	_, _, err := s.cardOperation(ctx, p, "batch_use", []any{ids, quoteToken}, func(tx *sql.Tx, _ time.Time) (string, error) {
		cards, err := lockBenefitCardsTx(ctx, tx, p.ActorUserID, ids)
		if err != nil {
			return "", err
		}
		at := normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		batch, err := previewCardsTx(ctx, tx, p.ActorUserID, ids, cards, at)
		if err != nil {
			return "", err
		}
		if batch.QuoteToken != quoteToken {
			return "", ErrCardQuote
		}
		for _, q := range batch.Previews {
			write := p
			write.At = at
			write.OperationID, err = newUUID()
			if err != nil {
				return "", err
			}
			q.QuoteToken = quoteToken
			result, err := applyCardBenefitTx(ctx, tx, write, q)
			if err != nil {
				return "", err
			}
			if err := recordCardUseTx(ctx, tx, write, q, result, p.OperationID); err != nil {
				return "", err
			}
		}
		return p.OperationID, nil
	})
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, userCardSelect+`WHERE c.user_id=$1 AND u.batch_operation_id=$2
 ORDER BY array_position($3::uuid[], c.id)`, p.ActorUserID, p.OperationID, ids)
	if err != nil {
		return nil, mapDBError("read batch use receipts", err)
	}
	defer rows.Close()
	used := make([]UserCard, 0, len(ids))
	for rows.Next() {
		card, err := scanUserCard(rows)
		if err != nil {
			return nil, err
		}
		used = append(used, card)
	}
	if err := rows.Err(); err != nil {
		return nil, mapDBError("iterate batch use receipts", err)
	}
	if len(used) != len(ids) {
		return nil, ErrConflict
	}
	return used, nil
}

func (s *Store) DeleteExpiredCard(ctx context.Context, p BillingWriteParams, cardID string) error {
	if !validUUIDText(cardID) {
		return ErrInvalid
	}
	p.Reason = "删除已过期卡片"
	_, _, err := s.cardOperation(ctx, p, "delete_expired", cardID, func(tx *sql.Tx, _ time.Time) (string, error) {
		cards, err := lockUserCardsTx(ctx, tx, p.ActorUserID, []string{cardID})
		if err != nil {
			return "", err
		}
		if len(cards) == 0 {
			return "", ErrNotFound
		}
		at := normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		result, err := tx.ExecContext(ctx, `UPDATE user_cards SET wallet_deleted_at=$3
 WHERE id=$1 AND user_id=$2 AND used_at IS NULL AND expires_at<=$3 AND replaced_at IS NULL
 AND wallet_deleted_at IS NULL`, cardID, p.ActorUserID, at)
		if err != nil {
			return "", mapDBError("remove expired wallet card", err)
		}
		return cardID, requireAffectedAs("remove expired wallet card", result, ErrConflict)
	})
	return err
}
