package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestForwardSupplierNativeProtocols(t *testing.T) {
	for _, test := range []struct {
		provider, path, model, response, media string
		input, output                          int64
	}{
		{"codex", "/v1/responses", "gpt-5.6", `{"object":"response","error":null,"usage":{"input_tokens":3,"output_tokens":2}}`, "application/json", 3, 2},
		{"codex", "/v1/responses", "gpt-5.6", "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n", "text/event-stream", 3, 2},
		{"anthropic", "/v1/messages", "claude-sonnet-4-6", `{"type":"message","stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":2}}`, "application/json", 3, 2},
		{"anthropic", "/v1/messages/count_tokens", "claude-sonnet-4-6", `{"input_tokens":3}`, "application/json", 0, 0},
		{"antigravity", "/v1beta/models/gemini-test:generateContent", "gemini-test", `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`, "application/json", 3, 2},
	} {
		t.Run(test.provider+test.path+test.media, func(t *testing.T) {
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != test.path || r.Header.Get("Cookie") != "" {
					t.Errorf("unexpected supplier request: %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", test.media)
				_, _ = io.WriteString(w, test.response)
			}))
			defer remote.Close()
			request, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, remote.URL+test.path, strings.NewReader(`{}`))
			writer := httptest.NewRecorder()
			result, failure := ForwardSupplier(t.Context(), writer, request, remote.Client(), test.provider, test.path, test.model, "abcdef0123456789", "")
			if failure != nil || result.Usage.InputTokens != test.input || result.Usage.OutputTokens != test.output || writer.Body.String() != test.response || result.UpstreamAccountID != "abcdef0123456789" {
				t.Fatalf("result=%+v failure=%+v body=%q", result, failure, writer.Body.String())
			}
		})
	}
}

func TestForwardSupplierCompactResponseFormats(t *testing.T) {
	for _, test := range []struct {
		name, response, wantID, wantModel, wantTier string
	}{
		{
			name:     "official compact envelope",
			response: `{"id":"cmp_official","object":"response.compaction","model":"gpt-6-astra","service_tier":"default","output":[{"type":"compaction","encrypted_content":"opaque"}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":0},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":2},"total_tokens":15}}`,
			wantID:   "cmp_official", wantModel: "gpt-6-astra", wantTier: "default",
		},
		{
			name:     "CPA nested compact envelope",
			response: `{"type":"response.compaction","response":{"id":"cmp_cpa","model":"gpt-6-astra","service_tier":"default","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":0},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":2},"total_tokens":15}}}`,
			wantID:   "cmp_cpa", wantModel: "gpt-6-astra", wantTier: "default",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/responses/compact" {
					t.Errorf("unexpected supplier request %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, test.response)
			}))
			defer remote.Close()
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, remote.URL+"/v1/responses/compact", strings.NewReader(`{"model":"gpt-6-astra"}`))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer sk-test")
			writer := httptest.NewRecorder()
			result, failure := ForwardSupplier(t.Context(), writer, request, remote.Client(), "codex", "/v1/responses/compact", "gpt-6-astra", "abcdef0123456789", "")
			if failure != nil || writer.Body.String() != test.response || result.ResponseID != test.wantID ||
				result.Model != test.wantModel || result.ServiceTier != test.wantTier || result.Usage.InputTokens != 10 ||
				result.Usage.CachedTokens != 4 || result.Usage.CacheWriteTokens != 0 || !result.Usage.CacheWriteTokensPresent ||
				result.Usage.OutputTokens != 5 || result.Usage.ReasoningTokens != 2 {
				t.Fatalf("result=%+v failure=%+v body=%q", result, failure, writer.Body.String())
			}
		})
	}
}

func TestSupplierCompactRejectsMissingUsageBeforeForwarding(t *testing.T) {
	for _, response := range []string{
		`{"object":"response.compaction","output":[{"type":"compaction","encrypted_content":"opaque"}]}`,
		`{"object":"response.compaction","usage":{"input_tokens":-1,"output_tokens":2}}`,
	} {
		remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, response)
		}))
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, remote.URL+"/v1/responses/compact", strings.NewReader(`{"model":"gpt-6-astra"}`))
		if err != nil {
			t.Fatal(err)
		}
		writer := httptest.NewRecorder()
		result, failure := ForwardSupplier(t.Context(), writer, request, remote.Client(), "codex", "/v1/responses/compact", "gpt-6-astra", "abcdef0123456789", "")
		remote.Close()
		if failure == nil || result.BytesOut != 0 || writer.Body.Len() != 0 {
			t.Fatalf("invalid compact response reached caller: result=%+v failure=%+v body=%q", result, failure, writer.Body.String())
		}
	}
}

func TestSupplierCompactUnsupportedStatusIsRetryable(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, remote.URL+"/v1/responses/compact", strings.NewReader(`{"model":"gpt-6-astra"}`))
		if err != nil {
			t.Fatal(err)
		}
		_, failure := ForwardSupplier(t.Context(), httptest.NewRecorder(), request, remote.Client(), "codex", "/v1/responses/compact", "gpt-6-astra", "abcdef0123456789", "")
		remote.Close()
		if failure == nil || failure.Code != "supplier_endpoint_unsupported" || failure.Status != http.StatusBadGateway {
			t.Fatalf("status %d produced failure %+v", status, failure)
		}
	}
}

func TestSupplierResponsesRejectInvalidStream(t *testing.T) {
	for _, stream := range []string{
		"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":-1,\"output_tokens\":2}}}\n\n",
		"data: " + strings.Repeat("x", maxSSEEventBytes) + "\n\n",
	} {
		response := &http.Response{Body: io.NopCloser(strings.NewReader(stream))}
		writer := httptest.NewRecorder()
		result, failure := forwardSupplierResponses(t.Context(), writer, response, "text/event-stream", Result{})
		if failure == nil || result.BytesOut != 0 || writer.Body.Len() != 0 {
			t.Fatalf("invalid SSE reached caller: result=%+v failure=%+v", result, failure)
		}
	}
}

func TestGeminiResponsesSupplierValidation(t *testing.T) {
	const usage = `"usage":{"input_tokens":3,"output_tokens":2,"output_tokens_details":{"reasoning_tokens":1}}`
	const response = `{"model":"gemini-4-neon-xhigh","status":"completed",` + usage + `}`
	for _, tc := range []struct {
		name, model, body, media string
		streaming, success       bool
	}{
		{"canonical echo", "gemini-4-neon", response, "application/json", false, true},
		{"wire echo", "gemini-4-neon", strings.Replace(response, "neon-xhigh", "neon", 1), "application/json", false, true},
		{"different model", "gemini-4-carbon", strings.Replace(response, "neon-xhigh", "carbon-high", 1), "application/json", false, false},
		{"missing usage", "gemini-4-neon", `{"status":"completed"}`, "application/json", false, false},
		{"undeclared tool", "gemini-4-neon", `{"status":"completed","output":[{"type":"function_call","name":"other"}],` + usage + `}`, "application/json", false, false},
		{"unexpected JSON", "gemini-4-neon", response, "application/json", true, false},
		{"unexpected SSE", "gemini-4-neon", "data: {\"type\":\"response.completed\",\"response\":" + response + "}\n\n", "text/event-stream", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.media)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			stream := ""
			if tc.streaming {
				stream = `,"stream":true`
			}
			body := `{"model":"` + tc.model + `","input":"hello"` + stream + `}`
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, upstream.URL+"/v1/responses", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			result, rejected := ForwardSupplier(t.Context(), w, req, upstream.Client(), "antigravity", "/v1/responses", tc.model, "abcdef0123456789", "")
			if (rejected == nil) != tc.success || !tc.success && w.Body.Len() > 0 || tc.success && (result.Usage.ReasoningTokens != 1 || result.Usage.OutputTokens != 2 || w.Body.String() != tc.body) {
				t.Fatalf("result=%+v failure=%v body=%s", result, rejected, w.Body)
			}
		})
	}
}
