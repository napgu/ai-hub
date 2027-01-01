package feature

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/cpaprotocol"
)

const (
	MaxRuleIDs      = 128
	MaxRoutes       = 16
	GeminiNative    = "native"
	GeminiResponses = "responses"
)

var modelID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// Rule's zero value preserves the supplier's existing eligibility. Policy
// affects selection between eligible accounts and is applied by the scheduler.
type Rule struct {
	// Routes is an alternative to the original single-rule fields. Keep the
	// JSON object envelope for old rows and reject nested or mixed shapes.
	Routes        []Rule   `json:"routes,omitempty"`
	GeminiFormats []string `json:"gemini_formats,omitempty"`
	Only          []string `json:"only,omitempty"`
	Exclude       []string `json:"exclude,omitempty"`
	OnlyModels    []string `json:"only_models,omitempty"`
	ExcludeModels []string `json:"exclude_models,omitempty"`
	Match         string   `json:"match,omitempty"`
	Policy        string   `json:"policy,omitempty"`
}

// Rules returns the complete alternatives in display order. A legacy object
// (including {}) is exactly one route. Never merge predicates across routes.
func (r Rule) Rules() []Rule {
	if r.Routes != nil {
		return r.Routes
	}
	return []Rule{r}
}

// AllowsRequest requires one alternative to satisfy both the resolved model
// and the request facts. Account capabilities and policy are separate checks.
func (r Rule) AllowsRequest(model string, f Facts, oauth bool) bool {
	for _, route := range r.Rules() {
		if route.AllowsModel(model) && (oauth && route.AllowsOAuth(f) || !oauth && route.AllowsEndpoint(f)) {
			return true
		}
	}
	return false
}

// Configured reports whether the rule narrows the default route. Merely
// saving the default matching mode or policy must not change request parsing.
func (r Rule) Configured() bool {
	for _, route := range r.Rules() {
		if route.GeminiFormats != nil || len(route.Only)+len(route.Exclude)+len(route.OnlyModels)+len(route.ExcludeModels) != 0 {
			return true
		}
	}
	return false
}

func validGeminiFormat(format string) bool {
	return format == GeminiNative || format == GeminiResponses
}

// AllowsGeminiFormat gates the original client format independently of
// feature matches. Legacy keys serve only native requests. CPA already
// accepted both formats for OAuth accounts before this rule existed.
func (r Rule) AllowsGeminiFormat(format string, oauth bool) bool {
	if r.Routes != nil || !validGeminiFormat(format) {
		return false
	}
	if r.GeminiFormats == nil {
		return oauth || format == GeminiNative
	}
	return slices.Contains(r.GeminiFormats, format)
}

// AllowsModel filters the resolved target model on a single route. A wrapper
// cannot be checked separately for model and feature eligibility.
func (r Rule) AllowsModel(model string) bool {
	return r.Routes == nil && (len(r.OnlyModels) == 0 || slices.Contains(r.OnlyModels, model)) &&
		!slices.Contains(r.ExcludeModels, model)
}

// A misspelled or null field must not silently remove a routing restriction.
// The provider-specific validation step is shared by writes and dispatch.
func (r *Rule) UnmarshalJSON(data []byte) error {
	return r.decode(data, true)
}

func (r *Rule) decode(data []byte, allowRoutes bool) error {
	// The database default is by far the most common rule on existing
	// installations. Avoid allocating a decoder per unrestricted candidate.
	if string(data) == "{}" {
		*r = Rule{}
		return nil
	}
	fields, err := cpaprotocol.Object(data)
	if err != nil {
		return err
	}
	if raw, ok := fields["routes"]; ok {
		var items []json.RawMessage
		if !allowRoutes || len(fields) != 1 || json.Unmarshal(raw, &items) != nil || len(items) == 0 || len(items) > MaxRoutes {
			return errors.New("invalid supplier routes")
		}
		routes := make([]Rule, len(items))
		for i, item := range items {
			if err := routes[i].decode(item, false); err != nil {
				return err
			}
		}
		*r = Rule{Routes: routes}
		return nil
	}
	for name, raw := range fields {
		switch name {
		case "only", "exclude", "only_models", "exclude_models", "match", "policy", "gemini_formats":
			if string(raw) == "null" {
				return errors.New("null supplier routing field")
			}
		default:
			return errors.New("unknown supplier routing field")
		}
	}
	type wire Rule
	var next wire
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	if slices.Contains(next.Only, "") || slices.Contains(next.Exclude, "") ||
		slices.Contains(next.OnlyModels, "") || slices.Contains(next.ExcludeModels, "") {
		return errors.New("empty supplier feature ID")
	}
	*r = Rule(next)
	return nil
}

func (r Rule) Validate(provider string) error {
	if definitions[provider] == nil {
		return errors.New("不支持该供应商协议")
	}
	if r.Routes != nil {
		if len(r.Routes) == 0 || len(r.Routes) > MaxRoutes || r.GeminiFormats != nil ||
			r.Only != nil || r.Exclude != nil || r.OnlyModels != nil || r.ExcludeModels != nil || r.Match != "" || r.Policy != "" {
			return errors.New("功能路由列表无效")
		}
		for _, route := range r.Routes {
			if route.Routes != nil {
				return errors.New("功能路由不能嵌套")
			}
			if err := route.Validate(provider); err != nil {
				return err
			}
		}
		return nil
	}
	if r.GeminiFormats != nil {
		if provider != "antigravity" || len(r.GeminiFormats) < 1 || len(r.GeminiFormats) > 2 {
			return errors.New("请选择有效的 Gemini 请求格式")
		}
		for i, format := range r.GeminiFormats {
			if !validGeminiFormat(format) || slices.Contains(r.GeminiFormats[:i], format) {
				return errors.New("Gemini 请求格式无效或重复")
			}
		}
	}
	switch r.Match {
	case "", "declared", "used":
	default:
		return errors.New("请选择有效的功能匹配方式")
	}
	switch r.Policy {
	case "", "mixed":
	case "strict", "fallback":
		if len(r.Only) == 0 {
			return errors.New("请先选择至少一项只接受的功能")
		}
	default:
		return errors.New("请选择有效的功能分流策略")
	}
	if len(r.Only)+len(r.Exclude) > MaxRuleIDs {
		return errors.New("功能规则合计不能超过 128 项")
	}
	if len(r.OnlyModels) > 0 && len(r.ExcludeModels) > 0 {
		return errors.New("模型仅允许与禁止不能同时设置")
	}
	if len(r.OnlyModels)+len(r.ExcludeModels) > MaxRuleIDs {
		return errors.New("模型规则不能超过 128 项")
	}
	models := make(map[string]bool, len(r.OnlyModels)+len(r.ExcludeModels))
	for _, list := range [][]string{r.OnlyModels, r.ExcludeModels} {
		for _, model := range list {
			if !modelID.MatchString(model) || config.ModelFamilyOf(model) == "" || models[model] {
				return errors.New("模型名称无效或重复")
			}
			models[model] = true
		}
	}
	seen := make(map[string]bool, len(r.Only)+len(r.Exclude))
	for _, ids := range [][]string{r.Only, r.Exclude} {
		for _, id := range ids {
			if !ValidID(provider, id) {
				return errors.New("功能标识无效或不适用于当前协议")
			}
			if seen[id] {
				return errors.New("功能不能重复选择或同时列入只接受和排除")
			}
			seen[id] = true
		}
	}
	return nil
}

// Expand fills in the broader categories implied by individual simulator
// choices. Keep declarations separate from uses, just as Extract does. Do
// not infer a built-in tool from an arbitrary function name.
func (f *Facts) Expand(provider string) {
	for i, ids := range []map[string]bool{f.Present, f.Declared} {
		// Resolve exact types first so parent classification is independent
		// of map iteration order. The type alone is a partial wire value.
		f.expandTypes(provider, ids, i == 1)
		for id, enabled := range ids {
			if !enabled {
				continue
			}
			switch id {
			case "video_read_client", "video_read_server", "input_video":
				ids["video_read"] = true
			case "web_search_preview":
				ids["web_search"] = true
			case "computer_use_preview":
				ids["computer"] = true
			case "tool_search_output":
				ids["tool_search"] = true
			case "grammar":
				ids["custom"] = true
			case "prompt_cache_key", "prompt_cache_retention":
				ids["prompt_cache"] = true
			case "service_tier_priority", "service_tier_flex":
				ids["service_tier"] = true
			case "reasoning_summary", "reasoning_effort":
				ids["reasoning"] = true
			case "json_schema", "json_object":
				ids["structured_output"] = true
			case "stream_generate_content":
				ids["stream"] = true
			case "images_edits":
				ids["input_image"] = true
			default:
				switch {
				case strings.HasPrefix(id, "reasoning_effort_"):
					ids["reasoning_effort"], ids["reasoning"] = true, true
				case strings.HasPrefix(id, "alpha_"):
					ids["alpha_search"] = true
				case strings.HasPrefix(id, "mcp:"):
					ids["mcp"] = true
				case strings.HasPrefix(id, "function:") && !ids["custom"] && !ids["grammar"]:
					// A named custom tool and a named function share the
					// function: selector. If both are needed, specify both.
					ids["function"] = true
				}
			}
		}
	}
}

// Apply the same protocol-specific discriminators as Extract. Unknown types
// remain exact selectors. A simulator cannot infer an execution mode, a name
// or the presence of a file from these discriminators alone.
func (f Facts) expandTypes(provider string, ids map[string]bool, declared bool) {
	x := extractor{Facts: f}
	for id, enabled := range ids {
		prefix, typ, ok := strings.Cut(id, ":")
		if !ok || !enabled || !validSuffix(typ) {
			continue
		}
		v := value{fields: map[string]value{"type": {kind: '"', word: typ}}}
		switch prefix {
		case "tool":
			switch provider {
			case "codex":
				x.tool(v, ids, "")
			case "anthropic":
				x.claudeTool(v, ids)
			}
		case "content":
			if declared {
				continue
			}
			switch provider {
			case "codex":
				x.part(v)
			case "anthropic":
				x.claudePart(v)
			}
		case "item":
			if !declared && provider == "codex" {
				x.item(v)
			}
		}
	}
}

// Validate checks manually supplied facts for the route simulator. A missing
// endpoint is allowed so the caller can infer the protocol's default.
func (f Facts) Validate(provider string) error {
	if definitions[provider] == nil {
		return errors.New("不支持该供应商协议")
	}
	if f.GeminiFormat != "" && (provider != "antigravity" || !validGeminiFormat(f.GeminiFormat)) {
		return errors.New("无效的 Gemini 请求格式")
	}
	var endpoint string
	var searchCommand bool
	for id, present := range f.Present {
		if !ValidID(provider, id) {
			return errors.New("功能标识无效或不适用于当前协议")
		}
		if !present {
			continue
		}
		switch id {
		case "responses", "responses_compact", "alpha_search", "images_generations", "images_edits", "messages", "count_tokens", "generate_content", "stream_generate_content":
			if endpoint != "" {
				return errors.New("每次模拟只能使用一个接口")
			}
			endpoint = id
		default:
			searchCommand = searchCommand || strings.HasPrefix(id, "alpha_")
		}
	}
	if searchCommand && endpoint != "" && endpoint != "alpha_search" {
		return errors.New("独立搜索命令只能用于 Alpha Search 接口")
	}
	if f.ImagesEndpoint() != "" {
		if len(f.Declared) > 0 {
			return errors.New("Images 接口不支持工具声明")
		}
		for id, present := range f.Present {
			if present && id != endpoint && id != "stream" && !(endpoint == "images_edits" && id == "input_image") {
				return errors.New("功能不适用于该 Images 接口")
			}
		}
	}
	for id := range f.Declared {
		if declarable, ok := lookup(provider, id); !ok || !declarable {
			return errors.New("工具声明包含无效的功能标识")
		}
	}
	return nil
}

// ImagesEndpoint returns the fixed route ID, distinct from the image_generation
// hosted tool available on ordinary Responses requests.
func (f Facts) ImagesEndpoint() string {
	if f.Present["images_generations"] {
		return "images_generations"
	}
	if f.Present["images_edits"] {
		return "images_edits"
	}
	return ""
}

// A shared feature such as stream cannot confer a transport capability.
func (r Rule) acceptsEndpoint(f Facts, oauth bool) bool {
	if r.Routes != nil || f.GeminiFormat != "" && !r.AllowsGeminiFormat(f.GeminiFormat, oauth) {
		return false
	}
	id := f.ImagesEndpoint()
	return oauth || id == "" || slices.Contains(r.Only, id)
}

func (r Rule) matches(f Facts, id string) bool {
	return f.Present[id] || (r.Match != "used" && f.Declared[id])
}

// Excludes gives the simulator the same rejection reason as live dispatch.
func (r Rule) Excludes(f Facts) bool {
	for _, id := range r.Exclude {
		if r.matches(f, id) {
			return true
		}
	}
	return false
}

// AllowsEndpoint is the API Key supplier predicate. Compact, like Images,
// requires an explicit endpoint opt-in even when other features match.
func (r Rule) AllowsEndpoint(f Facts) bool {
	return (!f.Present["responses_compact"] || slices.Contains(r.Only, "responses_compact")) && r.Allows(f)
}

// Allows applies API key opt-ins, exclusions, and finally any only-list.
func (r Rule) Allows(f Facts) bool {
	return r.acceptsEndpoint(f, false) && r.allowsFeatures(f)
}

// AllowsOAuth retains the capabilities advertised by CPA for official
// accounts. Only API Key suppliers require explicit Compact and Images opt-in.
func (r Rule) AllowsOAuth(f Facts) bool {
	return r.acceptsEndpoint(f, true) && r.allowsFeatures(f)
}

func (r Rule) allowsFeatures(f Facts) bool {
	if r.Excludes(f) {
		return false
	}
	for _, id := range r.Only {
		if r.matches(f, id) {
			return true
		}
	}
	return len(r.Only) == 0
}

// Hits reports the features covered by a supplier's only-list, in rule order.
// A strict policy may still cover a request that this supplier must exclude.
func (r Rule) Hits(f Facts) []string {
	return r.hits(f, false)
}

// OAuthHits reports protected features without API Key endpoint gating.
func (r Rule) OAuthHits(f Facts) []string {
	return r.hits(f, true)
}

func (r Rule) hits(f Facts, oauth bool) []string {
	if !r.acceptsEndpoint(f, oauth) {
		return nil
	}
	var result []string
	for _, id := range r.Only {
		if r.matches(f, id) {
			result = append(result, id)
		}
	}
	return result
}
