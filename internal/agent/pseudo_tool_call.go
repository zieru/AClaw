package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"goassistant/internal/provider"
	"goassistant/internal/tools"
)

// parsePseudoToolCall recognizes providers/models that ignore native OpenAI
// tool schemas and instead emit a single tool invocation as Markdown text, e.g.
//
//	```python
//	send_file("/home/zieru/AClaw/data/uploads/dashboard.html")
//	```
//
// The fallback is intentionally strict: the entire response must be exactly one
// fenced code block, containing exactly one call to an already-exposed tool.
// Anything else is treated as normal assistant text.
func parsePseudoToolCall(content string, exposed []tools.Tool) (provider.ToolCall, bool) {
	body, ok := extractSingleCodeBlock(content)
	if !ok {
		return provider.ToolCall{}, false
	}
	if call, ok := parsePseudoFunctionCall(body, exposed); ok {
		return call, true
	}
	if call, ok := parsePseudoJSONCall(body, exposed); ok {
		return call, true
	}
	return provider.ToolCall{}, false
}

func extractSingleCodeBlock(content string) (string, bool) {
	s := strings.TrimSpace(content)
	if !strings.HasPrefix(s, "```") {
		return "", false
	}
	rest := s[3:]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return "", false
	}
	info := strings.TrimSpace(rest[:nl])
	if strings.Contains(info, "`") || strings.ContainsAny(info, " \t\r") {
		return "", false
	}
	rest = rest[nl+1:]
	trimmedRest := strings.TrimRight(rest, " \t\r\n")
	if !strings.HasSuffix(trimmedRest, "```") {
		return "", false
	}
	closeIdx := len(trimmedRest) - 3
	body := rest[:closeIdx]
	// Only whitespace may follow the closing fence, and no nested fences are allowed.
	if strings.TrimSpace(rest[closeIdx+3:]) != "" {
		return "", false
	}
	if strings.Contains(body, "```") {
		return "", false
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return "", false
	}
	return body, true
}

func parsePseudoFunctionCall(body string, exposed []tools.Tool) (provider.ToolCall, bool) {
	body = strings.TrimSpace(body)
	body = strings.TrimSpace(strings.TrimSuffix(body, ";"))
	open := strings.IndexByte(body, '(')
	if open <= 0 {
		return provider.ToolCall{}, false
	}
	name := strings.TrimSpace(body[:open])
	if !isPseudoIdentifier(name) {
		return provider.ToolCall{}, false
	}
	tool := findExposedTool(exposed, name)
	if tool == nil {
		return provider.ToolCall{}, false
	}
	argsRaw, ok := extractCallArgs(body, open)
	if !ok {
		return provider.ToolCall{}, false
	}
	args, ok := parsePseudoArgs(argsRaw, tool)
	if !ok {
		return provider.ToolCall{}, false
	}
	return provider.ToolCall{Name: name, Arguments: args}, true
}

func parsePseudoJSONCall(body string, exposed []tools.Tool) (provider.ToolCall, bool) {
	var payload struct {
		Name      string                 `json:"name"`
		Arguments map[string]interface{} `json:"arguments"`
		Args      map[string]interface{} `json:"args"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return provider.ToolCall{}, false
	}
	name := strings.TrimSpace(payload.Name)
	if !isPseudoIdentifier(name) || findExposedTool(exposed, name) == nil {
		return provider.ToolCall{}, false
	}
	args := payload.Arguments
	if args == nil {
		args = payload.Args
	}
	if args == nil {
		args = make(map[string]interface{})
	}
	return provider.ToolCall{Name: name, Arguments: args}, true
}

func findExposedTool(exposed []tools.Tool, name string) tools.Tool {
	for _, t := range exposed {
		if t != nil && t.Name() == name {
			return t
		}
	}
	return nil
}

func extractCallArgs(body string, open int) (string, bool) {
	quote := byte(0)
	escaped := false
	depth := 0
	for i := open; i < len(body); i++ {
		c := body[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if c != ')' {
				return "", false
			}
			depth--
			if depth == 0 {
				tail := strings.TrimSpace(body[i+1:])
				tail = strings.TrimSpace(strings.TrimSuffix(tail, ";"))
				if tail != "" {
					return "", false
				}
				return body[open+1 : i], true
			}
			if depth < 0 {
				return "", false
			}
		}
	}
	return "", false
}

func parsePseudoArgs(raw string, tool tools.Tool) (map[string]interface{}, bool) {
	raw = strings.TrimSpace(raw)
	args := make(map[string]interface{})
	if raw == "" {
		return args, true
	}
	if strings.HasPrefix(raw, "{") {
		if err := json.Unmarshal([]byte(raw), &args); err == nil {
			return args, true
		}
	}
	parts, ok := splitTopLevelParts(raw)
	if !ok {
		return nil, false
	}
	var positional []interface{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false
		}
		key, valueRaw, hasKey := splitPseudoKeyValue(part)
		if hasKey {
			if !isPseudoIdentifier(key) {
				return nil, false
			}
			val, ok := parsePseudoLiteral(valueRaw)
			if !ok {
				return nil, false
			}
			args[key] = val
			continue
		}
		val, ok := parsePseudoLiteral(part)
		if !ok {
			return nil, false
		}
		positional = append(positional, val)
	}
	if len(positional) > 0 {
		if len(positional) != 1 {
			return nil, false
		}
		key, ok := solePositionalParam(tool.Parameters())
		if !ok {
			return nil, false
		}
		if _, exists := args[key]; exists {
			return nil, false
		}
		args[key] = positional[0]
	}
	return args, true
}

func solePositionalParam(schema tools.ParametersSchema) (string, bool) {
	if len(schema.Properties) == 1 {
		for key := range schema.Properties {
			return key, true
		}
	}
	if len(schema.Required) == 1 {
		key := schema.Required[0]
		if _, ok := schema.Properties[key]; ok {
			return key, true
		}
	}
	return "", false
}

func splitTopLevelParts(raw string) ([]string, bool) {
	var parts []string
	start := 0
	quote := byte(0)
	escaped := false
	depth := 0
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth < 0 {
				return nil, false
			}
		case ',':
			if depth == 0 {
				parts = append(parts, raw[start:i])
				start = i + 1
			}
		}
	}
	if quote != 0 || depth != 0 {
		return nil, false
	}
	parts = append(parts, raw[start:])
	return parts, true
}

func splitPseudoKeyValue(part string) (key, value string, ok bool) {
	quote := byte(0)
	escaped := false
	depth := 0
	for i := 0; i < len(part); i++ {
		c := part[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '=', ':':
			if depth == 0 {
				key = strings.TrimSpace(part[:i])
				value = strings.TrimSpace(part[i+1:])
				if key == "" || value == "" {
					return "", "", false
				}
				return key, value, true
			}
		}
	}
	return "", "", false
}

func parsePseudoLiteral(raw string) (interface{}, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	switch s {
	case "True", "true":
		return true, true
	case "False", "false":
		return false, true
	case "None", "null", "nil":
		return nil, true
	}
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'' || s[0] == '`') && s[len(s)-1] == s[0] {
		return unquotePseudoString(s)
	}
	var v interface{}
	if err := json.Unmarshal([]byte(s), &v); err == nil {
		return v, true
	}
	return nil, false
}

func unquotePseudoString(s string) (string, bool) {
	quote := s[0]
	if len(s) < 2 || s[len(s)-1] != quote {
		return "", false
	}
	if quote == '"' || quote == '`' {
		if v, err := strconv.Unquote(s); err == nil {
			return v, true
		}
	}
	inner := s[1 : len(s)-1]
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(inner) {
			return "", false
		}
		switch inner[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		case '\'':
			b.WriteByte('\'')
		case '"':
			b.WriteByte('"')
		case '`':
			b.WriteByte('`')
		default:
			b.WriteByte(inner[i])
		}
	}
	return b.String(), true
}

func isPseudoIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			if i == 0 && (c >= '0' && c <= '9') {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func pseudoToolCallID(turn, index int) string {
	return fmt.Sprintf("call_pseudo_%d_%d", turn, index)
}
