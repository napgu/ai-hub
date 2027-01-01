package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/cpaprotocol"
)

const (
	ChatCompletionsPath = "/v1/chat/completions"
	maxChatJSONBytes    = 16 << 20
)

// CPA reports usage regardless of the caller's stream preferences. Only
// IncludeUsage controls whether the downstream stream exposes that usage.
type ChatOptions struct {
	Stream, IncludeUsage bool
}

func (o ChatOptions) mediaType() string {
	if o.Stream {
		return "text/event-stream"
	}
	return "application/json"
}

func chatModel(model string) bool {
	return config.ModelFamilyOf(model) == config.ModelFamilyGPT && !config.IsImageModel(model)
}

// An upstream error can contain the caller's messages or tool arguments.
// Preserve known authentication and throttling outcomes, never provider text.
func sanitizeChatFailure(response *http.Response) *Failure {
	status := response.StatusCode
	retry := parseRetryAfter(response.Header.Get("Retry-After"))
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return sanitizeUpstreamFailure(response)
	case http.StatusTooManyRequests:
		// Only the allocation ledger can upgrade this to a retryable
		// pre-execution refusal.
		return &Failure{Status: status, Type: "rate_limit_error", Code: "upstream_rate_limited", Message: "上游当前已达到使用限制", RetryAfter: max(retry, 60)}
	}
	if status < 400 || status >= 500 {
		status = http.StatusBadGateway
	}
	return &Failure{Status: status, Type: "upstream_error", Code: "upstream_chat_request_failed", Message: "上游对话请求未成功", RetryAfter: retry}
}

var errInvalidChat = errors.New("invalid chat completion")

// Object checks exact duplicates at every depth. Reject case aliases in the
// protocol fields too, so Go's case-insensitive decoder cannot pick a different
// usage value than the one the caller receives.
func chatObject(raw []byte) (map[string]json.RawMessage, error) {
	fields, err := cpaprotocol.Object(raw)
	if err != nil {
		return nil, errInvalidChat
	}
	for key := range fields {
		if strings.ToLower(key) != key {
			return nil, errInvalidChat
		}
	}
	return fields, nil
}

func chatUsage(raw []byte) (Usage, error) {
	fields, err := chatObject(raw)
	if err != nil {
		return Usage{}, err
	}
	var u Usage
	var total int64
	count := func(raw json.RawMessage, dst *int64) bool {
		return len(raw) != 0 && raw[0] != 'n' && json.Unmarshal(raw, dst) == nil && *dst >= 0
	}
	if !count(fields["prompt_tokens"], &u.InputTokens) || !count(fields["completion_tokens"], &u.OutputTokens) ||
		u.InputTokens > math.MaxInt64-u.OutputTokens || u.Total() == 0 ||
		fields["total_tokens"] != nil && (!count(fields["total_tokens"], &total) || total != u.Total()) {
		return Usage{}, errInvalidChat
	}
	for _, key := range []string{"prompt_tokens_details", "completion_tokens_details"} {
		raw := fields[key]
		if raw == nil || bytes.Equal(raw, []byte("null")) {
			continue
		}
		details, err := chatObject(raw)
		if err != nil {
			return Usage{}, err
		}
		if key == "completion_tokens_details" {
			if v := details["reasoning_tokens"]; v != nil && (!count(v, &u.ReasoningTokens) || u.ReasoningTokens > u.OutputTokens) {
				return Usage{}, errInvalidChat
			}
			continue
		}
		if v := details["cached_tokens"]; v != nil && (!count(v, &u.CachedTokens) || u.CachedTokens > u.InputTokens) {
			return Usage{}, errInvalidChat
		}
		// CPA emits both spellings for the same counter. Never add them.
		for _, name := range []string{"cache_write_tokens", "cached_creation_tokens"} {
			if v := details[name]; v != nil {
				var n int64
				if !count(v, &n) || n > u.InputTokens-u.CachedTokens || u.CacheWriteTokensPresent && n != u.CacheWriteTokens {
					return Usage{}, errInvalidChat
				}
				u.CacheWriteTokens, u.CacheWriteTokensPresent = n, true
			}
		}
	}
	return u, nil
}

type chatMessage struct {
	Role             string                     `json:"role"`
	Content          string                     `json:"content"`
	ReasoningContent string                     `json:"reasoning_content"`
	Refusal          string                     `json:"refusal"`
	ToolCalls        []json.RawMessage          `json:"tool_calls"`
	FunctionCall     map[string]json.RawMessage `json:"function_call"`
}

type chatChoice struct {
	Index        int          `json:"index"`
	Message      *chatMessage `json:"message"`
	Delta        *chatMessage `json:"delta"`
	FinishReason string       `json:"finish_reason"`
}

type chatCompletion struct {
	id       string
	finished bool
	done     bool
	usage    json.RawMessage
}

// consume accepts one CPA choice at index 0, with usage either on the
// finish_reason chunk (Codex) or on a subsequent empty-choices chunk.
func (c *chatCompletion) consume(fields map[string]json.RawMessage, stream bool, result *Result) (token bool, err error) {
	var id, model, tier, object string
	var choices []chatChoice
	if c.done || c.usage != nil || fields["message"] != nil || fields["type"] != nil ||
		fields["error"] != nil && !bytes.Equal(fields["error"], []byte("null")) ||
		fields["id"] != nil && (json.Unmarshal(fields["id"], &id) != nil || len(id) > 512) ||
		json.Unmarshal(fields["object"], &object) != nil ||
		fields["model"] != nil && json.Unmarshal(fields["model"], &model) != nil ||
		fields["service_tier"] != nil && json.Unmarshal(fields["service_tier"], &tier) != nil ||
		json.Unmarshal(fields["choices"], &choices) != nil || choices == nil || len(choices) > 1 {
		return false, errInvalidChat
	}
	if stream && object != "chat.completion.chunk" || !stream && object != "chat.completion" {
		return false, errInvalidChat
	}
	if id != "" {
		if c.id != "" && c.id != id {
			return false, errInvalidChat
		}
		c.id = id
	}
	if len(choices) == 0 {
		if !c.finished || !stream {
			return false, errInvalidChat
		}
	} else {
		choice := choices[0]
		msg := choice.Message
		if stream {
			msg = choice.Delta
		}
		if c.finished || choice.Index != 0 || msg == nil || msg.Role != "assistant" && (!stream || msg.Role != "") {
			return false, errInvalidChat
		}
		token = msg.Content != "" || msg.ReasoningContent != "" || msg.Refusal != "" || len(msg.ToolCalls) > 0 || len(msg.FunctionCall) > 0
		switch choice.FinishReason {
		case "stop", "length", "tool_calls", "content_filter", "function_call":
			c.finished = true
		case "":
			if !stream {
				return false, errInvalidChat
			}
		default:
			return false, errInvalidChat
		}
	}
	if raw := fields["usage"]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		usage, err := chatUsage(raw)
		if err != nil || !c.finished {
			return false, errInvalidChat
		}
		result.Usage, c.usage = usage, raw
	} else if !stream || len(choices) == 0 {
		return false, errInvalidChat
	}
	if model != "" {
		result.Model = model
	}
	if tier != "" {
		result.ServiceTier = tier
	}
	return token, nil
}

// Buffer only the final choice until the usage and [DONE] marker have been
// verified. A malformed or interrupted stream must not appear to finish cleanly.
func forwardChatResponse(ctx context.Context, w http.ResponseWriter, response *http.Response, initial Result, options ChatOptions, observe func(*Result)) (result Result, failure *Failure) {
	result = initial
	defer func() {
		if result.UpstreamAccountID == "" && observe != nil {
			// An interrupted stream can end after allocation but before
			// the first write (e.g. a keepalive and a truncated tail).
			observe(&result)
		}
		result.CompletedAt = time.Now()
		result.AbortStream = failure != nil && !result.FirstByteAt.IsZero()
	}()
	invalid := &Failure{Status: http.StatusBadGateway, Type: "upstream_error", Code: "upstream_invalid_chat_response", Message: "上游对话响应或用量无效"}
	media, _, err := mime.ParseMediaType(result.ContentType)
	if err != nil || len(response.Header.Values("Content-Type")) != 1 || response.StatusCode != http.StatusOK ||
		media != options.mediaType() || !options.Stream && response.ContentLength > maxChatJSONBytes {
		return result, invalid
	}
	var writeFailed bool
	write := func(data []byte, token bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.FirstByteAt.IsZero() {
			// A pre-token keepalive can flush HTTP headers before allocation.
			if observe != nil {
				observe(&result)
			}
			if result.UpstreamAccountID == "" {
				return errInvalidChat
			}
			w.Header().Set("Content-Type", media)
			w.Header().Set("Cache-Control", "no-store")
			if options.Stream {
				w.Header().Set("X-Accel-Buffering", "no")
			}
			w.WriteHeader(http.StatusOK)
			result.FirstByteAt = time.Now()
		}
		n, err := w.Write(data)
		result.BytesOut += int64(n)
		if token && n > 0 && result.FirstTokenAt.IsZero() {
			result.FirstTokenAt = time.Now()
		}
		if err == nil && options.Stream {
			err = http.NewResponseController(w).Flush()
		}
		if err != nil || n != len(data) {
			writeFailed = true
			return io.ErrShortWrite
		}
		return nil
	}
	var completion chatCompletion
	if options.Stream {
		err = completion.stream(response.Body, &result, options.IncludeUsage, write)
	} else {
		var data []byte
		data, err = io.ReadAll(io.LimitReader(response.Body, maxChatJSONBytes+1))
		if err == nil && len(data) <= maxChatJSONBytes {
			fields, parseErr := chatObject(data)
			if parseErr != nil {
				return result, invalid
			}
			if _, err = completion.consume(fields, false, &result); err == nil {
				err = write(data, true)
			}
		}
	}
	switch {
	case err == nil && completion.usage != nil:
		// An SDK may close the connection as soon as it sees [DONE].
		// Successful delivery takes precedence over a later cancellation.
		return result, nil
	case ctx.Err() != nil:
		return result, transportFailure(ctx, ctx.Err())
	case writeFailed:
		return result, &Failure{Code: "client_disconnected", Type: "request_error", Message: "客户端已断开连接"}
	case isTimeout(err):
		return result, transportFailure(ctx, context.DeadlineExceeded)
	default:
		return result, invalid
	}
}

func (c *chatCompletion) stream(body io.Reader, result *Result, includeUsage bool, write func([]byte, bool) error) error {
	var terminal map[string]json.RawMessage
	var lastToken bool
	chunk := func(fields map[string]json.RawMessage, token bool) error {
		data, err := json.Marshal(fields)
		if err != nil {
			return errInvalidChat
		}
		return write(append(append([]byte("data: "), data...), '\n', '\n'), token)
	}
	err := readBoundedEvents(body, maxSSEEventBytes, func(frame, data []byte) error {
		for line := range bytes.Lines(frame) {
			if !bytes.HasPrefix(line, []byte("data:")) && line[0] != ':' && len(bytes.TrimSpace(line)) > 0 {
				return errInvalidChat
			}
		}
		if len(data) == 0 { // Ignore CPA keepalives, including before the first token.
			return nil
		}
		if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
			if c.done || c.usage == nil {
				return errInvalidChat
			}
			c.done = true
			return nil
		}
		fields, err := chatObject(data)
		if err != nil {
			return err
		}
		token, err := c.consume(fields, true, result)
		if err != nil {
			return err
		}
		if terminal != nil {
			return nil // A standalone usage chunk is emitted below.
		}
		// Preserve CPA's ordinary data-only frames when usage is untouched.
		if !c.finished && !includeUsage && fields["usage"] == nil && bytes.HasPrefix(frame, []byte("data:")) &&
			bytes.Count(frame, []byte("\n")) == 2 && !bytes.ContainsAny(data, "\r\n") {
			return write(frame, token)
		}
		if includeUsage {
			fields["usage"] = json.RawMessage("null")
		} else {
			delete(fields, "usage")
		}
		if c.finished {
			terminal, lastToken = fields, token
			return nil
		}
		return chunk(fields, token)
	})
	if err != nil {
		return err
	}
	if !c.done {
		return errInvalidChat
	}
	if err := chunk(terminal, lastToken); err != nil {
		return err
	}
	if includeUsage {
		terminal["choices"] = json.RawMessage("[]")
		terminal["usage"] = c.usage
		if err := chunk(terminal, false); err != nil {
			return err
		}
	}
	return write([]byte("data: [DONE]\n\n"), false)
}
