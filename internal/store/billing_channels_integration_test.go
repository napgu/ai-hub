//go:build integration

package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
)

func TestBillingChannelMigrationBindsOnlyOfficialPlansPostgresIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var upgrade Migration
	for _, migration := range migrations {
		if migration.Name == "0059_billing_channels.sql" {
			upgrade = migration
			break
		}
		if _, err := s.db.ExecContext(ctx, migration.SQL); err != nil {
			t.Fatalf("apply %s: %v", migration.Name, err)
		}
	}
	if upgrade.SQL == "" {
		t.Fatal("channel migration missing")
	}

	seller := legacyIntegrationUser(t, ctx, s, "prior-channel-seller", UserRoleMember)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_plans
		(name,price_usd,tier,allowance_usd,active,deleted_at,seller_user_id,updated_by_user_id,period_days,model_ids)
		VALUES ('official current',1,'day',10,true,NULL,NULL,$1,1,'["family:gpt"]'),
		       ('official inactive',1,'day',10,false,NULL,NULL,$1,1,'["family:gpt"]'),
		       ('official deleted',1,'day',10,false,now(),NULL,$1,1,'["family:gpt"]'),
		       ('seller',1,'day',10,true,NULL,$1,$1,1,'["family:gpt"]')`, seller.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, upgrade.SQL); err != nil {
		t.Fatal(err)
	}
	channel, err := scanBillingChannel(s.db.QueryRowContext(ctx, `SELECT `+billingChannelJSON+` FROM billing_channels c WHERE c.is_default`))
	if err != nil || !channel.IsDefault || channel.Name != "默认渠道" || channel.Revision != 1 {
		t.Fatalf("default channel = %+v, %v", channel, err)
	}
	for _, family := range billingChannelFamilies {
		setting := channel.Families[family]
		if !setting.Enabled || setting.Multiplier != "1.000000000000" {
			t.Fatalf("default setting %s = %+v", family, setting)
		}
	}
	var officials, sellers, versionChanges int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE seller_user_id IS NULL AND channel_id=$1),
		count(*) FILTER (WHERE seller_user_id IS NOT NULL AND channel_id IS NULL),
		count(*) FILTER (WHERE version<>1) FROM billing_plans`, channel.ID).Scan(&officials, &sellers, &versionChanges); err != nil {
		t.Fatal(err)
	}
	if officials != 3 || sellers != 1 || versionChanges != 0 {
		t.Fatalf("channel backfill changed rows or versions: officials=%d sellers=%d changed=%d", officials, sellers, versionChanges)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_plans SET channel_id=$1 WHERE seller_user_id IS NOT NULL`, channel.ID); !errors.Is(mapDBError("assign seller channel", err), ErrInvalid) {
		t.Fatalf("seller channel assignment: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE billing_plans SET channel_id=NULL WHERE seller_user_id IS NULL`); !errors.Is(mapDBError("remove official channel", err), ErrInvalid) {
		t.Fatalf("official channel removal: %v", err)
	}
}

func TestBillingChannelWritesAndKeyBindingsPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	s, ctx := f.s, f.ctx
	write := func() BillingWriteParams {
		return billingIntegrationWrite(t, f.actor.ID, "manage channels", f.now)
	}
	channels, err := s.ListBillingChannels(ctx)
	if err != nil || len(channels) != 1 || !channels[0].IsDefault {
		t.Fatalf("default channel = %+v, %v", channels, err)
	}
	defaultChannel := channels[0]
	defaultChannel.Families[config.ModelFamilyClaude] = BillingChannelFamily{Enabled: true, Multiplier: "1.5"}
	changed, err := s.UpdateBillingChannel(ctx, BillingChannelWriteParams{BillingWriteParams: write(), ChannelID: defaultChannel.ID,
		Name: defaultChannel.Name, Revision: defaultChannel.Revision, Families: defaultChannel.Families})
	if err != nil || changed.Families[config.ModelFamilyClaude].Multiplier != "1.500000000000" || changed.Revision != defaultChannel.Revision+1 {
		t.Fatalf("default channel edit: %+v, %v", changed, err)
	}
	if err := s.DeleteBillingChannel(ctx, DeleteBillingChannelParams{BillingWriteParams: write(), ChannelID: changed.ID, Revision: changed.Revision}); !errors.Is(err, ErrDefaultBillingChannel) {
		t.Fatalf("default channel delete: %v", err)
	}
	changed.Families[config.ModelFamilyGemini] = BillingChannelFamily{Enabled: false, Multiplier: "1"}
	changed, err = s.UpdateBillingChannel(ctx, BillingChannelWriteParams{BillingWriteParams: write(), ChannelID: changed.ID,
		Name: "新名字", Revision: changed.Revision, Families: changed.Families})
	if err != nil || changed.Name != "新名字" || !changed.IsDefault || changed.Families[config.ModelFamilyGemini].Enabled {
		t.Fatalf("default rename and family edit: %+v, %v", changed, err)
	}
	create := BillingChannelWriteParams{BillingWriteParams: write(), Name: "折扣渠道", Families: map[string]BillingChannelFamily{
		config.ModelFamilyGPT:    {Enabled: true, Multiplier: "0.500"},
		config.ModelFamilyGemini: {Enabled: false, Multiplier: "1"},
		config.ModelFamilyClaude: {Enabled: true, Multiplier: "2.5"},
	}}
	custom, err := s.CreateBillingChannel(ctx, create)
	if err != nil || custom.ID == "" || custom.IsDefault || custom.Revision != 1 || custom.Families[config.ModelFamilyGPT].Multiplier != "0.500000000000" {
		t.Fatalf("create channel: %+v, %v", custom, err)
	}
	customRetry, err := s.CreateBillingChannel(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	assertBillingPlanReplay(t, custom, customRetry)

	if !slices.Equal(custom.ModelIDs, []string{"billing-priced-model"}) || custom.ProviderMode != "all" {
		t.Fatalf("channel defaults: %+v", custom)
	}
	drop := func(c BillingChannel) error {
		return s.DeleteBillingChannel(ctx, DeleteBillingChannelParams{BillingWriteParams: write(), ChannelID: c.ID, Revision: c.Revision})
	}
	if err := drop(custom); !errors.Is(err, ErrBillingChannelInUse) {
		t.Fatalf("deleted channel with model: %v", err)
	}
	update := BillingChannelWriteParams{BillingWriteParams: write(), ChannelID: custom.ID, Revision: custom.Revision, Name: custom.Name, Families: custom.Families, IsDefault: true, ProviderMode: "selected", AccountIDs: []string{}}
	custom, err = s.UpdateBillingChannel(ctx, update)
	if err != nil || !custom.IsDefault || custom.ProviderMode != "selected" || len(custom.AccountIDs) > 0 {
		t.Fatalf("change default: %+v, %v", custom, err)
	}
	old, err := s.GetAPIKey(ctx, f.user.ID, f.key.ID)
	if err != nil || old.ChannelID != changed.ID || old.ChannelName != "新名字" || !old.AllowMemberChannel {
		t.Fatalf("existing key changed: %+v, %v", old, err)
	}
	next := globalUsageIntegrationKey(t, ctx, s, f.user, "other")
	if next.ChannelID != custom.ID || !next.AllowMemberChannel {
		t.Fatalf("wrong default for new key: %+v", next)
	}
	if _, err = s.SetAPIKeyChannel(ctx, write(), old.ID, custom.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's key changed: %v", err)
	}
	actor := BillingWriteParams{ActorUserID: f.user.ID}
	if _, err = s.SetAPIKeyChannel(ctx, actor, old.ID, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown channel: %v", err)
	}
	for range 2 {
		updated, err := s.SetAPIKeyChannel(ctx, actor, old.ID, custom.ID, false)
		if err != nil || updated.ChannelID != custom.ID || updated.AllowMemberChannel {
			t.Fatalf("key setting: %+v, %v", updated, err)
		}
	}
	lookedUp, err := s.LookupAPIKey(ctx, old.PublicID)
	if err != nil || lookedUp.ChannelID != custom.ID || lookedUp.AllowMemberChannel {
		t.Fatalf("lookup key channel: %+v, %v", lookedUp, err)
	}
	var audits int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE event_type='api_key.channel_changed'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit count %d, %v", audits, err)
	}

	if err = s.SyncModelAccessCatalog(ctx, []string{"billing-priced-model", "gpt-new"}); err != nil {
		t.Fatal(err)
	}
	channels, err = s.ListBillingChannels(ctx)
	if err != nil || len(channels) != 2 || !channels[0].IsDefault || channels[0].ID != custom.ID || !slices.Contains(channels[0].ModelIDs, "gpt-new") || slices.Contains(channels[1].ModelIDs, "gpt-new") {
		t.Fatalf("new catalog model: %+v, %v", channels, err)
	}
	change := ModelChannelWriteParams{BillingWriteParams: write(), Model: "billing-priced-model", ChannelIDs: []string{}, Revisions: map[string]int64{channels[0].ID: channels[0].Revision, channels[1].ID: channels[1].Revision}}
	for range 2 {
		if err := s.SetModelChannels(ctx, change); err != nil {
			t.Fatal(err)
		}
	}
	change.BillingWriteParams = write()
	if err := s.SetModelChannels(ctx, change); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale model grant: %v", err)
	}
	for _, models := range [][]string{{"gpt-new"}, {"gpt-new", "billing-priced-model"}} {
		if err := s.SyncModelAccessCatalog(ctx, models); err != nil {
			t.Fatal(err)
		}
	}
	channels, err = s.ListBillingChannels(ctx)
	if err != nil || !slices.Equal(channels[0].ModelIDs, []string{"gpt-new"}) || len(channels[1].ModelIDs) != 0 {
		t.Fatalf("sync overwrote grants: %+v, %v", channels, err)
	}
	if _, err := s.SetAPIKeyChannel(ctx, actor, old.ID, channels[1].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := drop(channels[1]); !errors.Is(err, ErrBillingChannelInUse) {
		t.Fatalf("deleted key channel: %v", err)
	}
	if _, err := s.SetAPIKeyChannel(ctx, actor, old.ID, custom.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := drop(channels[1]); err != nil {
		t.Fatal(err)
	}
}

func TestAPIKeyChannelUpgradePostgresIntegration(t *testing.T) {
	ctx := t.Context()
	s := newInformationIntegrationStore(t, ctx)
	migrations, err := EmbeddedMigrations()
	if err != nil {
		t.Fatal(err)
	}
	var upgrade Migration
	for _, migration := range migrations {
		if migration.Name == "0084_api_key_channels.sql" {
			upgrade = migration
			break
		}
		if _, err = s.db.ExecContext(ctx, migration.SQL); err != nil {
			t.Fatalf("apply %s: %v", migration.Name, err)
		}
	}
	if upgrade.SQL == "" {
		t.Fatal("missing API key channel upgrade")
	}
	user := globalUsageIntegrationUser(t, ctx, s, "migrate-keys", UserRoleMember)
	var legacy string
	if err := s.db.QueryRowContext(ctx, `UPDATE billing_channels SET gpt_multiplier=1.75 WHERE is_default RETURNING id`).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO billing_channels(name,gpt_enabled,gpt_multiplier,gemini_enabled,gemini_multiplier,claude_enabled,claude_multiplier)
		VALUES ('Claude only',false,1,false,1,true,1)`); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncModelAccessCatalog(ctx, []string{"claude-test", "gemini-test", "gpt-test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `WITH history AS (
		INSERT INTO api_key_history(id,user_id,key_prefix,created_at)
		SELECT gen_random_uuid(),$1,'cgk_old_key'||n,now()-interval '1 week' FROM generate_series(1,5) n
		RETURNING id,user_id,key_prefix,created_at
	) INSERT INTO api_keys(id,public_id,key_prefix,key_hash,user_id,name,status,app_id,created_at,expires_at)
	SELECT id,'prior_key_'||right(key_prefix,1),key_prefix,decode(repeat(right(key_prefix,1),64),'hex'),user_id,'legacy',
		CASE WHEN right(key_prefix,1)='2' THEN 'disabled' ELSE 'active' END,
		CASE WHEN right(key_prefix,1)='3' THEN 'prior-app' END,created_at,
		CASE WHEN right(key_prefix,1)='4' THEN now()-interval '1 day' END
	FROM history WHERE right(key_prefix,1)<>'5'`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, upgrade.SQL); err != nil {
		t.Fatal(err)
	}
	// Current Key and administrative readers also check membership. The
	// next migration must preserve the existing bindings and public access.
	billingIntegrationHelperMigration(t, ctx, s, "0085_billing_channel_members.sql")
	// The Owner catalog also includes outstanding rate card counts.
	billingIntegrationHelperMigration(t, ctx, s, "0090_redemption_cards.sql")
	billingIntegrationHelperMigration(t, ctx, s, "0091_card_rates.sql")
	billingIntegrationHelperMigration(t, ctx, s, "0097_api_key_usage_access.sql")
	keys, err := s.ListAPIKeys(ctx, user.ID)
	if err != nil || len(keys) != 4 {
		t.Fatalf("migrated key count %d: %v", len(keys), err)
	}
	for _, key := range keys {
		if !key.AllowAccountUsage {
			t.Fatalf("legacy key %s did not default to account usage access", key.ID)
		}
		if key.ChannelID != legacy || !key.AllowMemberChannel {
			t.Fatalf("key %s lost previous default", key.ID)
		}
	}
	channels, err := s.ListBillingChannels(ctx)
	if err != nil || len(channels) != 2 || channels[0].ID != legacy || !channels[0].IsDefault || channels[0].Families["gpt"].Multiplier != "1.750000000000" ||
		len(channels[0].ModelIDs) != 3 || !slices.Equal(channels[1].ModelIDs, []string{"claude-test"}) || channels[0].ProviderMode != "all" || channels[1].ProviderMode != "all" {
		t.Fatalf("channel migration: %+v, %v", channels, err)
	}
	var planColumn bool
	if err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='billing_plans'::regclass AND attname='channel_id' AND NOT attisdropped)`).Scan(&planColumn); err != nil || planColumn {
		t.Fatalf("plan column survived upgrade: %v", err)
	}
}

func TestBillingChannelProviderGrantsPostgresIntegration(t *testing.T) {
	f := newBillingPlanFixture(t)
	ctx, s := f.ctx, f.s
	actor := EgressActor{UserID: f.actor.ID}
	ids := []string{"b111110000000001", "b111110000000002"}
	for _, id := range ids {
		if err := s.CreateModelSupplier(ctx, ModelSupplier{ID: id, Ciphertext: []byte("opaque"), BaseURL: "https://supplier.example/v1", Models: []string{"billing-priced-model"}}, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO upstream_accounts(id,provider,status,access_mode,owner_user_id)
		VALUES ('b111110000000003','codex','available','shared',$1)`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	get := func() BillingChannel {
		t.Helper()
		all, err := s.ListBillingChannels(ctx)
		if err != nil || len(all) != 1 {
			t.Fatalf("list channel: %+v, %v", all, err)
		}
		return all[0]
	}
	save := func(c BillingChannel, accounts ...string) error {
		t.Helper()
		_, err := s.UpdateBillingChannel(ctx, BillingChannelWriteParams{
			BillingWriteParams: billingIntegrationWrite(t, f.actor.ID, "select accounts", f.now),
			ChannelID:          c.ID, Revision: c.Revision, Name: c.Name, Families: c.Families,
			ProviderMode: "selected", AccountIDs: accounts,
		})
		return err
	}
	if err := save(get(), "b111110000000003"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("member account in platform scope: %v", err)
	}
	if err := save(get(), ids[0], ids[0]); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate account: %v", err)
	}
	if err := save(get(), ids[0]); err != nil {
		t.Fatal(err)
	}
	selected := get()
	if !slices.Equal(selected.AccountIDs, ids[:1]) {
		t.Fatalf("missing selected provider: %+v", selected)
	}
	banner, err := s.BillingPromotions(ctx)
	if err != nil || banner.DefaultChannel == nil || banner.DefaultChannel.AccountIDs != nil || banner.DefaultChannel.ProviderMode != "" || !slices.Equal(banner.DefaultChannel.ModelIDs, selected.ModelIDs) {
		t.Fatalf("incorrect public channel: %+v, %v", banner, err)
	}
	combo, err := s.SaveSupplierCombination(ctx, SupplierCombination{Name: "渠道组合", AccessMode: "shared", Members: []SupplierMember{
		{ID: ids[0], Revision: 1, Rule: &feature.Rule{Only: []string{"video_read"}}},
		{ID: ids[1], Revision: 1, Rule: &feature.Rule{Exclude: []string{"video_read"}}},
	}}, false, false, actor)
	if err != nil {
		t.Fatal(err)
	}
	empty := get()
	if empty.ProviderMode != "selected" || len(empty.AccountIDs) != 0 || empty.Revision != selected.Revision+1 {
		t.Fatalf("combining accounts widened grants: %+v", empty)
	}
	if err := save(empty, ids[0]); !errors.Is(err, ErrInvalid) {
		t.Fatalf("selected a physical member: %v", err)
	}
	if err := save(empty, combo.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(get().AccountIDs, []string{combo.ID}) {
		t.Fatal("logical combination missing")
	}
	if _, err := s.SaveSupplierCombination(ctx, SupplierCombination{ID: combo.ID, Revision: combo.Revision}, false, true, actor); err != nil {
		t.Fatal(err)
	}
	if c := get(); c.ProviderMode != "selected" || len(c.AccountIDs) > 0 {
		t.Fatalf("dissolved combination widened scope: %+v", c)
	}
}
