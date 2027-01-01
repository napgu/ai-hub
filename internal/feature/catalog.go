// Package feature describes request capabilities for API key supplier routing.
package feature

import (
	"slices"
	"strings"
)

// Definition identifies a feature supported by a gateway request parser.
// Declared means the feature can occur in a tool declaration alone.
type Definition struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Group    string `json:"group"`
	Declared bool   `json:"declared"`
}

// Endpoints lists the mutually exclusive native interfaces normalized by
// the request parser. Transports such as WebSocket use their HTTP facts.
func Endpoints(provider string) []string {
	switch provider {
	case "codex":
		return []string{"responses", "responses_compact", "alpha_search", "images_generations", "images_edits"}
	case "anthropic":
		return []string{"messages", "count_tokens"}
	case "antigravity":
		return []string{"generate_content", "stream_generate_content"}
	}
	return nil
}

// These lists describe the native supplier routes, independent of the larger
// set of endpoints implemented by CPA. Labels can change without changing IDs.
var catalogs = map[string][]Definition{
	"codex": {
		{"responses", "Responses 对话", "接口", false},
		{"responses_compact", "Responses 上下文压缩", "接口", false},
		{"alpha_search", "Alpha Search 独立联网搜索", "接口", false},
		{"images_generations", "Images 文生图", "接口", false},
		{"images_edits", "Images 图片编辑", "接口", false},

		{"input_text", "文本输入", "输入", false},
		{"input_image", "图片输入", "输入", false},
		{"input_file", "文件输入", "输入", false},
		{"input_audio", "音频输入", "输入", false},
		{"input_video", "视频输入", "输入", false},
		{"file_id", "已上传的文件 ID", "输入", false},

		{"video_read", "视频读取", "工具", true},
		{"video_read_client", "客户端读取视频", "工具", true},
		{"video_read_server", "服务端读取视频", "工具", true},
		{"web_search", "网页搜索（含预览版）", "工具", true},
		{"web_search_preview", "网页搜索预览版", "工具", true},
		{"file_search", "文件搜索", "工具", true},
		{"image_generation", "Responses 图片生成工具", "工具", true},
		{"code_interpreter", "代码解释器", "工具", true},
		{"computer", "计算机操作", "工具", true},
		{"computer_use_preview", "计算机操作预览版", "工具", true},
		{"mcp", "MCP 工具", "工具", true},
		{"clock", "时钟", "工具", true},
		{"local_shell", "本地 Shell", "工具", true},
		{"shell", "Shell", "工具", true},
		{"apply_patch", "应用补丁", "工具", true},
		{"function", "函数调用", "工具", true},
		{"custom", "自定义工具", "工具", true},
		{"grammar", "自定义工具语法约束", "工具", true},
		{"namespace", "工具命名空间", "工具", true},
		{"tool_search", "工具搜索", "工具", true},
		{"programmatic_tool_calling", "编程式工具调用", "工具", true},
		{"additional_tools", "追加工具声明", "工具", false},
		{"tool_search_output", "工具搜索结果", "工具", false},
		{"configuration_update", "更新会话配置", "工具", false},
		{"tool_choice", "指定工具选择策略", "工具", false},
		{"parallel_tool_calls", "并行工具调用", "工具", false},

		{"alpha_search_query", "网页搜索", "Alpha Search 命令", false},
		{"alpha_literature_search_query", "文献搜索", "Alpha Search 命令", false},
		{"alpha_image_query", "图片搜索", "Alpha Search 命令", false},
		{"alpha_open", "打开网页", "Alpha Search 命令", false},
		{"alpha_click", "点击链接", "Alpha Search 命令", false},
		{"alpha_find", "页内查找", "Alpha Search 命令", false},
		{"alpha_screenshot", "页面截图", "Alpha Search 命令", false},
		{"alpha_finance", "金融行情", "Alpha Search 命令", false},
		{"alpha_weather", "天气查询", "Alpha Search 命令", false},
		{"alpha_sports", "体育赛事", "Alpha Search 命令", false},
		{"alpha_time", "时间查询", "Alpha Search 命令", false},

		{"stream", "流式响应", "输出", false},
		{"structured_output", "结构化输出", "输出", false},
		{"json_schema", "JSON Schema 输出", "输出", false},
		{"json_object", "JSON 对象输出", "输出", false},
		{"reasoning", "推理配置", "推理", false},
		{"reasoning_summary", "推理摘要", "推理", false},
		{"reasoning_summary_delivery", "推理摘要流式传输设置", "推理", false},
		{"reasoning_encrypted_content", "包含加密推理内容", "推理", false},
		{"reasoning_effort", "指定推理强度", "推理", false},
		{"reasoning_effort_disabled", "推理强度 disabled", "推理", false},
		{"reasoning_effort_none", "推理强度 none", "推理", false},
		{"reasoning_effort_minimal", "推理强度 minimal", "推理", false},
		{"reasoning_effort_low", "推理强度 low", "推理", false},
		{"reasoning_effort_medium", "推理强度 medium", "推理", false},
		{"reasoning_effort_high", "推理强度 high", "推理", false},
		{"reasoning_effort_xhigh", "推理强度 xhigh", "推理", false},
		{"reasoning_effort_max", "推理强度 max", "推理", false},
		{"reasoning_effort_auto", "推理强度 auto", "推理", false},

		{"previous_response_id", "续接上次响应", "会话与缓存", false},
		{"conversation", "引用会话", "会话与缓存", false},
		{"item_reference", "引用历史条目", "会话与缓存", false},
		{"context_management", "上下文管理", "会话与缓存", false},
		{"store", "存储响应", "会话与缓存", false},
		{"prompt_cache", "提示缓存设置", "会话与缓存", false},
		{"prompt_cache_key", "提示缓存键", "会话与缓存", false},
		{"prompt_cache_retention", "提示缓存保留时间", "会话与缓存", false},
		{"background", "后台处理", "服务", false},
		{"service_tier", "指定服务等级", "服务", false},
		{"service_tier_priority", "优先服务 priority", "服务", false},
		{"service_tier_flex", "弹性服务 flex", "服务", false},
	},
	"anthropic": {
		{"messages", "Messages 对话", "接口", false},
		{"count_tokens", "计算 Token 数", "接口", false},
		{"input_text", "文本输入", "输入", false},
		{"input_image", "图片输入", "输入", false},
		{"input_file", "文档输入", "输入", false},
		{"file_id", "已上传的文件 ID", "输入", false},
		{"function", "函数调用", "工具", true},
		{"web_search", "网页搜索", "工具", true},
		{"web_fetch", "网页读取", "工具", true},
		{"computer", "计算机操作", "工具", true},
		{"bash", "Bash", "工具", true},
		{"text_editor", "文本编辑器", "工具", true},
		{"code_execution", "代码执行", "工具", true},
		{"mcp", "MCP 工具", "工具", true},
		{"tool_search", "工具搜索", "工具", true},
		{"tool_choice", "指定工具选择策略", "工具", false},
		{"thinking", "思考设置", "推理", false},
		{"cache_control", "缓存控制", "会话与缓存", false},
		{"stream", "流式响应", "输出", false},
		{"structured_output", "结构化输出", "输出", false},
		{"json_schema", "JSON Schema 输出", "输出", false},
		{"service_tier", "指定服务等级", "服务", false},
	},
	"antigravity": {
		{"generate_content", "生成内容", "接口", false},
		{"stream_generate_content", "流式生成内容", "接口", false},
		{"input_text", "文本输入", "输入", false},
		{"function", "函数调用", "工具", true},
		{"tool_choice", "指定工具选择策略", "工具", false},
		{"thinking", "思考设置", "推理", false},
		{"stream", "流式响应", "输出", false},
		{"structured_output", "结构化输出", "输出", false},
		{"json_schema", "JSON Schema 输出", "输出", false},
		{"json_object", "JSON 对象输出", "输出", false},
	},
}

// Catalog returns only fixed IDs. Free-form exact matchers must never be
// populated from observed prompts, tool names, or remote server labels.
func Catalog(provider string) []Definition {
	return slices.Clone(catalogs[provider])
}

// Keep validation protocol-specific, even where a feature ID is shared.
var definitions = func() map[string]map[string]Definition {
	index := make(map[string]map[string]Definition)
	for provider, defs := range catalogs {
		index[provider] = make(map[string]Definition, len(defs))
		for _, def := range defs {
			index[provider][def.ID] = def
		}
	}
	return index
}()

func validSuffix(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	hasName := false
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			hasName = true
		case c == '-', c == '.', c == '_':
		default:
			return false
		}
	}
	return hasName
}

// lookup validates either a fixed feature or an exact, namespaced feature.
// Tool and content types are normalized; function names and MCP labels retain
// their case. A user function named "web_search" cannot match the built-in.
func lookup(provider, id string) (declared, valid bool) {
	defs := definitions[provider]
	if defs == nil {
		return false, false
	}
	if def, ok := defs[id]; ok {
		return def.Declared, true
	}
	prefix, suffix, ok := strings.Cut(id, ":")
	if !ok || !validSuffix(suffix) {
		return false, false
	}
	switch prefix {
	case "function":
		return true, true
	case "mcp":
		return true, provider != "antigravity"
	case "tool", "content":
		return prefix == "tool", provider != "antigravity" && suffix == strings.ToLower(suffix)
	case "item":
		return false, provider == "codex" && suffix == strings.ToLower(suffix)
	default:
		return false, false
	}
}

func ValidID(provider, id string) bool {
	_, ok := lookup(provider, id)
	return ok
}

// IsFixed identifies IDs that may be persisted in usage metadata.
func IsFixed(id string) bool {
	for _, defs := range definitions {
		if _, ok := defs[id]; ok {
			return true
		}
	}
	return false
}

// SafeIDs allows only static catalog entries, even if an unknown or malformed
// feature has reached the extractor. Request-controlled names stay in memory.
func (f Facts) SafeIDs() []string {
	var ids []string
	for id, present := range f.Present {
		if present && IsFixed(id) {
			ids = append(ids, id)
		}
	}
	for id, declared := range f.Declared {
		if declared && !f.Present[id] && IsFixed(id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
