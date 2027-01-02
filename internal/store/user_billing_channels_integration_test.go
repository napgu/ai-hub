//go:build integration

package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
)

func selectedUserChannel(t *testing.T, f *billingPlanFixture) BillingChannel {
	t.Helper()
	channel, err := f.s.CreateBillingChannel(f.ctx, BillingChannelWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "grant private channel", f.now),
		Name:               "Private", Access: &BillingChannelAccess{
			Visibility: "selected", MemberIDs: []string{f.user.ID}, DefaultUserIDs: []string{f.user.ID},
		},
		Families: map[string]BillingChannelFamily{
			"gpt":    {Enabled: true, Multiplier: "0.6"},
			"gemini": {Enabled: true, Multiplier: "0.8"},
			"claude": {Enabled: false, Multiplier: "1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func TestUserBillingChannelPermissions(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	f.fund(t, "10")
	private := selectedUserChannel(t, f)
	options, err := s.ListUserBillingChannels(ctx, f.user.ID)
	if err != nil || len(options) != 2 || options[0].ID != private.ID || options[0].Visibility != "selected" ||
		!options[0].IsDefault || options[1].IsDefault || options[1].Visibility != "public" || options[1].ID != f.key.ChannelID {
		t.Fatalf("user channel choices = %+v, %v", options, err)
	}
	for _, option := range options {
		if option.ProviderMode != "" || option.AccountIDs != nil || option.MemberIDs != nil ||
			option.MemberMultipliers != nil || option.DefaultUserIDs != nil || option.KeyCounts != nil {
			t.Fatalf("leaked administrative data: %+v", option)
		}
	}
	promo, err := s.UserBillingPromotions(ctx, f.user.ID)
	if err != nil || !reflect.DeepEqual(promo.DefaultChannel, &options[0]) {
		t.Fatalf("default channel preview = %+v, %v", promo.DefaultChannel, err)
	}

	// The same ID is invisible to another user even when explicitly supplied.
	other := globalUsageIntegrationKey(t, ctx, s, f.actor, "nonmember")
	options, err = s.ListUserBillingChannels(ctx, f.actor.ID)
	if err != nil || len(options) != 1 || options[0].ID != f.key.ChannelID || !options[0].IsDefault || other.ChannelID != f.key.ChannelID {
		t.Fatalf("nonmember choices = %+v, %v", options, err)
	}
	bad := appAuthorizationParams(f.actor.ID, "nonmember")
	bad.Key.ChannelID = private.ID
	if _, err = s.CreateAPIKey(ctx, bad.Key); !errors.Is(err, ErrInvalidAPIKeyChannel) {
		t.Fatalf("unauthorized new Key: %v", err)
	}
	if _, err = s.SetAPIKeyChannel(ctx, BillingWriteParams{ActorUserID: f.actor.ID}, other.ID, private.ID, true); !errors.Is(err, ErrInvalidAPIKeyChannel) {
		t.Fatalf("unauthorized rebinding: %v", err)
	}
	if _, _, err = s.ConfirmAppAuthorization(ctx, bad); !errors.Is(err, ErrInvalidAPIKeyChannel) {
		t.Fatalf("unauthorized app grant: %v", err)
	}

	if _, _, err = s.ConfirmAppAuthorization(ctx, appAuthorizationParams(f.actor.ID, "legitimate")); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ConfirmAppAuthorization(ctx, bad); !errors.Is(err, ErrInvalidAPIKeyChannel) {
		t.Fatalf("unauthorized selection on app reuse: %v", err)
	}

	fresh := globalUsageIntegrationKey(t, ctx, s, f.user, "private")
	app := appAuthorizationParams(f.user.ID, "private-app")
	key, created, err := s.ConfirmAppAuthorization(ctx, app)
	if err != nil || !created || fresh.ChannelID != private.ID || key.ChannelID != private.ID {
		t.Fatalf("personal default for Key/app = %s/%s, %v", fresh.ChannelID, key.ChannelID, err)
	}
	if old, err := s.GetAPIKey(ctx, f.user.ID, f.key.ID); err != nil || old.ChannelID != f.key.ChannelID {
		t.Fatalf("personal default rebound an existing Key: %+v, %v", old, err)
	}
	if _, err = s.CatalogAccessForKey(ctx, f.user.ID, fresh.ID); err != nil {
		t.Fatal(err)
	}
	pending := billingIntegrationReserveAndComplete(t, ctx, s, f.user, fresh, "before-revocation", f.now, 2_000_000, "1", "billing-priced-model")
	_, err = s.UpdateBillingChannel(ctx, BillingChannelWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "revoke private channel", f.now),
		Name:               private.Name, ChannelID: private.ID, Revision: private.Revision, Families: private.Families,
		Access: &BillingChannelAccess{Visibility: "selected"},
	})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := s.ListAPIKeys(ctx, f.user.ID)
	if err != nil || len(keys) != 3 {
		t.Fatalf("list after revocation: %v", err)
	}
	for _, k := range keys {
		if k.ID != f.key.ID && (k.ChannelName != "" || k.ChannelID != private.ID || k.Status != StatusActive) {
			t.Fatalf("revoked Key retained a name, was disabled or rebound: %+v", k)
		}
	}
	if _, err = s.KeyUsage(ctx, f.user.ID, fresh.ID); !errors.Is(err, ErrChannelRevoked) {
		t.Fatalf("usage snapshot after revocation: %v", err)
	}
	if _, err = s.CatalogAccessForKey(ctx, f.user.ID, fresh.ID); !errors.Is(err, ErrChannelRevoked) {
		t.Fatalf("websocket preflight after revocation: %v", err)
	}
	for _, endpoint := range []string{"responses", "models", "messages.count_tokens"} {
		admit := billingIntegrationAdmission(f.user, fresh, "channel-revoked-"+endpoint, f.now)
		admit.Usage.Endpoint = endpoint
		if endpoint != "responses" {
			admit.Billing = nil
		}
		if _, err = s.AdmitRequest(ctx, admit); !errors.Is(err, ErrChannelRevoked) {
			t.Fatalf("revoked channel on %s: %v", endpoint, err)
		}
	}
	if _, _, err = s.ConfirmAppAuthorization(ctx, appAuthorizationParams(f.user.ID, "private-reuse")); !errors.Is(err, ErrChannelRevoked) {
		t.Fatalf("revoked app reuse: %v", err)
	}
	if _, err = s.ConsumeAppCode(ctx, app.CodeHash, app.CodeChallenge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked app exchange: %v", err)
	}
	actor := BillingWriteParams{ActorUserID: f.user.ID}
	if _, err = s.SetAPIKeyChannel(ctx, actor, fresh.ID, private.ID, true); !errors.Is(err, ErrInvalidAPIKeyChannel) {
		t.Fatalf("reselecting a revoked channel: %v", err)
	}
	if _, err = s.SetAPIKeyChannel(ctx, actor, fresh.ID, f.key.ChannelID, false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CatalogAccessForKey(ctx, f.user.ID, fresh.ID); err != nil {
		t.Fatalf("failed to restore channel: %v", err)
	}
	after := globalUsageIntegrationKey(t, ctx, s, f.user, "restored")
	if after.ChannelID != f.key.ChannelID {
		t.Fatal("revocation retained an inaccessible default")
	}
	settled, err := s.SettleBilling(ctx, pending.RequestID, f.now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertBillingChannelSettlement(t, settled, "1.200000000000", "1.200000000000", "0.000000000000")
}

func TestUserBillingChannelRates(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	f.fund(t, "20")
	other, otherKey := billingIntegrationPrincipal(t, ctx, s, "channel-regular")
	regular := *f
	regular.user, regular.key = other, otherKey
	regular.fund(t, "10")
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=1.5 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_channel_user_multipliers(channel_id,user_id,gpt,claude)
		VALUES($1,$2,0.8,1.234567890123)`, f.key.ChannelID, f.user.ID); err != nil {
		t.Fatal(err)
	}
	checkPrice := func(user, rate, public string) {
		t.Helper()
		choices, err := s.ListUserBillingChannels(ctx, user)
		if err != nil || len(choices) != 1 {
			t.Fatalf("user prices: %v", err)
		}
		gpt := choices[0].Families["gpt"]
		if gpt.Multiplier != rate || gpt.PublicMultiplier != public || choices[0].Families["gemini"].PublicMultiplier != "" ||
			choices[0].Families["gemini"].Multiplier != "1.000000000000" || choices[0].MemberMultipliers != nil {
			t.Fatalf("effective families: %+v", choices[0])
		}
		if public != "" && choices[0].Families["claude"].Multiplier != "1.234567890123" {
			t.Fatalf("lost surcharge precision: %+v", choices[0])
		}
		promo, err := s.UserBillingPromotions(ctx, user)
		if err != nil || !reflect.DeepEqual(promo.DefaultChannel, &choices[0]) {
			t.Fatalf("promotion channel: %+v, %v", promo.DefaultChannel, err)
		}
	}
	checkPrice(f.user.ID, "0.800000000000", "1.500000000000")
	checkPrice(other.ID, "1.500000000000", "")
	// The first request spans public and personal price changes. It settles
	// through a restarted gateway using a subscription and wallet together.
	if _, err := s.PutSubscription(ctx, PutSubscriptionParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "mixed personal pricing", f.now),
		UserID:             f.user.ID, Name: "Split", Tier: BillingTierDay, AllowanceUSD: "1", ModelIDs: []string{"billing-priced-model"},
	}); err != nil {
		t.Fatal(err)
	}
	const pending = "channel-custom-price"
	if _, err := s.AdmitRequest(ctx, billingIntegrationAdmission(f.user, f.key, pending, f.now)); err != nil {
		t.Fatal(err)
	}
	full := billingIntegrationReserveAndComplete(t, ctx, s, other, otherKey, "channel-regular-price", f.now, 2_000_000, "1", "billing-priced-model")
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_channels SET gpt_multiplier=1.2 WHERE is_default`); err != nil {
		t.Fatal(err)
	}
	checkPrice(f.user.ID, "0.800000000000", "1.200000000000")
	next := globalUsageIntegrationKey(t, ctx, s, f.user, "stillcustom")
	second := billingIntegrationReserveAndComplete(t, ctx, s, f.user, next, "second-key-price", f.now, 2_000_000, "1", "billing-priced-model")
	if _, err := s.db.ExecContext(ctx, `DELETE FROM billing_channel_user_multipliers`); err != nil {
		t.Fatal(err)
	}
	checkPrice(f.user.ID, "1.200000000000", "")
	if _, err := s.CompleteUsageRequest(ctx, CompleteUsageRequestParams{
		RequestID: pending, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
		InputTokens: 2_000_000, ActualModel: "billing-priced-model",
	}); err != nil {
		t.Fatal(err)
	}
	restarted := modelMultiplierIntegrationReopen(t, ctx, s)
	if n, err := restarted.RetryUnsettledRequests(ctx, 10); err != nil || n != 1 {
		t.Fatalf("unsettled channel recovery = %d, %v", n, err)
	}
	billingIntegrationAssertAllocations(t, ctx, restarted, pending, []string{"subscription", "cash"}, []string{"1.000000000000", "0.600000000000"})
	reset := billingIntegrationReserveAndComplete(t, ctx, s, f.user, f.key, "channel-reset-price", f.now, 2_000_000, "1", "billing-priced-model")
	for _, test := range []struct{ id, cost string }{
		{pending, "1.600000000000"}, {full.RequestID, "3.000000000000"},
		{second.RequestID, "1.600000000000"}, {reset.RequestID, "2.400000000000"},
	} {
		for range 2 {
			got, err := s.SettleBilling(ctx, test.id, f.now.Add(2*time.Second))
			if err != nil {
				t.Fatal(err)
			}
			assertBillingChannelSettlement(t, got, test.cost, test.cost, "0.000000000000")
		}
	}

	// Configuration read failures must not fall back to the public price.
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE billing_channel_user_multipliers RENAME TO offline_rates`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdmitRequest(ctx, billingIntegrationAdmission(f.user, f.key, "channel-missing-rates", f.now)); err == nil {
		t.Fatal("admission fell back to list price")
	}
	if _, err := s.ListUserBillingChannels(ctx, f.user.ID); err == nil {
		t.Fatal("picker fell back to list price")
	}
}

// Seller-internal requests use the real seller identity and a synthetic
// history Key. A personal default belongs exclusively to physical Keys.
func TestUserBillingChannelSellerAndPerRequestPricing(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	billingIntegrationModelScopes(t, ctx, s, config.DefaultImageModel, "billing-priced-model")
	f.fund(t, "10")
	selectedUserChannel(t, f)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_channel_user_multipliers(channel_id,user_id,gpt)
		VALUES($1,$2,0.8)`, f.key.ChannelID, f.user.ID); err != nil {
		t.Fatal(err)
	}
	synthetic := APIKey{UserID: f.user.ID, KeyPrefix: "plan-quota"}
	if err := s.db.QueryRowContext(ctx, `INSERT INTO api_key_history(id,user_id,key_prefix,created_at)
		VALUES(gen_random_uuid(),$1,'plan-quota',now()) RETURNING id`, f.user.ID).Scan(&synthetic.ID); err != nil {
		t.Fatal(err)
	}
	reserved := billingIntegrationReserveAndComplete(t, ctx, s, f.user, synthetic, "channel-seller-cost", f.now, 2_000_000, "1", "billing-priced-model")
	snapshot, err := readTestBillingChannelSnapshot(f, reserved.RequestID)
	if err != nil || snapshot["platform"].ID != f.key.ChannelID || snapshot["platform"].Multiplier != "0.800000000000" {
		t.Fatalf("seller channel = %+v, %v", snapshot, err)
	}
	if _, err := s.SetAlphaSearchPrice(ctx, AlphaSearchPriceWriteParams{
		BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "set search price", f.now),
		USDPerRequest:      "0.01", Revision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		request AdmitRequestParams
		amount  string
	}{
		{searchTestAdmission(f, "channel-custom-search"), "0.008"},
		{imageTestAdmission(f, "channel-custom-image", "images.generations"), "0.04"},
	} {
		if _, err := s.AdmitRequest(ctx, test.request); err != nil {
			t.Fatal(err)
		}
		id := test.request.Usage.RequestID
		if _, err := s.CompleteUsageRequest(ctx, CompleteUsageRequestParams{
			RequestID: id, State: "completed", HTTPStatus: 200, CompletedAt: f.now.Add(time.Second),
			ActualModel: test.request.Usage.Model, UpstreamAccountID: upstreamIntegrationAccountID("per-request"),
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.SettleRequest(ctx, id, f.now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
		var amount string
		if err := s.db.QueryRowContext(ctx, `SELECT trim_scale(charged_usd)::text FROM billing_ledger_entries WHERE request_id=$1`, id).Scan(&amount); err != nil || amount != test.amount {
			t.Fatalf("per-request cost for %s = %s, %v", id, amount, err)
		}
	}
}
