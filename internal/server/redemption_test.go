package server

import "testing"

func TestRedemptionRequestValidation(t *testing.T) {
	for _, raw := range []string{
		`{"benefit":{"kind":"SUB","period_count":0}}`,
		`{"card_expires_at":null,"benefit":{"kind":"RATE","rates":{"gpt":"0.7"}}}`,
	} {
		if err := validateCardObject([]byte(raw), 0); err != nil {
			t.Errorf("valid request %s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		`{"benefit":{"kind":"SUB"}}`,
		`{"benefit":{"kind":"SUB","period_count":null}}`,
		`{"benefit":{"kind":"SUB","period_count":1,"period_count":0}}`,
		`{"benefit":{"kind":"RATE","rates":{"gpt":"1","gpt":"2"}}}`,
		`{"code":"one","Code":"two"}`,
		`{"code":"one"}{}`,
	} {
		if err := validateCardObject([]byte(raw), 0); err == nil {
			t.Errorf("accepted ambiguous request %s", raw)
		}
	}
}
