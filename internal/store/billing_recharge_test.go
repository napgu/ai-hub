package store

import (
	"context"
	"errors"
	"testing"
)

func TestRechargeRejectsInvalidAmountOrQuoteBeforeTransaction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, guga, cny, rate string
	}{
		{name: "missing"},
		{name: "both", guga: "10", cny: "10"},
		{name: "direct with rate", guga: "10", rate: "2"},
		{name: "zero direct", guga: "0.00"},
		{name: "negative direct", guga: "-1"},
		{name: "signed direct", guga: "+1"},
		{name: "direct precision", guga: "1.1234567"},
		{name: "direct range", guga: "1000000000000000000"},
		{name: "zero CNY", cny: "0"},
		{name: "zero rate", cny: "10", rate: "0"},
		{name: "rate precision", cny: "10", rate: "1.1234567890123"},
		{name: "invalid rate", cny: "10", rate: "NaN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (&Store{}).RechargeUser(context.Background(), RechargeUserParams{
				BillingWriteParams: BillingWriteParams{OperationID: "550e8400-e29b-41d4-a716-446655440000", ActorUserID: "owner", Reason: "test"},
				UserID:             "member", GugaAmount: tc.guga, CNYAmount: tc.cny, ExpectedUSDPerCNY: tc.rate,
			})
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("RechargeUser error = %v, want ErrInvalid", err)
			}
		})
	}
}
