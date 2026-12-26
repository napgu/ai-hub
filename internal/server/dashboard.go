package server

import (
	"encoding/csv"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

type usageSummary struct {
	Requests           int64   `json:"requests"`
	Tokens             int64   `json:"tokens"`
	OriginalCostUSD    string  `json:"original_cost_usd"`
	ChargedUSD         string  `json:"charged_usd"`
	InputTokens        int64   `json:"input_tokens"`
	CachedInputTokens  int64   `json:"cached_input_tokens"`
	CacheWriteTokens   int64   `json:"cache_write_tokens"`
	CacheWrite5mTokens int64   `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens int64   `json:"cache_write_1h_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	ReasoningTokens    int64   `json:"reasoning_tokens"`
	CacheRate          float64 `json:"cache_rate"`
	ErrorRate          float64 `json:"error_rate"`
	P95TTFTMillis      int64   `json:"p95_ttft_ms"`
	P95DurationMillis  int64   `json:"p95_duration_ms"`

	// Funding covers settled charges across all pages of the current filter.
	Funding *store.UsageFunding `json:"funding,omitempty"`
}

// The user and management pages share a session. Require both the Owner
// role and an unambiguous management request before exposing attribution
// or accepting a different user_id. An omitted scope is always personal.
func managementUsage(r *http.Request) bool {
	if userFrom(r.Context()).Role != store.UserRoleOwner {
		return false
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	return err == nil && slices.Equal(query["scope"], []string{"manage"})
}

func (s *Server) usageJSON(w http.ResponseWriter, r *http.Request) {
	filter, err := s.usageFilter(r)
	if err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_usage_filter", "统计筛选条件无效")
		return
	}
	requests, err := s.store.ListUsageRequests(r.Context(), filter)
	if err != nil {
		internalError(s, w, r, "list usage", err)
		return
	}
	exact, err := s.store.SummarizeUsageRequests(r.Context(), filter)
	if err != nil {
		internalError(s, w, r, "summarize usage", err)
		return
	}
	owner := managementUsage(r)
	accounts, err := s.usageAccountMetadata(r.Context(), requests, owner)
	if err != nil {
		internalError(s, w, r, "list usage account metadata", err)
		return
	}
	cleanedBefore, err := s.store.InformationCleanedBefore(r.Context())
	if err != nil {
		internalError(s, w, r, "get usage cleanup boundary", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summaryFromStore(exact), "requests": usageResponseDTO(requests, owner, accounts), "cleaned_before": cleanedBefore})
}

func (s *Server) usageCSV(w http.ResponseWriter, r *http.Request) {
	filter, err := s.usageFilter(r)
	if err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_usage_filter", "统计筛选条件无效")
		return
	}
	filter.Limit = 500
	requests, err := s.store.ListUsageRequests(r.Context(), filter)
	if err != nil {
		internalError(s, w, r, "export usage", err)
		return
	}
	owner := managementUsage(r)
	accounts, err := s.usageAccountMetadata(r.Context(), requests, owner)
	if err != nil {
		internalError(s, w, r, "export usage account metadata", err)
		return
	}
	writeUsageCSV(w, requests, owner, accounts)
}

func writeUsageCSV(w http.ResponseWriter, requests []store.UsageRequest, owner bool, accounts map[string]usageAccountIdentity) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="codex-gateway-usage.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	writer := csv.NewWriter(w)
	header := []string{
		"request_id", "user_id", "key_prefix", "project_id", "requested_model", "model",
		"requested_service_tier", "actual_service_tier", "pricing_service_tier", "context_class",
		"pricing_rule_version", "pricing_fallback_reason", "endpoint",
		"state", "http_status", "error_code", "requested_at", "ttft_ms", "duration_ms",
		"input_tokens", "cached_input_tokens", "cache_write_tokens", "cache_write_tokens_present", "cache_write_5m_tokens", "cache_write_1h_tokens", "cache_write_ttl_present",
		"output_tokens", "reasoning_tokens",
		"request_bytes", "response_bytes", "upstream_request_id",
		"route_features", "route_reason", "original_cost_usd", "charged_usd",
	}
	if owner {
		header = append(header, "upstream_account_id", "upstream_masked_email")
	}
	_ = writer.Write(header)
	for _, request := range requests {
		row := []string{
			request.RequestID, request.UserID, request.KeyPrefix, stringPointer(request.ProjectID),
			stringPointer(request.RequestedModel), request.Model,
			stringPointer(request.RequestedServiceTier), stringPointer(request.ActualServiceTier),
			stringPointer(request.PricingServiceTier), stringPointer(request.ContextClass),
			strconv.Itoa(request.PricingRuleVersion), stringPointer(request.PricingFallbackReason),
			request.Endpoint, request.State, intPointer(request.HTTPStatus), stringPointer(request.ErrorCode),
			request.RequestedAt.Format(time.RFC3339Nano), int64Pointer(request.TTFTMillis), int64Pointer(request.DurationMillis),
			strconv.FormatInt(request.InputTokens, 10), strconv.FormatInt(request.CachedInputTokens, 10),
			strconv.FormatInt(request.CacheWriteTokens, 10), strconv.FormatBool(request.CacheWriteTokensPresent),
			strconv.FormatInt(request.CacheWrite5mTokens, 10), strconv.FormatInt(request.CacheWrite1hTokens, 10), strconv.FormatBool(request.CacheWriteTTLPresent),
			strconv.FormatInt(request.OutputTokens, 10), strconv.FormatInt(request.ReasoningTokens, 10),
			strconv.FormatInt(request.RequestBytes, 10), strconv.FormatInt(request.ResponseBytes, 10),
			stringPointer(request.UpstreamRequestID),
			strings.Join(request.RouteFeatures, ","), request.RouteReason,
			stringPointer(request.OriginalCostUSD), stringPointer(request.ChargedUSD),
		}
		if owner {
			id := stringPointer(request.UpstreamAccountID)
			if !validUpstreamAccountID(id) {
				id = ""
			}
			row = append(row, id, accounts[id].MaskedEmail)
		}
		_ = writer.Write(row)
	}
	writer.Flush()
}

func (s *Server) usageFilter(r *http.Request) (store.UsageFilter, error) {
	query := r.URL.Query()
	if query.Has("device_id") {
		return store.UsageFilter{}, errors.New("device filtering is no longer supported")
	}
	until := time.Now().UTC().Add(time.Second)
	from := until.Add(-7 * 24 * time.Hour)
	var err error
	if value := query.Get("from"); value != "" {
		from, err = parseDashboardTime(value, false)
		if err != nil {
			return store.UsageFilter{}, err
		}
	}
	if value := query.Get("until"); value != "" {
		until, err = parseDashboardTime(value, true)
		if err != nil {
			return store.UsageFilter{}, err
		}
	}
	if !from.Before(until) || until.Sub(from) > 366*24*time.Hour {
		return store.UsageFilter{}, errors.New("usage interval is invalid")
	}
	user := userFrom(r.Context())
	userID := user.ID
	if query.Get("user_id") != "" && managementUsage(r) {
		userID = query.Get("user_id")
	}
	filter := store.UsageFilter{
		From: &from, Until: &until, UserID: userID,
		APIKeyID:  query.Get("api_key_id"),
		ProjectID: query.Get("project_id"), Model: query.Get("model"), State: query.Get("state"),
		Limit: 500,
	}
	if ids := query["upstream_account_id"]; len(ids) != 0 {
		// A hidden upstream column must not be inferable from counts or CSV.
		if !managementUsage(r) || len(ids) != 1 || !validUpstreamAccountID(ids[0]) {
			return store.UsageFilter{}, errors.New("invalid execution account filter")
		}
		filter.UpstreamAccountID = ids[0]
	}
	if status := query.Get("status"); status != "" {
		if len(status) == 3 && status[1:] == "xx" && status[0] >= '1' && status[0] <= '5' {
			filter.StatusClass = int(status[0] - '0')
		} else {
			value, err := strconv.Atoi(status)
			if err != nil || value < 100 || value > 599 {
				return store.UsageFilter{}, errors.New("invalid HTTP status filter")
			}
			filter.HTTPStatus = value
		}
	}
	return filter, nil
}

func parseDashboardTime(value string, endOfDay bool) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.UTC(), nil
	}
	parsed, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		parsed = parsed.Add(24 * time.Hour)
	}
	return parsed.UTC(), nil
}

func summarizeUsage(requests []store.UsageRequest) usageSummary {
	summary := usageSummary{OriginalCostUSD: "0", ChargedUSD: "0"}
	var errorsCount int64
	var ttft, duration []int64
	for _, request := range requests {
		summary.Requests++
		summary.InputTokens += request.InputTokens
		summary.CachedInputTokens += request.CachedInputTokens
		summary.CacheWriteTokens += request.CacheWriteTokens
		summary.CacheWrite5mTokens += request.CacheWrite5mTokens
		summary.CacheWrite1hTokens += request.CacheWrite1hTokens
		summary.OutputTokens += request.OutputTokens
		summary.ReasoningTokens += request.ReasoningTokens
		if (request.State == "failed" || request.State == "cancelled") || (request.HTTPStatus != nil && *request.HTTPStatus >= 400) || request.ErrorCode != nil {
			errorsCount++
		}
		if request.TTFTMillis != nil {
			ttft = append(ttft, *request.TTFTMillis)
		}
		if request.DurationMillis != nil {
			duration = append(duration, *request.DurationMillis)
		}
	}
	summary.Tokens = summary.InputTokens + summary.OutputTokens
	if summary.InputTokens > 0 {
		summary.CacheRate = float64(summary.CachedInputTokens) / float64(summary.InputTokens)
	}
	if summary.Requests > 0 {
		summary.ErrorRate = float64(errorsCount) / float64(summary.Requests)
	}
	summary.P95TTFTMillis = percentile95(ttft)
	summary.P95DurationMillis = percentile95(duration)
	return summary
}

func summaryFromStore(value store.UsageSummary) usageSummary {
	summary := usageSummary{
		Requests: value.RequestCount, OriginalCostUSD: value.OriginalCostUSD, ChargedUSD: value.ChargedUSD,
		Funding:           value.Funding,
		InputTokens:       value.InputTokens,
		CachedInputTokens: value.CachedInputTokens, OutputTokens: value.OutputTokens,
		CacheWriteTokens: value.CacheWriteTokens, CacheWrite5mTokens: value.CacheWrite5mTokens, CacheWrite1hTokens: value.CacheWrite1hTokens,
		ReasoningTokens: value.ReasoningTokens,
		P95TTFTMillis:   value.P95TTFTMillis, P95DurationMillis: value.P95DurationMillis,
	}
	summary.Tokens = summary.InputTokens + summary.OutputTokens
	if summary.InputTokens > 0 {
		summary.CacheRate = float64(summary.CachedInputTokens) / float64(summary.InputTokens)
	}
	if summary.Requests > 0 {
		summary.ErrorRate = float64(value.ErrorCount) / float64(summary.Requests)
	}
	return summary
}

func percentile95(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	index := (95*len(values) + 99) / 100
	if index < 1 {
		index = 1
	}
	return values[index-1]
}

func stringPointer(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func intPointer(value *int) string {
	if value == nil {
		return ""
	}
	return strconv.Itoa(*value)
}

func int64Pointer(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}
