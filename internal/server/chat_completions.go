package server

import (
	"net/http"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
)

func (s *Server) proxyChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_query", "Chat Completions 不支持查询参数")
		return
	}
	if !strictJSONRequest(r) || len(r.Header.Values("Content-Type")) != 1 || r.Header.Get("Content-Encoding") != "" {
		httpx.WriteError(w, r, http.StatusUnsupportedMediaType, "invalid_request_error", "unsupported_media_type", "请使用未压缩的 application/json 请求")
		return
	}
	s.proxyCodex(w, r, gatewayproxy.ChatCompletionsPath, "chat.completions", "")
}

// Only CPA's Codex path has been verified for Chat. Check the routed model
// before any Claude/Gemini dispatch or billing reservation. Scan the replay
// for policy and client options, leaving the wire format to CPA.
func (s *Server) prepareChat(w http.ResponseWriter, r *http.Request, p *preparedAPIRequest, limit int64) bool {
	if p.body.replayBytes > limit {
		badJSON(w, r, &http.MaxBytesError{Limit: limit})
		return false
	}
	if !s.config.UsagePricing.IsCodexTextModel(p.model) {
		const message = "Chat Completions 仅支持已定价的 GPT/Codex 文本模型"
		if p.requestedModel != "" {
			writeModelRouteIncompatible(w, r, p.requestedModel, p.model, message)
		} else {
			httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "model_provider_mismatch", message)
		}
		return false
	}
	facts, stream, includeUsage, err := feature.ExtractChat(p.body.replay())
	if err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_chat_request", err.Error())
		return false
	}
	p.features = facts
	p.chat = &gatewayproxy.ChatOptions{Stream: stream, IncludeUsage: includeUsage}
	return true
}
