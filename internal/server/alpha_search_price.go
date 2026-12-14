package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/wsw/codex-gateway/internal/billing"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

type alphaSearchPriceRepository interface {
	AlphaSearchPrice(context.Context) (store.AlphaSearchPrice, error)
	SetAlphaSearchPrice(context.Context, store.AlphaSearchPriceWriteParams) (store.AlphaSearchPrice, error)
}

func (s *Server) alphaSearchPriceStorage() alphaSearchPriceRepository {
	if s.alphaSearchPriceRepo != nil {
		return s.alphaSearchPriceRepo
	}
	return s.store
}

func (s *Server) alphaSearchPrice(w http.ResponseWriter, r *http.Request) {
	price, err := s.alphaSearchPriceStorage().AlphaSearchPrice(r.Context())
	if err != nil {
		internalError(s, w, r, "read alpha search price", err)
		return
	}
	writeJSON(w, http.StatusOK, price)
}

func (s *Server) updateAlphaSearchPrice(w http.ResponseWriter, r *http.Request) {
	var operation billingOperationInput
	var revision int64
	var price string
	if !s.decodeBillingPlanFields(w, r, map[string]any{
		"usd_per_request": &price, "revision": &revision, "operation_id": &operation.OperationID, "reason": &operation.Reason,
	}) {
		return
	}
	if revision < 1 || validateBillingOperation(operation.OperationID, operation.Reason) != nil {
		s.billingInputError(w, r)
		return
	}
	canonical, err := billing.ParsePrice(price)
	if err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_alpha_search_price", "搜索单价须为非负美元金额，整数最多 18 位，小数最多 12 位")
		return
	}
	result, err := s.alphaSearchPriceStorage().SetAlphaSearchPrice(r.Context(), store.AlphaSearchPriceWriteParams{
		BillingWriteParams: s.billingWriteParams(r, operation.OperationID, operation.Reason),
		USDPerRequest:      canonical,
		Revision:           revision,
	})
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.Is(err, store.ErrBillingOperationCleaned), errors.Is(err, store.ErrInvalid):
		s.billingStoreError(w, r, "save alpha search price", err)
	case errors.Is(err, store.ErrConflict):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "alpha_search_price_conflict", "搜索单价已变更或操作 ID 已被使用，请刷新后重新确认")
	default:
		internalError(s, w, r, "save alpha search price", err)
	}
}
