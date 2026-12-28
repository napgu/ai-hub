package feature

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestGeminiFormatRule(t *testing.T) {
	for _, raw := range []string{
		`{"gemini_formats":null}`, `{"gemini_formats":[]}`, `{"gemini_formats":["responses","responses"]}`,
		`{"gemini_formats":["native",null]}`, `{"gemini_formats":["chat"]}`, `{"gemini_formats":"native"}`,
		`{"gemini_formats":["native"],"gemini_formats":["responses"]}`,
	} {
		var r Rule
		if json.Unmarshal([]byte(raw), &r) == nil && r.Validate("antigravity") == nil {
			t.Errorf("accepted malformed format restriction %s", raw)
		}
	}
	for _, tc := range []struct {
		formats                                        []string
		native, responses, oauthNative, oauthResponses bool
	}{
		{nil, true, false, true, true},
		{[]string{GeminiNative}, true, false, true, false},
		{[]string{GeminiResponses}, false, true, false, true},
		{[]string{GeminiNative, GeminiResponses}, true, true, true, true},
	} {
		r := Rule{GeminiFormats: tc.formats}
		if r.Configured() != (tc.formats != nil) || r.Validate("antigravity") != nil ||
			(tc.formats != nil && (r.Validate("codex") == nil || r.Validate("anthropic") == nil)) {
			t.Fatalf("invalid format rule validation: %+v", r)
		}
		raw, err := json.Marshal(r)
		var saved Rule
		if err != nil || json.Unmarshal(raw, &saved) != nil || !slices.Equal(saved.GeminiFormats, tc.formats) {
			t.Fatalf("format rule round trip: %s", raw)
		}
		saved.Only = []string{"stream"}
		f := Facts{Present: map[string]bool{"stream": true, "stream_generate_content": true}}
		for _, wire := range []struct {
			format     string
			key, oauth bool
		}{
			{GeminiNative, tc.native, tc.oauthNative}, {GeminiResponses, tc.responses, tc.oauthResponses},
		} {
			f.GeminiFormat = wire.format
			if saved.AllowsEndpoint(f) != wire.key || saved.AllowsOAuth(f) != wire.oauth ||
				(len(saved.Hits(f)) > 0) != wire.key || (len(saved.OAuthHits(f)) > 0) != wire.oauth {
				t.Fatalf("stream bypassed format filter on %q: %s", f.GeminiFormat, raw)
			}
		}
	}
}

func TestGeminiFormatOverlap(t *testing.T) {
	native := Rule{Only: []string{"stream"}}
	responses := Rule{GeminiFormats: []string{GeminiResponses}, Only: []string{"thinking"}}
	if _, ok := Overlap("antigravity", native, responses); ok {
		t.Fatal("disjoint formats cannot overlap on a compound request")
	}
	both := Rule{GeminiFormats: []string{GeminiNative, GeminiResponses}, Only: []string{"stream"}}
	f, ok := Overlap("antigravity", both, responses)
	if !ok || f.GeminiFormat != GeminiResponses || !both.AllowsEndpoint(f) || !responses.AllowsEndpoint(f) {
		t.Fatalf("lost common format in conflict witness: %+v", f)
	}
	if !responses.OffersGeneration("antigravity") {
		t.Fatal("a Responses-only rule must still contribute to the shared catalog")
	}
}
