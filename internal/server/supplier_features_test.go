package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestCombinationDraftRouting(t *testing.T) {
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
	got := previewSuppliers("m", facts, drafts)
	if len(got) != 2 || got[0].ID != "" || got[0].MatchedID != b || !got[0].Eligible || got[1].Eligible {
		t.Fatalf("draft did not reserve video: %+v", got)
	}
	got = previewSuppliers("m2", facts, drafts)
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
	got = previewSuppliers("m", facts, savedDraft)
	if len(got) != 2 || got[0].ID != id || got[0].Eligible || !strings.Contains(got[0].Reason, "多个") {
		t.Fatalf("overlap resolved by order: %+v", got)
	}
	in.Rule = &video
	savedDraft, err = in.drafts("codex", false, savedDraft)
	if err != nil {
		t.Fatal(err)
	}
	if got = previewSuppliers("m", facts, savedDraft); got[0].MatchedID != a || !got[0].Eligible {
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
		got := previewSuppliers("m", f, values)
		if got[0].Eligible || !got[1].Eligible {
			t.Fatalf("denied model reserved a feature: %+v", got)
		}
	}
}
