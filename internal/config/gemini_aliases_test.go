package config

import (
	"slices"
	"testing"
)

func TestGeminiAliases(t *testing.T) {
	want := map[string][]string{
		"gemini-3-flash":          {"gemini-3-flash-preview"},
		"gemini-3.1-flash-lite":   {"gemini-3.1-flash-lite-preview"},
		"gemini-3.1-pro-low":      {"gemini-3.1-pro", "gemini-3.1-pro-preview"},
		"gemini-3.6-flash-high":   {"gemini-3.6-flash"},
		"gemini-3.8-flash-high":   {"gemini-3.8-flash"},
		"gemini-4-hydrogen-xhigh": {"gemini-4-hydrogen"},
		"gemini-4-neon-xhigh":     {"gemini-4-neon"},
	}
	seen := make(map[string]bool)
	for _, model := range AntigravityModels() {
		aliases := GeminiAliases(model)
		if !slices.Equal(aliases, want[model]) || ResolveGeminiModel(model) != model {
			t.Fatalf("%s: aliases %v, resolved ID %s", model, aliases, ResolveGeminiModel(model))
		}
		for _, alias := range aliases {
			if seen[alias] || IsAntigravityModel(alias) || ResolveGeminiModel(alias) != model || len(GeminiAliases(alias)) != 0 {
				t.Errorf("invalid alias %s for %s", alias, model)
			}
			seen[alias] = true
		}
		if len(aliases) != 0 {
			aliases[0] = "changed"
			if !slices.Equal(GeminiAliases(model), want[model]) {
				t.Fatalf("caller changed aliases for %s", model)
			}
		}
	}
	for _, name := range []string{
		"gemini-3.8-flash-medium", "gemini-3.1-pro-preview-customtools", "gemini-3.7-flash-high",
		"gemini-4-neon-high", "Gemini-4-neon", "gemini-4-neon ", "", "gpt-6-sol",
	} {
		if ResolveGeminiModel(name) != name || len(GeminiAliases(name)) != 0 {
			t.Errorf("unexpected alias resolution for %q", name)
		}
	}
}
