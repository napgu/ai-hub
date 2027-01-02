package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/identity"
	"github.com/wsw/codex-gateway/internal/security"
	"github.com/wsw/codex-gateway/internal/store"
)

type finishCeremonyRequest struct {
	FlowID     string          `json:"flow_id"`
	Credential json.RawMessage `json:"credential"`
}

func (s *Server) beginLogin(w http.ResponseWriter, r *http.Request) {
	ceremony, err := s.identity.BeginLogin()
	if err != nil {
		internalError(s, w, r, "begin login", err)
		return
	}
	writeJSON(w, http.StatusOK, ceremony)
}

func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request) {
	var input finishCeremonyRequest
	if err := decodeJSON(w, r, &input, 2<<20); err != nil {
		badJSON(w, r, err)
		return
	}
	result, err := s.identity.FinishLogin(r.Context(), input.FlowID, input.Credential, httpx.ClientIP(r.Context()), r.UserAgent())
	if err != nil {
		s.authenticationFailure(w, r, "login", err)
		return
	}
	if !s.setSessionCookie(w, r, result.SessionToken) {
		return
	}
	s.audit(r, result.User.ID, "", "identity.login", true, "user", result.User.ID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": publicUser(result.User)})
}

func (s *Server) beginRegistration(w http.ResponseWriter, r *http.Request) {
	var input struct {
		InvitationToken string `json:"invitation_token"`
		Username        string `json:"username"`
		DisplayName     string `json:"display_name"`
	}
	if err := decodeJSON(w, r, &input, 64<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	ceremony, err := s.identity.BeginInvitationRegistration(r.Context(), input.InvitationToken, input.Username, input.DisplayName)
	if err != nil {
		s.authenticationFailure(w, r, "registration", err)
		return
	}
	writeJSON(w, http.StatusOK, ceremony)
}

func (s *Server) finishRegistration(w http.ResponseWriter, r *http.Request) {
	var input struct {
		finishCeremonyRequest
		Notice json.RawMessage `json:"notice"`
	}
	if err := decodeJSON(w, r, &input, 2<<20); err != nil {
		badJSON(w, r, err)
		return
	}
	notice := currentRegistrationNotice(input.Notice)
	result, err := s.identity.FinishInvitationRegistration(r.Context(), input.FlowID, input.Credential, httpx.ClientIP(r.Context()), r.UserAgent(), notice)
	if errors.Is(err, identity.ErrRegistrationNoticeRequired) {
		registrationNoticeRequired(w, r)
		return
	}
	if err != nil {
		s.authenticationFailure(w, r, "registration", err)
		return
	}
	s.writeRegistrationResult(w, r, result, "passkey")
}

func (s *Server) beginRecovery(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Code     string `json:"recovery_code"`
	}
	if err := decodeJSON(w, r, &input, 32<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	ceremony, err := s.identity.BeginRecovery(r.Context(), input.Username, input.Code)
	if err != nil {
		s.authenticationFailure(w, r, "recovery", err)
		return
	}
	s.audit(r, "", "", "identity.recovery_started", true, "user", "", nil)
	writeJSON(w, http.StatusOK, ceremony)
}

func (s *Server) finishRecovery(w http.ResponseWriter, r *http.Request) {
	var input finishCeremonyRequest
	if err := decodeJSON(w, r, &input, 2<<20); err != nil {
		badJSON(w, r, err)
		return
	}
	result, err := s.identity.FinishRecovery(r.Context(), input.FlowID, input.Credential, httpx.ClientIP(r.Context()), r.UserAgent())
	if err != nil {
		s.authenticationFailure(w, r, "recovery", err)
		return
	}
	if !s.setSessionCookie(w, r, result.SessionToken) {
		return
	}
	s.audit(r, result.User.ID, "", "identity.account_recovered", true, "user", result.User.ID, nil)
	_, _ = s.store.CreateAlert(r.Context(), store.CreateAlertParams{
		Type: "account_recovery", Severity: "warning", UserID: result.User.ID,
		DedupeKey: "account_recovery:" + result.User.ID, Title: "账号已使用恢复码恢复",
		Details: map[string]any{"request_id": httpx.RequestID(r.Context())},
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "recovery_codes": result.RecoveryCodes,
		"warning": "旧会话和旧恢复码均已失效；新恢复码只显示这一次。",
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	session := sessionFrom(r.Context())
	if err := s.cancelOIDCReauthenticationOnSessionChange(r); err != nil {
		internalError(s, w, r, "cancel OIDC reauthentication on logout", err)
		return
	}
	if err := s.cancelOIDCFlows(r); err != nil {
		internalError(s, w, r, "cancel OIDC login on logout", err)
		return
	}
	if err := s.store.RevokeSession(r.Context(), session.ID, "user_logout", time.Now().UTC()); err != nil && !errors.Is(err, store.ErrNotFound) {
		internalError(s, w, r, "revoke session on logout", err)
		return
	}
	if oidcBrowser(r) != "" {
		s.setOIDCCookie(w, "", -1)
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) beginReauthentication(w http.ResponseWriter, r *http.Request) {
	ceremony, err := s.identity.BeginReauthentication(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		internalError(s, w, r, "begin reauthentication", err)
		return
	}
	writeJSON(w, http.StatusOK, ceremony)
}

func (s *Server) finishReauthentication(w http.ResponseWriter, r *http.Request) {
	var input finishCeremonyRequest
	if err := decodeJSON(w, r, &input, 2<<20); err != nil {
		badJSON(w, r, err)
		return
	}
	session := sessionFrom(r.Context())
	if err := s.identity.FinishReauthentication(r.Context(), input.FlowID, input.Credential, session.ID); err != nil {
		s.authenticationFailure(w, r, "reauthentication", err)
		return
	}
	s.audit(r, session.UserID, session.ID, "identity.reauthenticated", true, "session", session.ID, nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) beginAddPasskey(w http.ResponseWriter, r *http.Request) {
	ceremony, err := s.identity.BeginAddCredential(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		internalError(s, w, r, "begin add Passkey", err)
		return
	}
	writeJSON(w, http.StatusOK, ceremony)
}

func (s *Server) finishAddPasskey(w http.ResponseWriter, r *http.Request) {
	var input struct {
		FlowID     string          `json:"flow_id"`
		Credential json.RawMessage `json:"credential"`
		Nickname   string          `json:"nickname"`
	}
	if err := decodeJSON(w, r, &input, 2<<20); err != nil {
		badJSON(w, r, err)
		return
	}
	credential, err := s.identity.FinishAddCredential(r.Context(), input.FlowID, input.Credential, input.Nickname)
	if err != nil {
		s.authenticationFailure(w, r, "add_passkey", err)
		return
	}
	s.audit(r, userFrom(r.Context()).ID, sessionFrom(r.Context()).ID, "passkey.created", true, "webauthn_credential", credential.ID, nil)
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "credential_id": credential.ID})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	}
	if err := decodeJSON(w, r, &input, 32<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	project, err := s.store.CreateProject(r.Context(), store.CreateProjectParams{
		UserID: userFrom(r.Context()).ID, Slug: input.Slug, Name: input.Name,
	})
	if err != nil {
		s.storeWriteError(w, r, "create project", err)
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

// Only omission enables the default on a new key. Null or conflicting
// duplicates must not accidentally grant access to the account summary.
type newKeyUsageAccess struct{ allow *bool }

func (a *newKeyUsageAccess) UnmarshalJSON(data []byte) error {
	if a.allow != nil || json.Unmarshal(data, &a.allow) != nil || a.allow == nil {
		return errors.New("allow_account_usage must be a single boolean")
	}
	return nil
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name               string            `json:"name"`
		DefaultProjectID   string            `json:"default_project_id"`
		ExpiresDays        int               `json:"expires_days"`
		Models             []string          `json:"models"`
		ModelScope         string            `json:"model_scope"`
		ChannelID          json.RawMessage   `json:"channel_id"`
		AllowMemberChannel json.RawMessage   `json:"allow_member_channel"`
		AllowAccountUsage  newKeyUsageAccess `json:"allow_account_usage"`
	}
	if err := decodeJSON(w, r, &input, 64<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	if strings.TrimSpace(input.Name) == "" {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_api_key_name", "API Key 名称不能为空")
		return
	}
	if !validAPIKeyModelScope(input.ModelScope, input.Models) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_model_allowlist", "限制模式至少选择一个模型，不额外限制模式不能包含模型")
		return
	}
	user := userFrom(r.Context())
	if input.ModelScope == "restricted" {
		allowed, err := s.allowedModelsForAPIKey(r.Context(), store.APIKey{UserID: user.ID})
		if err != nil {
			internalError(s, w, r, "validate API key models", err)
			return
		}
		for _, model := range input.Models {
			if _, ok := allowed[model]; !ok {
				httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_model_allowlist", "模型不在当前可选目录中")
				return
			}
		}
	}
	if input.DefaultProjectID != "" {
		project, err := s.store.GetProject(r.Context(), user.ID, input.DefaultProjectID)
		if err != nil || project.Status != store.StatusActive {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_project", "默认项目无效")
			return
		}
	}
	for _, model := range input.Models {
		if !validModel(model) {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_model_allowlist", "模型白名单包含无效名称")
			return
		}
	}
	if input.ExpiresDays < 0 || input.ExpiresDays > 365 {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_expiry", "有效期必须为 0 到 365 天，0 表示无限期")
		return
	}
	params, token, err := s.newAPIKey(user.ID, input.Name, input.ExpiresDays)
	if err != nil {
		internalError(s, w, r, "prepare API key", err)
		return
	}
	if !s.setNewKeyChannel(w, r, &params, input.ChannelID, input.AllowMemberChannel) {
		return
	}
	params.DefaultProjectID, params.ModelAllowlist = input.DefaultProjectID, input.Models
	params.AllowAccountUsage = input.AllowAccountUsage.allow
	key, err := s.store.CreateAPIKey(r.Context(), params)
	if err != nil {
		s.storeWriteError(w, r, "create API key", err)
		return
	}
	s.notifyAPIKeyCreated(r, key)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": key.ID, "api_key": token, "prefix": params.KeyPrefix,
		"channel_id": key.ChannelID, "channel_name": key.ChannelName, "allow_member_channel": key.AllowMemberChannel,
		"allow_account_usage": key.AllowAccountUsage,
		"expires_at":          apiKeyExpiryJSON(key.ExpiresAt), "warning": "请安全保存 API Key，之后可在控制台再次查看。",
	})
}

func (s *Server) newAPIKey(userID, name string, days int) (store.CreateAPIKeyParams, string, error) {
	generated, err := security.GenerateAPIKey()
	if err != nil {
		return store.CreateAPIKeyParams{}, "", err
	}
	digest, err := security.HashAPIKey(s.config.KeyPepper, generated.Token)
	if err != nil {
		return store.CreateAPIKeyParams{}, "", err
	}
	ciphertext, err := security.EncryptAPIKeySecret(s.config.APIKeyEncryptionKey, userID, generated.PublicID, generated.Token)
	if err != nil {
		return store.CreateAPIKeyParams{}, "", err
	}
	now := time.Now().UTC()
	return store.CreateAPIKeyParams{
		PublicID: generated.PublicID, KeyPrefix: generated.Prefix, KeyHash: digest[:],
		SecretCiphertext: ciphertext, UserID: userID, Name: strings.TrimSpace(name),
		CreatedAt: now, ExpiresAt: apiKeyExpiry(now, days),
	}, generated.Token, nil
}

func (s *Server) notifyAPIKeyCreated(r *http.Request, key store.APIKey) {
	s.audit(r, key.UserID, sessionFrom(r.Context()).ID, "api_key.created", true, "api_key", key.ID, map[string]any{
		"prefix": key.KeyPrefix, "channel_id": key.ChannelID, "allow_member_channel": key.AllowMemberChannel,
		"allow_account_usage": key.AllowAccountUsage,
	})
	_, _ = s.store.CreateAlert(r.Context(), store.CreateAlertParams{
		Type: "api_key_created", Severity: "info", UserID: key.UserID,
		Title: "已创建新的 API Key", Details: map[string]any{"prefix": key.KeyPrefix},
	})
}

func apiKeyExpiry(now time.Time, days int) time.Time {
	if days == 0 {
		return time.Time{}
	}
	return now.Add(time.Duration(days) * 24 * time.Hour)
}

func (s *Server) revealAPIKey(w http.ResponseWriter, r *http.Request) {
	keyID := r.PathValue("id")
	user := userFrom(r.Context())
	secret, err := s.store.GetAPIKeySecret(r.Context(), user.ID, keyID)
	if err != nil {
		s.storeWriteError(w, r, "get API key secret", err)
		return
	}
	if len(secret.SecretCiphertext) == 0 {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "api_key_secret_unavailable", "此 API Key 创建于加密保存功能上线前，无法查看完整值")
		return
	}
	plaintext, err := s.decryptAPIKeySecret(user.ID, keyID, secret)
	if err != nil {
		internalError(s, w, r, "validate API key secret", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"api_key": plaintext})
}

func (s *Server) setAPIKeyStatus(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status string `json:"status"`
	}
	if err := decodeJSON(w, r, &input, 32<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	if input.Status != store.StatusActive && input.Status != store.StatusDisabled {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_api_key_status", "API Key 状态只能为 active 或 disabled")
		return
	}
	user := userFrom(r.Context())
	key, changed, err := s.store.SetAPIKeyStatus(
		r.Context(), user.ID, r.PathValue("id"), input.Status, time.Now().UTC(),
	)
	if errors.Is(err, store.ErrAPIKeyExpired) {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "api_key_expired", "已过期的 API Key 无法重新启用")
		return
	}
	if err != nil {
		s.storeWriteError(w, r, "set API key status", err)
		return
	}
	if changed {
		eventType := "api_key.enabled"
		if input.Status == store.StatusDisabled {
			eventType = "api_key.disabled"
		}
		s.audit(r, user.ID, sessionFrom(r.Context()).ID, eventType, true, "api_key", key.ID, map[string]any{"prefix": key.KeyPrefix})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": key.Status})
}

func (s *Server) setAPIKeyUsageAccess(w http.ResponseWriter, r *http.Request) {
	var allow *bool
	if !decodeAllowedJSONFields(w, r, 4096, map[string]any{"allow_account_usage": &allow}) {
		return
	}
	if allow == nil || !validBillingResourceID(r.PathValue("id")) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_api_key_usage_access", "请提供有效的 API Key ID 和账号用量查询开关")
		return
	}
	actor := s.billingWriteParams(r, "", "修改 API Key 账号用量查询权限")
	if err := s.store.SetAPIKeyUsageAccess(r.Context(), actor, r.PathValue("id"), *allow); err != nil {
		s.storeWriteError(w, r, "update API key usage access", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"allow_account_usage": *allow})
}

func (s *Server) setAPIKeyExpiry(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ExpiresDays int `json:"expires_days"`
	}
	if err := decodeJSON(w, r, &input, 32<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	if input.ExpiresDays < 0 || input.ExpiresDays > 365 {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_expiry", "有效期必须为 0 到 365 天，0 表示无限期")
		return
	}
	user := userFrom(r.Context())
	now := time.Now().UTC()
	expiresAt := apiKeyExpiry(now, input.ExpiresDays)
	key, changed, err := s.store.SetAPIKeyExpiry(r.Context(), user.ID, r.PathValue("id"), expiresAt, now)
	if err != nil {
		s.storeWriteError(w, r, "set API key expiry", err)
		return
	}
	if changed {
		s.audit(r, user.ID, sessionFrom(r.Context()).ID, "api_key.expiry_changed", true, "api_key", key.ID,
			map[string]any{"expires_at": apiKeyExpiryJSON(key.ExpiresAt)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expires_at": apiKeyExpiryJSON(key.ExpiresAt)})
}

func apiKeyExpiryJSON(expiresAt time.Time) *time.Time {
	if expiresAt.IsZero() {
		return nil
	}
	value := expiresAt
	return &value
}

func (s *Server) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	keyID := r.PathValue("id")
	user := userFrom(r.Context())
	history, err := s.store.DeleteAPIKey(r.Context(), user.ID, keyID)
	if err != nil {
		s.storeWriteError(w, r, "delete API key", err)
		return
	}
	s.audit(r, user.ID, sessionFrom(r.Context()).ID, "api_key.deleted", true, "api_key", history.ID, map[string]any{"prefix": history.KeyPrefix})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) createInvitation(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Kind             string         `json:"kind"`
		TargetUsername   optionalString `json:"target_username"`
		TargetUserID     optionalString `json:"target_user_id"`
		ExpiresAt        *time.Time     `json:"expires_at"`
		MaxUses          *int           `json:"max_uses"`
		RequiresApproval bool           `json:"requires_approval"`
		GroupID          string         `json:"group_id"`
	}
	if err := decodeJSON(w, r, &input, 32<<10); err != nil {
		badJSON(w, r, err)
		return
	}
	kind := store.InvitationMember
	targetID := ""
	targetUsername, targetUserID := input.TargetUsername.value, input.TargetUserID.value
	if targetUsername != nil && targetUserID != nil {
		s.invitationError(w, r, "create invitation", store.ErrInvalid)
		return
	}
	if input.Kind == "recovery" {
		kind = store.InvitationRecovery
		var target store.User
		var err error
		switch {
		case targetUserID != nil && validGroupID(*targetUserID):
			target, err = s.store.GetUser(r.Context(), *targetUserID)
		case targetUserID == nil && targetUsername != nil:
			target, err = s.store.GetUserByUsername(r.Context(), *targetUsername)
		default:
			err = store.ErrInvalid
		}
		if err != nil || target.Status != store.StatusActive {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "unknown_recovery_user", "恢复账号不存在")
			return
		}
		targetID = target.ID
	} else if input.Kind == store.InvitationGroup {
		kind = store.InvitationGroup
	} else if input.Kind != "" && input.Kind != "member" {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_invitation_kind", "邀请类型无效")
		return
	}
	maxUses := 1
	if input.MaxUses != nil {
		maxUses = *input.MaxUses
	}
	expiresAt := time.Now().UTC().Add(24 * time.Hour)
	if input.ExpiresAt != nil {
		expiresAt = input.ExpiresAt.UTC()
	}
	if maxUses < 1 || (kind == store.InvitationGroup && !validGroupID(input.GroupID)) ||
		(kind != store.InvitationGroup && input.GroupID != "") ||
		(kind == store.InvitationRecovery && (maxUses != 1 || input.RequiresApproval)) ||
		(kind != store.InvitationRecovery && (targetUsername != nil || targetUserID != nil)) {
		s.invitationError(w, r, "create invitation", store.ErrInvalid)
		return
	}
	generated, err := security.GenerateOpaqueToken(security.InvitationToken)
	if err != nil {
		internalError(s, w, r, "generate invitation", err)
		return
	}
	digest, err := security.PepperTokenDigest(s.config.TokenPepper, generated.Digest)
	if err != nil {
		internalError(s, w, r, "hash invitation", err)
		return
	}
	user := userFrom(r.Context())
	invitation, err := s.store.CreateInvitation(r.Context(), store.CreateInvitationParams{
		Kind: kind, TokenHash: digest[:], InviterID: user.ID, TargetUserID: targetID,
		ExpiresAt: expiresAt, SourceIP: safeIP(r.Context()), MaxUses: maxUses,
		RequiresApproval: input.RequiresApproval, GroupID: input.GroupID,
	})
	if err != nil {
		s.storeWriteError(w, r, "create invitation", err)
		return
	}
	link := invitationLink(s.config.PublicURL.String(), generated.Token, kind)
	s.audit(r, user.ID, sessionFrom(r.Context()).ID, "invitation.created", true, "invitation", invitation.ID, map[string]any{"kind": kind})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": invitation.ID, "link": link, "token": generated.Token, "expires_at": invitation.ExpiresAt,
		"kind": invitation.Kind, "max_uses": invitation.MaxUses, "requires_approval": invitation.RequiresApproval,
		"group_id": invitation.GroupID,
	})
}

func invitationLink(publicURL, token, kind string) string {
	fragment := "#token=" + token
	if kind == store.InvitationRecovery {
		fragment += "&kind=recovery"
	} else if kind == store.InvitationGroup {
		fragment += "&kind=group"
	}
	return strings.TrimRight(publicURL, "/") + "/join" + fragment
}

func (s *Server) adminState(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	projects, err := s.store.ListProjects(r.Context(), user.ID)
	if err != nil {
		internalError(s, w, r, "list projects", err)
		return
	}
	keys, err := s.store.ListAPIKeys(r.Context(), user.ID)
	if err != nil {
		internalError(s, w, r, "list API keys", err)
		return
	}
	credentials, err := s.store.ListWebAuthnCredentials(r.Context(), user.ID)
	if err != nil {
		internalError(s, w, r, "list Passkeys", err)
		return
	}
	methods, err := s.store.LoginMethods(r.Context(), user.ID)
	if err != nil {
		internalError(s, w, r, "get login methods", err)
		return
	}
	session := sessionFrom(r.Context())
	now := time.Now().UTC()
	recent := session.RecentlyVerified(now, s.config.ReauthMaxAge)
	var verificationExpires *time.Time
	if recent {
		value := session.RecentlyVerifiedAt.Add(s.config.ReauthMaxAge)
		verificationExpires = &value
	}
	response := newAdminStateResponse(
		user, projects, keys, credentials, methods, recent, verificationExpires,
	)
	link, err := s.store.GetExternalIdentity(r.Context(), user.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		internalError(s, w, r, "read external identity", err)
		return
	}
	// A broken app list must not block the dashboard used to repair it.
	// Only award the official label after a successful policy read.
	if cfg, err := s.dashboardRuntime(r.Context(), "connect"); err == nil {
		for i := range response.APIKeys {
			key := &response.APIKeys[i]
			_, key.AppOfficial = cfg.ConnectApps[key.AppID]
		}
	}
	response.ExternalIdentity = externalIdentityView(s.config.OIDCEnabled, link)
	response.LoginMethods.OIDC = s.config.OIDCEnabled && link.ID != ""
	response.BrowserClientEnabled = s.config.BrowserClientURL != nil
	response.Marketplace = s.marketplaceState(r.Context())
	response.Promotions = s.promotionsState(r.Context())
	if response.Marketplace.Enabled && user.Role == store.UserRoleOwner && r.URL.Query().Get("scope") != "self" && s.marketPlanStorage() != nil {
		// The review badge is a convenience: a failed count shows none.
		if pending, err := s.marketPlanStorage().PendingSellerPlans(r.Context()); err == nil {
			response.Marketplace.PendingReviews = len(pending)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

type adminStateResponse struct {
	ExternalIdentity            adminExternalIdentity `json:"external_identity"`
	BrowserClientEnabled        bool                  `json:"browser_client_enabled"`
	Marketplace                 adminMarketplaceState `json:"marketplace"`
	Promotions                  adminPromotionsState  `json:"promotions"`
	User                        adminUser             `json:"user"`
	Projects                    []adminProject        `json:"projects"`
	APIKeys                     []adminAPIKey         `json:"api_keys"`
	Passkeys                    []adminPasskey        `json:"passkeys"`
	LoginMethods                store.LoginMethods    `json:"login_methods"`
	RecentlyVerified            bool                  `json:"recently_verified"`
	RecentVerificationExpiresAt *time.Time            `json:"recent_verification_expires_at"`
	// This account requires verification within the last five minutes for sensitive writes.
	RecentVerificationRequired bool `json:"recent_verification_required"`
}

type adminUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

type adminProject struct {
	ID        string    `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type adminAPIKey struct {
	ChannelID            string     `json:"channel_id"`
	ChannelName          string     `json:"channel_name"`
	ChannelRevoked       bool       `json:"channel_revoked,omitempty"`
	AllowMemberChannel   bool       `json:"allow_member_channel"`
	AllowAccountUsage    bool       `json:"allow_account_usage"`
	AppID                string     `json:"app_id,omitempty"`
	AppOfficial          bool       `json:"app_official,omitempty"`
	ID                   string     `json:"id"`
	Name                 string     `json:"name"`
	KeyPrefix            string     `json:"key_prefix"`
	DefaultProjectID     *string    `json:"default_project_id"`
	Status               string     `json:"status"`
	SecretAvailable      bool       `json:"secret_available"`
	ModelAllowlist       []string   `json:"model_allowlist"`
	CreatedAt            time.Time  `json:"created_at"`
	ExpiresAt            *time.Time `json:"expires_at"`
	LastUsedAt           *time.Time `json:"last_used_at"`
	HasSuccessfulRequest bool       `json:"has_successful_request"`
}

type adminPasskey struct {
	ID             string     `json:"id"`
	Nickname       string     `json:"nickname"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at"`
}

func newAdminStateResponse(
	user store.User,
	projects []store.Project,
	keys []store.APIKey,
	credentials []store.WebAuthnCredential,
	methods store.LoginMethods,
	recent bool,
	verificationExpires *time.Time,
) adminStateResponse {
	response := adminStateResponse{
		User: adminUser{
			ID: user.ID, Username: user.Username, DisplayName: user.DisplayName, Role: user.Role,
		},
		Projects: make([]adminProject, 0, len(projects)),
		APIKeys:  make([]adminAPIKey, 0, len(keys)), Passkeys: make([]adminPasskey, 0, len(credentials)),
		LoginMethods:     methods,
		RecentlyVerified: recent, RecentVerificationExpiresAt: verificationExpires,
		RecentVerificationRequired: user.RequiresRecentVerification(),
	}
	for _, value := range projects {
		response.Projects = append(response.Projects, adminProject{
			ID: value.ID, Slug: value.Slug, Name: value.Name,
			Status: value.Status, CreatedAt: value.CreatedAt,
		})
	}
	for _, value := range keys {
		models := append([]string{}, value.ModelAllowlist...)
		response.APIKeys = append(response.APIKeys, adminAPIKey{
			ID: value.ID, Name: value.Name, KeyPrefix: value.KeyPrefix, AppID: value.AppID,
			ChannelID: value.ChannelID, ChannelName: value.ChannelName, ChannelRevoked: revokedKeyChannel(value), AllowMemberChannel: value.AllowMemberChannel,
			AllowAccountUsage: value.AllowAccountUsage,
			DefaultProjectID:  value.DefaultProjectID,
			Status:            value.Status, SecretAvailable: value.SecretAvailable,
			ModelAllowlist: models, CreatedAt: value.CreatedAt,
			ExpiresAt: apiKeyExpiryJSON(value.ExpiresAt), LastUsedAt: value.LastUsedAt,
			HasSuccessfulRequest: value.HasSuccessfulRequest,
		})
	}
	for _, value := range credentials {
		response.Passkeys = append(response.Passkeys, adminPasskey{
			ID: value.ID, Nickname: value.Nickname, BackupEligible: value.BackupEligible,
			BackupState: value.BackupState, CreatedAt: value.CreatedAt, LastUsedAt: value.LastUsedAt,
		})
	}
	return response
}

func (s *Server) alertsJSON(w http.ResponseWriter, r *http.Request) {
	alerts, err := s.store.ListAlerts(r.Context(), r.URL.Query().Get("status"), 200, 0)
	if err != nil {
		internalError(s, w, r, "list alerts", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": alerts})
}

func (s *Server) authenticationFailure(w http.ResponseWriter, r *http.Request, operation string, err error) {
	s.audit(r, "", "", "identity."+operation+"_failed", false, "", "", map[string]any{"reason": "verification_failed"})
	status := http.StatusBadRequest
	code := "webauthn_verification_failed"
	message := "Passkey 验证失败，请重新开始"
	if errors.Is(err, store.ErrInvitationUnavailable) {
		code, message = "invitation_invalid", "邀请已失效、已使用或已撤销"
	} else if errors.Is(err, identity.ErrRecoveryRejected) {
		code, message = "recovery_rejected", "用户名或恢复码无效"
	} else if errors.Is(err, store.ErrConflict) {
		status, code, message = http.StatusConflict, "identity_conflict", "用户名或凭证已存在"
	} else if errors.Is(err, identity.ErrInvalidUsername) || errors.Is(err, identity.ErrInvalidDisplayName) {
		code, message = "invalid_profile", "用户名或显示名称格式无效"
	} else if errors.Is(err, identity.ErrInvalidNickname) {
		code, message = "invalid_passkey_nickname", "Passkey 昵称必须为 1 到 80 个字符"
	}
	httpx.WriteError(w, r, status, "authentication_error", code, message)
}

func (s *Server) storeWriteError(w http.ResponseWriter, r *http.Request, operation string, err error) {
	if errors.Is(err, store.ErrChannelRevoked) {
		writeChannelRevoked(w, r)
		return
	}
	if errors.Is(err, store.ErrInvalidAPIKeyChannel) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_api_key_channel", "所选渠道已失效，请刷新后重新选择。")
		return
	}
	if errors.Is(err, store.ErrConflict) {
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "resource_conflict", "名称或资源已存在")
		return
	}
	if errors.Is(err, store.ErrInvalid) {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_resource", "资源参数无效")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		httpx.WriteError(w, r, http.StatusNotFound, "invalid_request_error", "resource_not_found", "资源不存在")
		return
	}
	internalError(s, w, r, operation, err)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) bool {
	if err := s.cancelOIDCReauthenticationOnSessionChange(r); err != nil {
		internalError(s, w, r, "cancel OIDC reauthentication on local authentication", err)
		return false
	}
	if err := s.cancelOIDCFlows(r); err != nil {
		internalError(s, w, r, "cancel OIDC login on local authentication", err)
		return false
	}
	if oidcBrowser(r) != "" {
		s.setOIDCCookie(w, "", -1)
	}
	s.writeSessionCookie(w, token)
	return true
}

// External login calls this only under its flow lock, after recording the
// session ID for cancellation by a racing local login or logout.
func (s *Server) writeSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: token, Path: "/", MaxAge: int(s.config.SessionMax.Seconds()),
		Secure: !s.config.DevInsecure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", MaxAge: -1,
		Secure: !s.config.DevInsecure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) audit(r *http.Request, userID, sessionID, eventType string, success bool, subjectType, subjectID string, metadata map[string]any) {
	_, _ = s.store.AppendAuditEvent(r.Context(), store.AppendAuditEventParams{
		ActorUserID: userID, ActorSessionID: sessionID, EventType: eventType,
		Severity: "info", Success: success, SourceIP: safeIP(r.Context()),
		SubjectType: subjectType, SubjectID: subjectID, RequestID: httpx.RequestID(r.Context()), Metadata: metadata,
	})
}

func publicUser(user store.User) map[string]any {
	return map[string]any{"id": user.ID, "username": user.Username, "display_name": user.DisplayName, "role": user.Role}
}

func validAPIKeyModelScope(scope string, models []string) bool {
	switch scope {
	case "": // Preserve existing API clients; the dashboard always sends a scope.
	case "unrestricted":
		return len(models) == 0
	case "restricted":
		if len(models) == 0 {
			return false
		}
	default:
		return false
	}
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		if !validModel(model) || seen[model] {
			return false
		}
		seen[model] = true
	}
	return true
}
