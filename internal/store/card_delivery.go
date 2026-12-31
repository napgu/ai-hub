package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/wsw/codex-gateway/internal/security"
)

// DeliverPendingCards resumes committed work after a dropped connection or
// restart. Pending rows are the queue. A worker locks ALL copies for a single
// recipient in sequence, so competing workers never split one user's delivery.
func (s *Store) DeliverPendingCards(ctx context.Context, batchID string) error {
	if batchID != "" && !validUUIDText(batchID) {
		return ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT batch_id,user_id,attempt FROM redemption_items
 WHERE status='pending' AND user_id IS NOT NULL AND ($1::uuid IS NULL OR batch_id=$1) ORDER BY batch_id,user_id LIMIT 1000`, valueOrNil(batchID))
	if err != nil {
		return mapDBError("find pending card deliveries", err)
	}
	defer rows.Close()
	type target struct {
		batch, user string
		attempt     int
	}
	var targets []target
	for rows.Next() {
		var dest target
		if err = rows.Scan(&dest.batch, &dest.user, &dest.attempt); err != nil {
			return err
		}
		targets = append(targets, dest)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, dest := range targets {
		err = s.withTx(ctx, nil, func(tx *sql.Tx) error {
			return s.deliverToUserTx(ctx, tx, dest.batch, dest.user, dest.attempt, nil)
		})
		if err == nil {
			continue
		}
		// A canceled or ambiguous commit is left to the next pass. Even if the
		// commit actually succeeded the conditional update cannot undo success.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		failure := "入包失败，请核对后重试"
		if errors.Is(err, ErrInvalid) || errors.Is(err, ErrNotFound) {
			failure = "账号或渠道不可用，或已超过用卡截止时间"
		}
		if _, markErr := s.db.ExecContext(ctx, `UPDATE redemption_items SET status='failed',failure=$3
 WHERE batch_id=$1 AND user_id=$2 AND status='pending' AND attempt=$4`, dest.batch, dest.user, failure, dest.attempt); markErr != nil {
			return mapDBError("record failed card delivery", markErr)
		}
	}
	return nil
}

// A manual extension is only possible for an entire failed delivery of
// prepaid cards past their original fixed deadline. Normal deliveries use
// the queued attempt number to keep stale workers from failing a later retry.
func (s *Store) deliverToUserTx(ctx context.Context, tx *sql.Tx, batch, user string, attempt int, extension *CardTerms) error {
	var p BillingWriteParams
	var channel, kind string
	var terms CardTerms
	var copies int
	err := tx.QueryRowContext(ctx, `SELECT actor_user_id,operation_id,benefit->>'kind',coalesce(benefit->>'channel_id',''),card_expires_at,card_valid_days,cards_per_user
 FROM redemption_batches WHERE id=$1 AND delivery_mode='direct'`, batch).Scan(&p.ActorUserID, &p.OperationID, &kind, &channel, &terms.CardExpiresAt, &terms.CardValidDays, &copies)
	if err != nil {
		return mapDBError("read card delivery", err)
	}
	if channel != "" {
		if err = validateCardChannelTx(ctx, tx, user, channel); err != nil {
			return err
		}
	}
	var active bool
	if err = tx.QueryRowContext(ctx, `SELECT status='active' FROM users WHERE id=$1 FOR SHARE`, user).Scan(&active); err != nil {
		return mapDBError("lock card recipient", err)
	}
	if !active {
		return ErrInvalid
	}
	state := "pending"
	if extension != nil {
		state = "failed"
	}
	var n int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT id FROM redemption_items
 WHERE batch_id=$1 AND user_id=$2 AND status=$3 AND attempt=$4 ORDER BY sequence FOR UPDATE) pending`, batch, user, state, attempt).Scan(&n)
	if err != nil {
		return mapDBError("lock card delivery", err)
	}
	if n == 0 && extension == nil {
		return nil
	}
	if n != copies {
		return ErrConflict
	}
	p.At = s.now().UTC().Truncate(time.Microsecond)
	if extension != nil {
		if kind != "TOPUP" || terms.CardExpiresAt == nil || p.At.Before(*terms.CardExpiresAt) {
			return ErrConflict
		}
		terms = *extension
	}
	if err = terms.validate("direct", p.At); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `WITH issued AS (
 UPDATE redemption_items SET status='issued', failure='' WHERE batch_id=$1 AND user_id=$2 AND status=$5 AND attempt=$6 RETURNING id,user_id,batch_id)
 INSERT INTO user_cards(item_id,user_id,source,benefit,received_at,expires_at)
 SELECT issued.id,issued.user_id,'direct',b.benefit,$3,$4 FROM issued JOIN redemption_batches b ON b.id=issued.batch_id`, batch, user, p.At, timeOrNil(terms.deadline(p.At)), state, attempt)
	if err != nil {
		return mapDBError("deliver cards", err)
	}
	return appendBillingAuditTx(ctx, tx, p, "billing.cards_delivered", "user", user, map[string]any{"batch_id": batch, "quantity": n})
}

func (s *Store) RedeemCard(ctx context.Context, p BillingWriteParams, code string) (UserCard, error) {
	kind, digest, err := security.RedemptionDigest(code)
	if err != nil {
		return UserCard{}, ErrCardUnavailable
	}
	p.Reason = "兑换领卡"
	id, _, err := s.cardOperation(ctx, p, "redeem", digest, func(tx *sql.Tx, at time.Time) (string, error) {
		if kind == "RATE" {
			if err := lockCardChannelsTx(ctx, tx); err != nil {
				return "", err
			}
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT status='active' FROM users WHERE id=$1 FOR SHARE`, p.ActorUserID).Scan(&active); err != nil {
			return "", mapDBError("lock redeeming user", err)
		}
		if !active {
			return "", ErrCardUnavailable
		}
		var itemID, codeID, channel string
		var t CardTerms
		err := tx.QueryRowContext(ctx, `SELECT i.id,k.id,coalesce(b.benefit->>'channel_id',''),k.expires_at,k.card_expires_at,k.card_valid_days
 FROM redemption_codes k JOIN redemption_items i ON i.id=k.item_id JOIN redemption_batches b ON b.id=i.batch_id
 WHERE k.digest=$1 AND b.benefit->>'kind'=$2 AND k.claimed_at IS NULL AND k.revoked_at IS NULL AND k.replaced_at IS NULL
 AND i.user_id IS NULL FOR UPDATE OF i,k`, digest, kind).Scan(&itemID, &codeID, &channel, &t.CodeExpiresAt, &t.CardExpiresAt, &t.CardValidDays)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrCardUnavailable
		}
		if err != nil {
			return "", mapDBError("lock redemption code", err)
		}
		if kind == "RATE" {
			if err = validateCardChannelTx(ctx, tx, p.ActorUserID, channel); err != nil {
				if errors.Is(err, ErrInvalid) {
					return "", ErrCardUnavailable
				}
				return "", err
			}
		}
		at = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		if t.validate("code", at) != nil {
			return "", ErrCardUnavailable
		}
		if _, err = tx.ExecContext(ctx, `UPDATE redemption_codes SET claimed_at=$2 WHERE id=$1`, codeID, at); err != nil {
			return "", mapDBError("claim code", err)
		}
		var cardID string
		err = tx.QueryRowContext(ctx, `WITH recipient AS (UPDATE redemption_items SET user_id=$2 WHERE id=$1 RETURNING id,user_id,batch_id)
 INSERT INTO user_cards(item_id,user_id,source,code_id,benefit,received_at,expires_at)
 SELECT r.id,r.user_id,'code',$3,b.benefit,$4,$5 FROM recipient r JOIN redemption_batches b ON b.id=r.batch_id RETURNING id`,
			itemID, p.ActorUserID, codeID, at, timeOrNil(t.deadline(at))).Scan(&cardID)
		return cardID, mapDBError("receive card", err)
	})
	if err != nil {
		return UserCard{}, err
	}
	return scanUserCard(s.db.QueryRowContext(ctx, userCardSelect+`WHERE c.id=$1 AND c.user_id=$2`, id, p.ActorUserID))
}

// A manual retry only requeues recipients whose previous attempts have
// definitively failed. Neither successful deliveries nor claimed codes change.
func (s *Store) ChangeRedemptionBatch(ctx context.Context, p BillingWriteParams, batch, action string) (RedemptionResult, error) {
	if !validUUIDText(batch) || (action != "retry" && action != "revoke") {
		return RedemptionResult{}, ErrInvalid
	}
	id, replay, err := s.cardOperation(ctx, p, action, batch, func(tx *sql.Tx, at time.Time) (string, error) {
		var mode string
		err := tx.QueryRowContext(ctx, `SELECT delivery_mode FROM redemption_batches WHERE id=$1 FOR UPDATE`, batch).Scan(&mode)
		if err != nil {
			return "", mapDBError("lock batch", err)
		}
		switch {
		case mode == "code" && action == "revoke":
			_, err = tx.ExecContext(ctx, `UPDATE redemption_codes k SET revoked_at=$2 FROM redemption_items i
 WHERE k.item_id=i.id AND i.batch_id=$1 AND k.replaced_at IS NULL AND k.claimed_at IS NULL AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at>$2)`, batch, at)
		case mode == "direct" && action == "retry":
			_, err = tx.ExecContext(ctx, `UPDATE redemption_items SET status='pending',failure='',attempt=attempt+1 WHERE batch_id=$1 AND status='failed'`, batch)
		default:
			return "", ErrInvalid
		}
		return batch, mapDBError("update batch", err)
	})
	if err != nil {
		return RedemptionResult{}, err
	}
	if action == "retry" {
		if err = s.DeliverPendingCards(ctx, id); err != nil {
			return RedemptionResult{}, err
		}
	}
	return s.batchResult(ctx, id, replay, nil)
}

func (s *Store) ReissueCard(ctx context.Context, p BillingWriteParams, target string, replaceCode bool, expectedCardID string, terms CardTerms) (RedemptionResult, error) {
	if !validUUIDText(target) || expectedCardID != "" && (replaceCode || !validUUIDText(expectedCardID)) {
		return RedemptionResult{}, ErrInvalid
	}
	var codes []IssuedCode
	id, replay, err := s.cardOperation(ctx, p, "reissue", []any{target, replaceCode, expectedCardID, terms}, func(tx *sql.Tx, at time.Time) (string, error) {
		if replaceCode {
			if err := lockCardChannelsTx(ctx, tx); err != nil {
				return "", err
			}
			var batch string
			var raw []byte
			var benefit CardBenefit
			var seq int
			err := tx.QueryRowContext(ctx, `SELECT b.id,b.benefit,i.sequence FROM redemption_codes k
 JOIN redemption_items i ON i.id=k.item_id JOIN redemption_batches b ON b.id=i.batch_id
 WHERE k.id=$1 AND k.claimed_at IS NULL AND k.replaced_at IS NULL AND (k.revoked_at IS NOT NULL OR k.expires_at<=$2)
 FOR UPDATE OF b,i,k`, target, at).Scan(&batch, &raw, &seq)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrConflict
			}
			if err != nil {
				return "", mapDBError("lock previous code", err)
			}
			if err := json.Unmarshal(raw, &benefit); err != nil {
				return "", err
			}
			if benefit.Kind == "RATE" {
				if _, err := normalizeRateBenefitTx(ctx, tx, benefit); err != nil {
					return "", err
				}
			}
			at = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
			if err := terms.validate("code", at); err != nil {
				return "", err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE redemption_codes SET replaced_at=$2 WHERE id=$1`, target, at); err != nil {
				return "", err
			}
			codes, err = issueCodesTx(ctx, tx, batch, benefit.Kind, seq, 1, terms, at)
			return batch, err
		}
		if err := terms.validate("direct", at); err != nil {
			return "", err
		}
		var batch, oldID string
		if expectedCardID == "" {
			var user string
			var attempt int
			err := tx.QueryRowContext(ctx, `SELECT i.batch_id,i.user_id,i.attempt FROM redemption_items i
 JOIN redemption_batches b ON b.id=i.batch_id WHERE i.id=$1 AND i.status='failed' AND b.delivery_mode='direct'
 AND b.benefit->>'kind'='TOPUP' AND b.card_expires_at<=$2 FOR UPDATE OF b`, target, at).Scan(&batch, &user, &attempt)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrConflict
			}
			if err != nil {
				return "", mapDBError("find expired failed delivery", err)
			}
			return batch, s.deliverToUserTx(ctx, tx, batch, user, attempt, &terms)
		}
		err := tx.QueryRowContext(ctx, `SELECT i.batch_id,c.id FROM redemption_items i JOIN user_cards c ON c.item_id=i.id
 WHERE i.id=$1 AND c.id=$3 AND c.source<>'draw' AND c.used_at IS NULL AND c.replaced_at IS NULL AND c.expires_at<=$2 AND c.benefit->>'kind'='TOPUP'
 FOR UPDATE OF i,c`, target, at, expectedCardID).Scan(&batch, &oldID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrConflict
		}
		if err != nil {
			return "", mapDBError("lock previous prepaid card", err)
		}
		at = normalizedBillingTime(p.At, s.now).Truncate(time.Microsecond)
		if err := terms.validate("direct", at); err != nil {
			return "", err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE user_cards SET replaced_at=$2 WHERE id=$1`, oldID, at); err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO user_cards(item_id,user_id,source,benefit,received_at,expires_at)
 SELECT item_id,user_id,source,benefit,$2,$3 FROM user_cards WHERE id=$1`, oldID, at, timeOrNil(terms.deadline(at)))
		return batch, mapDBError("reissue prepaid card", err)
	})
	if err != nil {
		return RedemptionResult{}, err
	}
	return s.batchResult(ctx, id, replay, codes)
}
