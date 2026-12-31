package agent

import (
	"context"
	"reflect"
	"testing"

	"goassistant/internal/tools"
)

type pseudoStubTool struct {
	name   string
	params tools.ParametersSchema
}

func (p pseudoStubTool) Name() string        { return p.name }
func (p pseudoStubTool) Description() string { return "stub" }
func (p pseudoStubTool) Parameters() tools.ParametersSchema {
	return p.params
}
func (p pseudoStubTool) Execute(context.Context, map[string]interface{}) (string, error) {
	return "", nil
}

func pseudoTestTools() []tools.Tool {
	discover := pseudoStubTool{
		name: "discover_tools",
		params: tools.ParametersSchema{
			Type: "object",
			Properties: map[string]tools.ParameterProperty{
				"category": {Type: "string"},
			},
		},
	}
	bash := pseudoStubTool{
		name: "bash_exec",
		params: tools.ParametersSchema{
			Type: "object",
			Properties: map[string]tools.ParameterProperty{
				"command": {Type: "string"},
				"timeout": {Type: "integer"},
			},
		},
	}
	sendFile := pseudoStubTool{
		name: "send_file",
		params: tools.ParametersSchema{
			Type: "object",
			Properties: map[string]tools.ParameterProperty{
				"file_path": {Type: "string"},
				"caption":   {Type: "string"},
			},
			Required: []string{"file_path"},
		},
	}
	return []tools.Tool{discover, bash, sendFile}
}

func TestParsePseudoToolCall(t *testing.T) {
	exposed := pseudoTestTools()
	tests := []struct {
		name     string
		content  string
		wantOK   bool
		wantName string
		wantArgs map[string]interface{}
	}{
		{
			name:     "python positional send_file",
			content:  "```python\nsend_file(\"/home/zieru/AClaw/data/uploads/dashboard.html\")\n```",
			wantOK:   true,
			wantName: "send_file",
			wantArgs: map[string]interface{}{"file_path": "/home/zieru/AClaw/data/uploads/dashboard.html"},
		},
		{
			name:     "go keyword send_file",
			content:  "```go\nsend_file(file_path=\"/home/zieru/AClaw/data/uploads/dashboard.html\", caption=\"Dashboard\")\n```",
			wantOK:   true,
			wantName: "send_file",
			wantArgs: map[string]interface{}{
				"file_path": "/home/zieru/AClaw/data/uploads/dashboard.html",
				"caption":   "Dashboard",
			},
		},
		{
			name:     "discover tools keyword",
			content:  "```bash\ndiscover_tools(category=\"files\")\n```",
			wantOK:   true,
			wantName: "discover_tools",
			wantArgs: map[string]interface{}{"category": "files"},
		},
		{
			name:     "multi arg with keyword values",
			content:  "```go\nbash_exec(command='uname -a', timeout=30);\n```",
			wantOK:   true,
			wantName: "bash_exec",
			wantArgs: map[string]interface{}{"command": "uname -a", "timeout": float64(30)},
		},
		{
			name:     "json object call",
			content:  "```json\n{\"name\":\"send_file\",\"arguments\":{\"file_path\":\"/tmp/a b.html\"}}\n```",
			wantOK:   true,
			wantName: "send_file",
			wantArgs: map[string]interface{}{"file_path": "/tmp/a b.html"},
		},
		{
			name:    "mixed text is not parsed",
			content: "Saya kirim file ini:\n```python\nsend_file(\"/tmp/a\")\n```",
			wantOK:  false,
		},
		{
			name:    "multiple calls are not parsed",
			content: "```python\nsend_file(\"/tmp/a\")\ndiscover_tools(\"files\")\n```",
			wantOK:  false,
		},
		{
			name:    "two code blocks are not parsed",
			content: "```python\nsend_file(\"/tmp/a\")\n```\n```\nfoo()\n```",
			wantOK:  false,
		},
		{
			name:    "unknown tool is rejected",
			content: "```python\nhidden_tool(\"x\")\n```",
			wantOK:  false,
		},
		{
			name:    "not a code block",
			content: "send_file(\"/tmp/a\")",
			wantOK:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			call, ok := parsePseudoToolCall(tt.content, exposed)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (call=%+v)", ok, tt.wantOK, call)
			}
			if !ok {
				return
			}
			if call.Name != tt.wantName {
				t.Errorf("Name = %q, want %q", call.Name, tt.wantName)
			}
			if !reflect.DeepEqual(call.Arguments, tt.wantArgs) {
				t.Errorf("Arguments = %#v, want %#v", call.Arguments, tt.wantArgs)
			}
		})
	}
}
