package feature

import (
	"maps"
	"slices"
	"strings"
)

// CoverageCases enumerates the combinations that the configured selectors
// distinguish. Unreferenced feature IDs do not need their own dimension.
// Start with the base request, then singles, pairs, etc. Stop at the budget
// rather than silently claiming complete coverage for a large rule set.
func CoverageCases(provider, endpoint, format string, selectors []string, limit int) ([]Facts, bool) {
	base := Facts{GeminiFormat: format, Present: map[string]bool{endpoint: true}, Declared: map[string]bool{}}
	if endpoint == "responses_ws" {
		base.Present = map[string]bool{"responses": true, "stream": true}
	}
	base.Expand(provider)
	type variant struct {
		Facts
		next int
	}
	var variants []variant
	endpoints := Endpoints(provider)
	for i, id := range selectors {
		if base.Present[id] || slices.Contains(endpoints, id) {
			continue
		}
		if base.ImagesEndpoint() != "" && id != "stream" || strings.HasPrefix(id, "alpha_") && endpoint != "alpha_search" {
			continue
		}
		// As in the simulator, declared and actually used tools are separate
		// facts. Discard impossible triggers (e.g. streaming Alpha Search).
		declarable, _ := lookup(provider, id)
		for _, declared := range []bool{false, true} {
			if declared && !declarable || len(triggerSources(provider, id, declared, endpoint == "alpha_search")) == 0 {
				continue
			}
			f := Facts{Present: map[string]bool{}, Declared: map[string]bool{}}
			if declared {
				f.Declared[id] = true
			} else {
				f.Present[id] = true
			}
			f.Expand(provider)
			variants = append(variants, variant{f, i + 1})
		}
		// Once there are more single-feature cases than the budget the
		// rest cannot be reached. Do not allocate their combinations.
		if len(variants) > limit {
			break
		}
	}
	cases := []Facts{base}
	next := []int{0}
	// Multiple selectors can imply one another. Count each normalized
	// request once and keep the first (shortest) representation.
	seen := map[string]bool{}
	for i := 0; i < len(cases); i++ {
		for _, v := range variants {
			if v.next <= next[i] {
				continue
			}
			f := Facts{GeminiFormat: format, Present: maps.Clone(cases[i].Present), Declared: maps.Clone(cases[i].Declared)}
			maps.Copy(f.Present, v.Present)
			maps.Copy(f.Declared, v.Declared)
			if !compatibleTriggers(provider, f) || f.Validate(provider) != nil {
				continue
			}
			key := strings.Join(slices.Sorted(maps.Keys(f.Present)), " ") + "|" + strings.Join(slices.Sorted(maps.Keys(f.Declared)), " ")
			if seen[key] {
				continue
			}
			if len(cases) >= limit {
				return cases, true
			}
			seen[key] = true
			cases, next = append(cases, f), append(next, v.next)
		}
	}
	return cases, len(variants) > limit
}
