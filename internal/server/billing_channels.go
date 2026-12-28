package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/wsw/codex-gateway/internal/billing"
	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/httpx"
	"github.com/wsw/codex-gateway/internal/store"
)

type billingChannelRepository interface {
	ListBillingChannels(context.Context) ([]store.BillingChannel, error)
	PlanScopeCandidates(context.Context, string) ([]store.PlanProviderScopeAccount, error)
	BillingChannelModels(context.Context) ([]string, error)
	SetModelChannels(context.Context, store.ModelChannelWriteParams) error
	CreateBillingChannel(context.Context, store.BillingChannelWriteParams) (store.BillingChannel, error)
	UpdateBillingChannel(context.Context, store.BillingChannelWriteParams) (store.BillingChannel, error)
	DeleteBillingChannel(context.Context, store.DeleteBillingChannelParams) error
}

func (s *Server) billingChannelStorage() billingChannelRepository {
	if s.billingChannelRepo != nil {
		return s.billingChannelRepo
	}
	return s.store
}

func (s *Server) billingChannelRoutes() {
	s.mux.Handle("GET /admin/api-keys/channels", s.requireSession(http.HandlerFunc(s.apiKeyChannels)))
	s.mux.Handle("PUT /admin/api-keys/{id}/channel", s.browserOrigin(s.requireRecentVerification(http.HandlerFunc(s.setAPIKeyChannel))))
	s.mux.Handle("PUT /admin/billing/channels/models", s.browserOrigin(s.requireRecentVerification(s.ownerOnly(http.HandlerFunc(s.setModelChannels)))))
	s.mux.Handle("GET /admin/billing/channels", s.requireSession(s.ownerOnly(http.HandlerFunc(s.billingChannels))))
	s.mux.Handle("POST /admin/billing/channels", s.browserOrigin(s.requireRecentVerification(s.ownerOnly(http.HandlerFunc(s.writeBillingChannel)))))
	s.mux.Handle("PUT /admin/billing/channels/{channel_id}", s.browserOrigin(s.requireRecentVerification(s.ownerOnly(http.HandlerFunc(s.writeBillingChannel)))))
	s.mux.Handle("DELETE /admin/billing/channels/{channel_id}", s.browserOrigin(s.requireRecentVerification(s.ownerOnly(http.HandlerFunc(s.deleteBillingChannel)))))
}

func (s *Server) billingChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.billingChannelStorage().ListBillingChannels(r.Context())
	if err != nil {
		s.billingChannelError(w, r, "list billing channels", err)
		return
	}
	if channels == nil {
		channels = []store.BillingChannel{}
	}
	accounts, err := s.billingChannelStorage().PlanScopeCandidates(r.Context(), "")
	if err != nil {
		s.billingChannelError(w, r, "list channel providers", err)
		return
	}
	models, err := s.billingChannelStorage().BillingChannelModels(r.Context())
	if err != nil {
		s.billingChannelError(w, r, "list channel models", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels, "accounts": accounts, "models": models})
}

func decodeBillingChannelFamilies(raw json.RawMessage) (map[string]store.BillingChannelFamily, error) {
	modelFamilies := config.ModelFamilies()
	familyBodies := make(map[string]*json.RawMessage, len(modelFamilies))
	fields := make(map[string]any, len(modelFamilies))
	for _, family := range modelFamilies {
		body := new(json.RawMessage)
		familyBodies[family.ID] = body
		fields[family.ID] = body
	}
	if err := decodeExactJSONObject(json.NewDecoder(bytes.NewReader(raw)), fields); err != nil {
		return nil, err
	}
	families := make(map[string]store.BillingChannelFamily, len(modelFamilies))
	for _, family := range modelFamilies {
		var enabled *bool
		var multiplier string
		err := decodeExactJSONObject(json.NewDecoder(bytes.NewReader(*familyBodies[family.ID])),
			map[string]any{"enabled": &enabled, "multiplier": &multiplier})
		if err != nil || enabled == nil {
			return nil, store.ErrInvalid
		}
		value, err := billing.ParseMultiplier(multiplier)
		if err != nil {
			return nil, store.ErrInvalid
		}
		families[family.ID] = store.BillingChannelFamily{Enabled: *enabled, Multiplier: value}
	}
	return families, nil
}

func (s *Server) writeBillingChannel(w http.ResponseWriter, r *http.Request) {
	var rawFamilies json.RawMessage
	var name, operationID string
	var revision int64
	var mode string
	var accountIDs, modelIDs []string
	var isDefault bool
	fields := map[string]any{"name": &name, "families": &rawFamilies, "operation_id": &operationID,
		"is_default": &isDefault, "provider_mode": &mode, "account_ids": &accountIDs, "model_ids": &modelIDs}
	updating := r.Method == http.MethodPut
	channelID := r.PathValue("channel_id")
	if updating {
		fields["revision"] = &revision
	}
	if !strictJSONRequest(r) {
		s.billingChannelError(w, r, "decode billing channel", store.ErrInvalid)
		return
	}
	if !decodeAllowedJSONFields(w, r, 256<<10, fields) {
		return
	}
	if !validBillingResourceID(operationID) || strings.TrimSpace(name) == "" ||
		updating && (!validBillingResourceID(channelID) || revision < 1) {
		s.billingChannelError(w, r, "decode billing channel", store.ErrInvalid)
		return
	}
	families, err := decodeBillingChannelFamilies(rawFamilies)
	if err != nil {
		s.billingChannelError(w, r, "decode billing channel", store.ErrInvalid)
		return
	}
	params := store.BillingChannelWriteParams{
		BillingWriteParams: s.billingWriteParams(r, operationID, "渠道配置变更"), ChannelID: channelID,
		Name: name, Families: families, Revision: revision, IsDefault: isDefault, ProviderMode: mode, AccountIDs: accountIDs, ModelIDs: modelIDs,
	}
	var channel store.BillingChannel
	if updating {
		channel, err = s.billingChannelStorage().UpdateBillingChannel(r.Context(), params)
	} else {
		channel, err = s.billingChannelStorage().CreateBillingChannel(r.Context(), params)
	}
	if err != nil {
		s.billingChannelError(w, r, "save billing channel", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": channel})
}

func (s *Server) deleteBillingChannel(w http.ResponseWriter, r *http.Request) {
	channelID := r.PathValue("channel_id")
	var operationID string
	var revision int64
	if !strictJSONRequest(r) || !validBillingResourceID(channelID) {
		s.billingChannelError(w, r, "decode billing channel deletion", store.ErrInvalid)
		return
	}
	fields := map[string]any{"operation_id": &operationID, "revision": &revision}
	if err := decodeExactJSONFields(r, 32<<10, fields); err != nil {
		badJSON(w, r, err)
		return
	}
	if revision < 1 || !validBillingResourceID(operationID) {
		s.billingChannelError(w, r, "decode billing channel deletion", store.ErrInvalid)
		return
	}
	if err := s.billingChannelStorage().DeleteBillingChannel(r.Context(), store.DeleteBillingChannelParams{
		BillingWriteParams: s.billingWriteParams(r, operationID, "删除渠道"), ChannelID: channelID, Revision: revision,
	}); err != nil {
		s.billingChannelError(w, r, "delete billing channel", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) billingChannelError(w http.ResponseWriter, r *http.Request, operation string, err error) {
	switch {
	case errors.Is(err, store.ErrDefaultBillingChannel):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "default_billing_channel", "请先将其他渠道设为默认，再删除此渠道")
	case errors.Is(err, store.ErrBillingChannelInUse):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "billing_channel_in_use", "仍有 API Key 或模型使用此渠道，无法删除")
	case errors.Is(err, store.ErrConflict):
		httpx.WriteError(w, r, http.StatusConflict, "invalid_request_error", "billing_channel_conflict", "渠道已变更或名称已存在，请刷新后重试")
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteError(w, r, http.StatusNotFound, "invalid_request_error", "billing_channel_not_found", "渠道不存在")
	case errors.Is(err, store.ErrInvalid):
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_billing_channel", "渠道参数无效")
	default:
		internalError(s, w, r, operation, err)
	}
}

// A member can see rates and model coverage, but never the underlying
// upstream account grants, internal labels or ownership details.
func (s *Server) apiKeyChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.billingChannelStorage().ListBillingChannels(r.Context())
	if err != nil {
		s.billingChannelError(w, r, "list API key channels", err)
		return
	}
	options := make([]map[string]any, 0, len(channels))
	for _, c := range channels {
		options = append(options, map[string]any{"id": c.ID, "name": c.Name, "is_default": c.IsDefault, "families": c.Families, "model_ids": c.ModelIDs})
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": options})
}

// Only omission selects the current default. Explicit null, empty, or
// malformed identifiers must never silently switch the key's channel.
func (s *Server) setNewKeyChannel(w http.ResponseWriter, r *http.Request, p *store.CreateAPIKeyParams, raw, allow json.RawMessage) bool {
	if raw != nil && (json.Unmarshal(raw, &p.ChannelID) != nil || !validBillingResourceID(p.ChannelID)) {
		s.storeWriteError(w, r, "invalid API key channel", store.ErrInvalidAPIKeyChannel)
		return false
	}
	if allow != nil && (json.Unmarshal(allow, &p.AllowMemberChannel) != nil || p.AllowMemberChannel == nil) {
		s.billingChannelError(w, r, "invalid member channel setting", store.ErrInvalid)
		return false
	}
	return true
}

func (s *Server) setAPIKeyChannel(w http.ResponseWriter, r *http.Request) {
	var channelID string
	var allow *bool
	if !decodeAllowedJSONFields(w, r, 4096, map[string]any{"channel_id": &channelID, "allow_member_channel": &allow}) {
		return
	}
	if !validBillingResourceID(channelID) || allow == nil || !validBillingResourceID(r.PathValue("id")) {
		s.billingChannelError(w, r, "invalid API key channel", store.ErrInvalid)
		return
	}
	key, err := s.store.SetAPIKeyChannel(r.Context(), s.billingWriteParams(r, "", "修改 API Key 渠道"), r.PathValue("id"), channelID, *allow)
	if err != nil {
		s.storeWriteError(w, r, "update API key channel", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel_id": key.ChannelID, "channel_name": key.ChannelName, "allow_member_channel": key.AllowMemberChannel})
}

func (s *Server) setModelChannels(w http.ResponseWriter, r *http.Request) {
	var p store.ModelChannelWriteParams
	reason := "模型渠道配置变更"
	var operationID string
	if !strictJSONRequest(r) {
		s.billingChannelError(w, r, "decode model channels", store.ErrInvalid)
		return
	}
	if !decodeAllowedJSONFields(w, r, 256<<10, map[string]any{"model": &p.Model, "channel_ids": &p.ChannelIDs, "revisions": &p.Revisions, "operation_id": &operationID, "reason": &reason}) {
		return
	}
	if !validBillingResourceID(operationID) || len(p.Revisions) == 0 || p.ChannelIDs == nil || p.Model == "" {
		s.billingChannelError(w, r, "invalid model channels", store.ErrInvalid)
		return
	}
	p.BillingWriteParams = s.billingWriteParams(r, operationID, reason)
	if err := s.billingChannelStorage().SetModelChannels(r.Context(), p); err != nil {
		s.billingChannelError(w, r, "set model channels", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
