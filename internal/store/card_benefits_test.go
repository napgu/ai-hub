package store

import (
	"errors"
	"testing"
	"time"
)

func TestCardBenefitRejectsMixedOrComputedFields(t *testing.T) {
	for _, b := range []CardBenefit{
		{}, {Kind: "OTHER"},
		{Kind: "GIFT", GugaAmount: "0"},
		{Kind: "GIFT", GugaAmount: "-1"},
		{Kind: "GIFT", GugaAmount: "0.0000001"},
		{Kind: "GIFT", GugaAmount: "3", CNYAmount: "2"},
		{Kind: "GIFT", GugaAmount: "3", PeriodDays: 1},
		{Kind: "TOPUP", CNYAmount: "2", GugaAmount: "3"},
		{Kind: "TOPUP", CNYAmount: "2", GugaPerCNY: "1000"},
		{Kind: "TOPUP", CNYAmount: "-1"},
		{Kind: "SUB", Name: "x", PeriodDays: 3651, AllowanceUSD: "1", ModelIDs: []string{"x"}},
		{Kind: "SUB", Name: "x", PeriodDays: 1, PeriodCount: 100, AllowanceUSD: "1", ModelIDs: []string{"x"}},
		{Kind: "SUB", Name: "x", PeriodDays: 1, PeriodCount: -1, AllowanceUSD: "1", ModelIDs: []string{"x"}},
		{Kind: "SUB", Name: "x", PeriodDays: 1, AllowanceUSD: "1"},
		{Kind: "SUB", Name: "x", PeriodDays: 1, AllowanceUSD: "0", ModelIDs: []string{"x"}},
		{Kind: "SUB", Name: " ", PeriodDays: 1, AllowanceUSD: "1", ModelIDs: []string{"x"}},
		{Kind: "RATE", ChannelName: "untrusted"},
		{Kind: "RATE", GugaAmount: "1"},
	} {
		if _, err := normalizeCardBenefitTx(t.Context(), nil, b); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unexpected validation result for %+v: %v", b, err)
		}
	}
	gift, err := normalizeCardBenefitTx(t.Context(), nil, CardBenefit{Kind: "GIFT", GugaAmount: "2.310000"})
	if err != nil || gift.GugaAmount != "2.31" {
		t.Fatalf("normalize gift %+v: %v", gift, err)
	}
}

func TestCardPreviewWindow(t *testing.T) {
	now := time.Date(2027, 1, 12, 8, 30, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	for _, c := range []UserCard{{UsedAt: &now}, {ExpiresAt: &now}, {ReceivedAt: future}} {
		if q, err := previewCardTx(t.Context(), nil, c, now); err != nil || q.Blocked == "" || q.QuoteToken != "" {
			t.Fatalf("unexpected card eligibility %+v: %v", q, err)
		}
	}
}

func TestWalletSelectionValidation(t *testing.T) {
	id := "22dca5fd-89cc-432f-82b4-b05e48bfb7ff"
	if !validCardSelection([]string{id}) {
		t.Fatal("valid selection rejected")
	}
	for _, ids := range [][]string{nil, {""}, {"invalid"}, {id, id}, make([]string, 101)} {
		if validCardSelection(ids) {
			t.Fatalf("invalid selection accepted %v", ids)
		}
	}
	for _, filter := range []CardFilter{{Sort: "received desc"}, {Order: "desc nulls first"}} {
		if _, err := filter.orderBy(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unsupported sort %+v: %v", filter, err)
		}
	}
}
