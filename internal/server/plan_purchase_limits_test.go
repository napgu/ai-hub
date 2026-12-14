package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

const planPurchaseTestPlanID = "550e8400-e29b-41d4-a716-446655440010"

type planPurchaseTestRepository struct {
	resets []store.ResetPlanPurchasesParams
	err    error
}

func (r *planPurchaseTestRepository) ResetPlanPurchases(_ context.Context, p store.ResetPlanPurchasesParams) (store.PlanPurchaseCounter, error) {
	r.resets = append(r.resets, p)
	remaining := int64(5)
	return store.PlanPurchaseCounter{PlanID: p.PlanID, PurchaseLimit: 5, PurchasesRemaining: &remaining}, r.err
}

type planPurchaseTestMarketplace struct{ enabled bool }

func (m planPurchaseTestMarketplace) MarketplaceSettings(context.Context) (store.MarketplaceSettings, error) {
	return store.MarketplaceSettings{Enabled: m.enabled}, nil
}

func (m planPurchaseTestMarketplace) SetMarketplaceSettings(context.Context, store.SetMarketplaceSettingsParams) (store.MarketplaceSettings, error) {
	return store.MarketplaceSettings{}, nil
}

func TestPlanPurchaseLimitIsOptionalAndBounded(t *testing.T) {
	now := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleOwner, &now)
	repo := &billingPlanTestRepository{}
	s.billingPlanRepo = repo
	for _, body := range []string{planTestCreate, strings.TrimSuffix(planTestCreate, "}") + `,"purchase_limit":0}`,
		strings.TrimSuffix(planTestCreate, "}") + `,"purchase_limit":1000000}`} {
		r := billingPlanTestRequest(http.MethodPost, "/admin/billing/plans", body)
		addBillingSourceTestSession(t, r)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("create %s: %d %s", body, w.Code, w.Body)
		}
	}
	if repo.creates[0].PurchaseLimit != nil || *repo.creates[1].PurchaseLimit != 0 || *repo.creates[2].PurchaseLimit != 1000000 {
		t.Fatalf("purchase limits: %v %v %v", repo.creates[0].PurchaseLimit, repo.creates[1].PurchaseLimit, repo.creates[2].PurchaseLimit)
	}
	update := strings.TrimSuffix(planTestCreate, "}") + `,"version":2,"min_period_count":1,"active":true}`
	r := billingPlanTestRequest(http.MethodPut, "/admin/billing/plans/"+planPurchaseTestPlanID, update)
	addBillingSourceTestSession(t, r)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || len(repo.updates) != 1 || repo.updates[0].PurchaseLimit != nil {
		t.Fatalf("an edit without a limit must keep the current one: %d %s %+v", w.Code, w.Body, repo.updates)
	}
	for _, bad := range []string{`-1`, `1000001`, `"5"`, `null`, `1.5`} {
		body := strings.TrimSuffix(planTestCreate, "}") + `,"purchase_limit":` + bad + `}`
		w := httptest.NewRecorder()
		if _, ok := s.decodeBillingPlan(w, billingPlanTestRequest(http.MethodPost, "/", body), false); ok || w.Code != http.StatusBadRequest {
			t.Fatalf("invalid platform limit %s accepted: %d", bad, w.Code)
		}
		seller := `{"operation_id":"` + planTestOperationID + `","name":"Mine","description":"","price_usd":"1","tier":"day","period_days":1,"allowance_usd":"2","model_ids":["gpt-test"],"min_period_count":1,"active":true,"purchase_limit":` + bad + `}`
		w = httptest.NewRecorder()
		if _, ok := s.decodeSellerPlan(w, billingPlanTestRequest(http.MethodPost, "/", seller), false); ok || w.Code != http.StatusBadRequest {
			t.Fatalf("invalid seller limit %s accepted: %d", bad, w.Code)
		}
	}
	seller := `{"operation_id":"` + planTestOperationID + `","name":"Mine","description":"","price_usd":"1","tier":"day","period_days":1,"allowance_usd":"2","model_ids":["gpt-test"],"min_period_count":1,"active":true,"purchase_limit":7}`
	input, ok := s.decodeSellerPlan(httptest.NewRecorder(), billingPlanTestRequest(http.MethodPost, "/", seller), false)
	if params := input.params(store.BillingWriteParams{}, ""); !ok || params.PurchaseLimit == nil || *params.PurchaseLimit != 7 {
		t.Fatalf("seller limit: %v %+v", ok, params.PurchaseLimit)
	}
}

type sellerLimitTestRepository struct {
	marketPlanRepository
	updates []store.SellerPlanParams
	err     error
}

func (r *sellerLimitTestRepository) UpdateSellerPlan(_ context.Context, p store.SellerPlanParams) (store.SellerPlan, error) {
	r.updates = append(r.updates, p)
	return store.SellerPlan{}, r.err
}

func TestPlanPurchaseLimitPreconditionOnUpdatesOnly(t *testing.T) {
	for _, tc := range []struct{ role, path, base string }{
		{store.UserRoleOwner, "/admin/billing/plans", strings.TrimSuffix(planTestCreate, "}")},
		{store.UserRoleMember, "/admin/me/plans", `{"operation_id":"` + planTestOperationID + `","name":"Mine","price_usd":"1","tier":"day","period_days":1,"allowance_usd":"2","model_ids":["gpt-test"]`},
	} {
		t.Run(tc.role, func(t *testing.T) {
			now := time.Now()
			s, _ := newBillingSourceTestServer(t, tc.role, &now)
			platform, seller := &billingPlanTestRepository{}, &sellerLimitTestRepository{}
			s.billingPlanRepo, s.marketPlanRepo = platform, seller
			s.marketplaceRepo = planPurchaseTestMarketplace{enabled: true}
			base := tc.base + `,"min_period_count":1,"active":true`
			put := func(fields string) *httptest.ResponseRecorder {
				r := billingPlanTestRequest(http.MethodPut, tc.path+"/"+planPurchaseTestPlanID, base+`,"version":2,`+fields+`}`)
				addBillingSourceTestSession(t, r)
				w := httptest.NewRecorder()
				s.mux.ServeHTTP(w, r)
				return w
			}
			create := billingPlanTestRequest(http.MethodPost, tc.path, base+`,"purchase_limit":7,"expected_purchase_limit":0}`)
			w := httptest.NewRecorder()
			var ok bool
			if tc.role == store.UserRoleOwner {
				_, ok = s.decodeBillingPlan(w, create, false)
			} else {
				_, ok = s.decodeSellerPlan(w, create, false)
			}
			if ok || w.Code != http.StatusBadRequest {
				t.Fatalf("creation accepted a precondition: %d %s", w.Code, w.Body)
			}
			for _, invalid := range []string{`"expected_purchase_limit":0`, `"purchase_limit":7,"expected_purchase_limit":-1`,
				`"purchase_limit":7,"expected_purchase_limit":1000001`, `"purchase_limit":7,"expected_purchase_limit":null`,
				`"purchase_limit":7,"expected_purchase_limit":"0"`, `"purchase_limit":7,"expected_purchase_limit":1.5`} {
				if w := put(invalid); w.Code != http.StatusBadRequest {
					t.Fatalf("invalid %s: %d %s", invalid, w.Code, w.Body)
				}
			}
			if len(platform.updates)+len(seller.updates) != 0 {
				t.Fatal("invalid update reached storage")
			}
			for i, fields := range []string{`"purchase_limit":7`, `"purchase_limit":7,"expected_purchase_limit":0`, `"purchase_limit":7,"expected_purchase_limit":1000000`} {
				if w := put(fields); w.Code != http.StatusOK {
					t.Fatalf("update %s: %d %s", fields, w.Code, w.Body)
				}
				var limit, expected *int
				if tc.role == store.UserRoleOwner {
					limit, expected = platform.updates[i].PurchaseLimit, platform.updates[i].ExpectedPurchaseLimit
				} else {
					limit, expected = seller.updates[i].PurchaseLimit, seller.updates[i].ExpectedPurchaseLimit
				}
				if limit == nil || *limit != 7 || (i == 0 && expected != nil) || (i > 0 && (expected == nil || *expected != (i-1)*store.MaxPlanPurchaseLimit)) {
					t.Fatalf("incorrect limit or expected value for %s", fields)
				}
			}
			platform.err, seller.err = store.ErrBillingPlanChanged, store.ErrBillingPlanChanged
			if w := put(`"purchase_limit":5,"expected_purchase_limit":7`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"billing_plan_changed"`) {
				t.Fatalf("stale limit: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestPlanPurchaseResetRoutesBelongToEachPlansMerchant(t *testing.T) {
	ownerPath := "/admin/billing/plans/" + planPurchaseTestPlanID + "/purchases/reset"
	sellerPath := "/admin/me/plans/" + planPurchaseTestPlanID + "/purchases/reset"
	for _, test := range []struct {
		name, role, path, body, code string
		marketplace                  bool
		status                       int
		seller                       string
	}{
		{name: "owner resets an official plan", role: store.UserRoleOwner, path: ownerPath, body: `{}`, status: 200},
		{name: "member cannot reset an official plan", role: store.UserRoleMember, path: ownerPath, body: `{}`, status: 403, code: "owner_required"},
		{name: "options are refused", role: store.UserRoleOwner, path: ownerPath, body: `{"purchased_count":3}`, status: 400, code: "invalid_json"},
		{name: "empty body is refused", role: store.UserRoleOwner, path: ownerPath, body: ``, status: 400},
		{name: "plan id must be a UUID", role: store.UserRoleOwner, path: "/admin/billing/plans/plan-1/purchases/reset", body: `{}`, status: 400, code: "invalid_billing_operation"},
		{name: "seller resets their plan", role: store.UserRoleMember, path: sellerPath, body: `{}`, marketplace: true, status: 200, seller: "self-1"},
		{name: "seller route is closed with the marketplace", role: store.UserRoleMember, path: sellerPath, body: `{}`, status: 404, code: "marketplace_disabled"},
		{name: "owner has no seller plans", role: store.UserRoleOwner, path: sellerPath, body: `{}`, marketplace: true, status: 403, code: "marketplace_member_only"},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Now()
			s, conn := newBillingSourceTestServer(t, test.role, &now)
			repo := &planPurchaseTestRepository{}
			s.planPurchaseRepo = repo
			s.marketplaceRepo = planPurchaseTestMarketplace{enabled: test.marketplace}
			r := billingPlanTestRequest(http.MethodPost, test.path, test.body)
			addBillingSourceTestSession(t, r)
			w := httptest.NewRecorder()
			s.mux.ServeHTTP(w, r)
			if w.Code != test.status || !strings.Contains(w.Body.String(), test.code) || len(conn.writes) != 0 {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
			if test.status != http.StatusOK {
				if len(repo.resets) != 0 {
					t.Fatal("refused reset reached storage")
				}
				return
			}
			if len(repo.resets) != 1 || repo.resets[0].PlanID != planPurchaseTestPlanID || repo.resets[0].SellerUserID != test.seller ||
				repo.resets[0].ActorUserID != "self-1" || repo.resets[0].ActorSessionID != "session-1" {
				t.Fatalf("reset params: %+v", repo.resets)
			}
			var counter map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &counter); err != nil || counter["purchases_remaining"] != float64(5) {
				t.Fatalf("reset response: %s %v", w.Body, err)
			}
		})
	}
}

func TestPlanPurchasedCountIsShownOnlyToTheMerchant(t *testing.T) {
	since := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	remaining := int64(2)
	plan := store.BillingPlan{ID: "plan-1", Name: "Limited", Version: 1, PurchaseLimit: 5, PurchasedCount: 3,
		PurchasesCountedSince: &since, PurchasesRemaining: &remaining}
	for _, role := range []string{store.UserRoleOwner, store.UserRoleMember} {
		s, _ := newBillingSourceTestServer(t, role, nil)
		s.billingPlanRepo = &billingPlanTestRepository{plans: []store.BillingPlan{plan}}
		r := billingPlanTestRequest(http.MethodGet, "/admin/billing/plans", "")
		addBillingSourceTestSession(t, r)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		body := w.Body.String()
		owner := role == store.UserRoleOwner
		if w.Code != http.StatusOK || !strings.Contains(body, `"purchase_limit":5`) || !strings.Contains(body, `"purchases_remaining":2`) ||
			strings.Contains(body, `"purchased_count":3`) != owner || strings.Contains(body, "purchases_counted_since") != owner {
			t.Fatalf("%s catalog: %d %s", role, w.Code, body)
		}
	}
	// A purchase result never tells the buyer how many were bought.
	now := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleMember, &now)
	s.billingPlanRepo = &billingPlanTestRepository{transaction: store.BillingPlanTransaction{Plan: plan, Quantity: 1}}
	r := billingPlanTestRequest(http.MethodPost, "/admin/billing/me/purchases", planTestPurchase)
	addBillingSourceTestSession(t, r)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "purchased_count") || !strings.Contains(w.Body.String(), `"purchases_remaining":2`) {
		t.Fatalf("purchase result: %d %s", w.Code, w.Body)
	}
}

func TestSoldOutPurchaseIsAConflictBuyersUnderstand(t *testing.T) {
	now := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleMember, &now)
	s.billingPlanRepo = &billingPlanTestRepository{err: store.ErrPlanSoldOut}
	r := billingPlanTestRequest(http.MethodPost, "/admin/billing/me/purchases", planTestPurchase)
	addBillingSourceTestSession(t, r)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "plan_sold_out") {
		t.Fatalf("sold out: %d %s", w.Code, w.Body)
	}
}

func TestMemberPlanCheckoutErrors(t *testing.T) {
	const purchasePath = "/admin/billing/me/purchases"
	const renewalPath = "/admin/billing/me/subscriptions/550e8400-e29b-41d4-a716-446655440001/renewals"
	for _, test := range []struct {
		path, body, code, message string
		err                       error
		status                    int
	}{
		{purchasePath, planTestPurchase, "member_plan_single_period", "限购套餐每份只能购买 1 期", store.ErrPlanSinglePeriod, http.StatusBadRequest},
		{renewalPath, planTestRenewal, "member_plan_single_period", "续费只能追加当前已开始周期后面的一期", store.ErrPlanSinglePeriod, http.StatusBadRequest},
		{renewalPath, planTestRenewal, "next_period_already_paid", "下一期已购买", store.ErrNextPeriodAlreadyPaid, http.StatusConflict},
		{renewalPath, planTestRenewal, "plan_sold_out", "套餐剩余限购份数不足", store.ErrPlanSoldOut, http.StatusConflict},
	} {
		t.Run(test.path+"/"+test.code, func(t *testing.T) {
			now := time.Now()
			s, _ := newBillingSourceTestServer(t, store.UserRoleMember, &now)
			s.billingPlanRepo = &billingPlanTestRepository{err: test.err}
			r := billingPlanTestRequest(http.MethodPost, test.path, test.body)
			addBillingSourceTestSession(t, r)
			w := httptest.NewRecorder()
			s.mux.ServeHTTP(w, r)
			if w.Code != test.status || !strings.Contains(w.Body.String(), test.code) || !strings.Contains(w.Body.String(), test.message) {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
		})
	}
}

func TestMemberPlanEditorPreservesLegacyPeriodCountForReplay(t *testing.T) {
	s, _ := newBillingSourceTestServer(t, store.UserRoleMember, nil)
	const body = `{"operation_id":"` + planTestOperationID + `","name":"Mine","price_usd":"1","tier":"day","period_days":1,"allowance_usd":"2","model_ids":["gpt-test"],"min_period_count":2,"active":true}`
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		payload := body
		if method == http.MethodPut {
			payload = strings.TrimSuffix(payload, "}") + `,"version":1}`
		}
		w := httptest.NewRecorder()
		input, ok := s.decodeSellerPlan(w, billingPlanTestRequest(method, "/", payload), method == http.MethodPut)
		if !ok || input.MinPeriodCount == nil || *input.MinPeriodCount != 2 || input.OperationID != planTestOperationID {
			t.Fatalf("%s legacy request cannot reach the store's replay lookup: %d %s", method, w.Code, w.Body)
		}
	}
}

func TestPlanRenewalBlockReasonInBillingState(t *testing.T) {
	plan := store.BillingPlan{ID: "member", MemberPlan: true}
	for _, reason := range []string{"next_period_already_paid", "current_period_not_started", "plan_sold_out"} {
		values := billingSubscriptionsResponse([]store.BillingSubscriptionState{
			{ID: "member-subscription", Plan: &plan, RenewalBlockReason: reason},
			{ID: "official-subscription", Plan: &store.BillingPlan{ID: "official"}, CanRenew: true},
		})
		if values[0]["renewal_block_reason"] != reason || values[0]["can_renew"] != false || values[1]["renewal_block_reason"] != nil || values[1]["can_renew"] != true {
			t.Fatalf("unexpected billing subscriptions: %+v", values)
		}
		encoded, err := json.Marshal(values)
		if err != nil || !strings.Contains(string(encoded), `"member_plan":true`) || strings.Contains(string(encoded), `"seller_user_id"`) {
			t.Fatalf("unexpected plan marker: %s %v", encoded, err)
		}
	}
}
