package feature

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

const chatText = `"model":"gpt-test","messages":[{"role":"user","content":"你好"}]`
const chatTool = `{"type":"function","function":{"name":"Run","strict":true,"parameters":{"type":"object","properties":{"X":{},"x":{},"tools":{"type":"input_image"}}}}}`
const chatCall = `{"id":"call-1","type":"function","function":{"name":"Run","arguments":"{}"}}`
const chatHistory = `{"role":"assistant","content":null,"tool_calls":[` + chatCall + `]},`

func TestExtractChat(t *testing.T) {
	tests := []struct {
		name, body, present, declared string
		stream, usage                 bool
	}{
		{"text", `{` + chatText + `,"store":false,"stream":false,"n":1,"max_tokens":16}`,
			"responses input_text", "", false, false},
		{"stream", `{` + chatText + `,"stream_options":{"include_usage":true},"stream":true,"max_completion_tokens":1024,
			"reasoning_effort":"high","service_tier":"priority","response_format":{"type":"json_schema","json_schema":{
			"name":"Result","strict":true,"schema":{"properties":{"stream":true,"web_search":{}}}}}}`,
			"responses input_text stream reasoning reasoning_effort reasoning_effort_high service_tier service_tier_priority structured_output json_schema", "", true, true},
		{"declaration", `{` + chatText + `,"stream":true,"stream_options":{"include_usage":false},"tools":[` + chatTool + `],"tool_choice":"required","parallel_tool_calls":false}`,
			"responses input_text stream tool_choice", "function tool:function function:Run", true, false},
		{"named choice", `{` + chatText + `,"tool_choice":{"type":"function","function":{"name":"Run"}},"tools":[` + chatTool + `],"parallel_tool_calls":true}`,
			"responses input_text function function:Run tool:function tool_choice parallel_tool_calls", "function tool:function function:Run", false, false},
		{"parallel history", `{"model":"gpt-test","messages":[
			{"role":"developer","content":"hello"},{"role":"system","content":[{"type":"text","text":"hello"}]},
			{"role":"assistant","content":"ok","reasoning_content":null,"tool_calls":null,"function_call":null,"refusal":null,"audio":null,"annotations":[]},
			{"role":"assistant","content":null,"tool_calls":[` + chatCall + `,{"id":"call-2","type":"function","function":{"name":"Other","arguments":"{\"type\":\"input_image\"}"}}]},
			{"role":"tool","tool_call_id":"call-2","content":"[{\"x\":1}]"},
			{"role":"tool","tool_call_id":"call-1","content":[{"type":"text","text":"[literal image_url]"}]},
			{"role":"user","content":"stream web_search tools"}]}`,
			"responses input_text item:function_call function function:Run function:Other item:function_call_output", "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, stream, usage, err := ExtractChat(iotest.OneByteReader(strings.NewReader(tc.body)))
			if err != nil || stream != tc.stream || usage != tc.usage || f.Validate("codex") != nil {
				t.Fatalf("unexpected extraction: %+v, stream=%t, usage=%t, err=%v", f, stream, usage, err)
			}
			checkIDs(t, f.Present, tc.present)
			checkIDs(t, f.Declared, tc.declared)
			if strings.Contains(strings.Join(f.SafeIDs(), ","), "Run") {
				t.Fatal("tool name appeared in persistable facts")
			}
		})
	}
}

func TestExtractChatInvalid(t *testing.T) {
	invalid := []string{``, `null`, `{}`, `{` + chatText + `} {}`, `{"model":"gpt-test"}`, `{"model":"gpt-test","messages":{}}`,
		`{"messages":[{"role":"user","content":"x"}]}`, `{"model":"gpt-test","messages":[]}`, `{"model":"gpt-test","messages":[null]}`}
	for _, field := range []string{
		`"stream":true,"str\u0065am":false`, `"Stream":true`, `"stream":1`, `"stream":null`, `"stream":"false"`, `"stream":[]`,
		`"stream_options":{"include_usage":false}`, `"stream":true,"stream_options":{"include_usage":0}`,
		`"stream":true,"stream_options":{"include_usage":true,"include_usage":false}`,
		`"tools":` + chatTool, `"tools":[` + chatTool + `,` + chatTool + `]`, `"tools":[{"type":"web_search"}]`,
		`"tools":[{"type":"function","function":{"name":"bad/name"}}]`, `"tools":[{"type":"function","function":{"name":"Run","parameters":[]}}]`,
		`"tools":[{"type":"function","function":{"name":"Run","parameters":{"x":{"a":1,"a":2}}}}]`,
		`"tool_choice":{"type":"function","function":{"name":"Run"}}`, `"tool_choice":"required"`,
		`"n":2`, `"n":"1"`, `"n":10`, `"n":1.1`, `"store":true`, `"parallel_tool_calls":1`, `"service_tier":"flex"`,
		`"temperature":0`, `"top_p":1`, `"reasoning_effort":"future"`, `"response_format":{"type":"json_object"}`,
		`"max_tokens":15`, `"max_tokens":"16"`, `"max_tokens":999999999999999999999999`, `"max_tokens":17,"max_completion_tokens":20`,
		`"input":"not-chat"`, `"secret-private":"bad"`, `"model":"gpt-test"`, `"messages":[]`,
	} {
		invalid = append(invalid, `{`+chatText+`,`+field+`}`)
	}
	for _, msg := range []string{
		`{"role":"user","content":null}`, `{"role":"unknown","content":"secret-private"}`,
		`{"role":"user","role":"system","content":"hi"}`, `{"role":"user","content":[]}`,
		`{"role":"user","content":"` + string([]byte{0xff}) + `"}`,
		`{"role":"user","content":[{"type":"image_url","image_url":{"url":"bad"}}]}`,
		`{"role":"user","content":[{"type":"text","text":0}]}`, `{"role":"tool","tool_call_id":"x","content":"hi"}`,
		`{"role":"assistant","tool_calls":[` + chatCall + `]}`, `{"role":"assistant","tool_calls":[` + chatCall + `,` + chatCall + `]}`,
		chatHistory + `{"role":"tool","tool_call_id":"wrong","content":"output"}`,
		chatHistory + `{"role":"tool","tool_call_id":"call-1","content":"[{\"type\":\"input_image\",\"file_id\":\"file-x\"}]"}`,
		chatHistory + `{"content":"\n\u005b{\"type\":\"image_url\"}]","role":"tool","tool_call_id":"call-1"}`,
		chatHistory + `{"role":"tool","tool_call_id":"call-1","content":"[{\"type\":\"image_\\u0075rl\"}]"}`,
	} {
		invalid = append(invalid, `{"model":"gpt-test","messages":[`+msg+`]}`)
	}
	for _, body := range invalid {
		f, stream, usage, err := ExtractChat(strings.NewReader(body))
		if err == nil || f.Present != nil || f.Declared != nil || stream || usage {
			t.Errorf("accepted malformed body %.200s or retained partial facts", body)
		} else if strings.Contains(err.Error(), "secret-private") {
			t.Error("error retained request-controlled content")
		}
	}
}

func TestExtractChatLargeTextAndErrors(t *testing.T) {
	body := `{"model":"gpt-test","messages":[{"role":"user","content":"` + strings.Repeat("界", 1<<20) + `"}],"stream":true}`
	f, stream, _, err := ExtractChat(strings.NewReader(body))
	if err != nil || !stream || !f.Present["input_text"] {
		t.Fatalf("large body: %v %v", f, err)
	}
	// Tool results are often serialized arrays. Preserve ordinary arrays at
	// any size while preventing CPA from promoting nested images.
	start := `{"model":"gpt-test","messages":[` + chatHistory + `{"role":"tool","tool_call_id":"call-1","content":"[` + strings.Repeat("23,", 20000)
	if _, err := Extract("chat.completions", strings.NewReader(start+`42]"}]}`)); err != nil {
		t.Fatal("rejected large serialized tool result")
	}
	if _, err := Extract("chat.completions", strings.NewReader(start+`{\"type\":\"input_image\"}]"}]}`)); err == nil {
		t.Fatal("missed image result following a large text prefix")
	}
	for _, param := range []string{"temperature", "top_p"} {
		_, _, _, err = ExtractChat(strings.NewReader(`{` + chatText + `,"` + param + `":0}`))
		if err == nil || !strings.Contains(err.Error(), param) {
			t.Fatalf("missing guidance for %s", param)
		}
	}
	reader := io.MultiReader(strings.NewReader(`{`+chatText+`}`), iotest.ErrReader(errors.New("do not expose")))
	if _, _, _, err := ExtractChat(reader); err != invalidChat {
		t.Fatal("read failure did not return a safe error")
	}
}
