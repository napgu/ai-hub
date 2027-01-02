package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wsw/codex-gateway/internal/httpx"
)

func acceptedNoticeInput() map[string]any {
	return map[string]any{
		"version": registrationNoticeVersion, "documents": []string{"terms", "privacy", "providers", "billing"},
		"region_confirmed": true, "terms_accepted": true, "privacy_acknowledged": true,
	}
}

func assertRegistrationNoticeRequired(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	var result httpx.ErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusBadRequest ||
		result.Error.Code != "registration_notice_required" || len(w.Result().Cookies()) != 0 {
		t.Fatalf("notice rejection: status=%d response=%s", w.Code, w.Body)
	}
}

func TestRegistrationNoticeValidation(t *testing.T) {
	for _, tt := range []struct {
		field string
		value any
	}{
		{"version", "1.0"}, {"version", "old"}, {"region_confirmed", false}, {"terms_accepted", false}, {"privacy_acknowledged", false},
		{"terms_accepted", "true"}, {"unknown", true}, {"documents", nil},
		{"documents", []string{"terms", "privacy", "providers"}},
		{"documents", []string{"terms", "privacy", "providers", "privacy"}},
		{"documents", []string{"terms", "privacy", "providers", "billing", "other"}},
	} {
		notice := acceptedNoticeInput()
		notice[tt.field] = tt.value
		body, err := json.Marshal(map[string]any{"notice": notice})
		if err != nil {
			t.Fatal(err)
		}
		// No identity service is needed until a complete acknowledgement arrives.
		r := httptest.NewRequest("POST", "/auth/password/register", bytes.NewReader(body))
		w := httptest.NewRecorder()
		new(Server).passwordRegister(w, r)
		assertRegistrationNoticeRequired(t, w)
	}
	notice := acceptedNoticeInput()
	notice["documents"] = []string{"privacy", "terms", "billing", "providers"}
	raw, err := json.Marshal(notice)
	if err != nil || currentRegistrationNotice(raw).Version != registrationNoticeVersion {
		t.Fatalf("complete notice rejected: %v", err)
	}
}
