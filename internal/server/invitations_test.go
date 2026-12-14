package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

func TestInvitationRoutesRequireOwnerOriginAndRecentVerification(t *testing.T) {
	endpoints := []groupHandlerEndpoint{
		{name: "create", method: http.MethodPost, path: "/admin/invitations", body: map[string]any{"kind": "member"}},
		{name: "review", method: http.MethodPost, path: "/admin/invitations/" + groupHandlerTestID + "/review", body: map[string]any{"application_ids": []string{groupHandlerMemberID}, "decision": "approve"}},
		{name: "revoke", method: http.MethodPost, path: "/admin/invitations/" + groupHandlerTestID + "/revoke"},
		{name: "list", method: http.MethodGet, path: "/admin/invitations"},
		{name: "pending list", method: http.MethodGet, path: "/admin/invitations?pending_only=true"},
		{name: "applications", method: http.MethodGet, path: "/admin/invitations/" + groupHandlerTestID + "/applications"},
		{name: "pending applications", method: http.MethodGet, path: "/admin/invitations/" + groupHandlerTestID + "/applications?pending_only=true"},
	}
	for _, endpoint := range endpoints {
		t.Run(endpoint.name, func(t *testing.T) {
			type routeCase struct {
				name, role, origin, site, code string
				session                        bool
				age                            time.Duration
				status                         int
			}
			cases := []routeCase{
				{name: "anonymous", origin: "https://gateway.example", code: "session_required", status: 401},
				{name: "member", role: store.UserRoleMember, origin: "https://gateway.example", code: "owner_required", session: true, status: 403},
			}
			if endpoint.method == http.MethodPost {
				cases = append(cases,
					routeCase{name: "cross origin", origin: "https://foreign.example", code: "invalid_origin", status: 403},
					routeCase{name: "cross site", origin: "https://gateway.example", site: "cross-site", code: "cross_site_request", status: 403},
					routeCase{name: "stale verification", role: store.UserRoleOwner, origin: "https://gateway.example", session: true, age: 6 * time.Minute, code: "recent_identity_verification_required", status: 403},
				)
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					verified := time.Now().Add(-tc.age)
					s, _ := newBillingSourceTestServer(t, tc.role, &verified)
					r := groupHandlerRequest(t, endpoint)
					r.Header.Set("Origin", tc.origin)
					r.Header.Set("Sec-Fetch-Site", tc.site)
					if tc.session {
						addBillingSourceTestSession(t, r)
					}
					w := httptest.NewRecorder()
					s.Handler().ServeHTTP(w, r)
					if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
						t.Fatalf("status=%d body=%s", w.Code, w.Body)
					}
					if w.Header().Get("Cache-Control") != "no-store" {
						t.Fatal("invitation response may be cached")
					}
				})
			}
		})
	}
}

func TestInvitationListFilter(t *testing.T) {
	now := time.Now().UTC()
	for _, query := range []string{
		"limit=0", "limit=101", "limit=no", "offset=-1", "offset=no",
		"include_expired=", "include_expired=1", "include_expired=%zz", "include_expired=true&include_expired=false",
		"pending_only=", "pending_only=1", "pending_only=%zz", "pending_only=true&pending_only=false",
	} {
		if _, err := invitationListFilter(httptest.NewRequest("GET", "/?"+query, nil), now); err == nil {
			t.Fatalf("accepted invitation filter %s", query)
		}
	}
	for _, path := range []string{"/", "/?include_expired=true", "/?pending_only=false"} {
		filter, err := invitationListFilter(httptest.NewRequest("GET", path, nil), now)
		if err != nil || filter.Limit != 50 || filter.Offset != 0 || filter.ExcludeExpiredAt != nil || filter.PendingOnly {
			t.Fatalf("defaults for %s: %+v %v", path, filter, err)
		}
	}
	filter, err := invitationListFilter(httptest.NewRequest("GET", "/?kind=group&group_id=abc&include_expired=false&limit=8&offset=16", nil), now)
	if err != nil || filter.Kind != "group" || filter.GroupID != "abc" || filter.Limit != 8 || filter.Offset != 16 ||
		filter.ExcludeExpiredAt == nil || !filter.ExcludeExpiredAt.Equal(now) {
		t.Fatalf("invitation filters: %+v %v", filter, err)
	}
}

func TestInvitationPublicMetadata(t *testing.T) {
	now := time.Now().UTC()
	target := "private-user"
	value := store.Invitation{ID: "invite", Kind: store.InvitationRecovery, MaxUses: 1, TokenHash: []byte("secret-hash"), TargetUserID: &target, ExpiresAt: now.Add(time.Hour)}
	raw, err := json.Marshal(publicInvitation(value, now))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"TokenHash", "token_hash", "TargetUserID", "target_user_id", target, "secret-hash", "pending_count", "pending_total"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("metadata leaked %s", secret)
		}
	}
	value.UsedAt = &now
	if result := publicInvitation(value, now); result.Status != "full" || result.UsedCount != 1 {
		t.Fatalf("legacy consumed invitation appears reusable: %+v", result)
	}
	if got := invitationLink("https://gateway.example", "token", store.InvitationGroup); got != "https://gateway.example/join#token=token&kind=group" {
		t.Fatal(got)
	}
}
