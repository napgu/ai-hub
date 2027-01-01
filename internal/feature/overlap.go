package feature

import (
	"maps"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
)

// OffersGeneration checks whether any ordinary generation request can
// satisfy this rule. To check a particular model, call it on the same
// alternative as AllowsModel, just as at dispatch.
// Compact, search, token counting and Images have independent endpoints.
func (r Rule) OffersGeneration(provider string) bool {
	if r.Routes != nil {
		return slices.ContainsFunc(r.Routes, func(route Rule) bool { return route.OffersGeneration(provider) })
	}
	switch provider {
	case "codex":
		return r.offers(provider, "responses")
	case "anthropic":
		return r.offers(provider, "messages")
	case "antigravity":
		return r.offers(provider, "generate_content") || r.offers(provider, "stream_generate_content")
	default:
		return false
	}
}

func (r Rule) offers(provider, endpoint string) bool {
	if len(r.Only)+len(r.Exclude) == 0 {
		return true
	}
	f := Facts{Present: map[string]bool{endpoint: true}, Declared: map[string]bool{}}
	f.Expand(provider)
	if r.Excludes(f) {
		return false
	}
	if r.AllowsEndpoint(f) {
		return true
	}
	for _, id := range r.Only {
		one := Rule{Only: []string{id}, Exclude: r.Exclude, Match: r.Match}
		if len(triggers(provider, f, one, Rule{})) != 0 {
			return true
		}
	}
	return false
}

// Overlap returns a reproducible conflict between two validated API Key
// suppliers. Alternatives on one credential may overlap. Different members
// must be disjoint across every pair of alternatives, regardless of current
// model discovery or transient availability.
func Overlap(provider string, a, b Rule) (Facts, bool) {
	for _, left := range a.Rules() {
		for _, right := range b.Rules() {
			if f, ok := overlap(provider, left, right); ok {
				return f, true
			}
		}
	}
	return Facts{}, false
}

// Only is a disjunction and exclusions are monotone. For each endpoint it
// suffices to take one positive trigger from each rule (none for an empty
// Only), close their implications and check the joint request. There is no
// need to enumerate subsets of the catalog or guess common request shapes.
func overlap(provider string, a, b Rule) (Facts, bool) {
	var format string
	if provider == "antigravity" {
		// The two formats share the same normalized generation features.
		// A single common format suffices for a conflict witness.
		for _, candidate := range []string{GeminiNative, GeminiResponses} {
			if a.AllowsGeminiFormat(candidate, false) && b.AllowsGeminiFormat(candidate, false) {
				format = candidate
				break
			}
		}
		if format == "" {
			return Facts{}, false
		}
	}
	for _, endpoint := range Endpoints(provider) {
		base := Facts{GeminiFormat: format, Present: map[string]bool{endpoint: true}, Declared: map[string]bool{}}
		base.Expand(provider)
		if _, ok := commonModel(a, b, base); !ok || a.Excludes(base) || b.Excludes(base) {
			continue
		}
		if a.AllowsEndpoint(base) && b.AllowsEndpoint(base) {
			return base, true
		}
		// These endpoints must themselves be on both Only lists.
		if endpoint == "responses_compact" || base.ImagesEndpoint() != "" {
			continue
		}
		left := triggers(provider, base, a, b)
		if len(left) == 0 {
			continue
		}
		right := triggers(provider, base, b, a)
		for _, l := range left {
			for _, r := range right {
				f := Facts{GeminiFormat: format, Present: maps.Clone(l.Present), Declared: maps.Clone(l.Declared)}
				maps.Copy(f.Present, r.Present)
				maps.Copy(f.Declared, r.Declared)
				if !compatibleTriggers(provider, f) {
					continue
				}
				if a.AllowsEndpoint(f) && b.AllowsEndpoint(f) {
					return f, true
				}
			}
		}
	}
	return Facts{}, false
}

// A pricing matrix without token-priced models exposes just the finite
// Images registry, independent of any supplier's discovered catalog.
var imageModelNames = (config.UsagePricing{SchemaVersion: config.PricingSchemaV2}).ManageableModelNames()

// OverlapModel is empty when the conflict can occur on arbitrary non-image
// models outside the two deny lists.
func OverlapModel(a, b Rule, f Facts) string {
	_, _, model := OverlapSources(a, b, f)
	return model
}

// OverlapSources identifies one-based rule numbers and a model witnessing
// the conflict. Always check the endpoint and the model on the same pair.
func OverlapSources(a, b Rule, f Facts) (int, int, string) {
	for i, left := range a.Rules() {
		if !left.AllowsEndpoint(f) {
			continue
		}
		for j, right := range b.Rules() {
			if model, ok := commonModel(left, right, f); ok && right.AllowsEndpoint(f) {
				return i + 1, j + 1, model
			}
		}
	}
	return 0, 0, ""
}

func commonModel(a, b Rule, f Facts) (string, bool) {
	images := f.ImagesEndpoint() != ""
	models := a.OnlyModels
	if len(models) == 0 {
		models = b.OnlyModels
	}
	if len(models) == 0 {
		if !images {
			return "", true
		}
		models = imageModelNames
	}
	for _, model := range models {
		if config.IsImageModel(model) == images && a.AllowsModel(model) && b.AllowsModel(model) {
			return model, true
		}
	}
	return "", false
}

func triggers(provider string, base Facts, rule, other Rule) []Facts {
	if rule.AllowsEndpoint(base) {
		return []Facts{base}
	}
	var result []Facts
	for _, id := range rule.Only {
		declarable, _ := lookup(provider, id)
		for _, declared := range []bool{false, true} {
			if declared && (!declarable || rule.Match == "used") {
				continue
			}
			for _, implies := range triggerSources(provider, id, declared, base.Present["alpha_search"]) {
				f := Facts{GeminiFormat: base.GeminiFormat, Present: maps.Clone(base.Present), Declared: map[string]bool{}}
				target := f.Present
				if declared {
					target = f.Declared
					// Alpha Search only sees tools declared in the input history.
					if f.Present["alpha_search"] {
						key := "additional_tools"
						if slices.Contains(rule.Exclude, key) || slices.Contains(other.Exclude, key) ||
							slices.Contains(rule.Exclude, "item:"+key) || slices.Contains(other.Exclude, "item:"+key) {
							key = "tool_search_output"
						}
						f.Present["item:"+key] = true
					}
				}
				target[id] = true
				for _, parent := range strings.Fields(implies) {
					target[parent] = true
				}
				f.Expand(provider)
				if !declared {
					for name := range target {
						if strings.HasPrefix(name, "tool:") {
							target["tool_choice"] = true
							break
						}
					}
				}
				if f.Validate(provider) == nil && compatibleTriggers(provider, f) && !rule.Excludes(f) && !other.Excludes(f) {
					result = append(result, f)
				}
			}
		}
	}
	return result
}

// Each string describes an alternative source of the requested feature.
// Expand resolves exact type selectors and their parents in the same way as
// the simulator. Account for other required wire facts here, including a
// named Codex selector that can be either a function or a custom tool.
func triggerSources(provider, id string, declared, search bool) []string {
	if strings.HasPrefix(id, "function:") {
		id = "function"
		if provider == "codex" {
			return append(triggerSources(provider, id, declared, search), triggerSources(provider, "custom", declared, search)...)
		}
	} else if strings.HasPrefix(id, "mcp:") {
		id = "mcp"
	}
	switch provider {
	case "anthropic":
		if !declared {
			if strings.HasPrefix(id, "tool:") {
				return nil // Claude tool_choice identifies a name, not a type.
			}
			switch id {
			case "input_image":
				return []string{"content:image"}
			case "input_file":
				return []string{"content:document"}
			case "function":
				return []string{"content:tool_use", "content:tool_result", "tool_choice"}
			case "mcp":
				return []string{"content:mcp_tool_use", "content:mcp_tool_result"}
			case "structured_output":
				return []string{"json_schema"}
			}
		}
	case "antigravity":
		if id == "structured_output" {
			return []string{"json_object", "json_schema"}
		}
	case "codex":
		if search {
			switch id {
			case "stream", "tool_choice", "parallel_tool_calls", "store", "background", "context_management",
				"prompt_cache_key", "prompt_cache_retention", "previous_response_id", "conversation",
				"service_tier", "service_tier_priority", "service_tier_flex", "reasoning_summary_delivery":
				return nil
			case "structured_output":
				return []string{"item:configuration_update json_schema", "item:configuration_update json_object"}
			case "json_schema", "json_object":
				return []string{"item:configuration_update"}
			case "reasoning_encrypted_content":
				return []string{"item:reasoning"}
			}
		}
		switch id {
		case "structured_output":
			return []string{"json_schema", "json_object"}
		case "input_file", "input_audio", "input_image":
			return []string{"content:" + id}
		case "input_video":
			return []string{"content:input_video", "content:input_video_reference"}
		case "item_reference", "additional_tools", "configuration_update", "tool_search_output":
			return []string{"item:" + id}
		case "grammar":
			return []string{"tool:custom"}
		case "function", "custom":
			options := []string{"tool:" + id}
			if !declared {
				call := "item:function_call"
				if id == "custom" {
					call = "item:custom_tool_call"
				}
				options = append(options, call, call+"_output")
			}
			return options
		case "mcp":
			if !declared {
				return []string{"tool:mcp", "item:mcp_call", "item:mcp_list_tools", "item:mcp_approval_request", "item:mcp_approval_response"}
			}
		case "video_read", "video_read_server", "video_read_client":
			if declared {
				return []string{"tool:video_read"}
			}
			return []string{"tool:video_read", "item:video_read_call", "item:video_read_call_output", "item:video_metadata_call", "item:video_metadata_call_output", "content:input_video", "content:input_video_reference"}
		case "web_search_preview":
			return []string{"tool:web_search_preview", "tool:web_search_preview_2025_03_11"}
		case "web_search":
			options := []string{"tool:web_search", "tool:web_search_2025_08_26", "tool:web_search_preview", "tool:web_search_preview_2025_03_11"}
			if !declared {
				options = append(options, "item:web_search_call")
			}
			return options
		case "computer_use_preview":
			return []string{"tool:computer_use_preview"}
		case "computer":
			options := []string{"tool:computer", "tool:computer_use", "tool:computer_use_preview"}
			if !declared {
				options = append(options, "item:computer_call", "item:computer_call_output")
			}
			return options
		case "code_interpreter", "image_generation", "file_search", "clock", "tool_search", "apply_patch", "shell", "local_shell":
			options := []string{"tool:" + id}
			if !declared {
				options = append(options, "item:"+id+"_call")
				switch id {
				case "clock", "apply_patch", "shell", "local_shell":
					options = append(options, "item:"+id+"_call_output")
				case "tool_search":
					options = append(options, "item:tool_search_output")
				}
			}
			return options
		}
		if declared && !strings.HasPrefix(id, "tool:") {
			return []string{"tool:" + id}
		}
	}
	return []string{""}
}

func compatibleTriggers(provider string, f Facts) bool {
	p := f.Present
	if p["generate_content"] && p["stream"] || p["service_tier_priority"] && p["service_tier_flex"] ||
		p["alpha_search"] && p["tool_choice"] {
		return false
	}
	if provider == "antigravity" {
		return !(p["json_schema"] && p["json_object"])
	}
	// A second structured output or reasoning setting can occur in the
	// input history even though the top-level fields are single-valued.
	if provider == "codex" {
		choices, efforts := 0, 0
		for key := range p {
			if strings.HasPrefix(key, "reasoning_effort_") {
				efforts++
			}
			if strings.HasPrefix(key, "tool:") {
				choices++
			}
		}
		if efforts > 1 || p["json_schema"] && p["json_object"] {
			p["item:configuration_update"], p["configuration_update"] = true, true
		}
		if choices > 1 {
			p["tool:namespace"], p["namespace"] = true, true
		}
	}
	return true
}
