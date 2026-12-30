package server

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

// Decode separately so malformed acknowledgements get the same response as
// missing or stale ones. The zero value is never accepted for account creation.
func currentRegistrationNotice(raw json.RawMessage) store.RegistrationNotice {
	var notice store.RegistrationNotice
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&notice) != nil || notice.Version != registrationNoticeVersion || !notice.Complete() {
		return store.RegistrationNotice{}
	}
	return notice
}

func registrationNoticeRequired(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "registration_notice_required",
		"请阅读最新版用户须知，确认地区资格、同意服务协议并确认已阅读隐私说明。")
}
