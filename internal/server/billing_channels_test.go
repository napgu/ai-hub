package server

import (
	"encoding/json"
	"testing"
)

func TestDecodeChannelAccessRequiresCompletePolicy(t *testing.T) {
	if access, err := decodeChannelAccess(nil, nil, nil, nil); err != nil || access != nil {
		t.Fatal("legacy request must preserve the current access policy")
	}
	visibility := "selected"
	if _, err := decodeChannelAccess(&visibility, nil, []string{}, []json.RawMessage{}); err == nil {
		t.Fatal("a missing list must not revoke every grant")
	}
	if access, err := decodeChannelAccess(&visibility, []string{}, []string{}, []json.RawMessage{}); err != nil || access == nil || access.Visibility != "selected" {
		t.Fatal("an explicit empty private list must be accepted")
	}
	visibility = "public"
	for _, invalid := range []string{
		`{"user_id":"u","gpt":"0.7","gpt":"1.4"}`,
		`{"user_id":"u","gpt":1.5}`,
		`{"user_id":"u","gpt":null,"claude":"1.4"}`,
		`{"user_id":"u","gpt":"1","Gpt":"2"}`,
		`{"user_id":"u","gpt":"1","gemini":""}`,
	} {
		if _, err := decodeChannelAccess(&visibility, []string{}, []string{}, []json.RawMessage{json.RawMessage(invalid)}); err == nil {
			t.Errorf("accepted ambiguous price entry %s", invalid)
		}
	}
}
