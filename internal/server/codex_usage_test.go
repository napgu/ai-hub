package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestCodexUsageAmountsAndContract(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for raw, want := range map[string]string{
		"0": "0.00", "0.009": "0.009", "12.350000000000": "12.35", "12.345678901500": "12.345678902",
		"999999999999999999.999999999999":   "1000000000000000000.00",
		"18446744073709551615.123456789":    "18446744073709551615.123456789",
		"18446744073709551615.999999999500": "", "-1": "", "NaN": "", "": "",
	} {
		result, err := formatCodexUsage(store.UsageMonth{PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0), ChargedUSD: raw})
		if want == "" {
			if err == nil {
				t.Errorf("accepted malformed or out-of-range amount %q", raw)
			}
			continue
		}
		body, marshalErr := json.Marshal(result)
		expected := `{"reached":false,"usage_periods":[{"period":"month","period_start":1798761600,"period_end":1801440000,"current_usage_amount":{"amount":"` + want + `","unit":"usd"},"effective_usage_limit":null}]}`
		if err != nil || marshalErr != nil || string(body) != expected {
			t.Errorf("amount %q: %s, %v %v", raw, body, err, marshalErr)
		}
	}
}
