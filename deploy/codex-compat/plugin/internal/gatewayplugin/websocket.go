package gatewayplugin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// WebSocketClaim binds a CPA execution to the one pending Gateway admission.
// It cannot open an admission or supply its own token or funding scope.
type WebSocketClaim struct {
	ConnectionID string `json:"connection_id"`
	RequestID    string `json:"request_id"`
	UserID       string `json:"user_id"`
	Affinity     string `json:"affinity"`
	Model        string `json:"model"`
	Generate     bool   `json:"generate"`
}

type webSocketTurn struct {
	claim  WebSocketClaim
	groups string
	picked bool
}

var (
	errWebSocketUnsupported = errors.New("responses_websocket_unsupported")
	errWebSocketProbe       = errors.New("websocket_unavailable")
)

func webSocketUpgrade(headers http.Header) bool {
	value, present, ok := singleHeader(headers, "Upgrade")
	return present && ok && strings.EqualFold(value, "websocket")
}

// ClaimWebSocket requests a per-turn capability through the same authenticated,
// bounded callback client as /attempt. An absent scope must be explicit.
func (c *GatewayClient) ClaimWebSocket(ctx context.Context, claim WebSocketClaim) (token, groups string, err error) {
	status, data, err := c.post(ctx, ProviderCodex, "ws-claim", claim, 2*maxGroupsHeader+1024)
	if err != nil || status != http.StatusOK {
		return "", "", ErrUnavailable
	}
	fields, err := decodeObject(data, "token", "groups")
	if err != nil || json.Unmarshal(fields["token"], &token) != nil || !validRequestToken(token) ||
		string(fields["groups"]) == "null" || json.Unmarshal(fields["groups"], &groups) != nil {
		return "", "", ErrUnavailable
	}
	if groups != "" {
		if _, ok := decodeScope(groups); !ok || strings.ContainsAny(groups, "\r\n") {
			return "", "", ErrUnavailable
		}
	}
	return token, groups, nil
}

func (p *Plugin) claimWebSocket(request pluginapi.RequestInterceptRequest) pluginapi.RequestInterceptResponse {
	deny := pluginapi.RequestInterceptResponse{Terminate: true, StatusCode: http.StatusServiceUnavailable}
	trusted, ok := ParseTrusted(request.Headers, false)
	generate, explicit := request.Metadata[metadataGenerate].(bool)
	if p.unavailable != nil || !ok || trusted.WSConnection == "" || !webSocketUpgrade(request.Headers) ||
		!request.Stream || request.SourceFormat != "openai-response" || !explicit ||
		!validUUID(request.RequestID) || request.Model == "" || strings.TrimSpace(request.Model) != request.Model {
		return deny
	}
	claim := WebSocketClaim{
		ConnectionID: trusted.WSConnection, RequestID: request.RequestID, UserID: trusted.UserID,
		Affinity: trusted.Affinity, Model: request.Model, Generate: generate,
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.CallbackTimeout)
	defer cancel()
	token, groups, err := p.alloc.ClaimWebSocket(ctx, claim)
	if err != nil || !p.requests.beginWebSocket(token, webSocketTurn{claim: claim, groups: groups}) {
		return deny
	}
	headers := http.Header{}
	headers.Set(HeaderRequest, token)
	if groups != "" {
		headers.Set(HeaderGroups, groups)
	}
	return pluginapi.RequestInterceptResponse{Headers: headers}
}

// CPA may answer generate:false locally before scheduling if even one
// credential for the model lacks native WebSockets. Check the entire visible
// Codex pool conservatively at upgrade, each turn's frontend auth and, with
// an auth ID, once the scheduler holds the selected account's slot.
func (p *Plugin) checkWebSocket(authID string, candidates []pluginapi.SchedulerAuthCandidate) error {
	// Fail closed without waiting for a loopback credential patch. The
	// scheduler and that patch can both need the host's auth manager.
	if !p.wsCredentialMu.TryRLock() {
		return errWebSocketProbe
	}
	defer p.wsCredentialMu.RUnlock()
	entries, err := p.host.AuthList()
	if err != nil {
		return errWebSocketProbe
	}
	found, supported := false, true
	for _, entry := range entries {
		if !strings.EqualFold(entry.Provider, ProviderCodex) || entry.Disabled {
			continue
		}
		if entry.ID == "" || entry.AuthIndex == "" || entry.Source != "file" || entry.RuntimeOnly ||
			entry.AccountType != "oauth" || entry.BaseURL != "" {
			return ErrUnavailable
		}
		supported = supported && entry.Websockets
		if authID == "" || authID == entry.ID {
			found = true
		}
	}
	if !found {
		return ErrUnavailable
	}
	// CPA executes the candidate snapshot, which can predate a live change.
	for _, candidate := range candidates {
		supported = supported && candidate.Attributes["websockets"] == "true"
	}
	if !supported {
		return errWebSocketUnsupported
	}
	return nil
}

// Validate the route and claim before distinguishing a missing transport
// capability from any other allocation failure.
func (p *Plugin) authorizeWebSocketPick(request pluginapi.SchedulerPickRequest, trusted Trusted) bool {
	headers := http.Header(request.Options.Headers)
	metadata := request.Options.Metadata
	generate, explicit := metadata[metadataGenerate].(bool)
	if trusted.WSConnection == "" || !webSocketUpgrade(headers) || !request.Stream ||
		!explicit || metadataString(metadata, metadataSelectionID) == "" || len(request.Candidates) == 0 {
		return false
	}
	for _, candidate := range request.Candidates {
		attrs := candidate.Attributes
		if candidate.Provider != ProviderCodex || attrs["auth_kind"] != "oauth" ||
			attrs["websockets"] != "" && attrs["websockets"] != "true" && attrs["websockets"] != "false" ||
			attrs["base_url"] != "" || attrs["http_to_websockets"] != "" && attrs["http_to_websockets"] != "false" {
			return false
		}
	}
	claim := WebSocketClaim{
		ConnectionID: trusted.WSConnection, RequestID: metadataString(metadata, "request_id"), UserID: trusted.UserID,
		Affinity: trusted.Affinity, Model: request.Model, Generate: generate,
	}
	return p.requests.authorizePick(trusted.Token, &webSocketTurn{claim: claim, groups: headers.Get(HeaderGroups)})
}

// Only CPA's authenticated management API writes credential fields. A native
// WebSocket opt-in must never change how ordinary HTTP requests are executed.
func (p *Plugin) setWebSocket(query url.Values, body []byte) []byte {
	if len(body) > maxStatusRequestBytes {
		return managementError(http.StatusBadRequest, "invalid_request")
	}
	fields, err := decodeObject(body, "enabled")
	value := string(fields["enabled"])
	if err != nil || value != "true" && value != "false" {
		return managementError(http.StatusBadRequest, "invalid_request")
	}
	p.credentialMu.Lock()
	defer p.credentialMu.Unlock()
	account, code, status := p.credentialAccount(ProviderCodex, query)
	if code != "" {
		return managementError(status, code)
	}
	if account.AccountType != "oauth" || account.BaseURL != "" {
		return managementError(http.StatusConflict, "unsupported_credential")
	}
	p.wsCredentialMu.Lock()
	defer p.wsCredentialMu.Unlock()
	for _, row := range p.concurrency.Snapshot([]string{account.ID}) {
		if row.ID == account.ID && row.ActiveRequests > 0 {
			return managementError(http.StatusConflict, "upstream_account_draining")
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"name": account.AuthID, "websockets": value == "true", "http_to_websockets": false,
	})
	ctx, cancel := context.WithTimeout(context.Background(), credentialCallTimeout)
	defer cancel()
	status, data, err := p.cpaManagement(ctx, http.MethodPatch, managementBase+"/auth-files/fields", nil, payload)
	var result struct {
		Status string `json:"status"`
	}
	if err != nil || status != http.StatusOK || json.Unmarshal(data, &result) != nil || result.Status != "ok" {
		return managementError(http.StatusBadGateway, "credential_update_failed")
	}
	return managementJSON(http.StatusOK, map[string]string{"status": "ok"})
}
