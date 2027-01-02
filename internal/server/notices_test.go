package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicRegistrationNotices(t *testing.T) {
	t.Parallel()
	s := &Server{mux: http.NewServeMux()}
	s.routes()
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notices", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		w.Header().Get("Cache-Control") != "no-store" || len(w.Result().Cookies()) != 0 {
		t.Fatalf("public notice page: status %d, headers %v", w.Code, w.Header())
	}
	page := w.Body.String()
	if !strings.Contains(page, `data-notice-version="`+registrationNoticeVersion+`"`) ||
		!strings.Contains(page, "版本 "+registrationNoticeVersion) {
		t.Fatal("the published version and the version required for registration must match")
	}
	for _, id := range acceptedNoticeInput()["documents"].([]string) {
		if strings.Count(page, `<article id="`+id+`"`) != 1 || !strings.Contains(page, `href="#`+id+`"`) {
			t.Errorf("missing or ambiguous public notice section %q", id)
		}
	}
	for _, text := range []string{"水源喵", "中国大陆", "香港特别行政区", "澳门特别行政区", "台湾地区", "不另存对话历史", "第三方 API 供应商"} {
		if !strings.Contains(page, text) {
			t.Errorf("missing disclosure %q", text)
		}
	}
	for _, private := range []string{"/static/app.js", "/static/oidc-callback.js", "【", "审核稿", "发布前核对清单", "百川阁"} {
		if strings.Contains(page, private) {
			t.Errorf("unexpected content %q on public page", private)
		}
	}
	if strings.Count(string(indexHTML), `href="/notices"`) < 3 ||
		!strings.Contains(dashboardSection(t, string(indexHTML), "overview"), `href="/notices"`) {
		t.Fatal("keep public links in the login header, overview and footer")
	}
}
