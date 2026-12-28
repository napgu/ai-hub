package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/cpaprotocol"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
)

// The previous ID belongs to one authenticated socket. Never retain the prompt,
// tool results or output in history, and never resolve IDs across connections.
type wsHistory struct {
	model, tier, responseID string
}

type wsTurn struct {
	body                                []byte
	model, tier, previousID, responseID string
	generate, supplier                  bool
	lastID                              string
	created, finished, completed        bool
	producedOutput                      bool
}

// Only gateway-controlled messages belong here. Upstream errors and transport
// failures can include private headers, provider credentials or request text.
type wsEventError struct {
	status        int
	code, message string
}

func (e *wsEventError) Error() string { return e.code }

var (
	wsUnsupported     = &wsEventError{http.StatusUpgradeRequired, "responses_websocket_unsupported", "当前连接不支持原生 Responses WebSocket，请改用 HTTPS/SSE"}
	wsInvalidRequest  = &wsEventError{400, "invalid_request", "无效的 Responses WebSocket 请求"}
	wsMissingPrevious = &wsEventError{400, "previous_response_not_found", "当前连接没有可续接的响应，请重新发送完整上下文"}
	wsInvalidResponse = &wsEventError{502, "invalid_upstream_response", "上游 WebSocket 响应无效"}
	wsInvalidUsage    = &wsEventError{502, "upstream_usage_missing", "上游未返回有效用量"}
)

func wsErrorEvent(err error) []byte {
	var e *wsEventError
	if !errors.As(err, &e) || e == nil {
		e = &wsEventError{502, "upstream_error", "WebSocket 请求失败"}
	}
	kind := "invalid_request_error"
	switch {
	case e.status >= 500:
		kind = "server_error"
	case e.status == http.StatusTooManyRequests:
		kind = "rate_limit_error"
	case e.status == http.StatusUnauthorized:
		kind = "authentication_error"
	case e.status == http.StatusForbidden:
		kind = "permission_error"
	}
	data, _ := json.Marshal(map[string]any{
		"type": "error", "status": e.status,
		"error": map[string]string{"type": kind, "code": e.code, "message": e.message},
	})
	return data
}

func wsString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func wsValidID(s string) bool {
	return s != "" && len(s) <= 512 && strings.IndexFunc(s, unicode.IsSpace) < 0 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func wsValidInput(input json.RawMessage) bool {
	if len(input) == 0 || input[0] != '[' && input[0] != '"' {
		return false
	}
	if input[0] == '"' {
		return true
	}
	// CPA can turn a compaction trigger into a separate non-WS request.
	// Check the exact discriminator, even if the item also has a "Type" key.
	d := json.NewDecoder(bytes.NewReader(input))
	_, _ = d.Token() // the enclosing request has already been validated
	for d.More() {
		var item wsFields
		if d.Decode(&item) != nil || item == nil || wsString(item["type"]) == "compaction_trigger" {
			return false
		}
	}
	return true
}

func wsValidClientMetadata(raw json.RawMessage) bool {
	fields := wsObject(raw)
	if fields == nil {
		return false
	}
	for k, v := range fields {
		// Some Codex client metadata keys act as per-message request headers.
		name := strings.ReplaceAll(strings.ToLower(k), "-", "_")
		switch name {
		case "ws_request_header_traceparent", "ws_request_header_tracestate", "ws_request_header_x_openai_internal_codex_responses_lite":
		default:
			if strings.HasPrefix(name, "ws_request_header_") || strings.HasPrefix(name, "x_codex_gateway_") || name == "authorization" || name == "cookie" {
				return false
			}
		}
		if v[0] != '"' || strings.ContainsAny(k, "\r\n\x00") || strings.ContainsAny(wsString(v), "\r\n\x00") {
			return false
		}
	}
	return true
}

func (h *wsHistory) prepare(raw []byte) (wsTurn, error) {
	o, err := cpaprotocol.Object(raw)
	if err != nil {
		return wsTurn{}, wsInvalidRequest
	}
	// Exact names also rule out case aliases and alternate routing / header
	// fields. Tool schemas, arguments and prompt text remain opaque.
	for k, value := range o {
		switch k {
		case "type", "event_id", "model", "service_tier", "previous_response_id", "input",
			"generate", "instructions", "tools", "tool_choice", "parallel_tool_calls", "reasoning",
			"stream_options", "include", "prompt_cache_key", "prompt_cache_retention", "prompt_cache_options",
			"text", "request_country", "access_programs", "context_management", "metadata", "user",
			"max_output_tokens", "max_tool_calls", "temperature", "top_p", "top_logprobs", "truncation", "safety_identifier":
		case "stream":
			if string(value) != "true" {
				return wsTurn{}, wsInvalidRequest
			}
		case "background", "store":
			if string(value) != "false" {
				return wsTurn{}, wsInvalidRequest
			}
		case "client_metadata":
			if !wsValidClientMetadata(value) {
				return wsTurn{}, wsInvalidRequest
			}
		default:
			return wsTurn{}, wsInvalidRequest
		}
	}

	kind := wsString(o["type"])
	if kind != "response.create" && kind != "response.append" {
		return wsTurn{}, wsInvalidRequest
	}
	t := wsTurn{model: h.model, tier: h.tier, lastID: h.responseID, generate: true}
	if v, ok := o["generate"]; ok {
		if string(v) != "true" && string(v) != "false" {
			return wsTurn{}, wsInvalidRequest
		}
		t.generate = string(v) == "true"
	}
	if v, ok := o["previous_response_id"]; ok {
		t.previousID = wsString(v)
		if !wsValidID(t.previousID) || t.previousID != h.responseID {
			return wsTurn{}, wsMissingPrevious
		}
	} else if kind == "response.append" {
		if h.responseID == "" {
			return wsTurn{}, wsMissingPrevious
		}
		t.previousID = h.responseID
		o["previous_response_id"], _ = json.Marshal(h.responseID)
	}
	if v, ok := o["model"]; ok {
		t.model = wsString(v)
	}
	if !validModel(t.model) {
		return wsTurn{}, wsInvalidRequest
	}
	if config.ModelFamilyOf(t.model) != config.ModelFamilyGPT || config.IsImageModel(t.model) {
		return wsTurn{}, &wsEventError{400, "model_provider_mismatch", "WebSocket 仅支持 Codex 文本模型"}
	}
	if h.model != "" && t.model != h.model {
		return wsTurn{}, &wsEventError{400, "websocket_model_changed", "切换模型需要新建连接"}
	}
	if v, ok := o["service_tier"]; ok {
		t.tier = wsString(v)
		if !validServiceTier(t.tier) {
			return wsTurn{}, wsInvalidRequest
		}
	}
	if t.tier != "" {
		o["service_tier"], _ = json.Marshal(t.tier)
	}
	if o["input"] == nil && !t.generate {
		o["input"] = json.RawMessage("[]")
	}
	if !wsValidInput(o["input"]) {
		return wsTurn{}, wsInvalidRequest
	}
	o["model"], _ = json.Marshal(t.model)
	o["stream"] = json.RawMessage("true")
	t.body, err = json.Marshal(o)
	if err != nil {
		return wsTurn{}, wsInvalidRequest
	}
	return t, nil
}

func (h *wsHistory) commit(t wsTurn) {
	if t.completed && t.lastID == h.responseID {
		*h = wsHistory{model: t.model, tier: t.tier, responseID: t.responseID}
	}
}

type wsFields = map[string]json.RawMessage

// Nested objects have already passed cpaprotocol.Object's recursive uniqueness
// check. Use exact keys for accounting rather than Go's case-insensitive tags.
func wsObject(raw json.RawMessage) wsFields {
	var fields wsFields
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return fields
}

func wsUsage(raw json.RawMessage) (gatewayproxy.Usage, error) {
	fields := wsObject(raw)
	var u gatewayproxy.Usage
	read := func(o wsFields, name string, dst *int64) bool {
		v := o[name]
		return len(v) > 0 && !bytes.Equal(v, []byte("null")) && json.Unmarshal(v, dst) == nil && *dst >= 0
	}
	if !read(fields, "input_tokens", &u.InputTokens) || !read(fields, "output_tokens", &u.OutputTokens) || u.InputTokens > math.MaxInt64-u.OutputTokens {
		return gatewayproxy.Usage{}, wsInvalidUsage
	}
	var total int64
	if fields["total_tokens"] != nil && (!read(fields, "total_tokens", &total) || total != u.Total()) {
		return gatewayproxy.Usage{}, wsInvalidUsage
	}
	for _, k := range []string{"input_tokens_details", "output_tokens_details"} {
		if fields[k] == nil || bytes.Equal(fields[k], []byte("null")) {
			continue
		}
		d := wsObject(fields[k])
		if d == nil {
			return gatewayproxy.Usage{}, wsInvalidUsage
		}
		if k == "input_tokens_details" {
			u.CacheWriteTokensPresent = d["cache_write_tokens"] != nil
			if d["cached_tokens"] != nil && !read(d, "cached_tokens", &u.CachedTokens) ||
				u.CacheWriteTokensPresent && !read(d, "cache_write_tokens", &u.CacheWriteTokens) ||
				u.CachedTokens > u.InputTokens || u.CacheWriteTokens > u.InputTokens-u.CachedTokens {
				return gatewayproxy.Usage{}, wsInvalidUsage
			}
		} else if d["reasoning_tokens"] != nil && (!read(d, "reasoning_tokens", &u.ReasoningTokens) || u.ReasoningTokens > u.OutputTokens) {
			return gatewayproxy.Usage{}, wsInvalidUsage
		}
	}
	return u, nil
}

func wsTransportRefused(o wsFields) bool {
	if wsString(o["type"]) != "error" {
		return false
	}
	// CPA can also represent a replay request as a structured error.
	// Never infer a transport change from a message or success metadata.
	return string(o["status"]) == "426" || wsString(wsObject(o["error"])["code"]) == "upstream_http_replay_required"
}

func (t *wsTurn) upstreamError(o, response wsFields) error {
	if !t.supplier && wsTransportRefused(o) {
		return wsUnsupported
	}
	failure := wsObject(o["error"])
	if failure == nil {
		failure = wsObject(response["error"])
	}
	// The client recognizes these codes and can reconnect with full history.
	switch wsString(failure["code"]) {
	case "rate_limit_exceeded":
		if t.supplier {
			return &wsEventError{429, "upstream_rate_limited", "上游请求受限，请稍后重试"}
		}
	case "previous_response_not_found":
		return wsMissingPrevious
	case "websocket_connection_limit_reached":
		return &wsEventError{503, "websocket_connection_limit_reached", "上游连接已过期，请重新连接"}
	case "context_length_exceeded":
		return &wsEventError{400, "context_length_exceeded", "请求超过模型上下文限制"}
	}
	switch wsString(o["type"]) {
	case "response.incomplete":
		return &wsEventError{400, "response_incomplete", "上游响应未完成"}
	case "response.cancelled", "response.canceled":
		return &wsEventError{400, "response_cancelled", "上游响应已取消"}
	}
	switch string(o["status"]) {
	case "400", "422":
		return &wsEventError{400, "invalid_request", "上游拒绝了请求参数"}
	case "429":
		return &wsEventError{429, "upstream_rate_limited", "上游请求受限，请稍后重试"}
	}
	return &wsEventError{502, "upstream_error", "上游 WebSocket 请求失败"}
}

func wsSelect(o wsFields, keys ...string) wsFields {
	out := make(wsFields)
	for _, k := range keys {
		if v, ok := o[k]; ok {
			out[k] = v
		}
	}
	return out
}

// Only response data events can carry generated content. The sidecar also
// sends account-scoped metadata, rate limits and other private extensions.
func wsOutputEvent(kind string) bool {
	switch kind {
	case "response.output_item.added", "response.output_item.done",
		"response.content_part.added", "response.content_part.done",
		"response.output_text.delta", "response.output_text.done", "response.output_text.annotation.added",
		"response.refusal.delta", "response.refusal.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done",
		"response.reasoning_text.delta", "response.reasoning_text.done",
		"response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		return true
	}
	return false
}

func wsPublicUsage(raw json.RawMessage) json.RawMessage {
	fields := wsObject(raw)
	safe := wsSelect(fields, "input_tokens", "output_tokens", "total_tokens")
	if d := wsObject(fields["input_tokens_details"]); d != nil {
		safe["input_tokens_details"], _ = json.Marshal(wsSelect(d, "cached_tokens", "cache_write_tokens"))
	}
	if d := wsObject(fields["output_tokens_details"]); d != nil {
		safe["output_tokens_details"], _ = json.Marshal(wsSelect(d, "reasoning_tokens"))
	}
	out, _ := json.Marshal(safe)
	return out
}

// observe handles exactly one JSON text message. The caller owns writes and
// byte counters. Errors never return an upstream payload to forward.
func (t *wsTurn) observe(raw []byte, result *gatewayproxy.Result) (send []byte, done bool, err error) {
	if t.finished {
		return nil, true, wsInvalidResponse
	}
	defer func() { t.finished = done || err != nil }()
	o, err := cpaprotocol.Object(raw)
	kind := wsString(o["type"])
	if err != nil || kind == "" {
		return nil, true, wsInvalidResponse
	}
	var terminal, failed bool
	switch kind {
	case "response.completed", "response.done":
		terminal = true
		o["type"] = json.RawMessage(`"response.completed"`)
	case "error", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		terminal, failed = true, true
	case "response.created":
		if t.created {
			return nil, true, wsInvalidResponse
		}
		t.created = true
	case "response.in_progress", "response.queued", "response.interrupt.accepted", "response.interrupt.failed":
	default:
		if !wsOutputEvent(kind) {
			return nil, false, nil
		}
		t.producedOutput = true
	}
	response := wsObject(o["response"])
	if response != nil {
		id := wsString(response["id"])
		if !wsValidID(id) || id == t.lastID || t.responseID != "" && t.responseID != id || strings.HasPrefix(id, "resp_prewarm_") {
			return nil, true, wsInvalidResponse
		}
		t.responseID, result.ResponseID = id, id
		if v := response["model"]; v != nil {
			model := wsString(v)
			if !validModel(model) || result.Model != "" && result.Model != model {
				return nil, true, wsInvalidResponse
			}
			result.Model = model
		}
		if v := response["service_tier"]; v != nil && string(v) != "null" {
			tier := wsString(v)
			if !validServiceTier(tier) {
				return nil, true, wsInvalidResponse
			}
			result.ServiceTier = tier
		}
	} else if kind == "response.created" || terminal && !failed {
		return nil, true, wsInvalidResponse
	}
	if v := o["response_id"]; v != nil && (t.responseID == "" || wsString(v) != t.responseID) {
		return nil, true, wsInvalidResponse
	}
	if terminal {
		usage := response["usage"]
		present := len(usage) > 0 && string(usage) != "null"
		if present {
			if result.Usage, err = wsUsage(usage); err != nil {
				return nil, true, err
			}
			response["usage"] = wsPublicUsage(usage)
		}
		if failed || wsHasError(o) || wsHasError(response) {
			return nil, true, t.upstreamError(o, response)
		}
		if v := response["status"]; v != nil && wsString(v) != "completed" {
			return nil, true, wsInvalidResponse
		}
		// A prewarm can omit usage only when it produced no output. Never
		// treat a billed response as free solely on the client's generate flag.
		if v := response["output"]; !t.generate && v != nil && string(v) != "null" {
			var items []json.RawMessage
			if json.Unmarshal(v, &items) != nil || len(items) != 0 {
				t.producedOutput = true
			}
		}
		if (t.generate || t.producedOutput) && (!present || result.Usage.Total() == 0) {
			return nil, true, wsInvalidUsage
		}
	} else if !strings.HasPrefix(kind, "response.interrupt.") && (wsHasError(o) || wsHasError(response)) {
		return nil, true, wsInvalidResponse
	}
	if result.FirstTokenAt.IsZero() && strings.HasSuffix(kind, ".delta") {
		result.FirstTokenAt = time.Now()
	}

	out := wsSelect(o, "type", "sequence_number", "response_id", "item", "item_id", "output_index", "content_index", "summary_index", "annotation_index", "annotation", "part", "delta", "text", "refusal", "arguments", "logprobs", "input", "name", "call_id")
	if response != nil {
		safe := wsSelect(response, "id", "object", "created_at", "completed_at", "status", "model", "service_tier", "output", "parallel_tool_calls")
		if terminal && response["usage"] != nil {
			safe["usage"] = response["usage"]
		}
		out["response"], _ = json.Marshal(safe)
	}
	send, err = json.Marshal(out)
	if err != nil {
		return nil, true, wsInvalidResponse
	}
	t.completed = terminal
	return send, terminal, nil
}

func wsHasError(o wsFields) bool {
	return o["error"] != nil && !bytes.Equal(o["error"], []byte("null"))
}
