//go:build integration

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wsw/codex-gateway/internal/store"
)

func fundDrawMember(t *testing.T, f invitationHTTPFixture, id string) {
	t.Helper()
	_, err := f.s.store.AdjustUserBalance(t.Context(), store.AdjustUserBalanceParams{
		BillingWriteParams: store.BillingWriteParams{ActorUserID: f.owner.ID, OperationID: uuid.NewString(), Reason: "抽卡联调", RequestID: uuid.NewString()},
		UserID:             id, USDAmount: "138"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCardDrawHTTP(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	user, _, member := profileHTTPMember(t, f, "draw-member")
	_, _, other := profileHTTPMember(t, f, "draw-other")
	const admin = "/admin/billing/card-draw"
	const path = "/admin/billing/me/card-draw"
	call := func(method, url string, body any, cookie string) map[string]any {
		return invitationResponse(t, f.send(t, method, url, body, cookie, 200))
	}
	f.send(t, "GET", admin, nil, member, 403)
	f.send(t, "GET", admin+"/orders", nil, member, 403)
	f.send(t, "GET", path, nil, "", 401)
	if v := call("GET", path, nil, member); v["pool"] != nil {
		t.Fatal("unexpected default pool")
	}
	pool := map[string]any{"name": "映月", "price": "10", "guarantee": 0, "daily_limit": 10, "tiers": []any{
		map[string]any{"name": "星河", "weight": 10000, "equal": true, "prizes": []any{
			map[string]any{"stock": 20, "expiry": "days", "card_valid_days": 30, "benefit": map[string]any{"kind": "GIFT", "guga_amount": "1"}},
		}},
	}}
	change := map[string]any{"pool": pool, "operation_id": uuid.NewString(), "reason": "开放抽卡", "revision": 0}
	for _, a := range []string{"preview", "publish", "save", "pause", "resume"} {
		f.send(t, "POST", admin+"/"+a, change, member, 403)
	}
	preview := call("POST", admin+"/preview", change, f.cookie)
	change["quote_token"] = preview["quote_token"]
	live := call("POST", admin+"/publish", change, f.cookie)["live"].(map[string]any)
	if live["version"] == nil {
		t.Fatal("missing version")
	}
	r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
	r.Header.Set("Origin", "https://elsewhere.example")
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: member})
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross-site draw: %d", w.Code)
	}
	req := map[string]any{"operation_id": uuid.NewString(), "version": live["version"], "total": "100", "count": 10}
	f.send(t, "POST", path, req, member, 400)
	fundDrawMember(t, f, user.ID)
	req["total"] = "1"
	f.send(t, "POST", path, req, member, 409)
	req["total"] = "100"
	req["user_id"] = user.ID
	f.send(t, "POST", path, req, other, 400)
	delete(req, "user_id")
	order := call("POST", path, req, member)
	if len(order["results"].([]any)) != 10 || order["balance_after"] != "38.000000000000" || order["highlight"] != float64(1) || order["guaranteed"] != false {
		t.Fatal("incorrect receipt", order)
	}
	if call("POST", path, req, member)["id"] != order["id"] {
		t.Fatal("replayed a new order")
	}
	query := "/orders?operation_id=" + req["operation_id"].(string)
	for cookie, n := range map[string]int{member: 1, other: 0} {
		if v := call("GET", path+query, nil, cookie); v["total"] != float64(n) {
			t.Fatal("history scope", v)
		}
	}
	if v := call("GET", admin+query, nil, f.cookie); v["total"] != float64(1) {
		t.Fatal("owner history", v)
	}
	if v := call("GET", admin+"/orders?version="+live["version"].(string), nil, f.cookie); v["total"] != float64(1) || v["spent"] != "100" || v["draws"] != float64(10) || v["guarantees"] != float64(0) {
		t.Fatal("incorrect per-version totals", v)
	}
	if v := call("GET", admin+"/orders?version="+uuid.NewString(), nil, f.cookie); v["total"] != float64(0) || v["spent"] != "0" {
		t.Fatal("included unrelated draw", v)
	}
	if v := call("GET", path, nil, member); v["remaining"] != float64(0) || v["has_history"] != true {
		t.Fatal("daily limit", v)
	}
}
