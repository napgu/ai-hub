package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsw/codex-gateway/internal/store"
)

type fakeInformationRepository struct {
	calls    int
	err      error
	cutoff   time.Time
	create   store.InformationCleanupParams
	deletion store.DeleteInformationUsersParams
	job      store.InformationCleanupJob
	blocked  []store.BlockedInformationUser
}

func (f *fakeInformationRepository) PreviewInformationCategory(_ context.Context, cutoff time.Time, category string) (store.InformationCleanupReport, error) {
	f.calls++
	f.cutoff = cutoff
	return store.InformationCleanupReport{Cutoff: cutoff}, f.err
}
func (f *fakeInformationRepository) CreateInformationCleanupJob(_ context.Context, p store.InformationCleanupParams) (store.InformationCleanupJob, error) {
	f.calls++
	f.create = p
	return f.job, f.err
}
func (f *fakeInformationRepository) GetInformationCleanupJob(context.Context, string) (store.InformationCleanupJob, error) {
	f.calls++
	return f.job, f.err
}
func (f *fakeInformationRepository) InformationCleanupHistory(context.Context) ([]store.InformationCleanupJob, error) {
	f.calls++
	return []store.InformationCleanupJob{{Status: "queued"}, f.job}, f.err
}
func (f *fakeInformationRepository) GetInformationSettings(context.Context) (store.InformationSettings, error) {
	f.calls++
	return store.InformationSettings{Revision: 1, RunTime: "04:00"}, f.err
}
func (f *fakeInformationRepository) UpdateInformationSettings(_ context.Context, actor store.BillingWriteParams, settings store.InformationSettings) (store.InformationSettings, error) {
	f.calls++
	settings.Revision++
	return settings, f.err
}
func (f *fakeInformationRepository) ControlInformationJob(_ context.Context, actor store.BillingWriteParams, id, action string) (store.InformationCleanupJob, error) {
	f.calls++
	status := "paused"
	if action == "resume" {
		status = "pending"
	}
	return store.InformationCleanupJob{ID: id, Status: status}, f.err
}
func (f *fakeInformationRepository) InformationStorageOverview(_ context.Context, _ store.InformationSettings, estimate bool) ([]store.InformationStorage, error) {
	f.calls++
	n := int64(10)
	return []store.InformationStorage{{Category: "runtime", EstimatedDeleteCount: &n}}, f.err
}
func (f *fakeInformationRepository) InformationCleanedBefore(context.Context) (*time.Time, error) {
	f.calls++
	return nil, f.err
}
func (f *fakeInformationRepository) ListInformationCandidates(context.Context, string, int, int, bool) ([]store.DeletableUser, error) {
	f.calls++
	return []store.DeletableUser{}, f.err
}
func (f *fakeInformationRepository) ListBlockedInformationUsers(_ context.Context, limit, offset int) ([]store.BlockedInformationUser, error) {
	f.calls++
	if offset >= len(f.blocked) {
		return []store.BlockedInformationUser{}, f.err
	}
	return f.blocked[offset:min(offset+limit, len(f.blocked))], f.err
}
func (f *fakeInformationRepository) DeleteInformationUsers(_ context.Context, p store.DeleteInformationUsersParams) (store.DeleteInformationUsersResult, error) {
	f.calls++
	f.deletion = p
	return store.DeleteInformationUsersResult{DeletedCount: len(p.UserIDs), UserIDs: p.UserIDs}, f.err
}

func TestInformationRoutesRequireOwnerAndWriteVerification(t *testing.T) {
	endpoints := []groupHandlerEndpoint{
		{name: "settings", method: "PUT", path: "/admin/information/settings", body: map[string]any{}},
		{name: "pause", method: "POST", path: "/admin/information/jobs/" + groupHandlerOperationID + "/pause", body: map[string]any{}},
		{name: "resume", method: "POST", path: "/admin/information/jobs/" + groupHandlerOperationID + "/resume", body: map[string]any{}},
		{name: "overview", method: "GET", path: "/admin/information"},
		{name: "preview", method: "POST", path: "/admin/information/preview", body: map[string]any{"retention_days": 90}},
		{name: "create", method: "POST", path: "/admin/information/jobs", body: map[string]any{"retention_days": 90, "operation_id": groupHandlerOperationID, "cutoff": "2020-01-01T00:00:00Z"}},
		{name: "status", method: "GET", path: "/admin/information/jobs/" + groupHandlerOperationID},
		{name: "candidates", method: "GET", path: "/admin/information/deletable-users"},
		{name: "delete", method: "POST", path: "/admin/information/users/delete", body: map[string]any{"operation_id": groupHandlerOperationID, "user_ids": []string{groupHandlerMemberID}}},
	}
	for _, endpoint := range endpoints {
		for _, scenario := range []string{"unauthenticated", "member", "foreign_origin", "unverified"} {
			if endpoint.method == "GET" && (scenario == "foreign_origin" || scenario == "unverified") {
				continue
			}
			if endpoint.name == "preview" && scenario == "unverified" {
				continue
			}
			t.Run(endpoint.name+"/"+scenario, func(t *testing.T) {
				verified := time.Now()
				var at *time.Time = &verified
				if scenario == "unverified" {
					at = nil
				}
				role := store.UserRoleOwner
				if scenario == "member" {
					role = store.UserRoleMember
				}
				s, _ := newBillingSourceTestServer(t, role, at)
				repo := &fakeInformationRepository{}
				s.informationRepo = repo
				r := groupHandlerRequest(t, endpoint)
				if scenario != "unauthenticated" {
					addBillingSourceTestSession(t, r)
				}
				if scenario == "foreign_origin" {
					r.Header.Set("Origin", "https://attacker.example")
				}
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				status := 403
				if scenario == "unauthenticated" {
					status = 401
				}
				if w.Code != status || repo.calls != 0 {
					t.Fatalf("status=%d calls=%d body=%s", w.Code, repo.calls, w.Body.String())
				}
			})
		}
	}
}

func TestInformationCategoryAndConfirmedCutoff(t *testing.T) {
	verified := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleOwner, &verified)
	repo := &fakeInformationRepository{}
	s.informationRepo = repo
	request := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Origin", "https://gateway.example")
		r.Header.Set("Content-Type", "application/json")
		addBillingSourceTestSession(t, r)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := request("/admin/information/preview", `{"category":"runtime","retention_days":90}`)
	want, _ := store.InformationCutoff(time.Now(), 90)
	if w.Code != 200 || !repo.cutoff.Equal(want) || !strings.Contains(w.Body.String(), `"retention_days":90`) {
		t.Fatalf("default preview: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{`{}`, `{"category":"all","retention_days":30}`, `{"category":"other","retention_days":10}`, `{"category":"finance","retention_days":36501}`, `{"category":"consumption","retention_days":0}`, `{"retention_days":-1}`, `{"retention_days":1.5}`, `{"retention_days":"90"}`} {
		w = request("/admin/information/preview", body)
		if w.Code != 400 {
			t.Fatalf("invalid preview %s: %d", body, w.Code)
		}
	}
	confirmed := want.AddDate(0, 0, -1).Format(time.RFC3339)
	w = request("/admin/information/jobs", `{"category":"runtime","retention_days":90,"cutoff":"`+confirmed+`","operation_id":"`+groupHandlerOperationID+`"}`)
	if w.Code != 202 || repo.create.Cutoff.Format(time.RFC3339) != confirmed || repo.create.Category != "runtime" || repo.create.ActorUserID == "" || repo.create.ActorSessionID == "" {
		t.Fatalf("confirmed preview: %d %s %+v", w.Code, w.Body.String(), repo.create)
	}
	w = request("/admin/information/jobs", `{"category":"runtime","retention_days":90,"cutoff":"`+time.Now().Add(24*time.Hour).Format(time.RFC3339)+`","operation_id":"`+groupHandlerOperationID+`"}`)
	if w.Code != 400 {
		t.Fatalf("future cutoff: %d", w.Code)
	}
}

func TestInformationUserConflictDetailsAndCleanedBillingError(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest("POST", "/admin/information/users/delete", nil)
	w := httptest.NewRecorder()
	s.informationStoreError(w, r, &store.UserDeletionBlockedError{Blockers: []store.UserDeletionBlocker{{UserID: groupHandlerMemberID, Reasons: []string{"balance", "ledger"}}}})
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"blockers"`) || !strings.Contains(w.Body.String(), `"balance"`) {
		t.Fatalf("conflict details: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	s.billingStoreError(w, r, "replay", store.ErrBillingOperationCleaned)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"billing_operation_cleaned"`) {
		t.Fatalf("cleaned operation: %s", w.Body.String())
	}
}

func TestInformationCandidateSearchExplainsBlockedUsers(t *testing.T) {
	verified := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleOwner, &verified)
	repo := &fakeInformationRepository{}
	for i := 0; i < 130; i++ {
		repo.blocked = append(repo.blocked, store.BlockedInformationUser{
			DeletableUser: store.DeletableUser{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Username: fmt.Sprintf("user%03d", i), DisplayName: "成员", Status: "disabled"},
			Reasons:       []string{"egress_servers"},
		})
	}
	repo.blocked = append(repo.blocked, store.BlockedInformationUser{
		DeletableUser: store.DeletableUser{ID: "00000000-0000-4000-8000-999999999999", Username: "carol", DisplayName: "卖家丙", Status: "disabled"},
		Reasons:       []string{"providers", "marketplace_sales"},
	})
	s.informationRepo = repo
	get := func(query string) map[string]any {
		t.Helper()
		r := httptest.NewRequest("GET", "/admin/information/deletable-users"+query, nil)
		addBillingSourceTestSession(t, r)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("candidates %s: %d %s", query, w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	// Without a search nothing is explained, and nothing is scanned for it.
	calls := repo.calls
	if blocked := get("")["blocked"].([]any); len(blocked) != 0 || repo.calls != calls+1 {
		t.Fatalf("unsearched blocked users = %v (calls %d)", blocked, repo.calls-calls)
	}
	// A search beyond the first page finds the user and the reasons.
	blocked := get("?q=carol")["blocked"].([]any)
	if len(blocked) != 1 {
		t.Fatalf("blocked = %v", blocked)
	}
	carol := blocked[0].(map[string]any)
	if carol["username"] != "carol" || carol["status"] != "disabled" || fmt.Sprint(carol["reasons"]) != "[providers marketplace_sales]" {
		t.Fatalf("carol = %v", carol)
	}
	// Explanations stop at the bound.
	if many := get("?q=user")["blocked"].([]any); len(many) != maxBlockedInformationUsers {
		t.Fatalf("bounded explanations = %d", len(many))
	}
}

func TestInformationManagementAPI(t *testing.T) {
	now := time.Now()
	s, _ := newBillingSourceTestServer(t, store.UserRoleOwner, &now)
	repo := &fakeInformationRepository{job: store.InformationCleanupJob{ID: groupHandlerOperationID, Status: "running"}}
	s.informationRepo = repo
	call := func(method, path, body string, want int, contains string) {
		t.Helper()
		r := httptest.NewRequest(method, "/admin/information"+path, strings.NewReader(body))
		r.Header.Set("Origin", "https://gateway.example")
		r.Header.Set("Content-Type", "application/json")
		addBillingSourceTestSession(t, r)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Body.String(), contains) {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
	}
	call("GET", "?estimate=true", "", 200, `"estimated_delete_count":10`)
	before := repo.calls
	call("GET", "?history_only=true", "", 200, `"active_job":{`)
	if repo.calls != before+1 {
		t.Fatal("polling must not recalculate storage")
	}
	call("PUT", "/settings", `{"run_time":"04:00","revision":1,"policies":[{"category":"runtime","retention_days":30,"enabled":true},{"category":"consumption","retention_days":60,"enabled":true},{"category":"summaries","retention_days":180,"enabled":true},{"category":"finance","retention_days":180,"enabled":true}]}`, 200, `"revision":2`)
	call("PUT", "/settings", `{}`, 400, "invalid_information_request")
	call("POST", "/jobs/"+groupHandlerOperationID+"/pause", "{}", 200, `"status":"paused"`)
	call("POST", "/jobs/"+groupHandlerOperationID+"/resume", "{}", 200, `"status":"pending"`)
	call("POST", "/jobs/"+groupHandlerOperationID+"/drop", "{}", 400, "invalid_information_request")
	call("GET", "/deletable-users?limit=-1&q=x", "", 400, "invalid_information_request")
	call("POST", "/users/delete", `{"operation_id":"`+groupHandlerOperationID+`","user_ids":["`+groupHandlerMemberID+`"]}`, 200, `"deleted_count":1`)
	if !repo.deletion.DisabledOnly {
		t.Fatal("missing safety default")
	}
}
