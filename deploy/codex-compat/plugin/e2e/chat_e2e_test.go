//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The provider only speaks Codex. Exercise CPA's own translation in both
// directions and pin the usage contract on which Gateway settlement depends.
func TestChatCompletions(t *testing.T) {
	h := newHarness(t)
	a := h.addAccount("a", nil)
	h.start()

	const base = `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]`
	const tools = `,"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object","properties":{}}}}]`
	for _, tc := range []struct {
		name, options, behavior, finish string
	}{
		{"ordinary", "", "", "stop"},
		{"stream", `,"stream":true`, "", "stop"},
		{"explicit false", `,"stream":true,"stream_options":{"include_usage":false}`, "", "stop"},
		{"explicit true", `,"stream":true,"stream_options":{"include_usage":true}`, "", "stop"},
		{"length", "", "chat-length", "length"},
		{"streamed length", `,"stream":true`, "chat-length", "length"},
		{"tools", tools, "chat-tools", "tool_calls"},
		{"streamed tools", tools + `,"stream":true`, "chat-tools", "tool_calls"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.resetObservations()
			h.provider.set(a.token, tc.behavior)
			got := h.do(call{path: "/v1/chat/completions", body: base + tc.options + "}"})
			if got.status != http.StatusOK {
				t.Fatalf("status %d: %s", got.status, got.body)
			}
			calls := h.provider.seen()
			if len(calls) != 1 || calls[0].Path != "/backend-api/codex/responses" || calls[0].Bearer != a.token {
				t.Fatalf("unexpected Codex dispatch (%d calls)", len(calls))
			}
			if reports := h.gateway.reportsFor(got.token); len(reports) != 1 || reports[0].AccountID != a.id {
				t.Fatal("missing Chat attribution")
			}

			object := "chat.completion"
			frames := []string{got.body}
			if strings.Contains(tc.options, `"stream":true`) {
				object += ".chunk"
				frames = nil
				for line := range strings.Lines(got.body) {
					if data, ok := strings.CutPrefix(line, "data: "); ok {
						frames = append(frames, strings.TrimSpace(data))
					}
				}
				if len(frames) == 0 || frames[len(frames)-1] != "[DONE]" {
					t.Fatalf("missing DONE: %s", got.body)
				}
				frames = frames[:len(frames)-1]
			}
			var usages, finishes int
			args := make(map[int]string)
			for _, data := range frames {
				type message struct {
					Calls []struct {
						Index    int `json:"index"`
						Function struct {
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				}
				var reply struct {
					Object  string `json:"object"`
					Choices []struct {
						Finish  string  `json:"finish_reason"`
						Delta   message `json:"delta"`
						Message message `json:"message"`
					} `json:"choices"`
					Usage *struct {
						Prompt     int `json:"prompt_tokens"`
						Completion int `json:"completion_tokens"`
						Total      int `json:"total_tokens"`
					} `json:"usage"`
				}
				if json.Unmarshal([]byte(data), &reply) != nil || reply.Object != object {
					t.Fatalf("invalid Chat response: %s", data)
				}
				if u := reply.Usage; u != nil {
					usages++
					if u.Prompt != 3 || u.Completion != 1 || u.Total != 4 {
						t.Fatalf("unexpected usage: %+v", *u)
					}
				}
				for _, choice := range reply.Choices {
					for i, call := range choice.Message.Calls {
						args[i] = call.Function.Arguments
					}
					for _, call := range choice.Delta.Calls {
						args[call.Index] += call.Function.Arguments
					}
					if choice.Finish != "" {
						finishes++
						if choice.Finish != tc.finish {
							t.Fatalf("finish_reason=%q, want %q", choice.Finish, tc.finish)
						}
					}
				}
			}
			if usages != 1 || finishes != 1 {
				t.Fatalf("want one usage and one finish: %s", got.body)
			}
			if tc.behavior == "chat-tools" {
				if len(args) != 2 || args[0] != "{}" || args[1] != "{}" {
					t.Fatalf("invalid parallel arguments: %v", args)
				}
				for _, id := range []string{"call_1", "call_2"} {
					if !strings.Contains(got.body, id) {
						t.Fatalf("lost tool call %s: %s", id, got.body)
					}
				}
			} else if !strings.Contains(got.body, "hello") {
				t.Fatalf("missing text: %s", got.body)
			}
		})
	}
	t.Run("tool results and output budget", func(t *testing.T) {
		h.resetObservations()
		h.provider.set(a.token, "chat-history")
		body := strings.TrimSuffix(base, "]") + `,
			{"role":"assistant","content":null,"tool_calls":[
				{"type":"function","id":"call_1","function":{"name":"lookup","arguments":"{}"}},
				{"type":"function","id":"call_2","function":{"name":"lookup","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"first"},
			{"role":"tool","tool_call_id":"call_2","content":"second"}],
			"max_completion_tokens":64,"parallel_tool_calls":false,"reasoning_effort":"high"` + tools + "}"
		got := h.do(call{path: "/v1/chat/completions", body: body})
		if got.status != http.StatusOK || len(h.provider.seen()) != 1 || !strings.Contains(got.body, "hello") {
			t.Fatalf("tool follow-up: %d %s", got.status, got.body)
		}
	})
	t.Run("upstream rejection", func(t *testing.T) {
		h.resetObservations()
		h.provider.set(a.token, "e400")
		got := h.do(call{path: "/v1/chat/completions", body: base + "}"})
		if got.status != http.StatusBadRequest || len(h.provider.seen()) != 1 {
			t.Fatalf("unexpected status %d or dispatch count %d", got.status, len(h.provider.seen()))
		}
	})
}

func checkChatHistory(t *testing.T, r io.Reader) {
	var req struct {
		Tools []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"tools"`
		MaxOutput int                     `json:"max_output_tokens"`
		Parallel  *bool                   `json:"parallel_tool_calls"`
		Reasoning struct{ Effort string } `json:"reasoning"`
		Input     []struct {
			Type   string `json:"type"`
			ID     string `json:"call_id"`
			Output string `json:"output"`
		} `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&req); err != nil {
		t.Errorf("decode Codex tool history: %v", err)
		return
	}
	if req.MaxOutput != 64 || req.Parallel == nil || *req.Parallel || req.Reasoning.Effort != "high" {
		t.Errorf("Chat options lost: %+v", req)
	}
	if len(req.Tools) != 1 || req.Tools[0].Type != "function" || req.Tools[0].Name != "lookup" {
		t.Errorf("unexpected downstream tools: %+v", req.Tools)
	}
	results := make(map[string]string)
	for _, item := range req.Input {
		if item.Type == "function_call_output" {
			results[item.ID] = item.Output
		}
	}
	if len(results) != 2 || results["call_1"] != "first" || results["call_2"] != "second" {
		t.Errorf("Chat tool result mismatch: %v", results)
	}
}

// Non-text completions still carry a billable terminal response.
func serveChatFixture(w http.ResponseWriter, behavior string) {
	w.Header().Set("Content-Type", "text/event-stream")
	if behavior == "chat-length" {
		body := strings.NewReplacer("MODEL", model, "response.completed", "response.incomplete",
			`"status":"completed","model"`, `"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model"`).Replace(sseBody)
		_, _ = io.WriteString(w, body)
		return
	}
	_, _ = io.WriteString(w, strings.ReplaceAll(strings.SplitN(sseBody, "\n\n", 2)[0], "MODEL", model)+"\n\n")
	var output []string
	for i := range 2 {
		item := fmt.Sprintf(`{"id":"fc_%d","type":"function_call","call_id":"call_%d","name":"lookup","arguments":"{}"}`, i+1, i+1)
		output = append(output, item)
		for _, event := range []string{"response.output_item.added", "response.output_item.done"} {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: "+`{"type":%q,"output_index":%d,"item":%s}`+"\n\n", event, event, i, item)
		}
	}
	_, _ = fmt.Fprintf(w, "event: response.completed\ndata: "+`{"type":"response.completed","response":{"id":"resp_1","model":%q,"status":"completed","output":[%s],"usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`+"\n\n", model, strings.Join(output, ","))
}
