package server

import (
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

const (
	relayQuotaPerUSD = 500000
	// Clients may decode the protocol's integer counts as JavaScript numbers.
	maxExactUnits = 1<<53 - 1
)

func (s *Server) relayUsageRoutes() {
	token := s.usageEndpoint(s.relayTokenUsage)
	s.mux.Handle("GET /api/usage/token", token)
	s.mux.Handle("GET /api/usage/token/{$}", token)
	s.mux.Handle("GET /api/status", s.usageGate(http.HandlerFunc(relayStatus)))
	for _, prefix := range []string{"/dashboard/billing/", "/v1/dashboard/billing/"} {
		s.mux.Handle("GET "+prefix+"subscription", s.usageEndpoint(s.legacySubscription))
		s.mux.Handle("GET "+prefix+"usage", s.usageEndpoint(s.legacyUsage))
	}
}

// Compatibility clients send arbitrary date ranges for a balance check.
// Validate but don't apply them: both operands must refer to the same month.
func validUsageQuery(u *url.URL) bool {
	if u.RawQuery == "" {
		return !u.ForceQuery
	}
	if u.Path != "/dashboard/billing/usage" && u.Path != "/v1/dashboard/billing/usage" {
		return false
	}
	if len(u.RawQuery) > 128 || strings.Count(u.RawQuery, "&") != 1 {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["start_date"]) != 1 || len(q["end_date"]) != 1 {
		return false
	}
	start, err1 := time.Parse(time.DateOnly, q.Get("start_date"))
	end, err2 := time.Parse(time.DateOnly, q.Get("end_date"))
	return err1 == nil && err2 == nil && !end.Before(start)
}

func relayStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]int{"quota_per_unit": relayQuotaPerUSD}})
}

var errRelayAmount = errors.New("invalid or unrepresentable usage amount")

// Only published decimal amounts enter the conversion. Never round a quota
// up, and never expose a failed read as a zero-balance account.
func relayQuota(reference string) (int64, error) {
	r, ok := new(big.Rat).SetString(reference)
	if !ok || r.Sign() < 0 {
		return 0, errRelayAmount
	}
	r.Mul(r, big.NewRat(relayQuotaPerUSD, 1))
	n := new(big.Int).Quo(r.Num(), r.Denom())
	if !n.IsInt64() || n.Int64() > maxExactUnits {
		return 0, errRelayAmount
	}
	return n.Int64(), nil
}

func (s *Server) relayTokenUsage(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	balance, err := s.store.UsageBalance(r.Context(), key.UserID, key.ID, false)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	quota, err := relayQuota(balance.ReferenceRemainingUSD)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	var expires int64
	if balance.ExpiresAt != nil {
		expires = balance.ExpiresAt.Unix()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": true, "message": "ok",
		"data": map[string]any{
			"object": "token_usage", "unlimited_quota": true, "expires_at": expires,
			"user_quota": map[string]int64{"total_available": quota},
		},
	})
}

type legacyBilling struct {
	Object            string      `json:"object"`
	HardLimitUSD      json.Number `json:"hard_limit_usd,omitempty"`
	TotalUsage        json.Number `json:"total_usage,omitempty"`
	AsOf              time.Time   `json:"as_of"`
	PeriodStart       int64       `json:"period_start"`
	PeriodEnd         int64       `json:"period_end"`
	BalanceBasis      string      `json:"balance_basis"`
	DateFilterApplied bool        `json:"date_filter_applied"`
}

// A nil reference requests usage in cents. Supplying it instead returns the
// dynamic dollar basis used only for legacy clients' balance subtraction.
func legacyAmounts(month store.UsageMonth, reference *string) (legacyBilling, error) {
	out := legacyBilling{AsOf: month.AsOf, PeriodStart: month.PeriodStart.Unix(), PeriodEnd: month.PeriodEnd.Unix(), BalanceBasis: "account_reference"}
	amount, ok := new(big.Rat).SetString(month.ChargedUSD)
	if !ok || amount.Sign() < 0 {
		return legacyBilling{}, errRelayAmount
	}
	if reference != nil {
		remaining, ok := new(big.Rat).SetString(*reference)
		if !ok || remaining.Sign() < 0 {
			return legacyBilling{}, errRelayAmount
		}
		amount.Add(amount, remaining)
	}
	if amount.Cmp(big.NewRat(maxExactUnits, 100)) > 0 {
		return legacyBilling{}, errRelayAmount
	}
	if reference != nil {
		out.Object = "billing_subscription"
		out.HardLimitUSD = json.Number(amount.FloatString(12))
	} else {
		out.Object = "list"
		out.TotalUsage = json.Number(amount.Mul(amount, big.NewRat(100, 1)).FloatString(10))
	}
	return out, nil
}

func (s *Server) legacySubscription(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	b, err := s.store.UsageBalance(r.Context(), key.UserID, key.ID, true)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	result, err := legacyAmounts(b.Month, &b.ReferenceRemainingUSD)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) legacyUsage(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	month, err := s.store.UsageMonth(r.Context(), key.UserID, key.ID)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	result, err := legacyAmounts(month, nil)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
