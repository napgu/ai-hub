package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

// The allowlist labels IDs. Neither a name nor a public ID authenticates the
// requesting application. Always require a separate, explicit user decision.
func (s *Server) allowConnectApp(w http.ResponseWriter, r *http.Request, id, name string) bool {
	if !config.ValidConnectApp(id, name) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_connect_app",
			"应用 ID 须以小写字母开头，仅含小写字母、数字和下划线，最多 64 位。第三方应用须在 thirdparty_ 后填写标识。名称须为 1 到 80 个可显示字符。")
		return false
	}
	if _, official := s.runtimeConfig(r.Context()).ConnectApps[id]; !official && !strings.HasPrefix(id, config.ThirdPartyAppPrefix) {
		httpx.WriteError(w, r, http.StatusForbidden, "permission_error", "connect_app_not_allowed",
			"该应用 ID 未加入官方白名单。请联系开发者使用以 thirdparty_ 开头的第三方应用 ID。")
		return false
	}
	return true
}

func (s *Server) connectInfo(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id, name := query.Get("id"), strings.TrimSpace(query.Get("name"))
	if !s.allowConnectApp(w, r, id, name) {
		return
	}
	userID := userFrom(r.Context()).ID
	key, err := s.store.GetAppAPIKey(r.Context(), userID, id)
	var previous map[string]any
	switch {
	case err == nil:
		previous = map[string]any{
			"id": key.ID, "name": key.Name, "status": key.Status, "created_at": key.CreatedAt,
			"expires_at": apiKeyExpiryJSON(key.ExpiresAt),
			"channel_id": key.ChannelID, "channel_name": key.ChannelName, "allow_member_channel": key.AllowMemberChannel,
			"allow_account_usage": key.AllowAccountUsage,
		}
		if revokedKeyChannel(key) {
			previous["channel_revoked"] = true
		}
	case !errors.Is(err, store.ErrNotFound):
		internalError(s, w, r, "read app authorization", err)
		return
	}
	officialName, official := s.runtimeConfig(r.Context()).ConnectApps[id]
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "name": name, "official": official, "official_name": officialName,
		"user_id": userID, "key": previous,
	})
}

func (s *Server) connectConfirm(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID                 string            `json:"id"`
		Name               string            `json:"name"`
		UserID             string            `json:"user_id"`
		ExpiresDays        int               `json:"expires_days"`
		ResetExpiry        bool              `json:"reset_expiry"`
		ExpectedKeyID      string            `json:"expected_key_id"`
		CodeChallenge      string            `json:"code_challenge"`
		ChannelID          json.RawMessage   `json:"channel_id"`
		AllowMemberChannel json.RawMessage   `json:"allow_member_channel"`
		AllowAccountUsage  newKeyUsageAccess `json:"allow_account_usage"`
	}
	if err := decodeJSON(w, r, &input, 4<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	userID := userFrom(r.Context()).ID
	if input.UserID != userID {
		httpx.WriteError(w, r, http.StatusConflict, "authentication_error", "connect_user_changed", "登录账号已变化，请刷新后重新确认")
		return
	}
	if !s.allowConnectApp(w, r, input.ID, input.Name) {
		return
	}
	if input.ExpiresDays < 0 || input.ExpiresDays > 365 {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_expiry", "有效期必须为 0 到 365 天，0 表示无限期")
		return
	}
	if input.CodeChallenge != "" {
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(input.CodeChallenge)
		if err != nil || len(input.CodeChallenge) != 43 || len(decoded) != sha256.Size {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_challenge", "应用提供的领取验证参数无效")
			return
		}
	}
	// The store only persists this candidate if there is no existing app key.
	params, _, err := s.newAPIKey(userID, input.Name, input.ExpiresDays)
	if err != nil {
		internalError(s, w, r, "prepare app API key", err)
		return
	}
	if !s.setNewKeyChannel(w, r, &params, input.ChannelID, input.AllowMemberChannel) {
		return
	}
	params.AllowAccountUsage = input.AllowAccountUsage.allow
	code, err := security.GenerateOpaqueToken(security.ConnectToken)
	if err != nil {
		internalError(s, w, r, "generate app authorization code", err)
		return
	}
	hash, err := security.PepperTokenDigest(s.config.TokenPepper, code.Digest)
	if err != nil {
		internalError(s, w, r, "hash app authorization code", err)
		return
	}
	key, created, err := s.store.ConfirmAppAuthorization(r.Context(), store.ConfirmAppAuthorizationParams{
		AppID: input.ID, Key: params, ResetExpiry: input.ResetExpiry, ExpectedKeyID: input.ExpectedKeyID,
		CodeHash: hash[:], CodeChallenge: input.CodeChallenge,
	})
	switch {
	case errors.Is(err, store.ErrConflict):
		httpx.WriteError(w, r, http.StatusConflict, "permission_error", "connect_key_unavailable", "应用授权已变化或密钥不可用，请刷新页面后重新核对")
		return
	case errors.Is(err, store.ErrAPIKeyExpired):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "api_key_expired", "原密钥已过期，请重置有效期后确认")
		return
	case err != nil:
		s.storeWriteError(w, r, "confirm app authorization", err)
		return
	}
	if created {
		s.notifyAPIKeyCreated(r, key)
	}
	s.audit(r, userID, sessionFrom(r.Context()).ID, "api_key.app_authorized", true, "api_key", key.ID,
		map[string]any{"app_id": key.AppID, "created": created, "expires_at": apiKeyExpiryJSON(key.ExpiresAt), "allow_account_usage": key.AllowAccountUsage})
	writeJSON(w, http.StatusOK, map[string]any{
		"code": code.Token, "expires_in": int(store.AppCodeTTL.Seconds()),
		"channel_id": key.ChannelID, "channel_name": key.ChannelName, "allow_member_channel": key.AllowMemberChannel,
		"allow_account_usage": key.AllowAccountUsage,
	})
}

var connectVerifier = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)

// Exchange does not need a website session. In the automatic flow the client
// keeps the verifier and only the public S256 challenge goes to the browser.
func (s *Server) connectExchange(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
	}
	if err := decodeJSON(w, r, &input, 4<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	invalid := func() {
		httpx.WriteError(w, r, http.StatusGone, "authentication_error", "connect_code_unavailable", "领取码无效、已使用或已过期，请重新授权")
	}
	raw, err := security.DigestOpaqueToken(security.ConnectToken, input.Code)
	if err != nil {
		invalid()
		return
	}
	hash, err := security.PepperTokenDigest(s.config.TokenPepper, raw)
	if err != nil {
		internalError(s, w, r, "hash app authorization code", err)
		return
	}
	challenge := ""
	if input.CodeVerifier != "" {
		if !connectVerifier.MatchString(input.CodeVerifier) {
			invalid()
			return
		}
		sum := sha256.Sum256([]byte(input.CodeVerifier))
		challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	key, err := s.store.ConsumeAppCode(r.Context(), hash[:], challenge)
	if errors.Is(err, store.ErrNotFound) {
		invalid()
		return
	}
	if err != nil {
		internalError(s, w, r, "consume app authorization code", err)
		return
	}
	secret, err := s.store.GetAPIKeySecret(r.Context(), key.UserID, key.ID)
	if errors.Is(err, store.ErrNotFound) {
		invalid()
		return
	}
	if err != nil {
		internalError(s, w, r, "load authorized API key", err)
		return
	}
	plaintext, err := s.decryptAPIKeySecret(key.UserID, key.ID, secret)
	if err != nil {
		internalError(s, w, r, "validate authorized API key", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"api_key": plaintext, "base_url": strings.TrimRight(s.config.PublicURL.String(), "/") + "/v1",
		"app_id": key.AppID, "app_name": key.Name, "expires_at": apiKeyExpiryJSON(key.ExpiresAt),
	})
}
