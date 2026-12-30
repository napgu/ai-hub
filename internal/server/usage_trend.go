package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

type usageTrendRepository interface {
	UsageTrend(context.Context, string, []time.Time) ([]store.UsageInterval, error)
}

type usageTrendDay struct {
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	Tokens       int64  `json:"tokens"`
	ChargedUSD   string `json:"charged_usd"`
}

// The browser supplies consecutive midnights so the daily total matches
// clicking through to the same day in Usage, even across DST changes.
func usageDayBoundaries(values []string) []time.Time {
	if len(values) < 2 || len(values) > 31 {
		return nil
	}
	times := make([]time.Time, len(values))
	for i, value := range values {
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return nil
		}
		times[i] = at.UTC()
		if i > 0 {
			span := at.Sub(times[i-1])
			if span < 22*time.Hour || span > 26*time.Hour {
				return nil
			}
		}
	}
	return times
}

// The overview is strictly personal, including for owners. There is no
// management mode and no user selector on this endpoint.
func (s *Server) usageTrendJSON(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	boundaries := usageDayBoundaries(query["boundary"])
	if boundaries == nil || query.Get("scope") != "self" || query.Has("user_id") {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_usage_filter", "统计筛选条件无效")
		return
	}
	repo := s.usageTrendRepo
	if repo == nil && s.store != nil {
		repo = s.store
	}
	if repo == nil {
		internalError(s, w, r, "usage trend", errors.New("usage repository unavailable"))
		return
	}
	days, err := repo.UsageTrend(r.Context(), userFrom(r.Context()).ID, boundaries)
	if err != nil {
		internalError(s, w, r, "usage trend", err)
		return
	}
	daily := make([]usageTrendDay, len(days))
	for i, day := range days {
		daily[i] = usageTrendDay{
			Requests: day.Requests, InputTokens: day.InputTokens, OutputTokens: day.OutputTokens,
			Tokens: day.InputTokens + day.OutputTokens, ChargedUSD: day.ChargedUSD,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"daily": daily})
}
