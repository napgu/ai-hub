//go:build integration

package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestChannelAccessAtomicWritesAndPersonalDefaults(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	write := func() BillingWriteParams { return billingIntegrationWrite(t, f.actor.ID, "channel members", f.now) }
	channels, err := s.ListBillingChannels(ctx)
	if err != nil || len(channels) != 1 || channels[0].Visibility != "public" || channels[0].KeyCounts[f.user.ID] != 1 {
		t.Fatalf("existing channels = %+v, %v", channels, err)
	}
	base := channels[0]
	change := func(c BillingChannel, a *BillingChannelAccess) BillingChannelWriteParams {
		return BillingChannelWriteParams{BillingWriteParams: write(), ChannelID: c.ID, Name: c.Name, Families: c.Families, Revision: c.Revision, Access: a}
	}
	personal := BillingChannelAccess{Visibility: "selected", MemberIDs: []string{f.actor.ID, f.user.ID}, DefaultUserIDs: []string{f.user.ID}}
	if _, err = s.UpdateBillingChannel(ctx, change(base, &personal)); !errors.Is(err, ErrDefaultBillingChannel) {
		t.Fatalf("private site default accepted: %v", err)
	}
	create := BillingChannelWriteParams{BillingWriteParams: write(), Name: "members only", Families: base.Families, Access: &personal}
	private, err := s.CreateBillingChannel(ctx, create)
	if err != nil || private.Visibility != "selected" || len(private.MemberIDs) != 2 || !slices.Equal(private.DefaultUserIDs, []string{f.user.ID}) {
		t.Fatalf("private channel = %+v, %v", private, err)
	}
	slices.Reverse(personal.MemberIDs)
	replay, err := s.CreateBillingChannel(ctx, create)
	if err != nil || !reflect.DeepEqual(replay, private) {
		t.Fatalf("reordered replay = %+v, %v", replay, err)
	}
	personal.DefaultUserIDs = nil
	if _, err = s.CreateBillingChannel(ctx, create); !errors.Is(err, ErrConflict) {
		t.Fatalf("operation reused for different grants: %v", err)
	}

	legacy := change(private, nil)
	legacy.Name = "renamed"
	private, err = s.UpdateBillingChannel(ctx, legacy)
	if err != nil || private.Visibility != "selected" || len(private.MemberIDs) != 2 || len(private.DefaultUserIDs) != 1 {
		t.Fatalf("legacy edit lost policy: %+v %v", private, err)
	}
	if _, err = s.UpdateBillingChannel(ctx, change(private, &BillingChannelAccess{Visibility: "selected", MemberIDs: []string{uuid.NewString()}})); !errors.Is(err, ErrConflict) {
		t.Fatalf("nonexistent member: %v", err)
	}
	prices := BillingChannelAccess{Visibility: "public", DefaultUserIDs: []string{f.user.ID}, MemberMultipliers: []BillingChannelMemberMultiplier{
		{UserID: f.actor.ID, GPT: "1.3"}, {UserID: f.user.ID, GPT: "0.500", Claude: "2"},
	}}
	base, err = s.UpdateBillingChannel(ctx, change(base, &prices))
	if err != nil || len(base.MemberMultipliers) != 2 || !slices.Equal(base.DefaultUserIDs, []string{f.user.ID}) {
		t.Fatalf("public channel = %+v, %v", base, err)
	}
	if _, err = s.UpdateBillingChannel(ctx, change(private, &private.BillingChannelAccess)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale editor restored old default: %v", err)
	}
	channels, err = s.ListBillingChannels(ctx)
	if err != nil || len(channels) != 2 || len(channels[1].MemberIDs) != 2 || len(channels[1].DefaultUserIDs) != 0 {
		t.Fatalf("moved personal default or lost previous members: %+v %v", channels, err)
	}
	// An audit failure must roll back grants, defaults, prices and revisions together.
	if _, err = s.db.ExecContext(ctx, `CREATE FUNCTION reject_channel_test_audit() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN RAISE EXCEPTION 'synthetic audit failure'; END $$;
        CREATE TRIGGER reject_channel_test_audit BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_channel_test_audit()`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateBillingChannel(ctx, change(base, &BillingChannelAccess{Visibility: "public"})); err == nil {
		t.Fatal("audit failure committed")
	}
	after, err := s.ListBillingChannels(ctx)
	if err != nil || !reflect.DeepEqual(after, channels) {
		t.Fatalf("partial channel write: %+v %v", after, err)
	}
}
