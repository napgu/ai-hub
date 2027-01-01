package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/wsw/codex-gateway/internal/config"
)

const (
	chatPrompt = `{"model":"gpt-test","messages":[{"role":"user","content":"test"}]}`
	chatTokens = `{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":30,"cache_write_tokens":40,"cached_creation_tokens":40},"completion_tokens_details":{"reasoning_tokens":5}}`
	chatJSON   = `{"id":"resp_1","object":"chat.completion","model":"gpt-test","service_tier":"priority","created":123,"choices":[{"index":0,"message":{"role":"assistant","content":null,"reasoning_content":null,"tool_calls":[{"type":"function","id":"call_1","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls","native_finish_reason":"tool_calls"}],"usage":` + chatTokens + `}`
	chatChunk  = `{"id":"resp_1","object":"chat.completion.chunk","model":"gpt-test","created":123,"choices":`
	chatText   = "data: " + chatChunk + `[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}` + "\r\n\r\n"
	chatFinal  = "data: " + chatChunk + `[{"index":0,"delta":{},"finish_reason":"stop","native_finish_reason":"stop"}],"service_tier":"priority"`
	chatTail   = chatFinal + `,"usage":` + chatTokens + "}\n\n"
	chatDone   = "data: [DONE]\n\n"
)

func TestChatDispatch(t *testing.T) {
	for _, test := range []struct {
		name, input, output string
		options             ChatOptions
	}{
		{"json", chatPrompt, chatJSON, ChatOptions{}},
		{"stream", `{"model":"gpt-test","messages":[{"role":"user","content":"test"}],"stream":true}`, chatText + chatTail + chatDone, ChatOptions{Stream: true, IncludeUsage: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ledger := NewAllocationLedger()
			calls := 0
			client := testRouterClient(false, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == pluginPath("upstream-accounts/capabilities") {
					return routerTestResponse(200, `{"protocol":"upstream_account_access_v1","group_upstream_account_scope":"group_upstream_account_scope_v1"}`), nil
				}
				calls++
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != test.input || r.Method != http.MethodPost || r.URL.RequestURI() != ChatCompletionsPath ||
					r.Header.Get("Accept") != test.options.mediaType() || r.Header.Get("Content-Type") != "application/json" ||
					r.Header.Get("Authorization") != "Bearer codex-secret" || r.Header.Get(affinityHeader) != strings.Repeat("A", 43) ||
					!strings.Contains(r.Header.Get(gatewayGroupsHeader), ledgerAccount) {
					t.Fatal("wrong CPA dispatch")
				}
				for header := range r.Header {
					if r.Header.Get(header) == "forged" {
						t.Errorf("untrusted header %q", header)
					}
				}
				res := routerTestResponse(200, test.output)
				res.Header.Set("Content-Type", test.options.mediaType()+"; charset=utf-8")
				res.Header.Set("Set-Cookie", "private")
				res.Header.Set(retiredAccountHeader, ledgerOther)
				res.Header.Set("X-Request-Id", "upstream-id")
				// CPA can flush its headers before completing allocation.
				res.Body = io.NopCloser(&imageResponseReader{Reader: res.Body, beforeRead: func() {
					reportAllocation(t, ledger, "codex", r, ledgerAccount, ledgerHash)
				}})
				return res, nil
			})
			client.UseAllocationLedger(ledger)
			registry := NewAdapterRegistry(NewRouterAdapter(NewRouter(client, nil, nil), ProviderCapabilities{Provider: "gateway"}))
			r := httptest.NewRequest(http.MethodPost, "/v1", strings.NewReader(test.input))
			for _, key := range []string{"Cookie", "Authorization", "Idempotency-Key", "X-Api-Key", "X-Provider", dispatchHeader, gatewayUserHeader, gatewayGroupsHeader, affinityHeader} {
				r.Header.Set(key, "forged")
			}
			w := httptest.NewRecorder()
			var allocated string
			got, failure := registry.Forward(t.Context(), w, r, "gpt-test", ChatCompletionsPath, TrustedRequestMetadata{
				Chat: &test.options, UserID: ledgerUser, AffinityScope: strings.Repeat("A", 43),
				Groups:            []AllocationGroup{{GroupID: ledgerUser, AccountIDs: []string{ledgerAccount}}},
				OnUpstreamAccount: func(id string) { allocated = id },
			})
			want := Usage{InputTokens: 100, OutputTokens: 20, CachedTokens: 30, CacheWriteTokens: 40, CacheWriteTokensPresent: true, ReasoningTokens: 5}
			if failure != nil || got.Usage != want || got.ServiceTier != "priority" || got.Model != "gpt-test" || got.UpstreamAccountID != ledgerAccount || allocated != ledgerAccount ||
				got.UpstreamRequestID != "upstream-id" || got.ConversationHash != ledgerHash || got.AbortStream || got.CompletedAt.IsZero() ||
				got.FirstByteAt.IsZero() || got.FirstTokenAt.Before(got.FirstByteAt) || got.BytesOut != int64(w.Body.Len()) || len(ledger.entries) != 0 || calls != 1 {
				t.Fatalf("calls=%d result=%+v failure=%v", calls, got, failure)
			}
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != test.options.mediaType() || w.Header().Get("Cache-Control") != "no-store" ||
				w.Header().Get("Set-Cookie") != "" || w.Header().Get(retiredAccountHeader) != "" {
				t.Fatal("response status or headers")
			}
			if !test.options.Stream && w.Body.String() != test.output || test.options.Stream && (!w.Flushed || !strings.Contains(w.Body.String(), `"choices":[]`)) {
				t.Fatal("incorrect Chat wire format")
			}
		})
	}
}

func TestChatRouteBoundaries(t *testing.T) {
	client := testRouterClient(false, func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected request")
		return nil, nil
	})
	for _, tc := range []string{"no ledger", "no user", "no affinity", "no options", "wrong method", "wrong path", "usage without stream", "anthropic", "antigravity", "image", "claude model", "gemini model", "supplier", "supplier URL"} {
		t.Run(tc, func(t *testing.T) {
			c := *client
			c.UseAllocationLedger(NewAllocationLedger())
			r := httptest.NewRequest(http.MethodPost, ChatCompletionsPath, strings.NewReader(chatPrompt))
			opts := searchOptions()
			opts.Chat = &ChatOptions{}
			path, model := ChatCompletionsPath, "gpt-test"
			switch tc {
			case "no ledger":
				c.UseAllocationLedger(nil)
			case "no user":
				opts.UserID = ""
			case "no affinity":
				opts.AffinityScope = ""
			case "no options":
				opts.Chat = nil
			case "wrong method":
				r.Method = http.MethodGet
			case "wrong path":
				path = "/v1/responses"
			case "usage without stream":
				opts.Chat.IncludeUsage = true
			case "anthropic":
				c.anthropic = true
			case "antigravity":
				c.antigravity = true
			case "image":
				model = config.DefaultImageModel
			case "claude model":
				model = "claude-test"
			case "gemini model":
				model = "gemini-test"
			case "supplier", "supplier URL":
				if tc == "supplier URL" {
					path = "/v1/responses"
				}
				if _, fail := ForwardSupplier(t.Context(), httptest.NewRecorder(), r, c.http, "codex", path, model, ledgerAccount, ""); fail == nil {
					t.Fatal("chat sent to ordinary supplier")
				}
				return
			}
			if _, fail := NewRouter(&c, nil, nil).ForwardWithOptions(t.Context(), httptest.NewRecorder(), r, model, path, opts); fail == nil {
				t.Fatal("accepted invalid dispatch")
			}
		})
	}
}

func chatResponse(t *testing.T, body string, opts ChatOptions) (*httptest.ResponseRecorder, Result, *Failure) {
	t.Helper()
	w := httptest.NewRecorder()
	res := routerTestResponse(200, body)
	res.Header.Set("Content-Type", opts.mediaType())
	res.Body = io.NopCloser(iotest.OneByteReader(res.Body))
	result, failure := forwardChatResponse(t.Context(), w, res, Result{StatusCode: 200, ContentType: opts.mediaType(), UpstreamAccountID: ledgerAccount}, opts, nil)
	return w, result, failure
}

func TestChatUsageValidation(t *testing.T) {
	for name, raw := range map[string]string{
		"missing": `{}`, "null": `null`, "zero": `{"prompt_tokens":0,"completion_tokens":0}`,
		"negative":      `{"prompt_tokens":-1,"completion_tokens":5}`,
		"fraction":      `{"prompt_tokens":1,"completion_tokens":1.2}`,
		"overflow":      `{"prompt_tokens":9223372036854775807,"completion_tokens":1}`,
		"missing input": `{"completion_tokens":1}`, "missing output": `{"prompt_tokens":2}`,
		"null count":       `{"prompt_tokens":null,"completion_tokens":1}`,
		"duplicate":        `{"prompt_tokens":1,"prompt_tokens":9,"completion_tokens":1}`,
		"folded":           `{"prompt_tokens":1,"Prompt_Tokens":9,"completion_tokens":1}`,
		"wrong total":      strings.Replace(chatTokens, "120", "119", 1),
		"wrong cache":      strings.Replace(chatTokens, "30", "101", 1),
		"wrong reasoning":  strings.Replace(chatTokens, ":5", ":21", 1),
		"cache conflict":   strings.Replace(chatTokens, "40", "41", 1),
		"cache overflow":   strings.ReplaceAll(chatTokens, "40", "71"),
		"cache null":       strings.Replace(chatTokens, "30", "null", 1),
		"duplicate detail": strings.Replace(chatTokens, "30", `30,"cached_tokens":30`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			w, result, fail := chatResponse(t, strings.Replace(chatJSON, chatTokens, raw, 1), ChatOptions{})
			if fail == nil || fail.Status != 502 || w.Body.Len() != 0 || result.Usage != (Usage{}) || result.AbortStream {
				t.Fatalf("result=%+v failure=%v", result, fail)
			}
		})
	}
	for _, name := range []string{"cache_write_tokens", "cached_creation_tokens"} {
		raw := `{"prompt_tokens":3,"completion_tokens":0,"prompt_tokens_details":{"` + name + `":0}}`
		usage, err := chatUsage([]byte(raw))
		if err != nil || !usage.CacheWriteTokensPresent || usage.Total() != 3 {
			t.Fatalf("usage=%+v err=%v", usage, err)
		}
	}
}

func TestChatStreamingTail(t *testing.T) {
	separate := chatFinal + "}\n\n" + "data: " + chatChunk + `[],"usage":` + chatTokens + "}\n\n"
	for _, ending := range []string{chatTail, separate} {
		for _, include := range []bool{false, true} {
			input := ": keep-alive\n\n" + chatText + ending + chatDone
			w, result, fail := chatResponse(t, input, ChatOptions{Stream: true, IncludeUsage: include})
			if fail != nil || result.AbortStream || result.Usage.Total() != 120 || result.BytesOut != int64(w.Body.Len()) ||
				result.FirstTokenAt.IsZero() || w.Header().Get("X-Accel-Buffering") != "no" || !strings.HasSuffix(w.Body.String(), chatDone) {
				t.Fatalf("result=%+v failure=%v", result, fail)
			}
			if !include && !strings.HasPrefix(w.Body.String(), chatText) {
				t.Fatal("ordinary CPA data frame was rewritten")
			}
			wire := strings.ReplaceAll(w.Body.String(), "\r\n", "\n")
			frames := strings.Split(strings.TrimSuffix(wire, chatDone), "\n\n")
			if include && len(frames) != 4 || !include && len(frames) != 3 {
				t.Fatalf("wrong frame count: %v", frames)
			}
			for i, frame := range frames[:len(frames)-1] {
				var fields map[string]json.RawMessage
				if json.Unmarshal([]byte(strings.TrimPrefix(frame, "data: ")), &fields) != nil || string(fields["id"]) != `"resp_1"` {
					t.Fatal("invalid chunk")
				}
				usage := string(fields["usage"])
				if !include && usage != "" || include && i < 2 && usage != "null" ||
					i == 2 && (string(fields["choices"]) != "[]" || usage != chatTokens) {
					t.Fatalf("incorrect usage frame: %s", frame)
				}
			}
		}
	}
}

func TestChatStreamingTiming(t *testing.T) {
	w := httptest.NewRecorder()
	res := routerTestResponse(200, "")
	res.Header.Set("Content-Type", "text/event-stream")
	tail := &imageResponseReader{Reader: strings.NewReader(chatTail + chatDone), beforeRead: func() {
		if !w.Flushed || !strings.Contains(w.Body.String(), "hello") {
			t.Fatal("first delta buffered until the terminal usage arrived")
		}
	}}
	res.Body = io.NopCloser(io.MultiReader(strings.NewReader(chatText), tail))
	initial := Result{StatusCode: 200, ContentType: "text/event-stream", UpstreamAccountID: ledgerAccount}
	if _, failure := forwardChatResponse(t.Context(), w, res, initial, ChatOptions{Stream: true, IncludeUsage: true}, nil); failure != nil {
		t.Fatal(failure)
	}
	for delta, token := range map[string]bool{`"role":"assistant"`: false, `"content":""`: false, `"refusal":"no"`: true, `"reasoning_content":"text"`: true, `"tool_calls":[{"index":0,"function":{"arguments":"{"}}]`: true} {
		body := strings.Replace(chatText, `"content":"hello"`, delta, 1) + chatTail + chatDone
		w, result, fail := chatResponse(t, body, ChatOptions{Stream: true})
		if fail != nil || result.FirstTokenAt.IsZero() == token || !strings.Contains(w.Body.String(), delta) {
			t.Fatalf("delta=%s result=%+v failure=%v", delta, result, fail)
		}
	}
}

func TestChatMalformedResponses(t *testing.T) {
	for name, body := range map[string]string{
		"top-level error": `{"error":{"message":"private"}}`,
		"masked error":    strings.Replace(chatJSON, "{", `{"error":"private",`, 1),
		"missing finish":  strings.Replace(chatJSON, `"finish_reason":"tool_calls"`, `"finish_reason":null`, 1),
		"missing usage":   strings.Replace(chatJSON, `,"usage":`+chatTokens, "", 1),
		"duplicate usage": strings.Replace(chatJSON, "{", `{"usage":null,`, 1),
		"extra body":      chatJSON + "{}",
		"wrong object":    strings.Replace(chatJSON, "chat.completion", "response", 1),
	} {
		t.Run(name, func(t *testing.T) {
			w, result, fail := chatResponse(t, body, ChatOptions{})
			if fail == nil || fail.Status != 502 || strings.Contains(fail.Error()+fail.Message, "private") || result.AbortStream || w.Body.Len() != 0 {
				t.Fatalf("result=%+v failure=%v", result, fail)
			}
		})
	}
	for name, tail := range map[string]string{
		"empty": "", "early DONE": chatDone, "no DONE": chatTail, "truncated": chatTail + strings.TrimSpace(chatDone),
		"no usage":          chatFinal + "}\n\n" + chatDone,
		"multiple terminal": chatTail + chatTail + chatDone, "duplicate DONE": chatTail + chatDone + chatDone,
		"late content":   chatTail + chatText + chatDone,
		"mixed requests": strings.Replace(chatTail, "resp_1", "resp_2", 1) + chatDone,
		"event error":    "event: error\ndata: private\n\n",
		"error":          "data: " + `{"error":{"message":"private"}}` + "\n\n",
		"wrong usage":    strings.Replace(chatTail, "120", "121", 1) + chatDone,
	} {
		t.Run(name, func(t *testing.T) {
			w, result, fail := chatResponse(t, chatText+tail, ChatOptions{Stream: true, IncludeUsage: true})
			if fail == nil || fail.Status != 502 || !result.AbortStream || !strings.Contains(w.Body.String(), "hello") || strings.Contains(w.Body.String(), "[DONE]") ||
				strings.Contains(fail.Error()+fail.Message+w.Body.String(), "private") || name == "no DONE" && result.Usage.Total() != 120 {
				t.Fatalf("result=%+v failure=%v", result, fail)
			}
		})
	}
}

type closeOnDone struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w closeOnDone) Flush() {
	w.ResponseRecorder.Flush()
	if strings.HasSuffix(w.Body.String(), chatDone) {
		w.cancel()
	}
}

func TestChatStreamDisconnectAtTail(t *testing.T) {
	for _, done := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		body := chatTail
		if done {
			body += chatDone
		}
		w := closeOnDone{httptest.NewRecorder(), cancel}
		res := routerTestResponse(200, body)
		res.Header.Set("Content-Type", "text/event-stream")
		initial := Result{StatusCode: 200, ContentType: "text/event-stream"}
		got, failure := forwardChatResponse(ctx, w, res, initial, ChatOptions{Stream: true}, func(r *Result) {
			r.UpstreamAccountID = ledgerAccount
		})
		cancel()
		if (failure == nil) != done || got.UpstreamAccountID != ledgerAccount || got.Usage.Total() != 120 || (w.Body.Len() > 0) != done {
			t.Fatalf("done=%t result=%+v failure=%v", done, got, failure)
		}
	}
}

func TestChatFailures(t *testing.T) {
	for _, status := range []int{307, 400, 401, 403, 404, 429, 500, 503} {
		res := routerTestResponse(status, `{"error":{"message":"private detail","code":"private","type":"private"}}`)
		fail := sanitizeChatFailure(res)
		if fail == nil || strings.Contains(fail.Error()+fail.Message+fail.Type, "private") || status == 429 && fail.Status != 429 {
			t.Fatalf("status=%d failure=%v", status, fail)
		}
	}
	for _, name := range []string{"no attribution", "bad status", "bad media", "duplicate media", "oversize", "read error", "write error", "cancelled", "stream mismatch"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := httptest.NewRecorder()
			var dst http.ResponseWriter = w
			res := routerTestResponse(200, chatJSON)
			initial := Result{StatusCode: 200, ContentType: "application/json", UpstreamAccountID: ledgerAccount}
			var opts ChatOptions
			switch name {
			case "no attribution":
				initial.UpstreamAccountID = ""
			case "bad status":
				res.StatusCode = 201
			case "bad media":
				initial.ContentType = "text/html"
			case "duplicate media":
				res.Header.Add("Content-Type", "application/json")
			case "oversize":
				res.ContentLength = maxChatJSONBytes + 1
			case "read error":
				res.Body = io.NopCloser(iotest.ErrReader(errors.New("private")))
			case "write error":
				dst = interruptedSearchWriter{w}
			case "cancelled":
				cancel()
			case "stream mismatch":
				opts.Stream = true
			}
			got, fail := forwardChatResponse(ctx, dst, res, initial, opts, nil)
			if fail == nil || strings.Contains(fail.Error()+fail.Message, "private") || got.CompletedAt.IsZero() {
				t.Fatalf("result=%+v failure=%v", got, fail)
			}
			if name == "write error" || name == "cancelled" {
				if fail.Code != "client_disconnected" || got.AbortStream != (name == "write error") || got.Usage.Total() != 120 {
					t.Fatalf("result=%+v failure=%v", got, fail)
				}
			} else if fail.Status != 502 || got.AbortStream || w.Body.Len() != 0 {
				t.Fatalf("result=%+v failure=%v", got, fail)
			}
		})
	}
}
