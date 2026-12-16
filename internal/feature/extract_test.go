package feature

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func extractFixture(t *testing.T, endpoint, body string) Facts {
	t.Helper()
	f, err := Extract(endpoint, iotest.OneByteReader(strings.NewReader(body)))
	if err != nil {
		t.Fatal(err)
	}
	provider := "codex"
	switch {
	case strings.HasPrefix(endpoint, "messages"):
		provider = "anthropic"
	case strings.HasPrefix(endpoint, "gemini."):
		provider = "antigravity"
	}
	if err := f.Validate(provider); err != nil {
		t.Fatalf("out of catalog: %+v (%s): %v", f, provider, err)
	}
	return f
}

func checkIDs(t *testing.T, m map[string]bool, ids string) {
	t.Helper()
	want := strings.Fields(ids)
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestExtractSeparatesDeclarationsAndContent(t *testing.T) {
	f := extractFixture(t, "responses", `{
		"input":"Discuss input_audio, video_read, /v1/alpha/search, and \"tools\".",
		"tools":[
			{"type":"namespace","tools":[{"type":"function","name":"run"}],"name":"web"},
			{"type":"function","name":"video_read","parameters":{"type":"object","properties":{"input":{"content":[{"type":"input_audio"}]},"tools":[{"type":"video_read"}],"file_id":"ignored"}}},
			{"name":"foo","type":"custom","format":{"type":"grammar","definition":"web_search"}},
			{"type":"mcp","server_label":"Case_Sensitive"},
			{"type":"NewTool"}
		],
		"metadata":{"tools":[{"type":"video_read"}],"input_audio":{}},
		"commands":{"weather":[{}]},
		"stream":false,"background":false,"store":false,"parallel_tool_calls":false,
		"previous_response_id":null,"conversation":null
	}`)
	checkIDs(t, f.Present, "responses input_text")
	checkIDs(t, f.Declared, "namespace tool:namespace function tool:function function:web.run function:video_read custom tool:custom function:foo grammar mcp tool:mcp mcp:Case_Sensitive tool:newtool")
	if f.Stateful {
		t.Fatal("schema or null fields triggered resource binding")
	}
}

func TestExtractCompactEndpointIsDistinctFromResponses(t *testing.T) {
	f := extractFixture(t, "responses.compact", `{"input":"previous conversation"}`)
	checkIDs(t, f.Present, "responses_compact input_text")
	if f.Present["responses"] {
		t.Fatal("compact endpoint was also classified as ordinary Responses")
	}
	if !slices.Contains(f.SafeIDs(), "responses_compact") {
		t.Fatalf("compact endpoint missing from safe features: %v", f.SafeIDs())
	}
	if (Facts{Present: map[string]bool{"responses": true, "responses_compact": true}}).Validate("codex") == nil {
		t.Fatal("simulator accepted two Codex endpoints in one request")
	}
}

func TestExtractResponsesToolTypes(t *testing.T) {
	for _, typ := range strings.Fields("function file_search computer computer_use_preview web_search mcp code_interpreter clock programmatic_tool_calling image_generation local_shell shell custom namespace tool_search web_search_preview apply_patch video_read") {
		t.Run(typ, func(t *testing.T) {
			f := extractFixture(t, "responses", fmt.Sprintf(`{"tools":[{"type":%q}]}`, typ))
			if !f.Declared[typ] || !f.Declared["tool:"+typ] || f.Present[typ] {
				t.Errorf("incorrect declaration: %+v", f)
			}
		})
	}
	f := extractFixture(t, "responses", `{"tools":[{"type":"web_search_preview_2025_03_11"},{"type":"web_search_2025_08_26"}],"tool_choice":{"type":"function","name":"DoIt"}}`)
	checkIDs(t, f.Present, "responses tool_choice function tool:function function:DoIt")
	checkIDs(t, f.Declared, "web_search web_search_preview tool:web_search_preview_2025_03_11 tool:web_search_2025_08_26")
	f = extractFixture(t, "responses", `{"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"web_search"}]}}`)
	checkIDs(t, f.Present, "responses tool_choice")
	checkIDs(t, f.Declared, "tool:web_search web_search")
}

func TestExtractVideoAndAudio(t *testing.T) {
	f := extractFixture(t, "responses", `{
		"t\u006fols":[{"execution":"server","type":"video_\u0072ead"}],
		"input":[
			{"role":"user","content":[
				{"t\u0079pe":"input_\u0061udio","audio_url":"data:audio/wav;base64,QQ=="},
				{"type":"input_image","image_url":"data:image/png;base64,QQ=="},
				{"type":"input_video_reference","execution":"client","video_id":"local"},
				{"type":"input_file","file_data":"QQ=="},
				{"type":"FutureKind"}
			]}
		]
	}`)
	checkIDs(t, f.Declared, "video_read video_read_server tool:video_read")
	checkIDs(t, f.Present, "responses input_audio input_image input_video video_read video_read_client input_file content:input_audio content:input_image content:input_video_reference content:input_file content:futurekind")
	if f.Stateful {
		t.Error("client video and inline media are portable")
	}
	for _, typ := range []string{"video_read_call", "video_read_call_output", "video_metadata_call", "video_metadata_call_output"} {
		f = extractFixture(t, "responses", fmt.Sprintf(`{"input":[{"type":%q,"execution":"server"}]}`, typ))
		checkIDs(t, f.Present, "responses item:"+typ+" video_read video_read_server")
	}
	for _, typ := range []string{"function_call_output", "custom_tool_call_output"} {
		f = extractFixture(t, "responses", fmt.Sprintf(`{"input":[{"output":[{"type":"input_audio","file_id":"file-xyz"}],"type":%q}]}`, typ))
		if !f.Present["input_audio"] || !f.Stateful || !slices.Equal(f.Resources, []string{"file_id:file-xyz"}) {
			t.Fatalf("missing audio in %s: %+v", typ, f)
		}
	}
}

func TestExtractLiteAndHistory(t *testing.T) {
	f := extractFixture(t, "responses", `{
		"input":[
			{"tools":[{"type":"video_read","execution":"client"}],"type":"additional_tools"},
			{"type":"tool_search_output","tools":[{"type":"function","name":"lookup"}]},
			{"type":"function_call","namespace":"web","name":"run","arguments":"{\"type\":\"input_audio\"}"},
			{"type":"mcp_call","server_label":"MyMCP"},
			{"type":"configuration_update","reasoning":{"effort":"disabled"},"text":{"format":{"type":"json_object"}}},
			{"type":"web_search_call"},{"type":"shell_call_output"},{"type":"unrecognized_call"}]
	}`)
	checkIDs(t, f.Declared, "video_read video_read_client tool:video_read function tool:function function:lookup")
	checkIDs(t, f.Present, `responses additional_tools item:additional_tools tool_search_output item:tool_search_output tool_search
		item:function_call function namespace function:web.run item:mcp_call mcp mcp:MyMCP
		item:configuration_update configuration_update reasoning reasoning_effort reasoning_effort_disabled structured_output json_object
		item:web_search_call web_search item:shell_call_output shell item:unrecognized_call`)
}

func TestExtractRequestControls(t *testing.T) {
	f := extractFixture(t, "responses", `{
		"stream":true,"stream_options":{"reasoning_summary_delivery":"sequential_cutoff"},
		"include":["reasoning.encrypted_content"],"reasoning":{"effort":"max","summary":"auto"},
		"parallel_tool_calls":true,"store":true,"background":true,"tool_choice":"auto",
		"prompt_cache_key":"secret","prompt_cache_retention":"24h","service_tier":"priority",
		"text":{"format":{"type":"json_schema","schema":{"type":"video_read"}}},
		"context_management":[{"type":"compaction","compact_threshold":2000}]
	}`)
	checkIDs(t, f.Present, `responses stream reasoning_summary_delivery reasoning_encrypted_content reasoning reasoning_effort reasoning_effort_max reasoning_summary parallel_tool_calls
		store background tool_choice prompt_cache prompt_cache_key prompt_cache_retention service_tier service_tier_priority structured_output json_schema context_management`)
	if f.Stateful {
		t.Fatal("a cache key is not a server-bound resource")
	}
}

func TestExtractResourceIDs(t *testing.T) {
	f := extractFixture(t, "responses", `{
		"previous_response_id":"resp_\u0031",
		"conversation":{"id":"conv_a"},
		"input":[{"id":"item-1"},{"type":"item_reference","id":"item-2"},
			{"role":"user","content":[{"type":"input_video_reference","file_id":"file-A","execution":"server"},{"type":"input_image","file_id":"file-A"}]}],
		"tools":[{"type":"code_interpreter","container":"cntr_1"},{"type":"file_search","vector_store_ids":["vs_1"]}],
		"prompt":{"id":"pmpt_1"}
	}`)
	if !f.Stateful || !f.Present["file_id"] || !f.Present["item_reference"] || f.PreviousResponseID != "resp_1" ||
		!slices.Equal(f.Resources, []string{"conversation:conv_a", "item_reference:item-1", "item_reference:item-2", "file_id:file-A", "container_id:cntr_1", "vector_store_id:vs_1", "prompt_id:pmpt_1"}) {
		t.Fatalf("invalid bindings: %+v", f)
	}
	data, err := json.Marshal(f)
	if err != nil || string(data) != "{}" {
		t.Fatal("facts leaked to JSON")
	}
	f = extractFixture(t, "responses", `{"conversation":"conv_b","tools":[{"type":"code_interpreter","container":{"type":"auto","file_ids":["file-B"]}}]}`)
	if !slices.Equal(f.Resources, []string{"conversation:conv_b", "file_id:file-B"}) {
		t.Fatalf("missing bindings: %+v", f)
	}
}

func TestExtractAlphaSearch(t *testing.T) {
	f := extractFixture(t, "alpha.search", `{
		"input":"hello", "commands":{"search_query":[{"q":"tools"}],"literature_search_query":[{}],"image_query":[{}],"open":[{}],"click":[{}],"find":[{}],
			"screenshot":[{}],"finance":[{}],"weather":[{}],"sports":[{}],"time":[{}],"unknown":{"type":"input_audio"}},
		"tools":[{"type":"web_search"}]
	}`)
	checkIDs(t, f.Present, `alpha_search input_text alpha_search_query alpha_literature_search_query alpha_image_query alpha_open alpha_click alpha_find
		alpha_screenshot alpha_finance alpha_weather alpha_sports alpha_time`)
	checkIDs(t, f.Declared, "")
	f = extractFixture(t, "alpha.search", `{"commands":{"weather":[],"sports":null},"id":"search"}`)
	checkIDs(t, f.Present, "alpha_search")
}

func TestExtractClaude(t *testing.T) {
	f := extractFixture(t, "messages", `{
		"system":[{"type":"text","cache_control":{"type":"ephemeral"}}], "thinking":{"type":"adaptive"},
		"messages":[{"content":[{"type":"tool_use","name":"lookup","input":{"file_id":"x"}},
			{"type":"tool_result","content":[{"type":"image","source":{"type":"base64","data":"abc"}}]},
			{"type":"document","source":{"type":"file","file_id":"file-d"}}]}],
		"tools":[{"name":"web_search","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}],
		"output_config":{"format":{"type":"json_schema"}},"stream":true
	}`)
	checkIDs(t, f.Present, `messages input_text content:text cache_control thinking function function:lookup content:tool_use content:tool_result content:image input_image
		content:document input_file file_id structured_output json_schema stream`)
	checkIDs(t, f.Declared, "function function:web_search tool:web_search_20250305 web_search")
	if !slices.Equal(f.Resources, []string{"file_id:file-d"}) {
		t.Fatal("tool arguments were interpreted as resources")
	}
	f = extractFixture(t, "messages.count_tokens", `{"messages":[{"content":"hello"}]}`)
	checkIDs(t, f.Present, "count_tokens input_text")
}

func TestExtractGemini(t *testing.T) {
	f := extractFixture(t, "gemini.streamGenerateContent", `{
		"contents":[{"parts":[{"text":"hello"},{"functionCall":{"name":"lookup","args":{"type":"input_audio"}}},{"functionResponse":{"name":"lookup"}}]}],
		"tools":[{"functionDeclarations":[{"name":"lookup"},{"name":"video_read"}]}],
		"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}},
		"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"},"responseMimeType":"application/json","responseSchema":{"type":"object"}}
	}`)
	checkIDs(t, f.Present, "stream_generate_content stream input_text function function:lookup tool_choice thinking structured_output json_schema")
	checkIDs(t, f.Declared, "function function:lookup function:video_read")
	f = extractFixture(t, "gemini.generateContent", `{"generationConfig":{"responseMimeType":"application/json"}}`)
	checkIDs(t, f.Present, "generate_content structured_output json_object")
}

func TestExtractFailsClosed(t *testing.T) {
	for _, raw := range []string{
		``, `null`, `[]`, `{}{}`, `{"tools":[{"type":"video_read"}]}invalid`, `{"tools":[}`, `{"tools":[],}`,
		`{"tools":[{"type":"video_read"}],"t\u006fols":[]}`,
		`{"tools":[{"type":"function","Type":"video_read"}]}`,
		`{"toolſ":[],"tools":[]}`, `{"previous_response_id":["a","b"]}`, `{"tools":[[{"type":"video_read"}]]}`,
		`{"input":[{"content":[{"type":"input_audio","ty\u0070e":"input_text"}]}]}`,
		`{"metadata":{"unrelated":"bad\x"}}`, `{"x":"\uabcx"}`, `{"x":1e+}`,
		`{"stream":true,"other":` + strings.Repeat("[", maxDepth+1) + strings.Repeat("]", maxDepth+1) + "}",
		`{"tools":[{"type":"` + strings.Repeat("x", maxWireWord+1) + `"}]}`,
		`{"previous_response_id":"` + strings.Repeat("x", maxResourceBytes+1) + `"}`,
	} {
		f, err := Extract("responses", strings.NewReader(raw))
		if err == nil || f.Present != nil || f.Declared != nil {
			t.Errorf("accepted ambiguous or malformed input %.100s", raw)
		}
	}
	if _, err := Extract("responses", io.MultiReader(strings.NewReader("{}"), iotest.ErrReader(io.ErrUnexpectedEOF))); err == nil {
		t.Fatal("swallowed read error after object")
	}
}

func largeRequest(size int) io.Reader {
	block := strings.Repeat("A", 32<<10)
	chunks := []io.Reader{strings.NewReader(`{"input":[{"role":"user","content":[{"audio_url":"data:audio/wav;base64,`)}
	for size > 0 {
		n := min(size, len(block))
		chunks = append(chunks, strings.NewReader(block[:n]))
		size -= n
	}
	chunks = append(chunks, strings.NewReader(`","type":"input_audio"}]}],"tools":[{"type":"video_read"}]}`))
	return io.MultiReader(chunks...)
}

func TestExtractLargeBody(t *testing.T) {
	f, err := Extract("responses", largeRequest(16<<20))
	if err != nil || !f.Present["input_audio"] || !f.Declared["video_read"] {
		t.Fatalf("didn't scan past media: %+v %v", f, err)
	}
}

func BenchmarkExtractMedia(b *testing.B) {
	for _, size := range []int{1 << 10, 16 << 20} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			raw, err := io.ReadAll(largeRequest(size))
			if err != nil {
				b.Fatal(err)
			}
			body := string(raw)
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				f, err := Extract("responses", strings.NewReader(body))
				if err != nil || !f.Present["input_audio"] || !f.Declared["video_read"] {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestExtractClaudeToolChoice(t *testing.T) {
	for _, tc := range []struct{ declaration, want string }{
		{`"name":"web_search","type":"web_search_20250305"`, "messages tool_choice web_search"},
		{`"name":"web_search","input_schema":{}`, "messages tool_choice function function:web_search"},
	} {
		f := extractFixture(t, "messages", `{"tool_choice":{"name":"web_search","type":"tool"},"tools":[{`+tc.declaration+`}]}`)
		checkIDs(t, f.Present, tc.want)
	}
	f := extractFixture(t, "messages", `{"tools":[{"type":"web_search_other"}]}`)
	checkIDs(t, f.Declared, "tool:web_search_other")
}

func TestExtractHistoryBudget(t *testing.T) {
	// The budget is per item. Long histories are not held in memory together.
	const part = `{"type":"input_text"}`
	body := `{"input":[` + strings.Repeat(part+",", maxFieldsPerItem) + `{"type":"input_audio"}]}`
	f, err := Extract("responses", strings.NewReader(body))
	if err != nil || !f.Present["input_audio"] {
		t.Fatalf("incomplete history: %v", err)
	}
	body = `{"input":[{"content":[` + strings.Repeat(part+",", maxFieldsPerItem) + part + `]}]}`
	if _, err := Extract("responses", strings.NewReader(body)); err == nil {
		t.Fatal("unbounded nested array")
	}
	var refs []string
	for i := 0; i <= maxResources; i++ {
		refs = append(refs, fmt.Sprintf(`{"type":"item_reference","id":"item-%d"}`, i))
	}
	body = `{"input":[` + strings.Join(refs, ",") + `]}`
	if _, err := Extract("responses", strings.NewReader(body)); err == nil {
		t.Fatal("excess resource IDs silently dropped")
	}
}

func FuzzExtract(f *testing.F) {
	for _, raw := range []string{
		`{"input":[{"type":"input_audio"}]}`,
		`{"tools":[{"type":"\u0076ideo_read","execution":"server"}],"reasoning":{"effort":123}}`,
		`{"input":"audio\/video","x":[1e-3, false, null, {}, ["\u1234"]]}`,
		`{"input":[{"type":"input_audio","type":"text"}]}`,
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 65536 {
			t.Skip()
		}
		got, err := Extract("responses", strings.NewReader(raw))
		one, errOne := Extract("responses", iotest.OneByteReader(strings.NewReader(raw)))
		if (err == nil) != (errOne == nil) || !maps.Equal(got.Present, one.Present) || !maps.Equal(got.Declared, one.Declared) || !slices.Equal(got.Resources, one.Resources) || got.Stateful != one.Stateful || got.PreviousResponseID != one.PreviousResponseID {
			t.Fatal("facts depend on chunking")
		}
		if err == nil && (!json.Valid([]byte(raw)) || got.Validate("codex") != nil) {
			t.Fatal("invalid JSON or unknown feature accepted")
		}
	})
}
