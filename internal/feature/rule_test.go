package feature

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRouteAlternativesWireFormat(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"only":["alpha_search"]}`,
		`{"routes":[{"only":["alpha_search"]},{"exclude":["alpha_search"],"exclude_models":["gpt-6.3-astra"]}]}`,
	} {
		var r Rule
		if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Validate("codex") != nil || r.Configured() != (raw != "{}") {
			t.Fatalf("bad config for %s: %+v, %v", raw, r, err)
		}
		if got, err := json.Marshal(r); err != nil || string(got) != raw {
			t.Fatalf("failed to preserve shape: %s -> %s: %v", raw, got, err)
		}
		if r.Routes == nil && len(r.Rules()) != 1 {
			t.Fatal("legacy rule must give one complete alternative")
		}
	}
	for _, raw := range []string{
		`{"routes":null}`, `{"routes":[]}`, `{"routes":{}}`, `{"routes":[null]}`,
		`{"routes":[{}],"only":[]}`, `{"routes":[{}],"policy":"mixed"}`, `{"routes":[{"routes":[{}]}]}`,
		`{"routes":[{},{"only":null}]}`, `{"routes":[{},{"onyl":["responses"]}]}`,
		`{"routes":[{},{"only":["messages"]}]}`, `{"routes":[{},{"policy":"strict"}]}`,
		`{"routes":[{"only":[],"only":["responses"]}]}`,
		`{"routes":[` + strings.Repeat("{},", MaxRoutes) + `{}]}`,
	} {
		var r Rule
		if json.Unmarshal([]byte(raw), &r) == nil && r.Validate("codex") == nil {
			t.Errorf("bad alternative accepted: %s", raw)
		}
	}
	if err := (Rule{Routes: make([]Rule, MaxRoutes)}).Validate("codex"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Rule{
		{Routes: []Rule{}}, {Routes: []Rule{{Routes: []Rule{{}}}}}, {Routes: []Rule{{}}, Match: "used"},
		{Routes: make([]Rule, MaxRoutes+1)},
	} {
		if r.Validate("codex") == nil {
			t.Errorf("invalid programmatic rule accepted: %+v", r)
		}
	}
}

func TestRouteAlternativesRequireCompleteRequest(t *testing.T) {
	limited := Rule{Routes: []Rule{
		{Only: []string{"responses_compact", "images_edits"}, OnlyModels: []string{"gpt-6-astra", "gpt-image-2"}},
		{Only: []string{"stream", "input_image"}},
	}}
	compact := Facts{Present: map[string]bool{"responses_compact": true, "input_image": true}}
	edit := ImagesFacts("images.edits", true)
	if !limited.AllowsRequest("gpt-6-astra", compact, false) || limited.AllowsRequest("gpt-6.3-astra", compact, false) ||
		!limited.AllowsRequest("gpt-image-2", edit, false) || limited.AllowsRequest("gpt-image-1", edit, false) {
		t.Fatal("borrowed explicit endpoint or model access across routes")
	}
	if !limited.AllowsRequest("gpt-6.3-astra", compact, true) || !limited.AllowsRequest("gpt-image-1", edit, true) {
		t.Fatal("OAuth inherited API key endpoint gating")
	}
}

func TestRuleComplementarySuppliers(t *testing.T) {
	features := []string{"video_read", "input_audio", "alpha_search"}
	basic, special := Rule{Exclude: features}, Rule{Only: features, Policy: "strict"}
	for _, tc := range []struct {
		name string
		f    Facts
		hits []string
	}{
		{"none", Facts{}, nil},
		{"text", Facts{Present: map[string]bool{"responses": true, "input_text": true}}, nil},
		{"search tool", Facts{Declared: map[string]bool{"web_search": true}}, nil},
		{"named function", Facts{Declared: map[string]bool{"function:video_read": true}}, nil},
		{"video declaration", Facts{Declared: map[string]bool{"video_read": true}}, features[:1]},
		{"combined", Facts{Present: map[string]bool{"input_audio": true, "input_text": true, "video_read": true}}, features[:2]},
		{"search request", Facts{Present: map[string]bool{"alpha_search": true}}, features[2:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !(Rule{}).Allows(tc.f) || basic.Allows(tc.f) != (len(tc.hits) == 0) ||
				special.Allows(tc.f) != (len(tc.hits) > 0) || !slices.Equal(special.Hits(tc.f), tc.hits) {
				t.Fatalf("basic=%t special=%t hits=%v", basic.Allows(tc.f), special.Allows(tc.f), special.Hits(tc.f))
			}
		})
	}
}

func TestImagesRequireIndependentEndpointOptIn(t *testing.T) {
	gen := Rule{Only: []string{"images_generations"}}
	edit := Rule{Only: []string{"images_edits"}}
	hosted := Rule{Only: []string{"image_generation"}}
	shared := Rule{Only: []string{"input_image", "stream"}, Policy: "strict"}
	for _, tc := range []struct {
		endpoint, id, raw string
		rule              Rule
	}{
		{"images.generations", "images_generations", `{"prompt":"image_generation","stream":true}`, gen},
		{"images.edits", "images_edits", `{"prompt":"images_generations","images":[{"image_url":"data:image/png;base64,YQ=="}],"stream":true}`, edit},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			if tc.rule.Validate("codex") != nil || tc.rule.Validate("anthropic") == nil || tc.rule.Validate("antigravity") == nil {
				t.Fatal("image endpoints must be exclusive to the Codex catalog")
			}
			f := extractFixture(t, tc.endpoint, tc.raw)
			sim := Facts{Present: map[string]bool{tc.id: true, "stream": true}, Declared: map[string]bool{}}
			sim.Expand("codex")
			if !reflect.DeepEqual(f, sim) || !reflect.DeepEqual(f, ImagesFacts(tc.endpoint, true)) ||
				f.ImagesEndpoint() != tc.id || !slices.Contains(f.SafeIDs(), tc.id) {
				t.Fatalf("routing facts diverged: %+v, simulator %+v", f, sim)
			}
			if !tc.rule.Allows(f) || gen.Allows(f) == edit.Allows(f) || (Rule{}).Allows(f) ||
				hosted.Allows(f) || shared.Allows(f) || len(shared.Hits(f)) > 0 {
				t.Fatalf("image request incorrectly eligible or protected: %+v", f)
			}
			restricted := Rule{Only: tc.rule.Only, Exclude: []string{"stream"}}
			if restricted.Allows(f) || !restricted.Allows(ImagesFacts(tc.endpoint, false)) {
				t.Fatal("image stream exclusion ignored")
			}
		})
	}
	response := extractFixture(t, "responses", `{"tools":[{"type":"image_generation"}]}`)
	if gen.Allows(response) || edit.Allows(response) || !hosted.Allows(response) {
		t.Fatal("Responses image tool matched a standalone Images endpoint")
	}
	for _, invalid := range []Facts{
		{Present: map[string]bool{"images_generations": true, "images_edits": true}},
		{Present: map[string]bool{"images_edits": true, "responses": true}},
		{Present: map[string]bool{"images_generations": true, "input_image": true}},
		{Present: map[string]bool{"images_edits": true}, Declared: map[string]bool{"image_generation": true}},
	} {
		if invalid.Validate("codex") == nil {
			t.Fatalf("accepted incompatible images simulation: %+v", invalid)
		}
	}
}

func TestRuleExclusionAndDeclaration(t *testing.T) {
	r := Rule{Only: []string{"video_read"}, Exclude: []string{"web_search"}, Match: "declared", Policy: "fallback"}
	f := Facts{Present: map[string]bool{"video_read": true}, Declared: map[string]bool{"web_search": true}}
	if !r.Excludes(f) || r.Allows(f) || !slices.Equal(r.Hits(f), r.Only) {
		t.Fatal("exclusion must win without hiding the only-list hit")
	}
	r.Match = "used"
	if r.Excludes(f) || !r.Allows(f) {
		t.Fatal("unused declarations must not exclude")
	}
	f.Present["web_search"] = true
	if r.Allows(f) {
		t.Fatal("active tool must exclude")
	}
	f = Facts{Declared: map[string]bool{"video_read": true}}
	if r.Allows(f) || len(r.Hits(f)) != 0 {
		t.Fatal("declaring a tool does not prove use")
	}
	r.Only = []string{"function:Web.run"}
	if r.Allows(Facts{Present: map[string]bool{"function:web.run": true}}) ||
		!r.Allows(Facts{Present: map[string]bool{"function:Web.run": true}}) {
		t.Fatal("named functions require an exact match")
	}
}

func TestRuleJSON(t *testing.T) {
	var r Rule
	if data, err := json.Marshal(r); err != nil || string(data) != "{}" {
		t.Fatalf("zero rule = %s, %v", data, err)
	}
	want := Rule{Only: []string{"alpha_search"}, Exclude: []string{"alpha_finance"}, Match: "used", Policy: "strict"}
	data, err := json.Marshal(want)
	if err != nil || json.Unmarshal(data, &r) != nil || !reflect.DeepEqual(r, want) {
		t.Fatalf("round trip = %+v, %s, %v", r, data, err)
	}
	for _, raw := range []string{
		"null", "[]", `{"Only":[]}`, `{"excludes":[]}`, `{"match":null}`, `{"policy":null}`, `{"policy":123}`,
		`{"only":null}`, `{"exclude":[null]}`, `{"only":"input_audio"}`, `{"only":["video_read"],"only":[]}`,
	} {
		if json.Unmarshal([]byte(raw), &r) == nil || !reflect.DeepEqual(r, want) {
			t.Errorf("malformed rule accepted or replaced valid rule: %s", raw)
		}
	}
	if err := json.Unmarshal([]byte("{}"), &r); err != nil || !reflect.DeepEqual(r, Rule{}) {
		t.Fatalf("explicit reset failed: %+v, %v", r, err)
	}
}

func TestRuleValidation(t *testing.T) {
	for _, r := range []Rule{
		{}, {Match: "declared", Policy: "mixed"}, {Match: "used", Exclude: []string{"video_read"}},
		{Policy: "strict", Only: []string{"input_audio"}}, {Policy: "fallback", Only: []string{"function:web.run"}},
	} {
		if err := r.Validate("codex"); err != nil {
			t.Errorf("rule %+v: %v", r, err)
		}
	}
	for _, r := range []Rule{
		{Match: "use"}, {Policy: "prefer"}, {Policy: "strict"}, {Policy: "fallback", Exclude: []string{"input_file"}},
		{Only: []string{"video_read", "video_read"}}, {Exclude: []string{"alpha_search", "alpha_search"}},
		{Only: []string{"video_read"}, Exclude: []string{"video_read"}}, {Only: []string{"messages"}},
		{Only: []string{"unknown"}}, {Exclude: []string{"content:*"}}, {Only: []string{"tool:invalid name"}},
	} {
		if r.Validate("codex") == nil {
			t.Errorf("invalid rule accepted: %+v", r)
		}
	}
	if (Rule{}).Validate("unrecognized") == nil {
		t.Fatal("unknown provider accepted")
	}
	var limit Rule
	for i := range MaxRuleIDs {
		limit.Only = append(limit.Only, fmt.Sprintf("function:f%d", i))
	}
	if err := limit.Validate("codex"); err != nil {
		t.Fatal(err)
	}
	limit.Exclude = []string{"input_file"}
	if limit.Validate("codex") == nil {
		t.Fatal("limit not applied to combined rule size")
	}
}

func TestFeatureCatalog(t *testing.T) {
	for _, provider := range []string{"codex", "anthropic", "antigravity"} {
		defs := Catalog(provider)
		if len(defs) == 0 {
			t.Fatalf("%s has no features", provider)
		}
		seen := make(map[string]bool)
		for _, d := range defs {
			if seen[d.ID] || d.Label == "" || d.Group == "" || !IsFixed(d.ID) || !ValidID(provider, d.ID) {
				t.Errorf("%s invalid definition: %+v", provider, d)
			}
			seen[d.ID] = true
			if ((Facts{Declared: map[string]bool{d.ID: true}}).Validate(provider) == nil) != d.Declared {
				t.Errorf("%s declaration support inconsistent for %s", provider, d.ID)
			}
		}
		defs[0] = Definition{}
		if Catalog(provider)[0].ID == "" {
			t.Fatal("catalog mutated by caller")
		}
	}
	for _, id := range []string{"function:Web.run", "mcp:Project_2", "tool:remote_search", "content:audio-v2", "item:custom_call", "function:" + strings.Repeat("x", 128)} {
		if !ValidID("codex", id) || IsFixed(id) {
			t.Errorf("invalid classification of %s", id)
		}
	}
	for _, id := range []string{"", "tool:", "function:...", "tool:Foo", "mcp:user/key", "tool:a:b", "function:" + strings.Repeat("x", 129)} {
		if ValidID("codex", id) {
			t.Errorf("invalid ID allowed: %q", id)
		}
	}
	if ValidID("antigravity", "mcp:server") || ValidID("anthropic", "item:tool") ||
		ValidID("anthropic", "alpha_search") || ValidID("unknown", "function:tool") || !ValidID("antigravity", "function:tool") {
		t.Fatal("provider validation failed")
	}
}

func TestFactsValidationAndSafeIDs(t *testing.T) {
	f := Facts{
		Present:  map[string]bool{"video_read": true, "input_audio": true, "function:PrivateTool": true, "stream": false},
		Declared: map[string]bool{"video_read": true, "web_search": true, "mcp:PrivateServer": true},
	}
	if err := f.Validate("codex"); err != nil {
		t.Fatal(err)
	}
	f.Present["unknown"] = true
	if got := f.SafeIDs(); !slices.Equal(got, []string{"input_audio", "video_read", "web_search"}) {
		t.Fatalf("unsafe, duplicate or missing feature IDs: %v", got)
	}
	for _, invalid := range []Facts{
		f, {Declared: map[string]bool{"alpha_search": true}}, {Declared: map[string]bool{"content:thing": true}},
		{Present: map[string]bool{"alpha_search": true, "responses": true}},
		{Present: map[string]bool{"alpha_open": true, "responses": true}},
	} {
		if invalid.Validate("codex") == nil {
			t.Errorf("invalid simulation accepted: %+v", invalid)
		}
	}
}

func TestExpandSimulatorFacts(t *testing.T) {
	f := Facts{
		Present:  map[string]bool{"alpha_weather": true, "reasoning_effort_max": true, "input_video": true},
		Declared: map[string]bool{"web_search_preview": true, "function:web.run": true, "mcp:Files": true},
	}
	f.Expand("codex")
	if err := f.Validate("codex"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha_search", "video_read", "reasoning_effort", "reasoning"} {
		if !f.Present[id] {
			t.Errorf("missing %s", id)
		}
	}
	for _, id := range []string{"web_search", "function", "mcp"} {
		if !f.Declared[id] || f.Present[id] {
			t.Errorf("expected only a declaration for %s", id)
		}
	}
	if f.Declared["alpha_search"] {
		t.Fatal("named function implied an independent search request")
	}
}

func TestExpandMatchesWireDiscriminators(t *testing.T) {
	for _, tc := range []struct {
		name, provider, endpoint, body, present, declared string
	}{
		{"named custom", "codex", "responses", `{"tools":[{"type":"custom","name":"video_read","format":{"type":"grammar"}}]}`,
			"responses", "tool:custom grammar function:video_read"},
		{"custom and function", "codex", "responses", `{"tools":[{"type":"custom","name":"video_read"},{"type":"function","name":"web_search"}]}`,
			"responses", "tool:custom function:video_read tool:function function:web_search"},
		{"aliases and history", "codex", "responses", `{"input":[{"type":"web_search_call"},{"type":"custom_tool_call","name":"run"}],"tools":[{"type":"web_search_preview_2025_03_11"},{"type":"computer_use_preview"}]}`,
			"responses item:web_search_call item:custom_tool_call function:run", "tool:web_search_preview_2025_03_11 tool:computer_use_preview"},
		{"media and future types", "codex", "responses", `{"input":[{"content":[{"type":"input_audio"},{"type":"input_video_reference"},{"type":"future"}]}],"tools":[{"type":"next"}]}`,
			"responses content:input_audio content:input_video_reference content:future", "tool:next"},
		{"Claude native custom", "anthropic", "messages", `{"messages":[{"content":[{"type":"image"}]}],"tools":[{"type":"custom","name":"Hello"},{"type":"web_search_20250305"}]}`,
			"messages content:image", "tool:custom function:Hello tool:web_search_20250305"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := extractFixture(t, tc.endpoint, tc.body)
			f := Facts{Present: map[string]bool{}, Declared: map[string]bool{}}
			for _, id := range strings.Fields(tc.present) {
				f.Present[id] = true
			}
			for _, id := range strings.Fields(tc.declared) {
				f.Declared[id] = true
			}
			f.Expand(tc.provider)
			if err := f.Validate(tc.provider); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(f, want) {
				t.Fatalf("simulated facts %+v differ from request %+v", f, want)
			}
		})
	}
}
