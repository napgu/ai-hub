package feature

import "strings"

func (x *extractor) responses(k string, v value) {
	p := x.Present
	switch k {
	case "input":
		x.item(v)
	case "commands":
		for command := range v.fields {
			if v.has(command) {
				p["alpha_"+command] = true
			}
		}
	case "tools":
		x.tool(v, x.Declared, "")
	case "tool_choice":
		p[k] = true
		if v.get("type") == "allowed_tools" {
			for _, t := range v.fields["tools"].list {
				x.tool(t, x.Declared, "")
			}
		} else if v.kind == '{' {
			x.tool(v, p, "")
		}
	case "parallel_tool_calls", "stream", "store", "background":
		if v.kind == 't' {
			p[k] = true
		}
	case "reasoning":
		x.reasoning(v)
	case "stream_options":
		if v.has("reasoning_summary_delivery") {
			p["reasoning_summary_delivery"] = true
		}
	case "include":
		if v.word == "reasoning.encrypted_content" {
			p["reasoning_encrypted_content"] = true
		}
	case "text":
		x.structured(v.fields["format"].get("type"))
	case "service_tier":
		p[k] = true
		if v.word == "priority" || v.word == "flex" {
			p[k+"_"+v.word] = true
		}
	case "context_management":
		if v.kind != '[' || v.nonempty {
			p[k] = true
		}
	case "prompt_cache_key", "prompt_cache_retention":
		p["prompt_cache"], p[k] = true, true
	case "prompt_cache_options":
		p["prompt_cache"] = true
	case "previous_response_id", "conversation":
		p[k] = true
		x.resource(k, v.reference())
	case "prompt":
		if v.has("id") {
			x.resource("prompt_id", v.get("id"))
		}
	}
}

func (v value) reference() string {
	if v.kind == '"' {
		return v.word
	}
	return v.get("id")
}

func (x *extractor) reasoning(v value) {
	x.Present["reasoning"] = true
	if v.has("summary") || v.has("generate_summary") {
		x.Present["reasoning_summary"] = true
	}
	if v.has("effort") {
		x.Present["reasoning_effort"] = true
		id := "reasoning_effort_" + v.get("effort")
		if ValidID("codex", id) {
			x.Present[id] = true
		}
	}
}

func markVideo(dst map[string]bool, execution string) {
	dst["video_read"] = true
	if execution == "client" || execution == "server" {
		dst["video_read_"+execution] = true
	}
}

func (x *extractor) functionName(dst map[string]bool, name, ns string) {
	if ns != "" && name != "" {
		dst["namespace"] = true
		name = ns + "." + name
	}
	x.exact(dst, "function", name)
}

func (x *extractor) tool(t value, dst map[string]bool, ns string) {
	typ := strings.ToLower(t.get("type"))
	x.exact(dst, "tool", typ)
	switch typ {
	case "web_search", "web_search_2025_08_26":
		dst["web_search"] = true
	case "web_search_preview", "web_search_preview_2025_03_11":
		dst["web_search"], dst["web_search_preview"] = true, true
	case "computer", "computer_use":
		dst["computer"] = true
	case "computer_use_preview":
		dst["computer"], dst["computer_use_preview"] = true, true
	case "mcp":
		dst[typ] = true
		x.exact(dst, "mcp", t.get("server_label"))
	case "video_read":
		markVideo(dst, t.get("execution"))
	case "function", "custom":
		dst[typ] = true
		if ns == "" {
			ns = t.get("namespace")
		}
		x.functionName(dst, t.get("name"), ns)
		if typ == "custom" && t.fields["format"].get("type") == "grammar" {
			dst["grammar"] = true
		}
	case "namespace":
		dst[typ] = true
		for _, sub := range t.fields["tools"].list {
			x.tool(sub, dst, t.get("name"))
		}
	case "code_interpreter", "shell":
		dst[typ] = true
		for _, key := range []string{"container", "environment"} {
			env := t.fields[key]
			if env.kind == '"' {
				x.resource("container_id", env.word)
			}
			if env.has("container_id") {
				x.resource("container_id", env.get("container_id"))
			}
			for _, id := range env.fields["file_ids"].list {
				x.Present["file_id"] = true
				x.resource("file_id", id.word)
			}
		}
	case "image_generation":
		dst[typ] = true
		x.file(t.fields["input_image_mask"])
	case "file_search":
		dst[typ] = true
		for _, id := range t.fields["vector_store_ids"].list {
			x.resource("vector_store_id", id.word)
		}
	case "tool_search", "apply_patch", "local_shell", "clock", "programmatic_tool_calling":
		dst[typ] = true
	}
}

func (x *extractor) item(v value) {
	p := x.Present
	typ := strings.ToLower(v.get("type"))
	if typ == "" && v.has("id") && !v.has("content") {
		typ = "item_reference"
	}
	x.exact(p, "item", typ)
	x.file(v)
	if env := v.fields["environment"]; env.has("container_id") {
		x.resource("container_id", env.get("container_id"))
	}
	if v.fields["caller"].get("type") == "program" {
		p["programmatic_tool_calling"] = true
	}
	if v.has("container_id") {
		x.resource("container_id", v.get("container_id"))
	}
	switch typ {
	case "", "message":
		if v.kind == '"' || v.fields["content"].kind == '"' {
			p["input_text"] = true
		}
		for _, part := range v.fields["content"].list {
			x.part(part)
		}
	case "input_image", "input_text", "input_audio", "input_file", "input_video_reference", "input_video":
		x.part(v)
	case "item_reference":
		p[typ] = true
		x.resource(typ, v.get("id"))
	case "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output":
		if strings.HasPrefix(typ, "function_") {
			p["function"] = true
		} else {
			p["custom"] = true
		}
		x.functionName(p, v.get("name"), v.get("namespace"))
		for _, part := range v.fields["output"].list {
			x.part(part)
		}
	case "video_read_call", "video_read_call_output", "video_metadata_call", "video_metadata_call_output":
		markVideo(p, v.get("execution"))
	case "mcp_call", "mcp_list_tools", "mcp_approval_request", "mcp_approval_response":
		p["mcp"] = true
		x.exact(p, "mcp", v.get("server_label"))
	case "additional_tools", "tool_search_output":
		p[typ] = true
		if typ == "tool_search_output" {
			p["tool_search"] = true
		}
		for _, t := range v.fields["tools"].list {
			x.tool(t, x.Declared, "")
		}
	case "configuration_update":
		p[typ] = true
		if v.has("reasoning") {
			x.reasoning(v.fields["reasoning"])
		}
		x.structured(v.fields["text"].fields["format"].get("type"))
	case "program", "program_output":
		p["programmatic_tool_calling"] = true
	case "reasoning":
		p["reasoning"] = true
		if v.has("encrypted_content") {
			p["reasoning_encrypted_content"] = true
		}
	case "computer_call", "computer_call_output":
		p["computer"] = true
		x.file(v.fields["output"])
	case "web_search_call", "file_search_call", "image_generation_call", "code_interpreter_call",
		"clock_call", "clock_call_output", "tool_search_call", "apply_patch_call", "apply_patch_call_output",
		"shell_call", "shell_call_output", "local_shell_call", "local_shell_call_output":
		p[strings.TrimSuffix(strings.TrimSuffix(typ, "_output"), "_call")] = true
	}
}

func (x *extractor) part(v value) {
	typ := strings.ToLower(v.get("type"))
	x.exact(x.Present, "content", typ)
	x.file(v)
	if v.has("prompt_cache_breakpoint") {
		x.Present["prompt_cache"] = true
	}
	switch typ {
	case "input_text", "input_file", "input_audio", "input_image":
		x.Present[typ] = true
	case "input_video_reference", "input_video":
		x.Present["input_video"] = true
		markVideo(x.Present, v.get("execution"))
	}
}
