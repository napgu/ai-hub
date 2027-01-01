package feature

import (
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// These errors are visible to clients. Never return arbitrary input, field
// names, JSON decoder diagnostics or reader errors.
type chatError string

func (e chatError) Error() string { return string(e) }

const (
	invalidChat    chatError = "Chat Completions 请求 JSON 无效，或包含重复字段"
	invalidMessage chatError = "messages 必须是非空的 Chat 消息数组，仅支持文本和 function 工具调用"
	invalidCall    chatError = "assistant 的 function 调用必须包含唯一 id、函数名和字符串 arguments，并与后续 tool 消息的 tool_call_id 一一对应"
	invalidTool    chatError = "tools 仅支持具有唯一名称的 function 工具，parameters 应为 JSON 对象"
	invalidChoice  chatError = "tool_choice 仅支持 auto、none、required 或已声明的 function"
	invalidStream  chatError = "stream_options 仅适用于 stream=true，且只支持布尔值 include_usage"
)

func unsupportedChatField(shape, key string) error {
	switch shape {
	case "chat":
		switch key {
		case "temperature", "top_p", "frequency_penalty", "presence_penalty", "logit_bias", "seed", "stop", "logprobs", "top_logprobs":
			return chatError("当前 Codex 渠道不支持此采样参数，请移除 " + key)
		case "input", "instructions", "max_output_tokens", "previous_response_id":
			return chatError("Chat Completions 不支持 Responses 参数，请使用 messages 或改用 /v1/responses")
		}
	case "chatMessage", "chatPart":
		return invalidMessage
	case "chatStream":
		return invalidStream
	}
	return chatError("请求包含当前 Chat Completions 接口不支持的字段")
}

type chatRequest struct {
	extractor
	model, messages, budget     bool
	streamOptions, includeUsage bool
	requiresTool                bool
	chosen                      string
	pending                     map[string]bool
}

// ExtractChat validates the original wire format in one streaming pass. Reuse
// the Responses feature vocabulary so an existing Codex routing rule protects
// the same capabilities on both endpoints. No prompt or tool argument is kept.
func ExtractChat(r io.Reader) (facts Facts, stream, includeUsage bool, err error) {
	if r == nil {
		return Facts{}, false, false, invalidChat
	}
	var c chatRequest
	c.Present = map[string]bool{"responses": true}
	c.Declared = make(map[string]bool)
	if err := scanRequest(r, "chat", c.field); err != nil {
		if _, ok := err.(chatError); !ok {
			err = invalidChat
		}
		return Facts{}, false, false, err
	}
	switch {
	case !c.model:
		err = chatError("请提供非空字符串 model")
	case !c.messages:
		err = invalidMessage
	case len(c.pending) != 0:
		err = invalidCall
	case c.streamOptions && !c.Present["stream"]:
		err = invalidStream
	case c.requiresTool && !c.Declared["function"], c.chosen != "" && !c.Declared["function:"+c.chosen]:
		err = invalidChoice
	default:
		return c.Facts, c.Present["stream"], c.includeUsage, nil
	}
	return Facts{}, false, false, err
}

func (c *chatRequest) field(k string, v value) error {
	switch k {
	case "model":
		c.model = v.kind == '"' && v.word != ""
	case "messages":
		c.messages = true
		return c.message(v)
	case "stream", "parallel_tool_calls":
		if v.kind != 't' && v.kind != 'f' {
			return chatError("stream 和 parallel_tool_calls 必须是布尔值")
		}
		c.responses(k, v)
	case "stream_options":
		if v.kind != '{' || !optionalKind(v, "include_usage", 't', 'f') {
			return invalidStream
		}
		c.streamOptions, c.includeUsage = true, v.fields["include_usage"].kind == 't'
	case "n":
		if v.kind != '1' || v.word != "1" {
			return chatError("Chat Completions 仅支持 n=1")
		}
	case "store":
		if v.kind != 'f' {
			return chatError("Chat Completions 仅支持 store=false")
		}
	case "max_tokens", "max_completion_tokens":
		// CPA raises smaller positive budgets to 16. Reject them rather
		// than silently allowing more output than the caller authorized.
		n, err := strconv.ParseInt(v.word, 10, 32)
		if c.budget || err != nil || n < 16 {
			return chatError("max_tokens 和 max_completion_tokens 只能指定一个，且须为不小于 16 的整数")
		}
		c.budget = true
	case "reasoning_effort":
		switch v.word {
		case "none", "minimal", "low", "medium", "high", "xhigh":
			c.Present["reasoning"], c.Present["reasoning_effort"], c.Present["reasoning_effort_"+v.word] = true, true, true
		default:
			return chatError("不支持此 reasoning_effort")
		}
	case "service_tier":
		if v.word != "default" && v.word != "priority" {
			return chatError("Chat Completions 仅支持 default 或 priority 服务等级")
		}
		c.responses(k, v)
	case "response_format":
		schema, provided := v.fields["json_schema"]
		if v.get("type") == "text" && !provided {
			break
		}
		if v.get("type") != "json_schema" || !chatName(schema.get("name")) || schema.fields["schema"].kind != '{' || !optionalKind(schema, "strict", 't', 'f') {
			return chatError("response_format 仅支持 text 或带有 name 和 schema 的 json_schema")
		}
		c.structured("json_schema")
	case "tools":
		fn := v.fields["function"]
		name := fn.get("name")
		if v.get("type") != "function" || !chatName(name) || c.Declared["function:"+name] ||
			!optionalKind(fn, "description", '"') || !optionalKind(fn, "parameters", '{') || !optionalKind(fn, "strict", 't', 'f') {
			return invalidTool
		}
		c.Declared["function"], c.Declared["tool:function"] = true, true
		c.functionName(c.Declared, name, "")
	case "tool_choice":
		c.Present["tool_choice"] = true
		if v.kind == '"' {
			switch v.word {
			case "none", "auto":
			case "required":
				c.requiresTool = true
			default:
				return invalidChoice
			}
			break
		}
		c.chosen = v.fields["function"].get("name")
		if v.get("type") != "function" || !chatName(c.chosen) {
			return invalidChoice
		}
		c.Present["function"], c.Present["tool:function"] = true, true
		c.functionName(c.Present, c.chosen, "")
	default:
		return invalidChat
	}
	return c.err
}

func optionalKind(v value, key string, kinds ...byte) bool {
	f, ok := v.fields[key]
	return !ok || slices.Contains(kinds, f.kind)
}

func chatName(name string) bool {
	return len(name) <= 64 && validSuffix(name) && !strings.Contains(name, ".")
}

func (c *chatRequest) message(v value) error {
	role := v.get("role")
	content := v.fields["content"]
	calls, hasCalls := v.fields["tool_calls"]
	id, hasID := v.fields["tool_call_id"]
	// An SDK can append CPA's returned assistant message verbatim, including
	// null placeholders and optional output-only annotations.
	if role == "assistant" {
		if !optionalKind(v, "reasoning_content", 0, '"') || !optionalKind(v, "annotations", 0, '[') ||
			v.fields["audio"].kind != 0 || v.fields["refusal"].kind != 0 || v.fields["function_call"].kind != 0 {
			return invalidMessage
		}
		hasCalls = calls.kind != 0
	} else {
		for _, key := range []string{"reasoning_content", "annotations", "audio", "refusal", "function_call"} {
			if _, present := v.fields[key]; present {
				return invalidMessage
			}
		}
	}
	if role != "tool" && (hasID || len(c.pending) != 0) || role != "assistant" && hasCalls {
		return invalidCall
	}
	switch role {
	case "developer", "system", "user":
	case "assistant":
		if hasCalls {
			if calls.kind != '[' || !calls.nonempty {
				return invalidCall
			}
			c.pending = make(map[string]bool)
			for _, call := range calls.list {
				fn, callID := call.fields["function"], call.get("id")
				if call.get("type") != "function" || callID == "" || c.pending[callID] ||
					!chatName(fn.get("name")) || fn.fields["arguments"].kind != '"' {
					return invalidCall
				}
				c.pending[callID] = true
				c.Present["function"], c.Present["item:function_call"] = true, true
				c.functionName(c.Present, fn.get("name"), "")
			}
			if content.kind == 0 {
				return c.err
			}
		}
	case "tool":
		if !c.pending[id.word] {
			return invalidCall
		}
		delete(c.pending, id.word)
		c.Present["item:function_call_output"] = true
		if content.imageParts {
			return chatError("工具结果仅支持文本，含图像标记的文本请通过 type=text 的内容数组传入")
		}
	default:
		return invalidMessage
	}
	if content.kind != '"' && (content.kind != '[' || !content.nonempty) {
		return invalidMessage
	}
	for _, part := range content.list {
		if part.get("type") != "text" || part.fields["text"].kind != '"' {
			return invalidMessage
		}
	}
	c.Present["input_text"] = true
	return c.err
}

// CPA promotes serialized arrays containing image results in tool.content
// to actual image inputs. Scan for the two quoted markers without retaining
// the whole string, even if the role follows content. Explicit text parts
// need no such check: CPA never interprets them as structured data.
func (s *scanner) readChatContent() (value, error) {
	v := value{kind: '"'}
	var array bool
	var token [6*len("input_image") + 2]byte // fully Unicode-escaped plus quotes
	n := 0
	for {
		ch, size, err := s.ReadRune()
		if err != nil || ch < ' ' || ch == utf8.RuneError && size == 1 {
			return value{}, invalidChat
		}
		if ch == '"' {
			return v, nil
		}
		if ch == '\\' {
			e, err := s.ReadByte()
			if err != nil {
				return value{}, invalidChat
			}
			switch e {
			case '"', '\\', '/':
				ch = rune(e)
			case 'n', 'r', 't', 'b', 'f':
				ch = ' '
			case 'u':
				var digits [4]byte
				if _, err = io.ReadFull(s.Reader, digits[:]); err != nil {
					return value{}, invalidChat
				}
				code, err := strconv.ParseUint(string(digits[:]), 16, 16)
				if err != nil {
					return value{}, invalidChat
				}
				ch = rune(code)
			default:
				return value{}, invalidChat
			}
		}
		if !array {
			if ch <= ' ' {
				continue
			}
			if ch != '[' {
				_, err = s.readString(false)
				return v, err
			}
			array = true
			continue
		}
		if ch == '"' {
			if n > 1 && n < len(token) {
				word := string(token[1:n])
				if strings.Contains(word, `\u`) {
					token[n] = '"'
					_ = json.Unmarshal(token[:n+1], &word)
				}
				if word == "input_image" || word == "image_url" {
					v.imageParts = true
					_, err = s.readString(false)
					return v, err
				}
			}
			token[0], n = '"', 1
		} else if ch >= utf8.RuneSelf {
			n = 0
		} else if n > 0 && n < len(token) {
			token[n] = byte(ch)
			n++
		}
	}
}
