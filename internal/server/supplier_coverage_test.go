package server

import (
	"slices"
	"testing"

	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

func TestCombinationCoverageShowsCompoundGaps(t *testing.T) {
	const model = "gpt-6.3-astra"
	member := func(id, only, exclude string) store.ModelSupplier {
		return store.ModelSupplier{ID: id, Enabled: true, CombinationID: "combo", CombinationEnabled: true, Models: []string{model},
			Rule: feature.Rule{Only: []string{only}, Exclude: []string{exclude}, Match: "used"}}
	}
	values := []store.ModelSupplier{member("audio", "input_audio", "video_read"), member("video", "video_read", "input_audio")}
	s := &Server{}
	report := s.combinationCoverage("codex", model, "", values)
	if report.Limited {
		t.Fatal("unexpected truncation")
	}
	var found int
	for _, row := range report.Rows {
		in := simulateSupplierInput{Model: model, Features: row.Features, Declared: row.Declared, WebSocket: row.Endpoint == "responses_ws"}
		f, ok := in.facts("codex")
		if !ok || s.previewSuppliers(model, f, values, in.WebSocket)[0] != row.supplierPreview {
			t.Fatalf("cannot reproduce %+v", row)
		}
		if row.Endpoint != "responses" {
			continue
		}
		found++
		audio, video := slices.Contains(row.Features, "input_audio"), slices.Contains(row.Features, "video_read")
		if row.Eligible != (audio != video) || !row.Eligible && len(row.Details) != 2 ||
			row.Eligible && (audio && row.MatchedID != "audio" || video && row.MatchedID != "video") {
			t.Fatalf("unexpected result: %+v", row)
		}
	}
	if found != 6 {
		t.Fatalf("want all audio x (no video, declared video, used video) combinations, got %d", found)
	}
}

func TestCombinationCoverageBudgetAndEndpoints(t *testing.T) {
	const model = "gpt-test"
	var keys []string
	for _, d := range feature.Catalog("codex") {
		keys = append(keys, d.ID)
	}
	v := store.ModelSupplier{ID: "member", Enabled: true, CombinationID: "combo", CombinationEnabled: true, Models: []string{model, "gpt-image-2"}, Rule: feature.Rule{Only: keys}}
	s := &Server{}
	report := s.combinationCoverage("codex", model, "", []store.ModelSupplier{v})
	if !report.Limited || len(report.Rows) > 4*128 {
		t.Fatalf("unexpected budget: %v %d", report.Limited, len(report.Rows))
	}
	endpoints := map[string]bool{}
	for _, row := range report.Rows {
		endpoints[row.Endpoint] = true
		if row.Endpoint == "alpha_search" && slices.Contains(row.Features, "stream") {
			t.Fatal("impossible streaming search request")
		}
	}
	if len(endpoints) != 4 || !endpoints["responses"] || !endpoints["responses_compact"] || !endpoints["alpha_search"] || !endpoints["responses_ws"] {
		t.Fatalf("unexpected endpoints: %v", endpoints)
	}
	report = s.combinationCoverage("codex", "gpt-image-2", "", []store.ModelSupplier{v})
	if report.Limited || len(report.Rows) != 4 {
		t.Fatalf("expected streaming and ordinary requests for both image endpoints: %+v", report.Rows)
	}
}
