package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestCombinationDraftRouting(t *testing.T) {
	s := &Server{}
	const a, b, c, id = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "cccccccccccccccc", "dddddddddddddddd"
	values := []store.ModelSupplier{
		{ID: a, Models: []string{"m", "m2"}, Enabled: true},
		{ID: b, Models: []string{"m"}, Enabled: true},
		{ID: c, Models: []string{"m"}, Enabled: true, OAuth: true},
	}
	video := feature.Rule{Only: []string{"video_read"}, Policy: "strict", OnlyModels: []string{"m"}}
	plain := feature.Rule{Only: []string{"responses"}, Exclude: []string{"video_read"}}
	in := simulateSupplierInput{MemberIDs: []string{a, b}, Rules: []supplierDraft{{a, &plain}}, ID: b, Rule: &video}
	drafts, err := in.drafts("codex", false, slices.Clone(values))
	if err != nil {
		t.Fatal(err)
	}
	facts := feature.Facts{Present: map[string]bool{"responses": true, "video_read": true}}
	got := s.previewSuppliers("m", facts, drafts, false)
	if len(got) != 2 || got[0].ID != "" || got[0].MatchedID != b || !got[0].Eligible || got[1].Eligible {
		t.Fatalf("draft did not reserve video: %+v", got)
	}
	got = s.previewSuppliers("m2", facts, drafts, false)
	if len(got) != 2 || got[0].Eligible || got[0].MatchedID != "" {
		t.Fatalf("borrowed member model for video: %+v", got)
	}
	for i := range drafts[:2] {
		drafts[i].CombinationID = id
	}
	in.CombinationID = id
	in.Rule = &feature.Rule{Only: []string{"responses"}}
	savedDraft, err := in.drafts("codex", false, drafts)
	if err != nil {
		t.Fatal(err)
	}
	facts = feature.Facts{Present: map[string]bool{"responses": true}}
	got = s.previewSuppliers("m", facts, savedDraft, false)
	if len(got) != 2 || got[0].ID != id || got[0].Eligible || !strings.Contains(got[0].Reason, "多个") {
		t.Fatalf("overlap resolved by order: %+v", got)
	}
	in.Rule = &video
	savedDraft, err = in.drafts("codex", false, savedDraft)
	if err != nil {
		t.Fatal(err)
	}
	if got = s.previewSuppliers("m", facts, savedDraft, false); got[0].MatchedID != a || !got[0].Eligible {
		t.Fatalf("saved member not selectable: %+v", got)
	}
	for _, bad := range []simulateSupplierInput{
		{MemberIDs: []string{a, a}}, {MemberIDs: []string{a, id}},
		{Rules: []supplierDraft{{a, nil}}}, {Rules: []supplierDraft{{a, &plain}, {a, &video}}},
		{Rules: []supplierDraft{{id, &video}}}, {CombinationID: id},
	} {
		if _, err := bad.drafts("codex", false, slices.Clone(values)); err == nil {
			t.Fatalf("bad draft accepted: %+v", bad)
		}
	}
}

func TestOAuthPreviewModelAndFallback(t *testing.T) {
	f := feature.Facts{Present: map[string]bool{"responses": true, "input_audio": true}}
	policy := featurePolicy{}
	primary := feature.Rule{Only: []string{"input_audio"}, Policy: "fallback"}
	policy.include(primary, f)
	if policy.oauth(feature.Rule{}, f) != "fallback" || policy.oauth(primary, f) != "preferred" ||
		policy.oauth(feature.Rule{Exclude: []string{"input_audio"}}, f) != "" {
		t.Fatal("OAuth fallback escaped account restrictions")
	}
	primary.Policy = "strict"
	policy.includeOAuth(primary, f)
	if policy.oauth(feature.Rule{}, f) != "" || policy.oauth(primary, f) != "strict" {
		t.Fatal("OAuth strict rule failed")
	}
	primary.ExcludeModels = []string{"m"}
	for _, oauth := range []bool{true, false} {
		values := []store.ModelSupplier{
			{ID: "a", Models: []string{"m"}, Enabled: true, Rule: primary, OAuth: oauth},
			{ID: "b", Models: []string{"m"}, Enabled: true, OAuth: !oauth},
		}
		got := (&Server{}).previewSuppliers("m", f, values, false)
		if got[0].Eligible || !got[1].Eligible {
			t.Fatalf("denied model reserved a feature: %+v", got)
		}
	}
}

func TestSupplierWebSocketPreview(t *testing.T) {
	s := &Server{}
	in := simulateSupplierInput{Model: "gpt-test", WebSocket: true, Features: []string{"input_audio"}}
	facts, ok := in.facts("codex")
	if !ok || !facts.Present["responses"] || !facts.Present["stream"] {
		t.Fatalf("missing WS facts: %+v", facts)
	}
	for _, provider := range []string{"anthropic", "antigravity"} {
		if _, ok := in.facts(provider); ok {
			t.Fatalf("accepted WS simulation on %s", provider)
		}
	}
	for _, endpoint := range []string{"responses_compact", "alpha_search", "images_generations", "images_edits"} {
		attempt := in
		attempt.Features = []string{endpoint}
		if _, ok := attempt.facts("codex"); ok {
			t.Fatalf("accepted %s with WS", endpoint)
		}
	}
	for _, model := range []string{"gpt-image-2", "claude-test", "gemini-test"} {
		attempt := in
		attempt.Model = model
		if _, ok := attempt.facts("codex"); ok {
			t.Fatalf("accepted %s with WS", model)
		}
	}

	member := store.ModelSupplier{ID: "a", Provider: "codex", BaseURL: "https://supplier.example/v1", Models: []string{in.Model},
		Enabled: true, CombinationID: "combo", CombinationEnabled: true, Rule: feature.Rule{Only: []string{"input_audio"}, Policy: "strict"}}
	sibling := member
	sibling.ID, sibling.ResponsesWSEnabled, sibling.Rule = "b", true, feature.Rule{Exclude: []string{"input_audio"}}
	values := []store.ModelSupplier{member, sibling, {ID: "oauth", Models: []string{in.Model}, Enabled: true, OAuth: true}}
	preview := func() []supplierPreview { return s.previewSuppliers(in.Model, facts, values, true) }
	if got := preview(); len(got) != 2 || got[0].MatchedID != "a" || got[0].Eligible || got[1].Eligible || !strings.Contains(got[0].Reason, "未启用") {
		t.Fatalf("WS capability bypassed a strict member: %+v", got)
	}
	if got := s.previewSuppliers(in.Model, facts, values, false); !got[0].Eligible || got[1].Eligible {
		t.Fatalf("opt-in changed HTTP routing: %+v", got)
	}
	values[0].Rule.Policy = "fallback"
	if got := preview(); got[0].Eligible || !got[1].Eligible || !strings.Contains(got[1].Reason, "兜底") {
		t.Fatalf("lost official fallback: %+v", got)
	}
	values[1].Rule = feature.Rule{}
	if got := preview(); got[0].Eligible || !strings.Contains(got[0].Reason, "多个") {
		t.Fatalf("resolved overlap using WS availability: %+v", got)
	}
	values[1] = sibling
	values[0].ResponsesWSEnabled = true
	if got := preview(); !got[0].Eligible || got[0].MatchedID != "a" {
		t.Fatalf("matching WS member was skipped: %+v", got)
	}
}
