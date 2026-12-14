package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

const alphaSearchPricePath = "/admin/billing/alpha-search-price"
const alphaSearchPriceBody = `{"usd_per_request":"0.012300","revision":1,"operation_id":"` + planTestOperationID + `","reason":"test price"}`

type fakeAlphaSearchPriceRepository struct {
	reads  int
	writes []store.AlphaSearchPriceWriteParams
	err    error
}

func (f *fakeAlphaSearchPriceRepository) AlphaSearchPrice(context.Context) (store.AlphaSearchPrice, error) {
	f.reads++
	return store.AlphaSearchPrice{USDPerRequest: "0", Revision: 1}, f.err
}

func (f *fakeAlphaSearchPriceRepository) SetAlphaSearchPrice(_ context.Context, p store.AlphaSearchPriceWriteParams) (store.AlphaSearchPrice, error) {
	f.writes = append(f.writes, p)
	return store.AlphaSearchPrice{USDPerRequest: p.USDPerRequest, Revision: p.Revision + 1, UpdatedAt: p.At}, f.err
}

func TestAlphaSearchPriceRoutes(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		method, role string
		verified     *time.Time
		foreign      bool
		status       int
	}{
		{"GET", "", nil, false, 401},
		{"GET", "member", &now, false, 403},
		{"GET", "owner", nil, false, 200},
		{"PUT", "", nil, false, 401},
		{"PUT", "member", &now, false, 403},
		{"PUT", "owner", &now, true, 403},
		{"PUT", "owner", nil, false, 403},
		{"PUT", "owner", &now, false, 200},
	} {
		s, _ := newBillingSourceTestServer(t, tc.role, tc.verified)
		repo := &fakeAlphaSearchPriceRepository{}
		s.alphaSearchPriceRepo = repo
		body := ""
		if tc.method == "PUT" {
			body = alphaSearchPriceBody
		}
		r := billingPlanTestRequest(tc.method, alphaSearchPricePath, body)
		if tc.role != "" {
			addBillingSourceTestSession(t, r)
		}
		if tc.foreign {
			r.Header.Set("Origin", "https://foreign.example")
		}
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body)
		}
		if w.Code != http.StatusOK {
			if repo.reads != 0 || len(repo.writes) != 0 {
				t.Fatalf("unauthorized access: %+v", tc)
			}
			continue
		}
		var price store.AlphaSearchPrice
		if err := json.Unmarshal(w.Body.Bytes(), &price); err != nil || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("bad response: %v %s", err, w.Body)
		}
		if tc.method == "GET" {
			if price.USDPerRequest != "0" || price.Revision != 1 || repo.reads != 1 || len(repo.writes) != 0 {
				t.Fatalf("initial price: %+v", price)
			}
			continue
		}
		if price.USDPerRequest != "0.0123" || price.Revision != 2 || price.UpdatedAt.IsZero() || len(repo.writes) != 1 {
			t.Fatalf("saved price: %+v", price)
		}
		p := repo.writes[0]
		if p.OperationID != planTestOperationID || p.ActorUserID != "self-1" || p.ActorSessionID != "session-1" || p.Reason != "test price" {
			t.Fatalf("write attribution: %+v", p)
		}
	}
}

func TestAlphaSearchPriceInputAndErrors(t *testing.T) {
	now := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleOwner, &now)
	repo := &fakeAlphaSearchPriceRepository{}
	s.alphaSearchPriceRepo = repo
	send := func(body string, status int, want string) {
		t.Helper()
		r := billingPlanTestRequest(http.MethodPut, alphaSearchPricePath, body)
		addBillingSourceTestSession(t, r)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != status || !strings.Contains(w.Body.String(), want) || strings.Contains(w.Body.String(), "private detail") {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	replace := func(old, next string) string { return strings.Replace(alphaSearchPriceBody, old, next, 1) }
	for _, value := range []string{`"-1"`, `"0.0000000000001"`, `"1e-5"`, `"1000000000000000000"`, `""`, `0.2`, `null`} {
		send(replace(`"0.012300"`, value), 400, "")
	}
	send(replace(`"revision":1`, `"revision":0`), 400, "invalid_billing_operation")
	send(replace("test price", " "), 400, "invalid_billing_operation")
	send(replace(planTestOperationID, "bad"), 400, "invalid_billing_operation")
	send(replace("}", `,"usd_per_request":"0"}`), 400, "invalid_json")
	send(replace("}", `,"actor":"other"}`), 400, "invalid_json")
	if len(repo.writes) != 0 {
		t.Fatalf("invalid writes: %+v", repo.writes)
	}
	send(replace("0.012300", "0.000"), 200, `"usd_per_request":"0"`)
	send(replace("0.012300", "0.000000000001"), 200, `"usd_per_request":"0.000000000001"`)
	repo.err = store.ErrConflict
	send(alphaSearchPriceBody, 409, "alpha_search_price_conflict")
	repo.err = store.ErrBillingOperationCleaned
	send(alphaSearchPriceBody, 409, "billing_operation_cleaned")
	repo.err = store.ErrNotFound
	send(alphaSearchPriceBody, 500, "internal_error")
	repo.err = errors.New("private detail")
	send(alphaSearchPriceBody, 500, "internal_error")
}
