package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRateCardInput(t *testing.T) {
	draft := CardBenefit{Kind: "RATE", ChannelID: "42536e65-7c80-42b4-94a5-28742a69e0f3", DurationDays: 7, Rates: map[string]string{"gpt": "0.70", "gemini": "0.000000000001", "claude": "1.2"}}
	result, err := normalizeCardRates(draft)
	if err != nil || result.Rates["gpt"] != "0.7" || draft.Rates["gpt"] != "0.70" {
		t.Fatalf("normalize card rates %+v, %v", result, err)
	}
	for _, rates := range []map[string]string{nil, {}, {"unknown": "1"}, {"gpt": "0"}, {"gpt": "1e-2"}, {"gpt": "-1"}, {"gpt": "0.0000000000001"}, {"gpt": "1000000000000000000"}} {
		b := draft
		b.Rates = rates
		if _, err := normalizeCardRates(b); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid rate %v", rates)
		}
	}
	for _, days := range []int{0, -1, 36501} {
		b := draft
		b.DurationDays = days
		if _, err := normalizeCardRates(b); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted duration %d", days)
		}
	}
	if value, ok, err := rateWithCard("100000000000000001.000000000002", "100000000000000001.000000000001"); err != nil || !ok || value != "100000000000000001.000000000001" {
		t.Fatalf("decimal precision lost: %s %t %v", value, ok, err)
	}
}

func TestRateCardSnapshotIsPlatformOnly(t *testing.T) {
	channel := BillingChannel{ID: "ch", Families: map[string]BillingChannelFamily{
		"gpt": {Enabled: true, Multiplier: "1.0"}, "gemini": {Enabled: true, Multiplier: "0.50"}, "claude": {Enabled: true, Multiplier: "0.4"},
	}}
	err := channel.applyCardRates([]byte(`{
        "gpt":{"id":"private-grant","multiplier":"0.7","ends_at":"2029-01-01T00:00:00Z"},
        "gemini":{"id":"same-grant","multiplier":"0.5","ends_at":"2029-01-01T00:00:00Z"},
        "claude":{"id":"higher-grant","multiplier":"0.7","ends_at":"2029-01-01T00:00:00Z"}
    }`))
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(channel); err != nil || strings.Contains(string(raw), "-grant") {
		t.Fatalf("member projection revealed grant identity: %s, %v", raw, err)
	}
	layers := []fundingLayer{{kind: FundingLayerSelf, tenant: true}, {kind: FundingLayerSubscription, tenant: true}, {kind: FundingLayerGroup}, {kind: FundingLayerPersonal}}
	for _, tc := range []struct{ model, price, grant string }{{"gpt-test", "0.7", "private-grant"}, {"gemini-test", "0.50", ""}, {"claude-test", "0.4", ""}} {
		prices := fundingChannelSnapshot(&channel, tc.model, layers)
		if len(prices) != 2 || prices["platform"].Multiplier != tc.price || prices["platform"].RateGrantID != tc.grant || prices["member"].Multiplier != "1" || prices["member"].RateGrantID != "" {
			t.Fatalf("unexpected snapshot for %s: %+v", tc.model, prices)
		}
	}
	if got := fundingChannelSnapshot(&channel, "gpt-test", layers[:1]); len(got) != 0 {
		t.Fatalf("charged self-use: %+v", got)
	}
}

func TestCardSelectionDiscountScopes(t *testing.T) {
	preview := func(channel, family, price string) CardPreview {
		return CardPreview{Card: UserCard{Benefit: CardBenefit{ChannelID: channel}}, Rates: map[string]string{family: price}}
	}
	list := []CardPreview{
		preview("one", "gpt", "0.800000000002"),
		preview("two", "gpt", "0.1"),
		preview("one", "gemini", "0.2"),
		preview("one", "gpt", "0.800000000001"),
		preview("one", "gpt", "0.3"),
	}
	list[4].Blocked = "expired"
	if err := combineSelectedRates(list); err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{0, 3} {
		if list[index].Rates["gpt"] != "0.800000000001" || len(list[index].Warnings) == 0 {
			t.Fatalf("missing best rate or warning %+v", list[index])
		}
	}
	if list[1].Rates["gpt"] != "0.1" || list[2].Rates["gemini"] != "0.2" || len(list[1].Warnings)+len(list[2].Warnings)+len(list[4].Warnings) != 0 {
		t.Fatalf("crossed channel or family %+v", list)
	}
}
