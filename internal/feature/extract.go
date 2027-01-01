package feature

import (
	"io"
	"strings"
	"unicode/utf8"
)

// Facts describe the incoming wire request, before any supplier-specific
// translation. Names and state references must not be exposed in diagnostics.
type Facts struct {
	GeminiFormat       string          `json:"-"`
	Present            map[string]bool `json:"-"`
	Declared           map[string]bool `json:"-"`
	Stateful           bool            `json:"-"`
	PreviousResponseID string          `json:"-"`
	Resources          []string        `json:"-"`
}

const (
	maxResourceBytes = 512
	maxResources     = 256
	maxFacts         = 4096
)

type extractor struct {
	Facts
	seen         map[string]bool
	claudeChoice string
	err          error
}

// ImagesFacts uses validated request controls for both JSON and multipart.
// Neither the uploaded files nor a user's prompt participates in routing.
func ImagesFacts(endpoint string, stream bool) Facts {
	f := Facts{Present: make(map[string]bool), Declared: make(map[string]bool)}
	switch endpoint {
	case "images.generations":
		f.Present["images_generations"] = true
	case "images.edits":
		f.Present["images_edits"], f.Present["input_image"] = true, true
	default:
		return Facts{}
	}
	if stream {
		f.Present["stream"] = true
	}
	return f
}

// Extract consumes a separate replay reader. It never rewrites the payload.
// An ambiguous or incomplete scan must not leave usable partial routing facts.
func Extract(endpoint string, r io.Reader) (Facts, error) {
	if r == nil {
		return Facts{}, errInvalidRequest
	}
	x := extractor{Facts: Facts{Present: make(map[string]bool), Declared: make(map[string]bool)}}
	root, id := "responses", endpoint
	switch endpoint {
	case "chat.completions":
		facts, _, _, err := ExtractChat(r)
		return facts, err
	case "responses":
	case "responses.compact":
		id = "responses_compact"
	case "alpha.search":
		root, id = "search", "alpha_search"
	case "images.generations", "images.edits":
		stream, err := ImageStream(r, endpoint == "images.edits")
		if err != nil {
			return Facts{}, err
		}
		return ImagesFacts(endpoint, stream), nil
	case "messages":
		root = "claude"
	case "messages.count_tokens":
		root, id = "claude", "count_tokens"
	case "gemini.generateContent":
		root, id = "gemini", "generate_content"
		x.GeminiFormat = GeminiNative
	case "gemini.streamGenerateContent":
		root, id = "gemini", "stream_generate_content"
		x.GeminiFormat = GeminiNative
		x.Present["stream"] = true
	default:
		return Facts{}, errInvalidRequest
	}
	x.Present[id] = true
	err := scanRequest(r, root, func(k string, v value) error {
		if v.kind == 0 {
			return nil
		}
		switch root {
		case "claude":
			x.claude(k, v)
		case "gemini":
			x.gemini(k, v)
		default:
			x.responses(k, v)
		}
		return x.err
	})
	if err != nil {
		return Facts{}, err
	}
	if x.claudeChoice != "" {
		// A Messages tool_choice carries a name, not the type. Resolve it
		// after declarations, regardless of their order on the wire.
		name := x.claudeChoice
		kind := claudeBuiltIn(name)
		if kind != "" && x.Declared[kind] && !x.Declared["function:"+name] {
			x.Present[kind] = true
		} else {
			x.Present["function"] = true
			x.exact(x.Present, "function", name)
		}
	}
	if x.err != nil {
		return Facts{}, x.err
	}
	return x.Facts, nil
}

func (x *extractor) exact(dst map[string]bool, prefix, suffix string) {
	if x.err == nil && validSuffix(suffix) {
		dst[prefix+":"+suffix] = true
		if len(x.Present)+len(x.Declared) > maxFacts {
			x.err = errInvalidRequest
		}
	}
}

func (x *extractor) resource(kind, id string) {
	x.Stateful = true
	if len(id) > maxResourceBytes || !utf8.ValidString(id) || strings.ContainsRune(id, utf8.RuneError) {
		x.err = errInvalidRequest
		return
	}
	if id == "" {
		return
	}
	if kind == "previous_response_id" {
		x.PreviousResponseID = id
		return
	}
	if x.seen == nil {
		x.seen = make(map[string]bool)
	}
	key := kind + ":" + id
	if !x.seen[key] {
		if len(x.seen) >= maxResources {
			x.err = errInvalidRequest
			return
		}
		x.seen[key] = true
		x.Resources = append(x.Resources, key)
	}
}

func (x *extractor) file(v value) {
	if v.has("file_id") {
		x.Present["file_id"] = true
		x.resource("file_id", v.get("file_id"))
	}
}

func (x *extractor) structured(format string) {
	if format == "json_schema" || format == "json_object" {
		x.Present["structured_output"], x.Present[format] = true, true
	}
}

// Each key points to its child shape. A flag consumes only presence / boolean
// state. A word is a short discriminator or resource identifier. A [] prefix
// also allows lists. Other paths (schema properties, arguments, text and blobs)
// are opaque, even if they contain exactly the same keys as a request.
var projection = map[string]map[string]string{
	"chat": {
		"model": "word", "messages": "[]chatMessage", "tools": "[]chatTool", "tool_choice": "chatChoice",
		"stream": "flag", "stream_options": "chatStream", "parallel_tool_calls": "flag", "store": "flag",
		"n": "integer", "max_tokens": "integer", "max_completion_tokens": "integer",
		"reasoning_effort": "word", "service_tier": "word", "response_format": "chatFormat",
	},
	"chatMessage": {
		"role": "word", "content": "[]chatPart", "tool_calls": "[]chatCall", "tool_call_id": "word",
		"reasoning_content": "flag", "annotations": "flag", "audio": "flag", "refusal": "flag", "function_call": "flag",
	},
	"chatPart":       {"type": "word", "text": "flag"},
	"chatCall":       {"type": "word", "id": "word", "function": "chatInvocation"},
	"chatInvocation": {"name": "word", "arguments": "flag"},
	"chatTool":       {"type": "word", "function": "chatFunction"},
	"chatFunction":   {"name": "word", "description": "flag", "parameters": "flag", "strict": "flag"},
	"chatChoice":     {"type": "word", "function": "chatChosen"},
	"chatChosen":     {"name": "word"},
	"chatStream":     {"include_usage": "flag"},
	"chatFormat":     {"type": "word", "json_schema": "chatSchema"},
	"chatSchema":     {"name": "word", "schema": "flag", "strict": "flag"},
	"responses": {
		"model": "flag", "input": "[]item", "tools": "[]tool", "tool_choice": "tool", "parallel_tool_calls": "flag",
		"stream": "flag", "stream_options": "stream", "reasoning": "reasoning", "include": "[]word",
		"text": "text", "service_tier": "word", "background": "flag", "store": "flag",
		"context_management": "flag", "previous_response_id": "word", "conversation": "ref",
		"prompt_cache_key": "flag", "prompt_cache_retention": "flag", "prompt_cache_options": "flag", "prompt": "prompt_ref",
	},
	"search": {"id": "flag", "model": "flag", "input": "[]item", "commands": "commands", "reasoning": "reasoning"},
	"images": {
		"model": "flag", "stream": "flag", "prompt": "imageText",
		"images": "[]imageRef", "mask": "imageRef", "file_id": "flag",
	},
	"imageRef": {"image_url": "imageText", "file_id": "flag"},
	"commands": {
		"search_query": "flag", "literature_search_query": "flag", "image_query": "flag",
		"open": "flag", "click": "flag", "find": "flag", "screenshot": "flag",
		"finance": "flag", "weather": "flag", "sports": "flag", "time": "flag",
	},
	"stream":     {"reasoning_summary_delivery": "flag"},
	"prompt_ref": {"id": "word"},
	"reasoning":  {"summary": "flag", "generate_summary": "flag", "effort": "word"},
	"text":       {"format": "format"},
	"format":     {"type": "word"},
	"ref":        {"id": "word", "file_id": "word", "file_ids": "[]word", "container_id": "word"},
	"item": {
		"type": "word", "name": "word", "namespace": "word", "execution": "word", "server_label": "word",
		"id": "word", "file_id": "word", "container_id": "word", "content": "[]part", "output": "[]part",
		"tools": "[]tool", "reasoning": "reasoning", "text": "text", "encrypted_content": "flag",
		"environment": "ref", "caller": "format",
	},
	"part": {"type": "word", "file_id": "word", "execution": "word", "prompt_cache_breakpoint": "flag"},
	"tool": {
		"type": "word", "name": "word", "namespace": "word", "server_label": "word", "execution": "word",
		"tools": "[]tool", "format": "format", "input_image_mask": "ref", "container": "ref",
		"environment": "ref", "vector_store_ids": "[]word",
	},
	"claude": {
		"model": "flag", "system": "[]claude_part", "messages": "[]claude_message", "tools": "[]claude_tool",
		"tool_choice": "claude_tool", "mcp_servers": "[]claude_tool", "thinking": "flag", "stream": "flag",
		"cache_control": "flag", "service_tier": "flag", "output_config": "text", "output_format": "format", "container": "ref",
	},
	"claude_message": {"content": "[]claude_part"},
	"claude_part": {
		"type": "word", "name": "word", "server_name": "word", "source": "ref", "file_id": "word",
		"content": "[]claude_part", "cache_control": "flag",
	},
	"claude_tool": {"type": "word", "name": "word", "mcp_server_name": "word", "cache_control": "flag"},
	"gemini": {
		"contents": "[]gemini_content", "systeminstruction": "gemini_content", "tools": "[]gemini_tool",
		"toolconfig": "flag", "generationconfig": "generation",
	},
	"gemini_content": {"parts": "[]gemini_part"},
	"gemini_part":    {"text": "flag", "functioncall": "named", "functionresponse": "named"},
	"gemini_tool":    {"functiondeclarations": "[]named"},
	"named":          {"name": "word"},
	"generation":     {"thinkingconfig": "flag", "responsemimetype": "word", "responseschema": "flag", "responsejsonschema": "flag"},
}
