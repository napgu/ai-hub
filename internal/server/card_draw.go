package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

// The regular card decoder validates the outer object and rejects unknown
// fields. Apply the same duplicate/case checks down both new arrays, and
// require the explicit zero-based threshold even when it is the lowest tier.
func validateDrawFields(raw []byte, level string) error {
	var fields map[string]json.RawMessage
	if rejectDuplicateJSON(raw) != nil || json.Unmarshal(raw, &fields) != nil {
		return store.ErrInvalid
	}
	for k, v := range fields {
		if k != strings.ToLower(k) || string(v) == "null" {
			return store.ErrInvalid
		}
	}
	switch level {
	case "pool":
		if fields["guarantee"] == nil || fields["version"] != nil || fields["ten_price"] != nil {
			return store.ErrInvalid
		}
	case "tiers":
		if fields["equal"] == nil {
			return store.ErrInvalid
		}
	case "prizes":
		if fields["batch_id"] != nil || fields["remaining"] != nil || fields["code_expires_at"] != nil {
			return store.ErrInvalid
		}
		return validateCardObject(fields["benefit"], 1)
	}
	next := "tiers"
	if level == "tiers" {
		next = "prizes"
	}
	var entries []json.RawMessage
	if json.Unmarshal(fields[next], &entries) != nil || len(entries) == 0 || len(entries) > 50 {
		return store.ErrInvalid
	}
	for _, e := range entries {
		if err := validateDrawFields(e, next); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) drawReply(w http.ResponseWriter, r *http.Request, v any, err error) {
	switch {
	case errors.Is(err, store.ErrDrawUnavailable):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "draw_unavailable", "奖池暂不可用或剩余抽数不足，请刷新后查看")
	case errors.Is(err, store.ErrCardQuote):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "draw_changed", "奖池、价格或库存已变化，请刷新后重新确认")
	case errors.Is(err, store.ErrInvalid):
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_draw", "请核对奖池、档次概率、卡片权益、期限、抽数和操作编号")
	default:
		s.cardReply(w, r, v, err)
	}
}

func (s *Server) adminDrawPool(w http.ResponseWriter, r *http.Request) {
	v, err := s.store.DrawPoolAdmin(r.Context())
	s.drawReply(w, r, v, err)
}

func (s *Server) changeDrawPool(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			cardWriteInput
			store.DrawPoolChange
		}
		if !decodeCardRequest(w, r, &in) {
			return
		}
		p := s.cardParams(r, in.OperationID, in.Reason)
		if action == "preview" {
			v, err := s.store.PreviewDrawPool(r.Context(), p, in.DrawPoolChange)
			s.drawReply(w, r, v, err)
			return
		}
		v, err := s.store.ChangeDrawPool(r.Context(), p, action, in.DrawPoolChange)
		s.drawReply(w, r, v, err)
	}
}

func (s *Server) memberDrawPool(w http.ResponseWriter, r *http.Request) {
	v, err := s.store.MemberDrawPool(r.Context(), userFrom(r.Context()).ID)
	s.drawReply(w, r, v, err)
}

func (s *Server) drawCards(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OperationID string `json:"operation_id"`
		store.DrawRequest
	}
	if !decodeCardRequest(w, r, &in) {
		return
	}
	v, err := s.store.DrawCards(r.Context(), s.cardParams(r, in.OperationID, "余额抽卡"), in.DrawRequest)
	s.drawReply(w, r, v, err)
}

func (s *Server) drawOrders(all bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, offset, err := parseBillingPagination(q)
		if err != nil || len(q["operation_id"]) > 1 || len(q["version"]) > 1 {
			s.billingInputError(w, r)
			return
		}
		filter := store.DrawOrderFilter{OperationID: q.Get("operation_id"), Version: q.Get("version")}
		if !all {
			filter.UserID = userFrom(r.Context()).ID
		}
		v, err := s.store.ListDrawOrders(r.Context(), filter, limit, offset)
		s.drawReply(w, r, v, err)
	}
}
