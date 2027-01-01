package feature

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestRuleModelScope(t *testing.T) {
	for _, rule := range []Rule{
		{OnlyModels: []string{"M-1.0", "model:1"}},
		{ExcludeModels: []string{"m-1.0"}},
	} {
		if !rule.Configured() || !rule.AllowsModel("M-1.0") || rule.AllowsModel("m-1.0") || rule.Validate("codex") != nil {
			t.Fatalf("model filtering: %+v", rule)
		}
		var decoded Rule
		data, err := json.Marshal(rule)
		if err != nil || json.Unmarshal(data, &decoded) != nil || !reflect.DeepEqual(rule, decoded) {
			t.Fatalf("model round trip: %+v, %v", decoded, err)
		}
	}
	if (Rule{Match: "used", Policy: "mixed"}).Configured() || !(Rule{}).AllowsModel("new-model") {
		t.Fatal("default rule changed")
	}
	for _, raw := range []string{
		`{"only_models":null}`, `{"exclude_models":[null]}`, `{"only_models":[1]}`,
		`{"only_models":["a"],"only_models":["b"]}`, `{"only_models":["a"],"exclude_models":["b"]}`,
		`{"only_models":["m","m"]}`, `{"exclude_models":["M*"]}`, `{"only_models":[" m"]}`,
		`{"only_models":["family:gpt"]}`, `{"exclude_models":["codex-auto-review"]}`,
	} {
		var r Rule
		if json.Unmarshal([]byte(raw), &r) == nil && r.Validate("codex") == nil {
			t.Errorf("unsafe model rule: %s", raw)
		}
	}
	if (Rule{OnlyModels: []string{strings.Repeat("x", 129)}}).Validate("codex") == nil {
		t.Fatal("accepted oversized model ID")
	}
}

func TestRuleEndpointOptIn(t *testing.T) {
	for _, endpoint := range []string{"images_edits", "images_generations", "responses_compact"} {
		f := Facts{Present: map[string]bool{endpoint: true, "stream": true}}
		only := Rule{Only: []string{"stream"}}
		if !(Rule{}).AllowsOAuth(f) || !only.AllowsOAuth(f) || only.AllowsEndpoint(f) || (Rule{}).AllowsEndpoint(f) {
			t.Fatalf("wrong endpoint policy: %s", endpoint)
		}
		only.Only = append(only.Only, endpoint)
		if !only.AllowsEndpoint(f) {
			t.Fatalf("opt-in failed: %s", endpoint)
		}
		deny := Rule{Exclude: []string{endpoint}}
		if deny.AllowsOAuth(f) {
			t.Fatalf("OAuth exclusion lost: %s", endpoint)
		}
	}
}

func TestRuleOverlapAlternatives(t *testing.T) {
	const astra = "gpt-6.3-astra"
	a := Rule{Routes: []Rule{
		{Only: []string{"alpha_search"}},
		{Exclude: []string{"alpha_search"}, ExcludeModels: []string{astra}},
	}}
	b := Rule{Routes: []Rule{
		{Only: []string{"responses"}, OnlyModels: []string{astra}},
		{Only: []string{"responses_compact"}},
	}}
	if _, ok := Overlap("codex", a, b); ok {
		t.Fatal("combined a model and endpoint from different routes")
	}
	b.Routes[1] = Rule{Only: []string{"responses"}, OnlyModels: []string{"gpt-6-astra"}}
	f, ok := Overlap("codex", a, b)
	i, j, model := OverlapSources(a, b, f)
	if !ok || i != 2 || j != 2 || model != "gpt-6-astra" || !f.Present["responses"] {
		t.Fatalf("wrong conflict: %d, %d, model %s, %+v", i, j, model, f)
	}
	a.Routes = a.Routes[:1]
	if a.OffersGeneration("codex") {
		t.Fatal("advertised a search-only route for conversation")
	}
}

func TestRuleOverlap(t *testing.T) {
	only := func(ids ...string) Rule { return Rule{Only: ids} }
	deny := func(ids ...string) Rule { return Rule{Exclude: ids} }
	used := func(id string) Rule { return Rule{Only: []string{id}, Match: "used"} }
	for _, tc := range []struct {
		name, provider string
		a, b           Rule
		want           bool
	}{
		{"empty defaults", "codex", Rule{}, Rule{}, true},
		{"complement", "codex", Rule{Only: []string{"responses"}, Exclude: []string{"video_read"}}, only("video_read"), false},
		{"partial", "codex", only("alpha_search"), only("responses"), false},
		{"compound", "codex", only("input_audio"), only("input_video"), true},
		{"priority", "codex", Rule{Only: []string{"input_audio"}, Exclude: []string{"video_read"}}, only("input_video"), false},
		{"either feature", "codex", only("input_audio", "input_image"), deny("input_audio"), true},
		{"parent", "codex", deny("video_read"), only("video_read_client"), false},
		{"exact type", "codex", deny("input_audio"), only("content:input_audio"), false},
		{"reverse implied type", "codex", deny("content:input_audio"), only("input_audio"), false},
		{"tool alias", "codex", deny("web_search"), only("tool:web_search_preview_2025_03_11"), false},
		{"function or custom", "codex", only("function:Foo"), deny("function"), true},
		{"exclude both", "codex", only("function:Foo"), deny("function", "custom"), false},
		{"declaration only", "codex", Rule{Exclude: []string{"video_read"}, Match: "used"}, only("video_read"), true},
		{"used only", "codex", Rule{Exclude: []string{"video_read"}, Match: "used"}, used("video_read"), false},
		{"mutually exclusive tier", "codex", only("service_tier_priority"), only("service_tier_flex"), false},
		{"reasoning history", "codex", only("reasoning_effort_low"), only("reasoning_effort_high"), true},
		{"single reasoning field", "codex", Rule{Only: []string{"reasoning_effort_low"}, Exclude: []string{"configuration_update"}}, only("reasoning_effort_high"), false},
		{"standalone search", "codex", deny("alpha_search"), only("alpha_weather"), false},
		{"search input", "codex", only("alpha_weather"), only("input_text"), true},
		{"search no stream", "codex", only("alpha_search"), only("stream"), false},
		{"compact opt in", "codex", Rule{}, only("responses_compact"), false},
		{"compact both", "codex", only("responses_compact"), only("responses_compact", "stream"), true},
		{"images opt in", "codex", only("input_image"), only("images_edits"), false},
		{"images input mandatory", "codex", Rule{Only: []string{"images_edits"}, Exclude: []string{"input_image"}}, only("images_edits"), false},
		{"same endpoint", "anthropic", only("messages"), only("input_image"), true},
		{"exclusive endpoints", "anthropic", only("messages"), only("count_tokens"), false},
		{"declaration-only type", "anthropic", used("tool:custom"), Rule{}, false},
		{"gemini stream", "antigravity", only("generate_content"), only("stream"), false},
		{"gemini function", "antigravity", only("stream_generate_content"), only("function:Foo"), true},
		{"gemini exclusive", "antigravity", only("json_schema"), only("json_object"), false},
		{"permit different models", "codex", Rule{OnlyModels: []string{"a"}}, Rule{OnlyModels: []string{"b"}}, false},
		{"shared model", "codex", Rule{OnlyModels: []string{"a", "b"}}, Rule{OnlyModels: []string{"b"}}, true},
		{"allow and deny", "codex", Rule{OnlyModels: []string{"a"}}, Rule{ExcludeModels: []string{"a"}}, false},
		{"open deny lists", "codex", Rule{ExcludeModels: []string{"a"}}, Rule{ExcludeModels: []string{"b"}}, true},
		{"models by endpoint", "codex", Rule{OnlyModels: []string{"gpt-image-2"}}, Rule{}, false},
		{"image allowed", "codex", Rule{OnlyModels: []string{"gpt-image-2"}, Only: []string{"images_edits"}}, only("images_edits"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.a.Validate(tc.provider) != nil || tc.b.Validate(tc.provider) != nil {
				t.Fatal("invalid test rule")
			}
			f, ok := Overlap(tc.provider, tc.a, tc.b)
			if ok != tc.want {
				t.Fatalf("got conflict %v, want %v: %+v", ok, tc.want, f)
			}
			if _, rev := Overlap(tc.provider, tc.b, tc.a); rev != ok {
				t.Fatal("asymmetric conflict")
			}
			if !ok {
				return
			}
			expanded := Facts{Present: maps.Clone(f.Present), Declared: maps.Clone(f.Declared)}
			expanded.Expand(tc.provider)
			if f.Validate(tc.provider) != nil || !tc.a.AllowsEndpoint(expanded) || !tc.b.AllowsEndpoint(expanded) {
				t.Fatalf("unreproducible witness: %+v", f)
			}
			model := OverlapModel(tc.a, tc.b, f)
			if !tc.a.AllowsModel(model) || !tc.b.AllowsModel(model) {
				t.Fatal("model outside intersection")
			}
		})
	}
}

// Exercise each discriminator contributed by the real extractor. Even when
// a rule excludes every missing fixed feature, the actual request proves that
// the two rules may coexist on an incoming request.
func TestOverlapCoversExtractedFacts(t *testing.T) {
	for _, tc := range []struct{ provider, endpoint, body string }{
		{"codex", "responses", `{"input":[{"type":"input_audio"},{"type":"input_video_reference"},{"type":"custom_tool_call","name":"demo"}],"stream":true,"tools":[{"type":"web_search_preview"},{"type":"mcp","server_label":"Demo"}]}`},
		{"codex", "alpha.search", `{"input":[{"type":"tool_search_output","tools":[{"type":"video_read"}]}],"commands":{"weather":[{}]},"reasoning":{"effort":"high"}}`},
		{"anthropic", "messages", `{"tools":[{"name":"demo"}],"messages":[{"content":[{"type":"image"},{"type":"text"}]}],"thinking":{}}`},
		{"antigravity", "gemini.streamGenerateContent", `{"contents":[{"parts":[{"functionCall":{"name":"Demo"}}]}],"generationConfig":{"responseMimeType":"application/json"}}`},
	} {
		f := extractFixture(t, tc.endpoint, tc.body)
		var exclude, ids []string
		for _, def := range Catalog(tc.provider) {
			if !f.Present[def.ID] && !f.Declared[def.ID] {
				exclude = append(exclude, def.ID)
			}
		}
		for id := range f.Present {
			ids = append(ids, id)
		}
		for id := range f.Declared {
			ids = append(ids, id)
		}
		for i, id := range ids {
			a := Rule{Only: []string{id}, Exclude: exclude}
			b := Rule{Only: []string{ids[(i+1)%len(ids)]}}
			if _, ok := Overlap(tc.provider, a, b); !ok {
				t.Errorf("%s failed for %s + %s: %+v", tc.endpoint, id, b.Only[0], f)
			}
		}
	}
}

func TestRuleOffersGeneration(t *testing.T) {
	for _, tc := range []struct {
		provider string
		rule     Rule
		want     bool
	}{
		{"codex", Rule{Only: []string{"alpha_weather", "responses_compact", "images_generations"}}, false},
		{"codex", Rule{Only: []string{"video_read_client"}, Exclude: []string{"video_read"}}, false},
		{"codex", Rule{Only: []string{"video_read_client"}, Exclude: []string{"tool_choice"}}, true},
		{"anthropic", Rule{Only: []string{"count_tokens"}}, false},
		{"anthropic", Rule{Only: []string{"input_image"}}, true},
		{"antigravity", Rule{Only: []string{"stream"}, Exclude: []string{"stream_generate_content"}}, false},
		{"antigravity", Rule{Exclude: []string{"stream"}}, true},
	} {
		if got := tc.rule.OffersGeneration(tc.provider); got != tc.want {
			t.Errorf("%s eligibility for %+v: got %v, want %v", tc.provider, tc.rule, got, tc.want)
		}
	}
}
