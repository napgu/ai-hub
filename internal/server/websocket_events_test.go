package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
)

func TestWSEventsCodexPrewarmAndContinuation(t *testing.T) {
	var history wsHistory
	warmup, err := history.prepare([]byte(`{"type":"response.create","model":"gpt-5.4","service_tier":"priority","generate":false,"stream":true,"store":false,"input":[{"role":"developer","content":"private"}],"client_metadata":{"x-codex-turn-metadata":"{}","ws_request_header_x_openai_internal_codex_responses_lite":"true"}}`))
	if err != nil || warmup.generate {
		t.Fatal("warmup", err)
	}
	var result gatewayproxy.Result
	if _, done, err := warmup.observe([]byte(`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`), &result); done || err != nil {
		t.Fatal(done, err)
	}
	history.commit(warmup)
	if history != (wsHistory{}) {
		t.Fatal("accepted unfinished prewarm")
	}
	if _, done, err := warmup.observe([]byte(`{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[],"usage":null}}`), &result); !done || err != nil {
		t.Fatal(done, err)
	}
	history.commit(warmup)
	if history != (wsHistory{model: "gpt-5.4", tier: "priority", responseID: "resp_1"}) {
		t.Fatal("wrong prewarm history")
	}

	turn, err := history.prepare([]byte(`{"type":"response.create","previous_response_id":"resp_1","input":[]}`))
	if err != nil || !turn.generate || turn.previousID != "resp_1" || turn.model != "gpt-5.4" || turn.tier != "priority" {
		t.Fatal("first inference did not inherit warmup", err)
	}
	result = gatewayproxy.Result{}
	for _, event := range []string{
		`{"type":"codex.rate_limits","account_id":"private"}`,
		`{"type":"codex.response.metadata","headers":{"Authorization":"private"}}`,
		`{"type":"response.subscription_usage","data":"private"}`,
		`{"type":"response.metadata","payload":"private"}`,
	} {
		if data, done, err := turn.observe([]byte(event), &result); len(data) > 0 || done || err != nil {
			t.Fatal("leaked private event or broke stream", done, err)
		}
	}
	for _, event := range []string{
		`{"type":"response.created","headers":{"x-codex-gateway-request":"private"},"response":{"id":"resp_2","model":"gpt-5.4","service_tier":"auto","metadata":{"private":1}}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{}","sequence_number":2}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","name":"read","call_id":"call_1","arguments":"{}"}}`,
	} {
		data, done, err := turn.observe([]byte(event), &result)
		if done || err != nil || bytes.Contains(data, []byte("private")) || wsString(wsObject(data)["type"]) != wsString(wsObject([]byte(event))["type"]) {
			t.Fatalf("invalid forwarded event %s, %v", data, err)
		}
	}
	terminal := []byte(`{"type":"response.completed","response":{"id":"resp_2","status":"completed","model":"gpt-5.4","service_tier":"priority","usage":{"input_tokens":20,"output_tokens":4,"total_tokens":24,"input_tokens_details":{"cached_tokens":3,"cache_write_tokens":1},"output_tokens_details":{"reasoning_tokens":2}}}}`)
	data, done, err := turn.observe(terminal, &result)
	if !done || err != nil || len(data) == 0 || result.ResponseID != "resp_2" || result.Model != "gpt-5.4" || result.ServiceTier != "priority" || result.FirstTokenAt.IsZero() ||
		result.Usage != (gatewayproxy.Usage{InputTokens: 20, OutputTokens: 4, CachedTokens: 3, CacheWriteTokensPresent: true, CacheWriteTokens: 1, ReasoningTokens: 2}) {
		t.Fatal("incorrect result", result, err)
	}
	history.commit(turn)
	if _, _, err := turn.observe(terminal, &result); err == nil {
		t.Fatal("second terminal accepted")
	}
	next, err := history.prepare([]byte(`{"type":"response.append","input":[{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`))
	if err != nil || !next.generate || next.previousID != "resp_2" || bytes.Contains(next.body, []byte("private")) {
		t.Fatal("append", err)
	}
	fields := wsObject(next.body)
	if wsString(fields["model"]) != "gpt-5.4" || wsString(fields["service_tier"]) != "priority" || wsString(fields["previous_response_id"]) != "resp_2" ||
		string(fields["stream"]) != "true" || !bytes.Contains(fields["input"], []byte("call_1")) {
		t.Fatal("append omitted required fields")
	}
	full, err := history.prepare([]byte(`{"type":"response.create","model":"gpt-5.4","input":"full history","service_tier":"default","generate":true}`))
	if err != nil || full.previousID != "" || full.tier != "default" || wsObject(full.body)["previous_response_id"] != nil {
		t.Fatal("self-contained request was changed into an append")
	}
}

func TestWSEventsRejectAmbiguousOrUnsupportedRequests(t *testing.T) {
	initial := wsHistory{model: "gpt-5.4", tier: "flex", responseID: "resp_current"}
	for _, raw := range []string{
		`{}`, `[]`, `{"type":"response.create","input":[]}{}`, `{"type":"response.cancel"}`,
		`{"type":"response.create","input":[],"type":"response.append"}`,
		`{"type":"response.create","model":"gpt-5.4","MODEL":"gpt-5.4","input":[]}`,
		`{"type":"response.create","model":"gpt-5.4","\u006dodel":"gpt-5.4","input":[]}`,
		`{"type":"response.create","model":"gpt-other","input":[]}`,
		`{"type":"response.create","input":[],"generate":null}`,
		`{"type":"response.create","input":[],"generate":"false"}`,
		`{"type":"response.create","input":[],"generate":0}`,
		`{"type":"response.create","input":[],"generate":false,"Generate":true}`,
		`{"type":"response.create","input":[],"stream":false}`,
		`{"type":"response.create","input":[],"service_tier":null}`,
		`{"type":"response.create","input":[],"background":true}`,
		`{"type":"response.append","input":null}`,
		`{"type":"response.create","input":[{"type":"compaction_trigger"}]}`,
		`{"type":"response.create","input":[{"role":"user","role":"assistant"}]}`,
		`{"type":"response.create","input":[],"headers":{"X-Codex-Gateway-Request":"forged"}}`,
		`{"type":"response.create","input":[],"route_to_claude":true}`,
		`{"type":"response.create","input":[],"client_metadata":{"X-Codex-Gateway-Affinity":"forged"}}`,
		`{"type":"response.create","input":[],"client_metadata":{"ws_request_header_authorization":"forged"}}`,
		`{"type":"response.create","input":[],"previous_response_id":"resp_stale"}`,
	} {
		history := initial
		if _, err := history.prepare([]byte(raw)); err == nil || history != initial {
			t.Errorf("accepted or mutated state for %s", raw)
		}
	}
	var fresh wsHistory
	for _, model := range []string{"", "gpt-image-2", "claude-test", "gemini-test", "codex-auto-review", "bad model"} {
		if _, err := fresh.prepare(fmt.Appendf(nil, `{"type":"response.create","model":%q,"input":[]}`, model)); err == nil {
			t.Errorf("allowed %q", model)
		}
	}
	for _, raw := range []string{
		`{"type":"response.create","model":"gpt-5.4","input":[],"previous_response_id":"resp_current"}`,
		`{"type":"response.append","model":"gpt-5.4","input":[]}`,
	} {
		if _, err := fresh.prepare([]byte(raw)); !errors.Is(err, wsMissingPrevious) {
			t.Fatal("new socket accepted previous response", err)
		}
	}
}

func TestWSEventsRequireVerifiedTerminalUsage(t *testing.T) {
	for _, usage := range []string{
		`null`, `{}`, `{"input_tokens":1}`, `{"input_tokens":null,"output_tokens":5}`,
		`{"input_tokens":0,"output_tokens":0}`, `{"input_tokens":2,"output_tokens":-1}`,
		`{"input_tokens":"2","output_tokens":3}`, `{"input_tokens":9223372036854775807,"output_tokens":1}`,
		`{"input_tokens":2,"output_tokens":1,"total_tokens":5}`,
		`{"input_tokens":2,"output_tokens":1,"input_tokens_details":{"cached_tokens":3}}`,
		`{"input_tokens":2,"output_tokens":1,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":1}}`,
		`{"input_tokens":2,"output_tokens":1,"output_tokens_details":{"reasoning_tokens":2}}`,
		`{"input_tokens":2,"output_tokens":1,"input_tokens":1}`,
	} {
		turn := wsTurn{generate: true}
		var result gatewayproxy.Result
		raw := fmt.Appendf(nil, `{"type":"response.completed","response":{"id":"resp_1","usage":%s}}`, usage)
		if data, done, err := turn.observe(raw, &result); err == nil || !done || data != nil || result.Usage.Total() != 0 || turn.completed {
			t.Errorf("accepted malformed usage %s", usage)
		}
	}
}

func TestWSEventsRejectInvalidLifecycle(t *testing.T) {
	for _, raw := range []string{
		`not JSON`, `{"type":"response.created","response":{"id":"resp_1"}}`,
		`{"type":"response.completed","response":{"id":"resp_1"}}`,
		`{"type":"response.completed","response":{"id":"resp_other","usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"response.completed","response":{"status":"failed","id":"resp_1","usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"response.done","response":{"id":"resp_1","error":{"message":"private"}}}`,
		`{"type":"response.output_item.done","response_id":"resp_other","item":{}}`,
	} {
		turn := wsTurn{generate: true}
		var result gatewayproxy.Result
		_, _, err := turn.observe([]byte(`{"type":"response.created","response":{"id":"resp_1"}}`), &result)
		if err != nil {
			t.Fatal(err)
		}
		if data, done, err := turn.observe([]byte(raw), &result); !done || err == nil || data != nil || turn.completed {
			t.Error(raw)
		}
	}
	warmup := wsTurn{}
	if _, _, err := warmup.observe([]byte(`{"type":"response.completed","response":{"id":"resp_prewarm_local","usage":{"input_tokens":0,"output_tokens":0}}}`), &gatewayproxy.Result{}); err == nil {
		t.Fatal("accepted a locally synthesized prewarm")
	}
}

func TestWSEventsSanitizeErrorsAndRetainObservedUsage(t *testing.T) {
	for _, kind := range []string{"response.failed", "response.incomplete", "response.cancelled"} {
		turn := wsTurn{generate: true}
		var result gatewayproxy.Result
		data, done, err := turn.observe(fmt.Appendf(nil, `{"type":%q,"response":{"id":"resp_1","error":{"message":"private"},"usage":{"input_tokens":10,"output_tokens":4}}}`, kind), &result)
		if !done || err == nil || data != nil || result.Usage.Total() != 14 || turn.completed || strings.Contains(err.Error(), "private") || bytes.Contains(wsErrorEvent(err), []byte("private")) {
			t.Fatal("failure attribution or redaction", kind, result, err)
		}
	}
	turn := wsTurn{generate: true}
	_, _, err := turn.observe([]byte(`{"type":"error","status":400,"headers":{"Authorization":"private"},"error":{"code":"previous_response_not_found","message":"private"}}`), &gatewayproxy.Result{})
	var event struct {
		Type   string
		Status int
		Error  struct{ Code string }
	}
	if !errors.Is(err, wsMissingPrevious) || json.Unmarshal(wsErrorEvent(err), &event) != nil || event.Type != "error" || event.Status != 400 || event.Error.Code != "previous_response_not_found" {
		t.Fatal("missing retry signal", event, err)
	}
	if bytes.Contains(wsErrorEvent(errors.New("private")), []byte("private")) {
		t.Fatal("transport error leaked")
	}
	for _, supplier := range []bool{false, true} {
		turn := wsTurn{generate: true, supplier: supplier}
		_, _, err := turn.observe([]byte(`{"type":"error","status":426,"error":{"message":"private"}}`), &gatewayproxy.Result{})
		wantUnsupported := !supplier
		if err == nil || errors.Is(err, wsUnsupported) != wantUnsupported || bytes.Contains(wsErrorEvent(err), []byte("private")) {
			t.Fatalf("unexpected transport refusal for supplier=%v: %v", supplier, err)
		}
	}
}

func TestWSEventsPrewarmUsageIsNotAssumedFree(t *testing.T) {
	for _, tc := range []struct {
		fields  string
		charged int64
		invalid bool
	}{
		{`"output":[],"usage":{"input_tokens":0,"output_tokens":0}`, 0, false},
		{`"output":[],"usage":{"input_tokens":2,"output_tokens":0,"account_id":"private","input_tokens_details":{"cached_tokens":1,"internal":"private"}}`, 2, false},
		{`"output":[{"type":"message"}],"usage":null`, 0, true},
		{`"output":[],"usage":{"input_tokens":0}`, 0, true},
	} {
		history := wsHistory{}
		turn, err := history.prepare([]byte(`{"type":"response.create","model":"gpt-5.4","generate":false}`))
		if err != nil {
			t.Fatal(err)
		}
		var result gatewayproxy.Result
		send, done, err := turn.observe(fmt.Appendf(nil, `{"type":"response.done","response":{"id":"resp_warm",%s}}`, tc.fields), &result)
		if !done || (err != nil) != tc.invalid || result.Usage.Total() != tc.charged || bytes.Contains(send, []byte("private")) || !tc.invalid && wsString(wsObject(send)["type"]) != "response.completed" {
			t.Errorf("prewarm result send=%s charged=%d err=%v", send, result.Usage.Total(), err)
		}
	}
}

func TestWSEventsCPAReplaySignal(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"type":"error","error":{"code":"upstream_http_replay_required","status":426}}`, true},
		{`{"type":"error","status":426}`, true},
		{`{"type":"error","status":502,"error":{"message":"upstream requires HTTP replay"}}`, false},
		{`{"type":"error","status":502,"error":{"code":"upstream_websocket_lost"}}`, false},
		{`{"type":"response.completed","response":{"id":"resp_ok","metadata":{"upstream_transport":"https"}}}`, false},
		{`{"type":"error","status":502,"status":426}`, false},
	} {
		got := (socketRead{body: []byte(tc.raw)}).cpaRefusal()
		if (got != nil) != tc.want {
			t.Errorf("unexpected CPA fallback decision for %s: %v", tc.raw, got)
		}
	}
}

func TestWSEventsInterruptAcknowledgementDoesNotFinishGeneration(t *testing.T) {
	turn := wsTurn{generate: true}
	var result gatewayproxy.Result
	for _, event := range []string{
		`{"type":"response.created","response":{"id":"resp_1"}}`,
		`{"type":"response.interrupt.accepted","response_id":"resp_1"}`,
	} {
		if send, done, err := turn.observe([]byte(event), &result); err != nil || done || len(send) == 0 {
			t.Fatalf("sending %s, %t %v", send, done, err)
		}
	}
	if send, done, err := turn.observe([]byte(`{"type":"response.incomplete","response":{"id":"resp_1","incomplete_details":{"reason":"interrupted"},"usage":{"input_tokens":12,"output_tokens":2}}}`), &result); !done || err == nil || send != nil || result.Usage.Total() != 14 {
		t.Fatal("interrupt lost usage or completed normally", err)
	}
}
