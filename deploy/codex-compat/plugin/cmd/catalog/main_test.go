package main

import (
	"encoding/json"
	"testing"
)

func TestSupplementClaudePreservesReleaseDefinitions(t *testing.T) {
	base := []json.RawMessage{
		json.RawMessage(`{"id":"claude-opus-5-5","unknown_field":true}`),
		json.RawMessage(`{"id":"claude-opus-5-6","context_length":2000000}`),
	}
	got, err := supplementClaude(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || string(got[0]) != string(base[0]) || string(got[1]) != string(base[1]) {
		t.Fatalf("unexpected Claude catalog: %s", got)
	}
	var added struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(got[2], &added); err != nil || added.ID != "claude-sonnet-5-6" {
		t.Fatalf("missing Sonnet 5.6: %s", got[2])
	}
	again, err := supplementClaude(got)
	if err != nil || len(again) != len(got) {
		t.Fatalf("already complete catalog changed: %s, %v", again, err)
	}
	if _, err := supplementClaude(nil); err == nil {
		t.Fatal("accepted an empty base catalog")
	}
}
