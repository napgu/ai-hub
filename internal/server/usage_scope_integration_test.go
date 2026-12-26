//go:build integration

package server

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

// Exercise the same attributed rows through the user and management pages,
// including both views of the same Owner session.
func TestUsageWorkspaceHTTPPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	member, _, cookie := profileHTTPMember(t, f, "usage-member")
	ctx, repo := t.Context(), f.s.store
	const id, alias, name, email = "0123456789abcdef", "private-alias", "private-name", "p***@example.com"
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO upstream_accounts
		(id, provider, status, credential_kind, alias, display_name, masked_email)
		VALUES ($1, 'codex', 'available', 'oauth', $2, $3, $4)`, id, alias, name, email); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Minute)
	first := start.Add(3410 * time.Millisecond)
	for _, user := range []store.User{f.owner, member} {
		digest := sha256.Sum256([]byte(user.ID))
		key, err := repo.CreateAPIKey(ctx, store.CreateAPIKeyParams{
			UserID: user.ID, Name: "usage", PublicID: "usagekey-" + user.Role, KeyPrefix: "usage-" + user.Role,
			KeyHash: digest[:], SecretCiphertext: []byte{1}, CreatedAt: start,
		})
		if err != nil {
			t.Fatal(err)
		}
		row, err := repo.BeginUsageRequest(ctx, store.BeginUsageRequestParams{
			RequestID: "usage-request-" + user.Role, UserID: user.ID, APIKeyID: key.ID,
			Model: "model-" + user.Role, Endpoint: "responses", RequestedAt: start,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.CompleteUsageRequest(ctx, store.CompleteUsageRequestParams{
			RequestID: row.RequestID, State: "completed", HTTPStatus: 200, UpstreamAccountID: id,
			FirstTokenAt: &first, CompletedAt: start.Add(9510 * time.Millisecond), OutputTokens: 255,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range []string{"/admin/usage", "/admin/usage.csv", "/admin/usage/models"} {
		filter := path + "?scope=manage&upstream_account_id="
		f.send(t, http.MethodGet, filter+id, nil, cookie, http.StatusBadRequest)
		f.send(t, http.MethodGet, path+"?scope=self&upstream_account_id="+id, nil, f.cookie, http.StatusBadRequest)
		f.send(t, http.MethodGet, filter+"invalid", nil, f.cookie, http.StatusBadRequest)
		f.send(t, http.MethodGet, filter+id+"&upstream_account_id="+id, nil, f.cookie, http.StatusBadRequest)
		for _, exec := range []string{id, "0000000000000001"} {
			data := f.send(t, http.MethodGet, filter+exec, nil, f.cookie, http.StatusOK).Body.String()
			if strings.Contains(data, "model-"+f.owner.Role) != (exec == id) {
				t.Fatalf("wrong execution account filter for %s: %s", path, data)
			}
		}
	}

	for _, tc := range []struct {
		name, session, query string
		want                 store.User
		managed              bool
	}{
		{"member", cookie, "?scope=self", member, false},
		{"member requests management", cookie, "?scope=manage&user_id=" + f.owner.ID, member, false},
		{"owner default", f.cookie, "?user_id=" + member.ID, f.owner, false},
		{"owner personal", f.cookie, "?scope=self&user_id=" + member.ID, f.owner, false},
		{"owner management", f.cookie, "?scope=manage", f.owner, true},
		{"owner drilldown", f.cookie, "?scope=manage&user_id=" + member.ID, member, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := func(path string) string {
				t.Helper()
				return f.send(t, http.MethodGet, path+tc.query, nil, tc.session, http.StatusOK).Body.String()
			}
			detail, download, models := get("/admin/usage"), get("/admin/usage.csv"), get("/admin/usage/models")
			for _, value := range []string{"upstream_account_id", "upstream_masked_email", id, email} {
				if strings.Contains(detail, value) != tc.managed || strings.Contains(download, value) != tc.managed || strings.Contains(models, value) {
					t.Errorf("wrong account visibility for %q", value)
				}
			}
			for _, value := range []string{"upstream_alias", "upstream_display_name", alias, name} {
				if strings.Contains(detail, value) != tc.managed || strings.Contains(download, value) || strings.Contains(models, value) {
					t.Errorf("wrong account visibility for %q", value)
				}
			}
			var body struct{ Requests []usageRequestDTO }
			if err := json.Unmarshal([]byte(detail), &body); err != nil || len(body.Requests) != 1 {
				t.Fatalf("usage detail %s: %v", detail, err)
			}
			row := body.Requests[0]
			if row.UserID != tc.want.ID || row.OutputTokens != 255 || row.TTFTMillis == nil || *row.TTFTMillis != 3410 || row.DurationMillis == nil || *row.DurationMillis != 9510 {
				t.Errorf("unexpected user or timing: %s", detail)
			}
			records, err := csv.NewReader(strings.NewReader(download)).ReadAll()
			if err != nil || len(records) != 2 || !slices.Contains(records[1], tc.want.ID) {
				t.Errorf("unexpected CSV scope: %s: %v", download, err)
			}
			var result usageModelsResponse
			if err := json.Unmarshal([]byte(models), &result); err != nil || len(result.Models) != 1 || result.Models[0].Model != "model-"+tc.want.Role {
				t.Errorf("unexpected model scope: %s: %v", models, err)
			}
		})
	}
}
