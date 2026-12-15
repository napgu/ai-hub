package feature

import "strings"

func (x *extractor) gemini(k string, v value) {
	p := x.Present
	switch k {
	case "contents", "systeminstruction":
		for _, part := range v.fields["parts"].list {
			if part.has("text") {
				p["input_text"] = true
			}
			for _, key := range []string{"functioncall", "functionresponse"} {
				if part.has(key) {
					p["function"] = true
					x.exact(p, "function", part.fields[key].get("name"))
				}
			}
		}
	case "tools":
		for _, t := range v.fields["functiondeclarations"].list {
			x.Declared["function"] = true
			x.exact(x.Declared, "function", t.get("name"))
		}
	case "toolconfig":
		p["tool_choice"] = true
	case "generationconfig":
		if v.has("thinkingconfig") {
			p["thinking"] = true
		}
		if v.has("responseschema") || v.has("responsejsonschema") {
			x.structured("json_schema")
		} else if v.get("responsemimetype") == "application/json" {
			x.structured("json_object")
		}
	}
}

func (x *extractor) claude(k string, v value) {
	p := x.Present
	switch k {
	case "messages":
		content := v.fields["content"]
		if content.kind == '"' {
			p["input_text"] = true
		}
		for _, part := range content.list {
			x.claudePart(part)
		}
	case "system":
		x.claudePart(v)
	case "mcp_servers":
		x.Declared["mcp"] = true
		x.exact(x.Declared, "mcp", v.get("name"))
	case "tools":
		x.claudeTool(v, x.Declared)
	case "tool_choice":
		p["tool_choice"] = true
		if v.get("type") == "tool" {
			x.claudeChoice = v.get("name")
		}
	case "stream":
		if v.kind == 't' {
			p[k] = true
		}
	case "service_tier", "thinking", "cache_control":
		p[k] = true
	case "output_config":
		x.structured(v.fields["format"].get("type"))
	case "output_format":
		x.structured(v.get("type"))
	case "container":
		x.resource("container_id", v.reference())
	}
}

func (x *extractor) claudeTool(v value, d map[string]bool) {
	typ := strings.ToLower(v.get("type"))
	x.exact(d, "tool", typ)
	if v.has("cache_control") {
		x.Present["cache_control"] = true
	}
	switch typ {
	case "", "custom":
		d["function"] = true
		x.exact(d, "function", v.get("name"))
	case "mcp_toolset":
		d["mcp"] = true
		x.exact(d, "mcp", v.get("mcp_server_name"))
	default:
		if kind := claudeBuiltIn(typ); kind != "" {
			d[kind] = true
		}
	}
}

// Anthropic server tools have dated type names. User-defined tools are
// classified by the declaration kind, not by resemblance to a server name.
func claudeBuiltIn(typ string) string {
	// Strip only a date suffix; an arbitrary new type stays an exact match.
	if n := len(typ); n > 9 && typ[n-9] == '_' && strings.Trim(typ[n-8:], "0123456789") == "" {
		typ = typ[:n-9]
	}
	switch typ {
	case "web_search", "web_fetch", "computer", "bash", "text_editor", "code_execution", "tool_search":
		return typ
	case "str_replace_editor", "str_replace_based_edit_tool":
		return "text_editor"
	case "tool_search_tool_regex", "tool_search_tool_bm25":
		return "tool_search"
	case "bash_code_execution", "text_editor_code_execution":
		return "code_execution"
	}
	return ""
}

func (x *extractor) claudePart(v value) {
	p := x.Present
	typ := strings.ToLower(v.get("type"))
	x.exact(p, "content", typ)
	if v.has("cache_control") {
		p["cache_control"] = true
	}
	x.file(v)
	x.file(v.fields["source"])
	switch typ {
	case "", "text":
		if typ == "text" || v.kind == '"' {
			p["input_text"] = true
		}
	case "image":
		p["input_image"] = true
	case "document":
		p["input_file"] = true
	case "thinking", "redacted_thinking":
		p["thinking"] = true
	case "tool_use", "tool_result":
		p["function"] = true
		x.exact(p, "function", v.get("name"))
	case "server_tool_use":
		if kind := claudeBuiltIn(v.get("name")); kind != "" {
			p[kind] = true
		}
	case "mcp_tool_use", "mcp_tool_result":
		p["mcp"] = true
		x.exact(p, "mcp", v.get("server_name"))
	case "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result", "tool_search_tool_result",
		"bash_code_execution_tool_result", "text_editor_code_execution_tool_result":
		p[claudeBuiltIn(strings.TrimSuffix(typ, "_tool_result"))] = true
	}
	for _, child := range v.fields["content"].list {
		x.claudePart(child)
	}
}
