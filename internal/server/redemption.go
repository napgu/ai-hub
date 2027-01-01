package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

func (s *Server) redemptionRoutes() {
	const base = "/admin/billing/"
	const wallet = base + "me/cards"
	const batches = base + "redemption-batches"
	get := func(path string, f http.HandlerFunc) { s.mux.Handle("GET "+path, s.requireSession(f)) }
	write := func(path string, f http.HandlerFunc) {
		s.mux.Handle("POST "+path, s.browserOrigin(s.requireRecentVerification(f)))
	}
	ownerGet := func(path string, f http.HandlerFunc) { get(path, s.ownerOnly(f).ServeHTTP) }
	ownerPost := func(path string, f http.HandlerFunc) { write(path, s.ownerOnly(f).ServeHTTP) }
	const pool = base + "card-draw"
	const draws = base + "me/card-draw"
	get(draws, s.memberDrawPool)
	write(draws, s.drawCards)
	get(draws+"/orders", s.drawOrders(false))
	ownerGet(pool, s.adminDrawPool)
	ownerGet(pool+"/orders", s.drawOrders(true))
	for _, action := range []string{"preview", "save", "publish", "pause", "resume"} {
		ownerPost(pool+"/"+action, s.changeDrawPool(action))
	}
	get(wallet, s.myCards)
	write(wallet+"/redeem", s.redeemCard)
	s.mux.Handle("POST "+wallet+"/batch-preview", s.browserOrigin(s.requireSession(http.HandlerFunc(s.previewCards))))
	write(wallet+"/batch-use", s.useCards)
	write(wallet+"/{card_id}/delete", s.deleteExpiredCard)
	get(wallet+"/{card_id}/preview", s.previewCard)
	write(wallet+"/{card_id}/use", s.useCard)
	ownerGet(batches, s.listRedemptionBatches)
	ownerPost(batches+"/preview", s.createRedemptionBatch(true))
	ownerPost(batches, s.createRedemptionBatch(false))
	ownerGet(batches+"/{batch_id}/items", s.redemptionItems)
	ownerGet(batches+"/{batch_id}/codes", s.redemptionItems)
	ownerPost(batches+"/{batch_id}/revoke", s.changeRedemptionBatch("revoke"))
	ownerPost(batches+"/{batch_id}/retry", s.changeRedemptionBatch("retry"))
	ownerPost(base+"redemption-codes/{id}/reissue", s.reissueCard(true))
	ownerPost(base+"redemption-items/{id}/reissue", s.reissueCard(false))
}

// Disallow case aliases and duplicate keys even in the nested benefit and
// rate objects. Never interpolate request data (particularly a code) in errors.
func decodeCardRequest(w http.ResponseWriter, r *http.Request, destination any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		badJSON(w, r, err)
		return false
	}
	if err = validateCardObject(raw, 0); err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		err = dec.Decode(destination)
	}
	if err != nil || r.URL.RawQuery != "" {
		badJSON(w, r, err)
		return false
	}
	return true
}

func validateCardObject(raw []byte, depth int) error {
	if depth > 2 || rejectDuplicateJSON(raw) != nil {
		return store.ErrInvalid
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	// Require an explicit zero to issue an unlimited subscription.
	if depth == 1 && fields["period_count"] == nil {
		var kind string
		if err := json.Unmarshal(fields["kind"], &kind); err != nil || kind == "SUB" {
			return store.ErrInvalid
		}
	}
	for key, v := range fields {
		if key != strings.ToLower(key) || (string(v) == "null" && key != "card_expires_at" && key != "code_expires_at") {
			return store.ErrInvalid
		}
		if key == "pool" && depth == 0 {
			if err := validateDrawFields(v, "pool"); err != nil {
				return err
			}
		}
		if key == "benefit" || key == "rates" {
			if err := validateCardObject(v, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) cardReply(w http.ResponseWriter, r *http.Request, value any, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, value)
	case errors.Is(err, store.ErrCardUnavailable):
		httpx.WriteError(w, r, 400, "invalid_request_error", "card_unavailable", "兑换码无效、已被领取或不适用于当前账号")
	case errors.Is(err, store.ErrCardQuote):
		httpx.WriteError(w, r, 409, "invalid_request_error", "card_quote_changed", "权益、价格或领取资格已变化，请刷新预览后重新确认")
	case errors.Is(err, store.ErrReceiptUsed):
		httpx.WriteError(w, r, 409, "invalid_request_error", "card_receipt_used", "该收款参考号已经用于充值批次，请先核对原批次")
	case errors.Is(err, store.ErrConflict):
		httpx.WriteError(w, r, 409, "invalid_request_error", "card_conflict", "卡片或批次状态已变化，或操作编号已使用，请刷新后核对")
	case errors.Is(err, store.ErrInvalid):
		httpx.WriteError(w, r, 400, "invalid_request_error", "invalid_card", "请检查卡片权益、期限、发放数量和操作编号")
	default:
		s.billingStoreError(w, r, "card operation", err)
	}
}

func (s *Server) cardParams(r *http.Request, op, reason string) store.BillingWriteParams {
	p := s.billingWriteParams(r, op, reason)
	p.At = time.Time{} // Evaluate deadlines in the transaction, after waiting for locks.
	return p
}

func (s *Server) myCards(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parseBillingPagination(r.URL.Query())
	if err != nil {
		s.billingInputError(w, r)
		return
	}
	q := r.URL.Query()
	for _, key := range []string{"status", "kind", "sort", "order"} {
		if len(q[key]) > 1 {
			s.billingInputError(w, r)
			return
		}
	}
	v, err := s.store.FilterUserCards(r.Context(), userFrom(r.Context()).ID, store.CardFilter{
		Status: q.Get("status"), Kind: q.Get("kind"), Sort: q.Get("sort"), Order: q.Get("order"),
	}, limit, offset)
	s.cardReply(w, r, v, err)
}

func (s *Server) redeemCard(w http.ResponseWriter, r *http.Request) {
	for key, limit := range map[string]int{"redeem:ip:" + safeIP(r.Context()): 60, "redeem:user:" + userFrom(r.Context()).ID: 15} {
		if ok, retry := s.attempts.allow(key, limit, time.Minute); !ok {
			w.Header().Set("Retry-After", integerString(retry))
			httpx.WriteError(w, r, http.StatusTooManyRequests, "rate_limit_error", "redemption_rate_limited", "兑换尝试次数过多，请稍后重试")
			return
		}
	}
	var input struct {
		OperationID string `json:"operation_id"`
		Code        string `json:"code"`
	}
	if !decodeCardRequest(w, r, &input) {
		return
	}
	v, err := s.store.RedeemCard(r.Context(), s.cardParams(r, input.OperationID, "兑换领卡"), input.Code)
	s.cardReply(w, r, map[string]any{"card": v}, err)
}

func (s *Server) previewCard(w http.ResponseWriter, r *http.Request) {
	v, err := s.store.PreviewCard(r.Context(), userFrom(r.Context()).ID, r.PathValue("card_id"))
	s.cardReply(w, r, v, err)
}

func (s *Server) useCard(w http.ResponseWriter, r *http.Request) {
	var input struct {
		OperationID string `json:"operation_id"`
		QuoteToken  string `json:"quote_token"`
	}
	if !decodeCardRequest(w, r, &input) {
		return
	}
	v, err := s.store.UseCard(r.Context(), s.cardParams(r, input.OperationID, "使用卡片"), r.PathValue("card_id"), input.QuoteToken)
	s.cardReply(w, r, map[string]any{"card": v}, err)
}

func (s *Server) previewCards(w http.ResponseWriter, r *http.Request) {
	var input struct {
		CardIDs []string `json:"card_ids"`
	}
	if !decodeCardRequest(w, r, &input) {
		return
	}
	v, err := s.store.PreviewCards(r.Context(), userFrom(r.Context()).ID, input.CardIDs)
	s.cardReply(w, r, v, err)
}

func (s *Server) useCards(w http.ResponseWriter, r *http.Request) {
	var input struct {
		CardIDs     []string `json:"card_ids"`
		OperationID string   `json:"operation_id"`
		QuoteToken  string   `json:"quote_token"`
	}
	if !decodeCardRequest(w, r, &input) {
		return
	}
	v, err := s.store.UseCards(r.Context(), s.cardParams(r, input.OperationID, "批量使用卡片"), input.CardIDs, input.QuoteToken)
	s.cardReply(w, r, map[string]any{"cards": v}, err)
}

func (s *Server) deleteExpiredCard(w http.ResponseWriter, r *http.Request) {
	var input struct {
		OperationID string `json:"operation_id"`
	}
	if !decodeCardRequest(w, r, &input) {
		return
	}
	err := s.store.DeleteExpiredCard(r.Context(), s.cardParams(r, input.OperationID, "删除已过期卡片"), r.PathValue("card_id"))
	s.cardReply(w, r, map[string]bool{"deleted": err == nil}, err)
}

type cardWriteInput struct {
	OperationID string `json:"operation_id"`
	Reason      string `json:"reason"`
}

func (s *Server) createRedemptionBatch(preview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			cardWriteInput
			store.RedemptionDraft
			QuoteToken string `json:"quote_token"`
		}
		if !decodeCardRequest(w, r, &input) {
			return
		}
		p := s.cardParams(r, input.OperationID, input.Reason)
		if preview {
			v, err := s.store.PreviewRedemptionBatch(r.Context(), p, input.RedemptionDraft)
			s.cardReply(w, r, v, err)
			return
		}
		v, err := s.store.CreateRedemptionBatch(r.Context(), p, input.RedemptionDraft, input.QuoteToken)
		s.cardReply(w, r, v, err)
	}
}

func (s *Server) listRedemptionBatches(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset, err := parseBillingPagination(q)
	if err != nil {
		s.billingInputError(w, r)
		return
	}
	v, err := s.store.ListRedemptionBatches(r.Context(), q.Get("operation_id"), limit, offset)
	s.cardReply(w, r, v, err)
}

func (s *Server) redemptionItems(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parseBillingPagination(r.URL.Query())
	if err != nil {
		s.billingInputError(w, r)
		return
	}
	v, err := s.store.ListRedemptionItems(r.Context(), r.PathValue("batch_id"), limit, offset)
	s.cardReply(w, r, v, err)
}

func (s *Server) changeRedemptionBatch(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input cardWriteInput
		if !decodeCardRequest(w, r, &input) {
			return
		}
		v, err := s.store.ChangeRedemptionBatch(r.Context(), s.cardParams(r, input.OperationID, input.Reason), r.PathValue("batch_id"), action)
		s.cardReply(w, r, v, err)
	}
}

func (s *Server) reissueCard(code bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			cardWriteInput
			store.CardTerms
			ExpectedCardID string `json:"expected_card_id"`
		}
		if !decodeCardRequest(w, r, &input) {
			return
		}
		v, err := s.store.ReissueCard(r.Context(), s.cardParams(r, input.OperationID, input.Reason), r.PathValue("id"), code, input.ExpectedCardID, input.CardTerms)
		s.cardReply(w, r, v, err)
	}
}
