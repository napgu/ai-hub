package server

import (
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/wsw/codex-gateway/internal/store"
)

type codexAmount struct {
	Amount string `json:"amount"`
	Unit   string `json:"unit"`
}

type codexUsagePeriod struct {
	Period      string       `json:"period"`
	PeriodStart int64        `json:"period_start"`
	PeriodEnd   int64        `json:"period_end"`
	Current     codexAmount  `json:"current_usage_amount"`
	Limit       *codexAmount `json:"effective_usage_limit"`
}

type codexUsageResponse struct {
	Reached      bool               `json:"reached"`
	UsagePeriods []codexUsagePeriod `json:"usage_periods"`
}

// Codex accepts 2–9 fractional digits and an unsigned 64-bit whole part.
// Round the sum once, checking the whole part after any carry.
func formatCodexUsage(month store.UsageMonth) (codexUsageResponse, error) {
	total, ok := new(big.Rat).SetString(month.ChargedUSD)
	if !ok || total.Sign() < 0 {
		return codexUsageResponse{}, errors.New("invalid monthly charge")
	}
	whole, fraction, _ := strings.Cut(total.FloatString(9), ".")
	if _, err := strconv.ParseUint(whole, 10, 64); err != nil {
		return codexUsageResponse{}, err
	}
	amount := whole + "." + fraction[:2] + strings.TrimRight(fraction[2:], "0")
	// Neither rolling plans nor a wallet impose a calendar-month spend cap.
	return codexUsageResponse{UsagePeriods: []codexUsagePeriod{{
		Period: "month", PeriodStart: month.PeriodStart.Unix(), PeriodEnd: month.PeriodEnd.Unix(),
		Current: codexAmount{Amount: amount, Unit: "usd"},
	}}}, nil
}

func (s *Server) codexUsage(w http.ResponseWriter, r *http.Request) {
	key := apiKeyFrom(r.Context())
	month, err := s.store.UsageMonth(r.Context(), key.UserID, key.ID)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	usage, err := formatCodexUsage(month)
	if err != nil {
		s.usageReadError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}
