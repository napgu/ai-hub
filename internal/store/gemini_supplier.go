package store

import (
	"encoding/json"
	"slices"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
)

// GeminiModels maps format -> gateway ID -> upstream ID. The union of the
// gateway IDs is ModelSupplier.Models, used for permissions and billing.
type GeminiModels map[string]map[string]string

// ValidFor also checks stored values before interpolating a supplier name
// into an outbound path. A vendor cannot redirect an ID to another model.
func (m GeminiModels) ValidFor(provider string, models []string) bool {
	if m == nil {
		return true
	}
	if provider != UpstreamProviderAntigravity || len(m) == 0 {
		return false
	}
	seen := make(map[string]bool)
	for format, names := range m {
		if (format != feature.GeminiNative && format != feature.GeminiResponses) || names == nil {
			return false
		}
		for id, name := range names {
			if !config.IsAntigravityModel(id) || config.ResolveGeminiModel(name) != id {
				return false
			}
			seen[id] = true
		}
	}
	for _, model := range models {
		if !seen[model] {
			return false
		}
		delete(seen, model)
	}
	return len(seen) == 0
}

func (m GeminiModels) encode(provider string, models []string) (string, error) {
	if m == nil {
		return "{}", nil
	}
	if !m.ValidFor(provider, models) {
		return "", ErrInvalid
	}
	data, err := json.Marshal(m)
	return string(data), err
}

// GeminiModel checks the executor's catalog. Its format rule is evaluated
// separately, including for legacy catalogs that only list exact IDs.
func (s ModelSupplier) GeminiModel(format, canonical string) (string, bool) {
	if len(s.GeminiModels) == 0 {
		return canonical, slices.Contains(s.Models, canonical)
	}
	id, ok := s.GeminiModels[format][canonical]
	return id, ok
}
