package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/wsw/codex-gateway/internal/cpaprotocol"
)

const (
	// AlphaSearchPath is the standalone, non-streaming Codex search route.
	AlphaSearchPath = "/v1/alpha/search"
	// AlphaSearchTimeout bounds dispatch and response reads on both transports.
	AlphaSearchTimeout = 2 * time.Minute

	alphaSearchHeader           = "X-Codex-Gateway-Alpha-Search"
	alphaSearchProtocol         = "alpha_search_v1"
	maxAlphaSearchResponseBytes = 32 << 20
)

// CPA derives X-Session-ID from the search payload. Do not pass a competing
// client header. CPA forwards Session_id verbatim to the provider on this
// route, so keep the hint local to the scheduler under the hyphenated name.
func setAlphaSearchHeaders(dst, src http.Header) {
	dst.Set(alphaSearchHeader, "1")
	dst.Set("Content-Type", "application/json")
	dst.Set("Accept", "application/json")
	for _, name := range []string{"User-Agent", "Version", "X-Client-Request-Id", "Session-Id", "Thread-Id", "Thread_id", "X-Codex-Parent-Thread-Id"} {
		value := src.Get(name)
		if name == "Session-Id" && value == "" {
			value = src.Get("Session_id")
		}
		if strings.TrimSpace(value) != "" && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0 {
			dst.Set(name, value)
		}
	}
}

// A search bypasses CPA's normal generation hooks. Before sending the body,
// verify the plugin knows how to scope the caller and release the slot.
func (c *Client) requireAlphaSearchCapability(ctx context.Context) *Failure {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var reply struct {
		Protocol string `json:"protocol"`
	}
	if err := c.accountJSON(probe, http.MethodGet, "alpha-search", &reply); err != nil || reply.Protocol != alphaSearchProtocol {
		return &Failure{Status: http.StatusServiceUnavailable, Type: "server_error", Code: "upstream_search_protocol_unavailable", Message: "上游暂不支持 Codex 搜索", Cause: err}
	}
	return nil
}

// Release on every path, including client disconnects and transport errors.
// Completion is idempotent. A lost acknowledgement may be retried, but the
// billable search itself must never be replayed. The plugin also expires
// stranded slots if the Gateway or the management link disappears.
func (c *Client) completeAlphaSearch(ctx context.Context, token string) {
	body, _ := json.Marshal(struct {
		Token string `json:"token"`
	}{token})
	for range 2 {
		var reply struct {
			Status string `json:"status"`
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		err := c.accountJSONBody(cleanup, http.MethodPost, "alpha-search/complete", string(body), &reply)
		cancel()
		if err == nil && reply.Status == "ok" {
			return
		}
	}
}

// A search is billed by successful call. Validate the complete native
// response before committing a success and leave usage and token timing
// unset. Preserve structured results and future fields byte-for-byte.
func forwardAlphaSearchResponse(ctx context.Context, w http.ResponseWriter, response *http.Response, initial Result) (result Result, failure *Failure) {
	result = initial
	defer func() { result.CompletedAt = time.Now() }()
	media, _, err := mime.ParseMediaType(result.ContentType)
	if err != nil || media != "application/json" || result.StatusCode != http.StatusOK ||
		result.UpstreamAccountID == "" || response.ContentLength > maxAlphaSearchResponseBytes {
		return result, invalidSearchResponse()
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxAlphaSearchResponseBytes+1))
	if err != nil {
		// Never retain errors that could carry raw supplier response data.
		if ctx.Err() != nil {
			return result, transportFailure(ctx, ctx.Err())
		}
		if isTimeout(err) {
			return result, transportFailure(ctx, context.DeadlineExceeded)
		}
		return result, invalidSearchResponse()
	}
	if len(data) > maxAlphaSearchResponseBytes || !validAlphaSearchResponse(data) {
		return result, invalidSearchResponse()
	}
	if err := ctx.Err(); err != nil {
		return result, transportFailure(ctx, err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	writer := &timedWriter{writer: w}
	n, err := writer.Write(data)
	result.BytesOut, result.FirstByteAt = int64(n), writer.firstByte
	if err != nil || n != len(data) {
		result.AbortStream = true
		return result, &Failure{Type: "request_error", Code: "client_disconnected", Message: "客户端已断开连接", Cause: err}
	}
	return result, nil
}

func validAlphaSearchResponse(data []byte) bool {
	fields, err := cpaprotocol.Object(data)
	if err != nil || len(fields["output"]) == 0 || fields["output"][0] != '"' {
		return false
	}
	if raw := fields["error"]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		return false
	}
	if raw := fields["encrypted_output"]; raw != nil && !bytes.Equal(raw, []byte("null")) && raw[0] != '"' {
		return false
	}
	raw := fields["results"]
	return raw == nil || bytes.Equal(raw, []byte("null")) || raw[0] == '['
}

func invalidSearchResponse() *Failure {
	return &Failure{Status: http.StatusBadGateway, Type: "upstream_error", Code: "upstream_invalid_search_response", Message: "上游搜索响应无效"}
}
