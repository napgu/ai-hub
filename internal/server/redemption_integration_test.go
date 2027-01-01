//go:build integration

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestRedemptionHTTP(t *testing.T) {
	f := newInvitationHTTPFixture(t)
	u, _, member := profileHTTPMember(t, f, "redeem-member")
	_, _, other := profileHTTPMember(t, f, "redeem-other")
	const owner = "/admin/billing/redemption-batches"
	const wallet = "/admin/billing/me/cards"
	call := func(method, path string, data any, cookie string) map[string]any {
		return invitationResponse(t, f.send(t, method, path, data, cookie, 200))
	}
	f.send(t, "GET", wallet, nil, "", 401)
	f.send(t, "GET", owner, nil, member, 403)
	d := map[string]any{"delivery_mode": "code", "operation_id": uuid.NewString(), "quantity": 2, "reason": "launch gift",
		"card_valid_days": 7, "benefit": map[string]any{"kind": "GIFT", "guga_amount": "20"}}
	f.send(t, "POST", owner+"/preview", d, member, 403)
	q := call("POST", owner+"/preview", d, f.cookie)
	d["quote_token"] = q["quote_token"]
	d["quantity"] = 3
	f.send(t, "POST", owner, d, f.cookie, 409)
	d["quantity"] = 2
	issued := call("POST", owner, d, f.cookie)
	batch := issued["batch"].(map[string]any)
	batchID := batch["id"].(string)
	codes := issued["codes"].([]any)
	code := codes[0].(map[string]any)["code"].(string)
	if len(codes) != 2 || !strings.HasPrefix(code, "GIFT-") {
		t.Fatal("expected two gift codes")
	}
	replay := call("POST", owner, d, f.cookie)
	if replay["replayed"] != true || replay["codes"] != nil {
		t.Fatal("duplicate creation exposed a code")
	}
	list := call("GET", owner+"?operation_id="+d["operation_id"].(string), nil, f.cookie)
	if list["total"] != float64(1) {
		t.Fatalf("unexpected batch count %v", list["total"])
	}
	for _, suffix := range []string{"/items", "/codes"} {
		w := f.send(t, "GET", owner+"/"+batchID+suffix, nil, f.cookie, 200)
		if strings.Contains(w.Body.String(), code) {
			t.Fatal("plaintext in history")
		}
	}
	payload := map[string]any{"operation_id": uuid.NewString(), "code": strings.ToLower(code)}
	r := httptest.NewRequest("POST", wallet+"/redeem", strings.NewReader("{}"))
	r.Header.Set("Origin", "https://elsewhere.example")
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: member})
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross-site redeem returned %d", w.Code)
	}
	f.send(t, "POST", wallet+"/redeem", map[string]any{"code": strings.Replace(code, "GIFT-", "SUB-", 1), "operation_id": uuid.NewString()}, member, 400)
	card := call("POST", wallet+"/redeem", payload, member)["card"].(map[string]any)
	if card["used_at"] != nil || card["result"] != nil || card["expires_at"] == nil {
		t.Fatal("unexpected initial state")
	}
	if again := call("POST", wallet+"/redeem", payload, member)["card"].(map[string]any); again["id"] != card["id"] {
		t.Fatal("lost replay")
	}
	payload["operation_id"] = uuid.NewString()
	f.send(t, "POST", wallet+"/redeem", payload, other, 400)
	path := wallet + "/" + card["id"].(string)
	f.send(t, "GET", path+"/preview", nil, other, 404)
	preview := call("GET", path+"/preview", nil, member)
	if preview["balance_before"] != "0.000000000000" {
		t.Fatal("claim changed balance")
	}
	use := map[string]any{"quote_token": preview["quote_token"], "operation_id": uuid.NewString()}
	f.send(t, "POST", path+"/use", use, other, 404)
	for range 2 {
		result := call("POST", path+"/use", use, member)["card"].(map[string]any)["result"].(map[string]any)
		if result["balance_after"] != "20.000000000000" {
			t.Fatal("wrong use receipt")
		}
	}
	use["operation_id"] = uuid.NewString()
	f.send(t, "POST", path+"/use", use, member, 409)
	if call("GET", wallet+"?status=used", nil, member)["total"] != float64(1) {
		t.Fatal("used card not visible")
	}
	action := map[string]any{"operation_id": uuid.NewString(), "reason": "withdraw unused"}
	call("POST", owner+"/"+batchID+"/revoke", action, f.cookie)
	payload["code"] = codes[1].(map[string]any)["code"]
	f.send(t, "POST", wallet+"/redeem", payload, member, 400)
	action["operation_id"] = uuid.NewString()
	newCode := call("POST", "/admin/billing/redemption-codes/"+codes[1].(map[string]any)["id"].(string)+"/reissue", action, f.cookie)
	if len(newCode["codes"].([]any)) != 1 {
		t.Fatal("no replacement")
	}
	d = map[string]any{"delivery_mode": "direct", "user_ids": []string{u.ID, u.ID}, "cards_per_user": 3, "operation_id": uuid.NewString(), "reason": "three passes",
		"benefit": map[string]any{"kind": "SUB", "name": "subscription", "period_days": 28, "period_count": 1, "allowance_usd": "100", "model_ids": []string{"gpt-test"}}}
	q = call("POST", owner+"/preview", d, f.cookie)
	if q["total"] != float64(3) {
		t.Fatal("recipient not deduplicated")
	}
	d["quote_token"] = q["quote_token"]
	if call("POST", owner, d, f.cookie)["codes"] != nil {
		t.Fatal("direct mode generated codes")
	}
	available := call("GET", wallet+"?limit=2&offset=0", nil, member)
	if available["total"] != float64(3) || len(available["cards"].([]any)) != 2 {
		t.Fatal("invalid pagination")
	}
	for _, query := range []string{"?kind=other", "?kind=SUB&kind=TOPUP", "?sort=invalid", "?order=invalid"} {
		f.send(t, "GET", wallet+query, nil, member, 400)
	}
	filtered := call("GET", wallet+"?kind=SUB&sort=duration&order=desc&limit=2", nil, member)
	if filtered["total"] != float64(3) || filtered["counts"].(map[string]any)["used"] != float64(0) {
		t.Fatalf("filtered wallet %+v", filtered)
	}
	var ids []string
	for _, raw := range filtered["cards"].([]any) {
		ids = append(ids, raw.(map[string]any)["id"].(string))
	}
	f.send(t, "POST", wallet+"/batch-preview", map[string]any{"card_ids": []string{ids[0], ids[0]}}, member, 400)
	selection := map[string]any{"card_ids": ids}
	batchQuote := call("POST", wallet+"/batch-preview", selection, member)
	if len(batchQuote["previews"].([]any)) != 2 || batchQuote["quote_token"] == nil {
		t.Fatalf("missing preview %+v", batchQuote)
	}
	selection["operation_id"] = uuid.NewString()
	selection["quote_token"] = batchQuote["quote_token"]
	f.send(t, "POST", wallet+"/batch-use", selection, other, 409)
	for range 2 {
		applied := call("POST", wallet+"/batch-use", selection, member)["cards"].([]any)
		if len(applied) != 2 || applied[0].(map[string]any)["used_at"] != applied[1].(map[string]any)["used_at"] {
			t.Fatalf("batch receipt %+v", applied)
		}
	}
	remove := map[string]any{"operation_id": uuid.NewString()}
	f.send(t, "POST", wallet+"/"+ids[0]+"/delete", remove, other, 404)
	f.send(t, "POST", wallet+"/"+ids[0]+"/delete", remove, member, 409)

	// The limiter uses wall-clock minutes. Allow a rollover during the test.
	for range 31 {
		r := httptest.NewRequest("POST", wallet+"/redeem", strings.NewReader(`{"code":"invalid"}`))
		r.Header.Set("Origin", "https://gateway.example")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: member})
		w := httptest.NewRecorder()
		f.s.Handler().ServeHTTP(w, r)
		if w.Code == http.StatusTooManyRequests && w.Header().Get("Retry-After") != "" {
			return
		}
		if w.Code != http.StatusBadRequest {
			t.Fatalf("unexpected invalid code response %d", w.Code)
		}
	}
	t.Fatal("no redemption rate limit")
}
