//go:build integration

package server

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestOIDCGroupInvitationPostgres(t *testing.T) {
	for _, mode := range []string{"first-login", "returning", "cancel", "revoked", "late-cancellation"} {
		t.Run(mode, func(t *testing.T) {
			f := newOIDCHTTPFixture(t)
			ctx := context.Background()
			approval := mode == "first-login"
			if !approval {
				f.register(t)
			}
			group, err := f.s.store.PutGroup(ctx, store.PutGroupParams{
				BillingWriteParams: store.BillingWriteParams{ActorUserID: f.owner.ID, OperationID: uuid.NewString(), Reason: "OIDC invitation"},
				Name:               "设计组", LimitUSD: "5", Period: "day",
			})
			if err != nil {
				t.Fatal(err)
			}
			create := func(body map[string]any) map[string]any {
				return invitationResponse(t, f.send(t, "POST", "/admin/invitations", body, f.cookie, 201))
			}
			invite := create(map[string]any{"kind": "group", "group_id": group.ID, "requires_approval": approval})
			token, id := invite["token"].(string), invite["id"].(string)
			member := create(map[string]any{"kind": "member"})
			f.request(t, "/auth/oidc/group/login", "POST", "", "", map[string]any{"invitation_token": member["token"]}, 400)
			f.request(t, "/auth/oidc/group/login", "POST", f.cookie, "", map[string]string{"invitation_token": token}, 409)
			begin := f.request(t, "/auth/oidc/group/login", "POST", "", "", map[string]string{"invitation_token": token}, 200)
			browser := oidcResponseCookie(t, begin, oidcCookieName)
			target, err := url.Parse(invitationResponse(t, begin)["authorization_url"].(string))
			if err != nil || strings.Contains(begin.Body.String(), token) || strings.Contains(begin.Body.String(), group.ID) {
				t.Fatal("invitation exposed to provider")
			}
			state := target.Query().Get("state")
			w := f.request(t, "/auth/oidc/complete", "POST", "", browser, map[string]string{"state": state, "code": "authorised"}, 200)
			var registrationID string
			if approval {
				choice := invitationResponse(t, w)
				if choice["result"] != "registration_required" || choice["group_login"] != true || strings.Contains(w.Body.String(), token) {
					t.Fatal("wrong first-login choice")
				}
				bad := oidcRegistrationInput(choice["flow_id"].(string))
				bad["username"] = "?"
				retry := invitationResponse(t, f.request(t, "/auth/oidc/register", "POST", "", browser, bad, 400))
				registrationID = retry["flow_id"].(string)
				w = f.request(t, "/auth/oidc/register", "POST", "", browser, oidcRegistrationInput(registrationID), 200)
			}
			oidcAssertTransactionCookieCleared(t, w)
			cookie := oidcResponseCookie(t, w, sessionCookieName)
			session, err := f.s.oidcCurrentSession(cookieRequest(cookie))
			if err != nil || session.ID == "" {
				t.Fatal("missing issued session")
			}
			preview := invitationResponse(t, w)["group_invitation"].(map[string]any)
			key := preview["flow_id"].(string)
			if len(key) != 43 || key == state || key == registrationID || preview["group_name"] != group.Name ||
				preview["user"].(map[string]any)["id"] != session.UserID || preview["requires_approval"] != approval ||
				strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), cookie) {
				t.Fatal("unsafe or incorrect group preview")
			}
			assertApplications := func(n int) {
				t.Helper()
				applications, err := f.s.store.ListInvitationApplications(ctx, id, 50, 0)
				if err != nil || len(applications) != n {
					t.Fatalf("got %d applications, want %d: %v", len(applications), n, err)
				}
				billing, err := f.s.store.GetBillingState(ctx, session.UserID, 50, 0)
				if err != nil || (billing.Group != nil) != (n > 0 && !approval) {
					t.Fatalf("unexpected membership: %+v %v", billing.Group, err)
				}
			}
			assertApplications(0)
			payload := map[string]string{"flow_id": key}
			post := func(action, sessionCookie string, status int) map[string]any {
				return invitationResponse(t, f.request(t, "/auth/oidc/group/"+action, "POST", sessionCookie, "", payload, status))
			}
			post("confirm", "", 401)
			post("confirm", f.cookie, 400)
			post("confirm", f.localSession(t, session.UserID), 400)
			f.request(t, "/auth/oidc/group/confirm", "POST", cookie, "", map[string]string{"flow_id": state}, 400)
			assertApplications(0)
			switch mode {
			case "cancel":
				post("cancel", cookie, 200)
				post("confirm", cookie, 400)
				f.request(t, "/admin/state", "GET", cookie, "", nil, 200)
				assertApplications(0)
			case "late-cancellation":
				f.request(t, "/auth/oidc/cancel", "POST", cookie, "", map[string]string{"flow_id": state}, 200)
				post("confirm", cookie, 401)
				assertApplications(0)
			case "revoked":
				f.send(t, "POST", "/admin/invitations/"+id+"/revoke", map[string]any{}, f.cookie, 200)
				post("confirm", cookie, 400)
				assertApplications(0)
			default:
				status := post("confirm", cookie, 200)["status"]
				if (approval && status != "pending") || (!approval && status != "approved") {
					t.Fatalf("unexpected review status: %v", status)
				}
				post("confirm", cookie, 400)
				post("cancel", cookie, 400)
				assertApplications(1)
			}
		})
	}
}
