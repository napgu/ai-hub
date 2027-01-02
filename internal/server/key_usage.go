package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

func (s *Server) usageRoutes() {
	s.mux.Handle("GET /v1/usage", s.usageEndpoint(s.keyUsage))
	s.mux.Handle("GET /v1/usage/me", s.usageEndpoint(s.codexUsage))
	s.relayUsageRoutes()
}

// A real, active API key can always inspect its own usage, even with no
// funding or no requests left. These reads must never enter model admission.
func (s *Server) usageEndpoint(handler http.HandlerFunc) http.Handler {
	authenticated := s.requireAPIKey(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := apiKeyFrom(r.Context())
		for _, scope := range []struct {
			name  string
			limit int
		}{
			{"usage-key:" + key.ID, 12}, {"usage-user:" + key.UserID, 60},
		} {
			if ok, retry := s.attempts.allow(scope.name, scope.limit, time.Minute); !ok {
				w.Header().Set("Retry-After", integerString(retry))
				httpx.WriteError(w, r, http.StatusTooManyRequests, "rate_limit_error", "usage_rate_limited", "用量查询过于频繁，请稍后重试")
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		handler(w, r.WithContext(ctx))
	}))
	return s.usageGate(authenticated)
}

func (s *Server) usageGate(next http.Handler) http.Handler {
	return httpx.NoStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.config.UsageAPIDisabled {
			httpx.WriteError(w, r, http.StatusServiceUnavailable, "server_error", "usage_api_disabled", "本站已暂停 API 用量查询")
			return
		}
		if _, internal := r.Context().Value(sellerQuotaHopKey{}).(sellerQuotaHop); internal {
			httpx.WriteError(w, r, http.StatusForbidden, "permission_error", "usage_requires_key", "请使用本人的 API Key 查询用量")
			return
		}
		if !validUsageQuery(r.URL) {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_usage_query", "用量查询参数无效")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

type dailyRequests struct {
	Limit     *int64    `json:"limit"`
	Used      int64     `json:"used"`
	Remaining *int64    `json:"remaining"`
	Unlimited bool      `json:"unlimited"`
	ResetsAt  time.Time `json:"resets_at"`
}

func usageDailyRequests(limit, used int64, at time.Time) dailyRequests {
	d := dailyRequests{Used: used, Unlimited: limit == 0, ResetsAt: at.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)}
	if limit > 0 {
		remaining := max(0, limit-used)
		d.Limit, d.Remaining = &limit, &remaining
	}
	return d
}

func effectiveDailyRemaining(key, account dailyRequests) *int64 {
	if key.Remaining == nil {
		return account.Remaining
	}
	if account.Remaining == nil || *key.Remaining < *account.Remaining {
		return key.Remaining
	}
	return account.Remaining
}

type usageKeyDetails struct {
	ExpiresAt          *time.Time       `json:"expires_at"`
	AllowMemberChannel bool             `json:"allow_member_channel"`
	Today              store.UsageToday `json:"today"`
	DailyRequests      dailyRequests    `json:"daily_requests"`
}

type usageAccountDetails struct {
	store.UsageFundingSnapshot
	Today              store.UsageToday `json:"today"`
	DailyRequests      dailyRequests    `json:"daily_requests"`
	EffectiveRemaining *int64           `json:"effective_daily_requests_remaining"`
}

type keyUsageResponse struct {
	Object   string    `json:"object"`
	Scope    string    `json:"scope"`
	AsOf     time.Time `json:"as_of"`
	IsValid  bool      `json:"isValid"`
	PlanName string    `json:"planName"`
	// CC Switch reads a number, including zero. Omit it entirely when
	// account access is off. The itemized amounts are exact strings.
	Remaining json.Number          `json:"remaining,omitempty"`
	Unit      string               `json:"unit,omitempty"`
	Key       usageKeyDetails      `json:"key"`
	Account   *usageAccountDetails `json:"account,omitempty"`
}

func formatKeyUsage(snapshot store.KeyUsageSnapshot, limits store.QuotaLimits) keyUsageResponse {
	result := keyUsageResponse{
		Object: "watermiao.usage", Scope: "key", AsOf: snapshot.AsOf, IsValid: true, PlanName: "仅当前 Key",
		Key: usageKeyDetails{ExpiresAt: snapshot.ExpiresAt, AllowMemberChannel: snapshot.AllowMemberChannel,
			Today: snapshot.KeyToday, DailyRequests: usageDailyRequests(limits.KeyDailyRequests, snapshot.KeyRequests, snapshot.AsOf)},
	}
	if f := snapshot.Funding; f != nil {
		daily := usageDailyRequests(limits.UserDailyRequests, snapshot.AccountRequests, snapshot.AsOf)
		result.Account = &usageAccountDetails{UsageFundingSnapshot: *f, Today: snapshot.AccountToday,
			DailyRequests: daily, EffectiveRemaining: effectiveDailyRemaining(result.Key.DailyRequests, daily)}
		result.Scope = "account"
		result.Unit = "USD"
		result.Remaining = json.Number(f.ReferenceRemainingUSD)
		result.PlanName = "账号参考额度"
		if len(f.Groups) > 0 {
			result.PlanName = "账号参考额度（含共享）"
		}
	}
	return result
}

func (s *Server) keyUsage(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	snapshot, err := s.store.KeyUsage(r.Context(), key.UserID, key.ID)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	key.DailyRequestLimit = snapshot.DailyRequestLimit
	writeJSON(w, http.StatusOK, formatKeyUsage(snapshot, s.quotaLimits(r.Context(), key)))
}

func (s *Server) usageReadError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrUsageKeyInactive):
		httpx.WriteError(w, r, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "API Key 无效或已过期")
	case errors.Is(err, store.ErrAccountUsageDisabled):
		httpx.WriteError(w, r, http.StatusForbidden, "permission_error", "account_usage_disabled", "此 Key 已关闭账号额度与汇总用量查询")
	case errors.Is(err, store.ErrUsageHistoryIncomplete):
		httpx.WriteError(w, r, http.StatusServiceUnavailable, "server_error", "usage_history_incomplete", "本月用量历史不完整，无法提供准确合计")
	case errors.Is(err, store.ErrChannelRevoked):
		writeChannelRevoked(w, r)
	default:
		s.logger.Error("read usage", "request_id", httpx.RequestID(r.Context()), "error", fmt.Sprintf("%T", err))
		httpx.WriteError(w, r, http.StatusServiceUnavailable, "server_error", "usage_unavailable", "暂时无法读取用量，请稍后重试")
	}
}
