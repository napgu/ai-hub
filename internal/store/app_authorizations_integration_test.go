//go:build integration

package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

func appAuthorizationParams(userID, suffix string) ConfirmAppAuthorizationParams {
	keyHash := sha256.Sum256([]byte("key-" + suffix))
	codeHash := sha256.Sum256([]byte("code-" + suffix))
	return ConfirmAppAuthorizationParams{
		AppID: "thirdparty_writer", CodeHash: codeHash[:], CodeChallenge: "challenge",
		Key: CreateAPIKeyParams{
			UserID: userID, Name: "写作助手", PublicID: "app_key_" + suffix,
			KeyPrefix: "cgk_app_" + suffix, KeyHash: keyHash[:], SecretCiphertext: []byte{1},
		},
	}
}

func TestAppAuthorizationLifecycle(t *testing.T) {
	ctx := context.Background()
	s := informationIntegrationStore(t, ctx)
	now := time.Now().UTC().Truncate(time.Second)
	s.now = func() time.Time { return now }
	user := usageSummaryUser(t, ctx, s, "connect")
	other := usageSummaryUser(t, ctx, s, "connect-other")
	p := appAuthorizationParams(user.ID, "initial")
	if _, err := s.GetAppAPIKey(ctx, user.ID, p.AppID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing authorization: %v", err)
	}
	first, created, err := s.ConfirmAppAuthorization(ctx, p)
	if err != nil || !created || first.AppID != p.AppID || !first.ExpiresAt.IsZero() || len(first.ModelAllowlist) != 0 {
		t.Fatalf("first authorization: created=%v err=%v", created, err)
	}
	isolated, created, err := s.ConfirmAppAuthorization(ctx, appAuthorizationParams(other.ID, "other"))
	if err != nil || !created || isolated.ID == first.ID {
		t.Fatalf("other user: created=%v err=%v", created, err)
	}
	// A duplicate digest rolls back the key update along with the failed issue.
	p.Key.Name = "写作助手 Pro"
	if _, _, err := s.ConfirmAppAuthorization(ctx, p); !errors.Is(err, ErrConflict) {
		t.Fatalf("code collision: %v", err)
	}
	if key, err := s.GetAppAPIKey(ctx, user.ID, p.AppID); err != nil || key.Name != first.Name {
		t.Fatalf("name changed on rollback: %v", err)
	}
	reset := appAuthorizationParams(user.ID, "reset")
	reset.ResetExpiry, reset.Key.ExpiresAt, reset.Key.Name = true, now.Add(24*time.Hour), p.Key.Name
	key, created, err := s.ConfirmAppAuthorization(ctx, reset)
	if err != nil || created || key.ID != first.ID || key.PublicID != first.PublicID ||
		key.Name != reset.Key.Name || !key.ExpiresAt.Equal(reset.Key.ExpiresAt) {
		t.Fatalf("name and expiry reset: created=%v err=%v", created, err)
	}
	reuse := appAuthorizationParams(user.ID, "reuse")
	key, created, err = s.ConfirmAppAuthorization(ctx, reuse)
	if err != nil || created || key.ID != first.ID || !key.ExpiresAt.Equal(reset.Key.ExpiresAt) {
		t.Fatalf("preserve expiry: created=%v err=%v", created, err)
	}
	now = reset.Key.ExpiresAt
	renew := appAuthorizationParams(user.ID, "renew")
	if _, _, err := s.ConfirmAppAuthorization(ctx, renew); !errors.Is(err, ErrAPIKeyExpired) {
		t.Fatalf("expired key without renewal: %v", err)
	}
	renew.ResetExpiry = true
	key, created, err = s.ConfirmAppAuthorization(ctx, renew)
	if err != nil || created || key.ID != first.ID || !key.ExpiresAt.IsZero() {
		t.Fatalf("explicitly renewed permanent key: created=%v err=%v", created, err)
	}
	if _, _, err := s.SetAPIKeyStatus(ctx, user.ID, key.ID, StatusDisabled, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ConfirmAppAuthorization(ctx, appAuthorizationParams(user.ID, "disabled")); !errors.Is(err, ErrConflict) {
		t.Fatalf("disabled key authorization: %v", err)
	}
	if _, err := s.ConsumeAppCode(ctx, renew.CodeHash, renew.CodeChallenge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled key exchange: %v", err)
	}
	second := appAuthorizationParams(user.ID, "sibling")
	second.AppID = "thirdparty_translate"
	sibling, created, err := s.ConfirmAppAuthorization(ctx, second)
	if err != nil || !created || sibling.ID == key.ID {
		t.Fatalf("second app: created=%v err=%v", created, err)
	}
	if _, err := s.DeleteAPIKey(ctx, user.ID, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAPIKeySecret(ctx, user.ID, key.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old secret survived revocation: %v", err)
	}
	var pending int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM one_time_codes WHERE resource_id = $1", key.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("revoked codes: count=%d err=%v", pending, err)
	}
	next, created, err := s.ConfirmAppAuthorization(ctx, appAuthorizationParams(user.ID, "after"))
	if err != nil || !created || next.ID == first.ID || next.PublicID == first.PublicID {
		t.Fatalf("new key after revocation: created=%v err=%v", created, err)
	}
	if _, err := s.ConsumeAppCode(ctx, renew.CodeHash, renew.CodeChallenge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked code exchange: %v", err)
	}
	if got, err := s.ConsumeAppCode(ctx, second.CodeHash, second.CodeChallenge); err != nil || got.ID != sibling.ID {
		t.Fatalf("other app's code affected: %v", err)
	}
	if got, err := s.GetAppAPIKey(ctx, other.ID, p.AppID); err != nil || got.ID != isolated.ID {
		t.Fatalf("other user's key affected: %v", err)
	}
	if err := s.DisableUser(ctx, user.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ConfirmAppAuthorization(ctx, appAuthorizationParams(user.ID, "blocked")); !errors.Is(err, ErrConflict) {
		t.Fatalf("disabled user authorization: %v", err)
	}
	blocked := appAuthorizationParams(user.ID, "after")
	if _, err := s.ConsumeAppCode(ctx, blocked.CodeHash, blocked.CodeChallenge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled user exchange: %v", err)
	}
}

func TestAppAuthorizationConcurrentIssueAndExchange(t *testing.T) {
	ctx := context.Background()
	s := informationIntegrationStore(t, ctx)
	user := usageSummaryUser(t, ctx, s, "connect-parallel")
	type result struct {
		key     APIKey
		created bool
		err     error
	}
	const attempts = 8
	results := make(chan result, attempts)
	for i := range attempts {
		go func() {
			key, created, err := s.ConfirmAppAuthorization(ctx, appAuthorizationParams(user.ID, fmt.Sprint(i)))
			results <- result{key, created, err}
		}()
	}
	created := 0
	var id string
	for range attempts {
		got := <-results
		if got.err != nil || (id != "" && id != got.key.ID) {
			t.Fatalf("concurrent confirmation: %v", got.err)
		}
		id = got.key.ID
		if got.created {
			created++
		}
	}
	keys, err := s.ListAPIKeys(ctx, user.ID)
	if err != nil || created != 1 || len(keys) != 1 || keys[0].ID != id || keys[0].AppID != "thirdparty_writer" {
		t.Fatalf("created=%d listed=%d err=%v", created, len(keys), err)
	}
	p := appAuthorizationParams(user.ID, "0")
	if _, err := s.ConsumeAppCode(ctx, p.CodeHash, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("challenge bypass: %v", err)
	}
	for range attempts {
		go func() {
			key, err := s.ConsumeAppCode(ctx, p.CodeHash, p.CodeChallenge)
			results <- result{key: key, err: err}
		}()
	}
	success := 0
	for range attempts {
		got := <-results
		switch {
		case got.err == nil && got.key.ID == id:
			success++
		case !errors.Is(got.err, ErrNotFound):
			t.Fatalf("concurrent exchange: %v", got.err)
		}
	}
	if success != 1 {
		t.Fatalf("successful exchanges = %d, want 1", success)
	}
}

func TestOneTimeCodePurposeAndExpiry(t *testing.T) {
	ctx := context.Background()
	s := informationIntegrationStore(t, ctx)
	now := time.Now().UTC().Truncate(time.Second)
	s.now = func() time.Time { return now }
	user := usageSummaryUser(t, ctx, s, "connect-ttl")
	p := appAuthorizationParams(user.ID, "ttl")
	p.CodeChallenge = ""
	key, _, err := s.ConfirmAppAuthorization(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.withTx(ctx, nil, func(tx *sql.Tx) error {
		_, _, err := consumeOneTimeCodeTx(ctx, tx, "redemption", p.CodeHash, "", now)
		return err
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong purpose: %v", err)
	}
	other := appAuthorizationParams(user.ID, "expires")
	if _, _, err := s.ConfirmAppAuthorization(ctx, other); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour - time.Second)
	if got, err := s.ConsumeAppCode(ctx, p.CodeHash, ""); err != nil || got.ID != key.ID {
		t.Fatalf("manual handoff just before expiry: %v", err)
	}
	now = now.Add(time.Second)
	if _, err := s.ConsumeAppCode(ctx, other.CodeHash, other.CodeChallenge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("exchange after one hour: %v", err)
	}
	if n, err := s.PurgeExpiredOneTimeCodes(ctx); err != nil || n != 2 {
		t.Fatalf("purge count=%d err=%v", n, err)
	}
	if _, err := s.GetAPIKey(ctx, user.ID, key.ID); err != nil {
		t.Fatalf("code expiry affected key: %v", err)
	}
}
