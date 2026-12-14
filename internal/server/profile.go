package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/identity"
	"github.com/wsw/codex-gateway/internal/store"
)

func (s *Server) patchProfile(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username    optionalString `json:"username"`
		DisplayName optionalString `json:"display_name"`
	}
	if err := decodeJSON(w, r, &input, 4<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	username, displayName := input.Username.value, input.DisplayName.value
	if username == nil && displayName == nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_profile", "请至少提交用户名或显示名称")
		return
	}
	if username != nil {
		if userFrom(r.Context()).RequiresRecentVerification() && !sessionFrom(r.Context()).RecentlyVerified(time.Now().UTC(), s.config.ReauthMaxAge) {
			httpx.WriteError(w, r, http.StatusForbidden, "authentication_error", "recent_identity_verification_required", "此操作需要在 5 分钟内再次验证身份")
			return
		}
		value, err := identity.ValidateUsername(*username)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_profile", "用户名必须为 3 到 32 位，以英文字母开头，仅允许字母、数字、下划线和连字符")
			return
		}
		username = &value
	}
	if displayName != nil {
		value, err := identity.ValidateDisplayName(*displayName)
		if err != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_profile", "显示名称必须为 1 到 80 个字符")
			return
		}
		displayName = &value
	}
	s.saveProfile(w, r, store.UpdateUserProfileParams{Username: username, DisplayName: displayName})
}

func (s *Server) setRecentVerification(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &input, 1024); err != nil || input.Enabled == nil {
		badJSON(w, r, err)
		return
	}
	// The store checks the current preference and session under lock before
	// allowing a disable, even if this request started before an enable.
	s.saveProfile(w, r, store.UpdateUserProfileParams{RecentVerificationEnabled: input.Enabled})
}

func (s *Server) saveProfile(w http.ResponseWriter, r *http.Request, params store.UpdateUserProfileParams) {
	session := sessionFrom(r.Context())
	params.UserID, params.SessionID = session.UserID, session.ID
	params.VerificationMaxAge = s.config.ReauthMaxAge
	params.SourceIP, params.RequestID = safeIP(r.Context()), httpx.RequestID(r.Context())
	user, err := s.store.UpdateUserProfile(r.Context(), params)
	if errors.Is(err, store.ErrUsernameTaken) {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "username_taken", "用户名已被使用")
		return
	}
	if errors.Is(err, store.ErrProfileVerificationRequired) {
		httpx.WriteError(w, r, http.StatusForbidden, "authentication_error", "recent_identity_verification_required", "此操作需要在 5 分钟内再次验证身份")
		return
	}
	if err != nil {
		s.storeWriteError(w, r, "update profile", err)
		return
	}
	if params.RecentVerificationEnabled != nil {
		writeJSON(w, http.StatusOK, map[string]bool{"recent_verification_required": user.RequiresRecentVerification()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(user)})
}
