package config

import "slices"

// Aliases are exact wire names in preference order after the canonical ID.
// Price families also group independent models such as Carbon and Carbon High.
var geminiAliases = map[string][]string{
	"gemini-3-flash":          {"gemini-3-flash-preview"},
	"gemini-3.1-flash-lite":   {"gemini-3.1-flash-lite-preview"},
	"gemini-3.1-pro-low":      {"gemini-3.1-pro", "gemini-3.1-pro-preview"},
	"gemini-3.6-flash-high":   {"gemini-3.6-flash"},
	"gemini-3.8-flash-high":   {"gemini-3.8-flash"},
	"gemini-4-hydrogen-xhigh": {"gemini-4-hydrogen"},
	"gemini-4-neon-xhigh":     {"gemini-4-neon"},
}

// GeminiAliases returns a private copy of the aliases for a canonical model.
func GeminiAliases(model string) []string {
	return slices.Clone(geminiAliases[model])
}

// ResolveGeminiModel maps an exact alias to its catalog ID. Callers still
// have to check model availability, permissions and any endpoint constraints.
func ResolveGeminiModel(name string) string {
	for model, aliases := range geminiAliases {
		if slices.Contains(aliases, name) {
			return model
		}
	}
	return name
}
