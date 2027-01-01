//go:build integration

package store

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/feature"
)

func TestSupplierAlternativePolicySelfUsePostgres(t *testing.T) {
	ctx := t.Context()
	repo := informationIntegrationStore(t, ctx)
	user := usageSummaryUser(t, ctx, repo, "self-use-policy")
	if _, err := repo.db.ExecContext(ctx, "UPDATE marketplace_settings SET enabled=true,allow_member_suppliers=true"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetSelfUse(ctx, SetSelfUseParams{UserID: user.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	pool := repo.WithUpstreamOwner(user.ID)
	actor := EgressActor{UserID: user.ID}
	v := ModelSupplier{ID: "a500000000000003", BaseURL: "https://supplier.example/v1", Ciphertext: []byte("opaque"), Models: []string{"gpt-test"}}
	if err := pool.CreateModelSupplier(ctx, v, "", actor); err != nil {
		t.Fatal(err)
	}
	if err := pool.SetModelSupplierEnabled(ctx, v.ID, false); err != nil {
		t.Fatal(err)
	}
	for i, policy := range []string{"strict", "fallback", "mixed"} {
		rule := feature.Rule{Routes: []feature.Rule{{Only: []string{"alpha_search"}}, {Only: []string{"video_read"}, Policy: policy}}}
		if err := pool.ReplaceModelSupplierRule(ctx, v.ID, int64(i+1), rule, actor); err != nil {
			t.Fatal(err)
		}
		got, err := repo.TenantReachableAccounts(ctx, user.ID)
		if err != nil || slices.Contains(got, v.ID) != (policy != "mixed") {
			t.Fatalf("disabled supplier policy %s, got %v, %v", policy, got, err)
		}
	}
}

func TestSupplierWebSocketRevisionPostgres(t *testing.T) {
	ctx := t.Context()
	repo := informationIntegrationStore(t, ctx)
	actor := EgressActor{UserID: usageSummaryUser(t, ctx, repo, "socket-owner").ID}
	const a, b = "a700000000000001", "a700000000000002"
	for _, id := range []string{a, b} {
		value := ModelSupplier{ID: id, BaseURL: "https://supplier.example/v1", Ciphertext: []byte("opaque"), Models: []string{"gpt-test"}}
		if err := repo.CreateModelSupplier(ctx, value, "", actor); err != nil {
			t.Fatal(err)
		}
	}
	input := SupplierCombination{Name: "对话", Members: []SupplierMember{
		{ID: a, Revision: 1, Rule: &feature.Rule{Only: []string{"input_audio"}}},
		{ID: b, Revision: 1, Rule: &feature.Rule{Exclude: []string{"input_audio"}}},
	}}
	combo, err := repo.SaveSupplierCombination(ctx, input, false, false, actor)
	if err != nil {
		t.Fatal(err)
	}
	check := func(revision int64, enabled bool) ModelSupplier {
		t.Helper()
		values, err := repo.RoutableModelSuppliers(ctx, nil)
		if err != nil || len(values) != 2 || values[0].ID != a || values[0].ResponsesWSEnabled != enabled ||
			values[0].Revision != revision || values[0].CombinationRevision != revision-1 || values[0].CombinationID != combo.ID ||
			!slices.Equal(values[0].Rule.Only, []string{"input_audio"}) || values[1].ResponsesWSEnabled || values[1].Revision != 2 {
			t.Fatalf("unexpected member state: %+v, %v", values, err)
		}
		return values[0]
	}
	check(2, false)
	if err := repo.WithUpstreamProvider(UpstreamProviderAnthropic).UpdateSupplierWebSocket(ctx, a, 2, true, actor); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-protocol opt-in: %v", err)
	}
	if err := repo.UpdateSupplierWebSocket(ctx, a, 2, true, EgressActor{UserID: uuid.NewString()}); err == nil {
		t.Fatal("accepted unaudited update")
	}
	check(2, false)
	if err := repo.UpdateSupplierWebSocket(ctx, a, 2, true, actor); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateSupplierWebSocket(ctx, a, 2, false, actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	v := check(3, true)
	v.Ciphertext = []byte("replacement")
	if err := repo.ReplaceModelSupplierKey(ctx, v); err != nil {
		t.Fatal(err)
	}
	v = check(4, true)
	if err := repo.ReplaceModelSupplierModels(ctx, v); err != nil {
		t.Fatal(err)
	}
	check(5, true)
	if err := repo.UpdateSupplierWebSocket(ctx, a, 5, false, actor); err != nil {
		t.Fatal(err)
	}
	check(6, false)
}

func TestModelSupplierPostgresLifecycle(t *testing.T) {
	ctx := t.Context()
	// The corrupt-rule check must not interfere with unrelated readers.
	repo := informationIntegrationStore(t, ctx)
	user := usageSummaryUser(t, ctx, repo, "supplier-"+uuid.NewString()[:12])
	actor := EgressActor{UserID: user.ID}
	node, err := repo.SaveEgressServer(ctx, EgressServer{ID: uuid.NewString(), Name: "Supplier test", Server: "egress.example.com", Port: 8388, Cipher: "aes-256-gcm", PasswordCiphertext: bytes.Repeat([]byte{1}, 40)}, true, actor)
	if err != nil {
		t.Fatal(err)
	}
	pool := repo.WithUpstreamProvider(UpstreamProviderAnthropic)
	value := ModelSupplier{ID: upstreamIntegrationAccountID(user.ID), BaseURL: "https://supplier.example.com/v1", Ciphertext: []byte("encrypted-test-value"), Models: []string{"claude-test"}}
	if err := pool.CreateModelSupplier(ctx, value, node.ID, actor); err != nil {
		t.Fatal(err)
	}
	var concurrentLimit int
	if err := repo.db.QueryRowContext(ctx, `SELECT concurrent_limit FROM upstream_accounts WHERE id=$1`, value.ID).Scan(&concurrentLimit); err != nil || concurrentLimit != 10000 {
		t.Fatalf("new API key supplier concurrent limit=%d err=%v, want 10000", concurrentLimit, err)
	}
	if err := pool.SyncUpstreamAccounts(ctx, nil, time.Now().UTC().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	values, err := pool.ModelSuppliers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var persisted ModelSupplier
	for _, item := range values {
		if item.ID == value.ID {
			persisted = item
		}
	}
	if !persisted.Enabled || persisted.Revision != 1 || !bytes.Equal(value.Ciphertext, persisted.Ciphertext) {
		t.Fatalf("supplier lost after OAuth inventory sync: %+v", persisted)
	}
	eligible, err := pool.EligibleUpstreamAccountLimits(ctx, user.ID, []string{value.ID})
	if err != nil || len(eligible) != 1 || eligible[0].ID != value.ID {
		t.Fatalf("supplier eligibility=%+v %v", eligible, err)
	}
	rule := feature.Rule{Only: []string{"messages"}, Exclude: []string{"thinking"}, Policy: "fallback"}
	if err := pool.ReplaceModelSupplierRule(ctx, value.ID, 1, feature.Rule{Only: []string{"alpha_search"}}, actor); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-protocol rule: %v", err)
	}
	if err := pool.ReplaceModelSupplierRule(ctx, value.ID, 1, rule, actor); err != nil {
		t.Fatal(err)
	}
	if err := pool.ReplaceModelSupplierRule(ctx, value.ID, 1, feature.Rule{}, actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale rule update: %v", err)
	}
	if err := pool.ReplaceModelSupplierModels(ctx, persisted); !errors.Is(err, ErrConflict) {
		t.Fatalf("refresh based on obsolete rule revision: %v", err)
	}
	persisted.Revision++
	persisted.Ciphertext = []byte("replacement-encrypted-value")
	if err := pool.ReplaceModelSupplierKey(ctx, persisted); err != nil {
		t.Fatal(err)
	}
	if err := pool.ReplaceModelSupplierKey(ctx, persisted); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale key rotation=%v", err)
	}
	persisted.Revision++
	persisted.Models = []string{"claude-new-model"}
	if err := pool.ReplaceModelSupplierModels(ctx, persisted); err != nil {
		t.Fatalf("replace discovered model catalog: %v", err)
	}
	if err := pool.ReplaceModelSupplierModels(ctx, persisted); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale catalog refresh=%v", err)
	}
	persisted.Revision++
	persisted.Models = nil
	if err := pool.ReplaceModelSupplierModels(ctx, persisted); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty catalog refresh=%v", err)
	}
	values, err = pool.ModelSuppliers(ctx)
	if err != nil || len(values) != 1 || values[0].Revision != 4 || !slices.Equal(values[0].Models, []string{"claude-new-model"}) {
		t.Fatalf("failed refresh changed saved supplier: %+v %v", values, err)
	}
	if !slices.Equal(values[0].Rule.Only, rule.Only) || !slices.Equal(values[0].Rule.Exclude, rule.Exclude) || values[0].Rule.Policy != rule.Policy {
		t.Fatalf("key or model refresh discarded the feature rule: %+v", values[0].Rule)
	}
	// Force a bad actor FK so the audit write fails after updating the row.
	if err := pool.ReplaceModelSupplierRule(ctx, value.ID, 4, feature.Rule{}, EgressActor{UserID: uuid.NewString()}); err == nil {
		t.Fatal("rule updated without recording an audit")
	}
	if err := pool.DeleteModelSupplier(ctx, value.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("enabled credential deletion=%v", err)
	}
	if err := pool.SetModelSupplierEnabled(ctx, value.ID, false); err != nil {
		t.Fatal(err)
	}
	live, err := pool.RoutableModelSuppliers(ctx, nil)
	if err != nil || len(live) != 1 || live[0].Enabled || live[0].Revision != 4 || live[0].Rule.Policy != rule.Policy {
		t.Fatalf("disabled account lost its routing policy: %+v %v", live, err)
	}
	if _, err := repo.db.ExecContext(ctx, `UPDATE model_suppliers SET feature_rule='{"only":["unknown_feature"]}' WHERE account_id=$1`, value.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.RoutableModelSuppliers(ctx, nil); err == nil {
		t.Fatal("invalid saved rule treated as unrestricted")
	}
	if err := pool.DeleteModelSupplier(ctx, value.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteEgressServer(ctx, node.ID, actor); err != nil {
		t.Fatalf("supplier deletion did not release its node: %v", err)
	}
	rows, err := pool.SummarizeUpstreamAccounts(ctx, UpstreamAccountSummaryFilter{All: true, LiveFrom: time.Now().UTC().Add(-time.Hour), Until: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.AccountID != nil && *row.AccountID == value.ID && row.CredentialKind == "supplier" && row.Status == UpstreamAccountStatusUnavailable {
			return
		}
	}
	t.Fatal("deleted supplier no longer appears in historical summaries")
}
