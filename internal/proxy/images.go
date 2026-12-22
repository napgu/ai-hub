package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ImagesGenerationsPath = "/v1/images/generations"
	ImagesEditsPath       = "/v1/images/edits"

	// A complete base64 image can easily exceed the text protocol's 4 MiB
	// event limit. Bound each JSON document or SSE frame independently.
	maxImagesResponseBytes = 64 << 20
)

func IsImagesPath(path string) bool {
	return path == ImagesGenerationsPath || path == ImagesEditsPath
}

// Copy only the validated media type, including the exact multipart boundary.
// Caller credentials, idempotency keys and session hints never cross this hop.
func setImagesHeaders(dst, src http.Header, path string) bool {
	contentType := src.Get("Content-Type")
	media, params, err := mime.ParseMediaType(contentType)
	if len(src.Values("Content-Type")) != 1 || err != nil || strings.ContainsAny(contentType, "\r\n") {
		return false
	}
	if media != "application/json" && !(path == ImagesEditsPath && media == "multipart/form-data" && params["boundary"] != "") {
		return false
	}
	dst.Set("Content-Type", contentType)
	dst.Set("Accept", "application/json, text/event-stream")
	return true
}

// Image providers may include the prompt, input URLs or credentials in the
// error message. Keep the status and the trusted allocation failure only.
func sanitizeImagesFailure(response *http.Response) *Failure {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		return sanitizeUpstreamFailure(response)
	}
	status := response.StatusCode
	if status < 400 || status >= 500 {
		status = http.StatusBadGateway
	}
	return &Failure{Status: status, Type: "upstream_error", Code: "upstream_image_request_failed", Message: "上游图片请求未成功"}
}

var errInvalidImage = errors.New("invalid image response")

// A completed call pays once. Never infer success from a 2xx status, usage,
// a preview, or a [DONE] marker. Validate before forwarding each payload.
func forwardImagesResponse(ctx context.Context, w http.ResponseWriter, response *http.Response, initial Result, path string, observe func(*Result)) (result Result, failure *Failure) {
	result = initial
	writer := &timedWriter{writer: w}
	defer func() {
		result.CompletedAt = time.Now()
		result.FirstByteAt, result.BytesOut = writer.firstByte, writer.bytes.Load()
		result.AbortStream = failure != nil && !result.FirstByteAt.IsZero()
	}()
	media, _, err := mime.ParseMediaType(result.ContentType)
	stream := media == "text/event-stream"
	invalid := &Failure{Status: http.StatusBadGateway, Type: "upstream_error", Code: "upstream_invalid_image_response", Message: "上游图片响应无效"}
	if err != nil || len(response.Header.Values("Content-Type")) != 1 || (!stream && (media != "application/json" || response.ContentLength > maxImagesResponseBytes)) {
		return result, invalid
	}
	var completed, done, writeFailed bool
	emit := func(frame, data []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if stream && len(data) == 0 {
			// Ignore upstream comments and keepalives. An error event without
			// a body must not turn an interrupted stream into a success.
			if bytes.Contains(frame, []byte("event:")) {
				return errInvalidImage
			}
			return nil
		}
		if done {
			return errInvalidImage
		}
		if stream && bytes.Equal(data, []byte("[DONE]")) {
			if !completed || bytes.Contains(frame, []byte("event:")) {
				return errInvalidImage
			}
			done = true
		} else {
			final, err := parseImagesPayload(path, frame, data, &result)
			if err != nil || (completed && !final) {
				return errInvalidImage
			}
			completed = final
		}
		if writer.firstByte.IsZero() {
			// CPA can flush a keepalive before the plugin reports its choice.
			// Re-read the ledger, never trusting response headers for identity.
			if observe != nil {
				observe(&result)
			}
			if result.UpstreamAccountID == "" {
				return errInvalidImage
			}
			w.Header().Set("Content-Type", media)
			w.Header().Set("Cache-Control", "no-store")
			if stream {
				w.Header().Set("X-Accel-Buffering", "no")
			}
			w.WriteHeader(response.StatusCode)
		}
		if !stream {
			frame = data
		}
		if n, err := writer.Write(frame); err != nil || n != len(frame) {
			writeFailed = true
			return io.ErrShortWrite
		}
		return nil
	}
	if stream {
		err = readBoundedEvents(response.Body, maxImagesResponseBytes, emit)
	} else {
		var data []byte
		data, err = io.ReadAll(io.LimitReader(response.Body, maxImagesResponseBytes+1))
		if err == nil && len(data) <= maxImagesResponseBytes {
			err = emit(nil, data)
		}
	}
	if ctx.Err() != nil {
		return result, transportFailure(ctx, ctx.Err())
	}
	if writeFailed {
		return result, &Failure{Code: "client_disconnected", Type: "request_error", Message: "客户端已断开连接"}
	}
	if isTimeout(err) {
		return result, transportFailure(ctx, context.DeadlineExceeded)
	}
	if err != nil || !completed {
		return result, invalid
	}
	return result, nil
}

// Reject repeated controls, including case-folded duplicates. In particular
// the last of two data or error fields must not decide whether a call pays.
type imageField[T any] struct {
	seen  bool
	value T
}

func (f *imageField[T]) UnmarshalJSON(raw []byte) error {
	if f.seen {
		return errInvalidImage
	}
	f.seen = true
	if bytes.Equal(raw, []byte("null")) {
		return nil
	}
	return json.Unmarshal(raw, &f.value)
}

type imageFields struct {
	Type   imageField[string]          `json:"type"`
	Status imageField[string]          `json:"status"`
	Error  imageField[json.RawMessage] `json:"error"`
	B64    imageField[imageReference]  `json:"b64_json"`
	URL    imageField[imageReference]  `json:"url"`
}

func (f imageFields) failed() bool {
	switch strings.ToLower(f.Status.value) {
	case "error", "failed", "failure", "incomplete", "cancelled", "canceled":
		return true
	}
	return f.Error.value != nil || strings.EqualFold(f.Type.value, "error")
}

func (f imageFields) hasImage() bool {
	return f.B64.value == base64Image && f.URL.value == 0 || f.URL.value == urlImage && f.B64.value == 0
}

// Only retain the number of valid entries, never the encoded image strings.
type imageEntry struct{}

func (*imageEntry) UnmarshalJSON(raw []byte) error {
	var item imageFields
	if json.Unmarshal(raw, &item) != nil || item.failed() || !item.hasImage() {
		return errInvalidImage
	}
	return nil
}

func parseImagesPayload(path string, frame, data []byte, result *Result) (bool, error) {
	var payload struct {
		imageFields
		Data  imageField[[]imageEntry]    `json:"data"`
		Model imageField[string]          `json:"model"`
		Usage imageField[json.RawMessage] `json:"usage"`
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &payload) != nil || payload.failed() {
		return false, errInvalidImage
	}
	if frame == nil {
		if len(payload.Data.value) == 0 {
			return false, errInvalidImage
		}
	} else {
		prefix := "image_generation."
		if path == ImagesEditsPath {
			prefix = "image_edit."
		}
		kind := payload.Type.value
		if !payload.hasImage() || (kind != prefix+"completed" && kind != prefix+"partial_image") {
			return false, errInvalidImage
		}
		for line := range bytes.Lines(frame) {
			if event, ok := bytes.CutPrefix(line, []byte("event:")); ok && string(bytes.TrimSpace(event)) != kind {
				return false, errInvalidImage
			}
		}
		if kind == prefix+"partial_image" {
			return false, nil
		}
	}
	if model := payload.Model.value; model != "" {
		result.Model = model
	}
	// Image usage is optional. Retain the reported counts for statistics
	// without inferring tokens from the image byte count.
	if raw := payload.Usage.value; len(raw) != 0 {
		var counts usageFields
		if json.Unmarshal(raw, &counts) != nil || nativeUsageCounts(raw, "input_tokens", "output_tokens", "total_tokens") != nil {
			return false, errInvalidImage
		}
		u := convertUsage(counts)
		if u.InputTokens > math.MaxInt64-u.OutputTokens || u.CachedTokens < 0 || u.CachedTokens > u.InputTokens ||
			u.ReasoningTokens < 0 || u.ReasoningTokens > u.OutputTokens || u.CacheWriteTokens < 0 {
			return false, errInvalidImage
		}
		result.Usage = u
	}
	return true, nil
}

type imageReference byte

const (
	base64Image imageReference = iota + 1
	urlImage
)

// Inspect ordinary Base64 in place. Only escaped JSON strings need unquoting.
// HTTP URLs are opaque results for the caller. Never fetch them here.
func (ref *imageReference) UnmarshalJSON(raw []byte) error {
	if len(raw) < 3 || raw[0] != '"' {
		return errInvalidImage
	}
	value := raw[1 : len(raw)-1]
	if bytes.IndexByte(value, '\\') >= 0 {
		var decoded string
		if json.Unmarshal(raw, &decoded) != nil {
			return errInvalidImage
		}
		value = []byte(decoded)
	}
	*ref = base64Image
	if bytes.HasPrefix(value, []byte("data:")) {
		prefix, data, ok := bytes.Cut(value, []byte(","))
		if !ok || len(prefix) > 32 {
			return errInvalidImage
		}
		switch string(prefix) {
		case "data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64":
			value, *ref = data, urlImage
		default:
			return errInvalidImage
		}
	} else if bytes.Contains(value, []byte("://")) {
		u, err := url.Parse(string(value))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return errInvalidImage
		}
		*ref = urlImage
		return nil
	}
	n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), bytes.NewReader(value)))
	if err != nil || n == 0 {
		return errInvalidImage
	}
	return nil
}
