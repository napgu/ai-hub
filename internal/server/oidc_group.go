package server

import (
	"net/http"
	"time"

	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/identity"
	"github.com/wsw/codex-gateway/internal/store"
)

// The provider only receives the ordinary OIDC state. The group invitation is
// bound to that browser transaction by its peppered digest, never by a URL.
func (s *Server) beginOIDCGroupLogin(w http.ResponseWriter, r *http.Request) {
	if !s.oidcAvailable(w, r) || !s.oidcRequireLoggedOut(w, r) {
		return
	}
	digest, ok := s.invitationDigest(w, r)
	if !ok {
		return
	}
	invitation, err := s.store.InspectInvitation(r.Context(), digest, time.Now().UTC())
	if err != nil {
		s.invitationError(w, r, "inspect group invitation before login", err)
		return
	}
	if invitation.Kind != store.InvitationGroup || invitation.GroupID == nil {
		s.invitationError(w, r, "check group invitation", store.ErrInvitationUnavailable)
		return
	}
	s.beginOIDC(w, r, oidcFlow{Kind: "login", groupInvitationDigest: digest})
}

// Caller holds the original lifecycle lock. Rotate in place, retaining the
// original deadline and late cancellation but no provider exchange secrets.
func (s *Server) oidcGroupPreview(r *http.Request, flow oidcFlow, user store.User) map[string]any {
	invitation, err := s.store.InspectInvitation(r.Context(), flow.groupInvitationDigest, time.Now().UTC())
	if err != nil || invitation.Kind != store.InvitationGroup || invitation.GroupID == nil || invitation.GroupName == "" {
		return nil
	}
	flow.Kind = "group"
	flow.Nonce, flow.Verifier, flow.Identity = "", "", identity.OIDCIdentity{}
	now := time.Now().UTC()
	key, ok := s.oidcFlows.confirmation(flow, now)
	if !ok {
		return nil
	}
	return map[string]any{
		"flow_id": key, "expires_at": flow.Expires, "user": publicUser(user),
		"group_name": invitation.GroupName, "requires_approval": invitation.RequiresApproval,
		"status": publicInvitation(invitation, now).Status,
	}
}

func (f *oidcFlowStore) takeGroup(key string, session store.Session, now time.Time) (oidcFlow, bool) {
	return f.takeBound(key, now, func(flow oidcFlow) bool {
		return flow.Kind == "group" && len(flow.groupInvitationDigest) != 0 &&
			session.ID != "" && session.UserID != "" && flow.SessionID == session.ID && flow.UserID == session.UserID
	})
}

func (s *Server) finishOIDCGroup(confirm bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.oidcAvailable(w, r) {
			return
		}
		var input struct {
			FlowID string `json:"flow_id"`
		}
		if err := decodeJSON(w, r, &input, 1024); err != nil {
			badJSON(w, r, err)
			return
		}
		flow, ok := s.oidcFlows.takeGroup(input.FlowID, sessionFrom(r.Context()), time.Now())
		if ok {
			flow.lifecycle.mu.Lock()
			defer flow.lifecycle.mu.Unlock()
		}
		if !ok || !flow.active(time.Now()) || flow.lifecycle.issuedSessionID != flow.SessionID || r.Context().Err() != nil {
			httpx.WriteError(w, r, http.StatusBadRequest, "authentication_error", "group_confirmation_invalid",
				"入群确认已失效或登录账号已变化，请重新打开原群组邀请链接。")
			return
		}
		if !confirm {
			// The login succeeded. Cancel only the single-use group confirmation.
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		// JoinInvitation rechecks status, capacity and existing applications
		// transactionally, just like the password and Passkey paths.
		application, err := s.store.JoinInvitation(r.Context(), flow.groupInvitationDigest, flow.UserID)
		if err != nil {
			s.invitationError(w, r, "join group after login", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": application.Status})
	}
}
