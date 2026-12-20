//go:build integration

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestBillingUserDirectoryHTTPPostgresIntegration(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	member, _, cookie := profileHTTPMember(t, f, "alice")
	const path = "/admin/billing/users"
	const summary = path + "?view=summary"
	f.send(t, http.MethodGet, summary, nil, "", http.StatusUnauthorized)
	f.send(t, http.MethodGet, summary, nil, cookie, http.StatusForbidden)
	f.send(t, http.MethodGet, path+"?view=unknown", nil, f.cookie, http.StatusBadRequest)
	f.send(t, http.MethodGet, summary+"&view=summary", nil, f.cookie, http.StatusBadRequest)
	f.send(t, http.MethodPatch, "/admin/profile", map[string]string{"display_name": "张三"}, cookie, http.StatusOK)

	// Leave a period rollover due. Only the detail read should advance it.
	ctx := context.Background()
	sub, err := f.s.store.PutSubscription(ctx, store.PutSubscriptionParams{
		BillingWriteParams: store.BillingWriteParams{
			OperationID: uuid.NewString(), ActorUserID: f.owner.ID, Reason: "Directory test", At: time.Now().Add(-36 * time.Hour),
		},
		UserID: member.ID, Name: "Daily", Tier: store.BillingTierDay, PeriodCount: 3,
		AllowanceUSD: "10", ModelIDs: []string{"gpt-test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	list := func(url string) []map[string]any {
		t.Helper()
		w := f.send(t, http.MethodGet, url, nil, f.cookie, http.StatusOK)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("billing user list may be cached")
		}
		var response struct{ Users []map[string]any }
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if len(response.Users) != 2 || response.Users[0]["id"] != member.ID {
			t.Fatalf("unexpected billing users: %+v", response.Users)
		}
		return response.Users
	}
	users := list(summary)
	if users[0]["pinyin_full"] != "zhangsan" || users[0]["pinyin_initials"] != "zs" {
		t.Fatalf("missing name search fields: %+v", users[0])
	}
	var periodID string
	if err := f.s.store.DB().QueryRowContext(ctx, "SELECT current_period_id FROM billing_subscriptions WHERE id=$1", sub.ID).Scan(&periodID); err != nil {
		t.Fatal(err)
	}
	if sub.PeriodID == nil || periodID != *sub.PeriodID {
		t.Fatal("summary rolled the subscription period")
	}
	w := f.send(t, http.MethodGet, path+"/"+member.ID, nil, f.cookie, http.StatusOK)
	var detail struct {
		Subscriptions []store.BillingSubscriptionState
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Subscriptions) != 1 || detail.Subscriptions[0].CurrentPeriodNumber != 2 {
		t.Fatalf("detail did not advance subscription: %+v", detail.Subscriptions)
	}
	full := list(path)
	for _, user := range full {
		for _, key := range []string{"subscriptions", "source_disabled", "cash_preferences"} {
			if _, ok := user[key]; !ok {
				t.Fatalf("default response missing %s", key)
			}
			delete(user, key)
		}
	}
	if !reflect.DeepEqual(users, full) {
		t.Fatalf("summary = %+v, want consumer fields from default response %+v", users, full)
	}
}
