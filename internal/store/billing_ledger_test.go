package store

import "testing"

func TestUsageChargeFunding(t *testing.T) {
	zero, tiny := "0.000000000000", "0.000000000001"
	actual, charged, group, personal := "5.000000000002", "5.000000000001", "1.000000000000", "4.000000000001"
	delta := "-0.000000000001"
	got := usageChargeFunding(&actual, &charged, &group, &personal, &delta, &tiny)
	want := UsageFunding{
		GroupUSD: group, SubscriptionUSD: "4.000000000000", WalletGuga: tiny, WalletUSD: tiny,
		UncoveredUSD: tiny, SelfUseUSD: zero,
	}
	if got == nil || *got != want {
		t.Fatalf("mixed funding = %+v, want %+v", got, want)
	}
	self := usageChargeFunding(&actual, &zero, &zero, &zero, &zero, &zero)
	if self == nil || self.SelfUseUSD != actual || self.UncoveredUSD != zero || self.WalletGuga != zero {
		t.Fatalf("self-use funding = %+v", self)
	}
	uncovered := usageChargeFunding(&actual, &zero, &zero, &zero, &zero, &actual)
	if uncovered == nil || uncovered.UncoveredUSD != actual || uncovered.SelfUseUSD != zero || uncovered.WalletGuga != zero {
		t.Fatalf("uncovered funding = %+v", uncovered)
	}
}

func TestUsageChargeFundingOmitsUnreliableAmounts(t *testing.T) {
	zero, one, negativeTwo := "0.000000000000", "1.000000000000", "-2.000000000000"
	for name, split := range map[string]*UsageFunding{
		"unsettled":         usageChargeFunding(nil, nil, nil, nil, nil, nil),
		"unknown group":     usageChargeFunding(&one, &one, nil, &one, &zero, &zero),
		"missing debit":     usageChargeFunding(&one, &one, &zero, &one, nil, &zero),
		"invalid credit":    usageChargeFunding(&one, &one, &zero, &one, &one, &zero),
		"excessive debit":   usageChargeFunding(&one, &one, &zero, &one, &negativeTwo, &zero),
		"missing cost":      usageChargeFunding(nil, &one, &zero, &one, &zero, &zero),
		"inconsistent cost": usageChargeFunding(&one, &one, &zero, &one, &zero, &one),
	} {
		if split != nil {
			t.Errorf("%s unexpectedly reported %+v", name, split)
		}
	}
}
