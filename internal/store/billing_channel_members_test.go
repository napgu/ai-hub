package store

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestNormalizeChannelAccess(t *testing.T) {
	id := uuid.NewString()
	valid := BillingChannelMemberMultiplier{UserID: id, GPT: "0.25"}
	for _, tc := range []BillingChannelAccess{
		{Visibility: "unknown"},
		{Visibility: "public", MemberIDs: []string{id}},
		{Visibility: "selected", MemberIDs: []string{id, id}},
		{Visibility: "selected", DefaultUserIDs: []string{id}},
		{Visibility: "selected", MemberMultipliers: []BillingChannelMemberMultiplier{valid}},
		{Visibility: "public", DefaultUserIDs: []string{"invalid"}},
		{Visibility: "public", MemberMultipliers: []BillingChannelMemberMultiplier{valid, valid}},
		{Visibility: "public", MemberMultipliers: []BillingChannelMemberMultiplier{{UserID: id}}},
		{Visibility: "public", MemberMultipliers: []BillingChannelMemberMultiplier{{UserID: id, Gemini: "0"}}},
		{Visibility: "public", MemberMultipliers: []BillingChannelMemberMultiplier{{UserID: id, Claude: "0.0000000000001"}}},
	} {
		if _, err := normalizeChannelAccess(tc); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid access %+v: %v", tc, err)
		}
	}
}
