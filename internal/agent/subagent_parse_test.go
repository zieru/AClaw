package agent

import (
	"context"
	"strings"
	"testing"

	"goassistant/internal/provider"
	"goassistant/internal/tools"
)

func TestParseJSONTasks_RobustCases(t *testing.T) {
	tests := []struct {
		name            string
		input           string
		wantCount       int
		wantFirstRole   string
		wantInstrSubstr string
		wantCtxSubstr   string
	}{
		{
			name: "array with whitespace, newlines, and indentation",
			input: `
			[
				{
					"role": "analyst",
					"instruction": "Audit keamanan domain *.go.id",
					"context_data": "target: example.go.id"
				},
				{
					"role": "researcher",
					"instruction": "Cek header HTTP"
				}
			]
			`,
			wantCount:       2,
			wantFirstRole:   "analyst",
			wantInstrSubstr: "Audit keamanan domain *.go.id",
			wantCtxSubstr:   "target: example.go.id",
		},
		{
			name:            "single JSON object wrapped automatically",
			input:           `{"role": "analyst", "instruction": "Scan subdomain *.go.id", "context_data": "scope: passive"}`,
			wantCount:       1,
			wantFirstRole:   "analyst",
			wantInstrSubstr: "Scan subdomain *.go.id",
			wantCtxSubstr:   "scope: passive",
		},
		{
			name:            "escaped quotes inside string values",
			input:           `[{"role":"analyst","instruction":"Cari string \"admin\" dan \"login\" pada halaman \"*.go.id\"","context_data":"header: \"X-Frame-Options\""}]`,
			wantCount:       1,
			wantFirstRole:   "analyst",
			wantInstrSubstr: `Cari string "admin" dan "login"`,
			wantCtxSubstr:   `"X-Frame-Options"`,
		},
		{
			name:            "nested JSON object and array inside context_data",
			input:           `[{"role":"analyst","instruction":"Analisis target","context_data":{"domain":"example.go.id","ports":[80,443],"nested":{"tls":true}}}]`,
			wantCount:       1,
			wantFirstRole:   "analyst",
			wantInstrSubstr: "Analisis target",
			wantCtxSubstr:   `"domain":"example.go.id"`,
		},
		{
			name:            "double-encoded JSON string",
			input:           `"[{\"role\":\"analyst\",\"instruction\":\"Cek kerentanan \\\"XSS\\\"\",\"context_data\":\"example.go.id\"}]"`,
			wantCount:       1,
			wantFirstRole:   "analyst",
			wantInstrSubstr: `Cek kerentanan "XSS"`,
			wantCtxSubstr:   "example.go.id",
		},
		{
			name:            "array of JSON-encoded task strings",
			input:           `["{\"role\":\"analyst\",\"instruction\":\"Analisis DNS\"}", "{\"role\":\"coder\",\"instruction\":\"Buat script\"}"]`,
			wantCount:       2,
			wantFirstRole:   "analyst",
			wantInstrSubstr: "Analisis DNS",
		},
		{
			name:            "wrapper object containing tasks key",
			input:           `{"tasks": [{"role": "analyst", "instruction": "Audit TLS"}]}`,
			wantCount:       1,
			wantFirstRole:   "analyst",
			wantInstrSubstr: "Audit TLS",
		},
		{
			name: "markdown code fence, trailing comma, and raw newline inside string",
			input: "```json\n[\n  {\"role\": \"analyst\", \"instruction\": \"Baris 1\nBaris 2\", \"context_data\": \"data\",},\n]\n```",
			wantCount:       1,
			wantFirstRole:   "analyst",
			wantInstrSubstr: "Baris 1\nBaris 2",
			wantCtxSubstr:   "data",
		},
		{
			name:            "UTF-8 BOM and stray prose around JSON",
			input:           "\uFEFFBerikut daftar tugasnya: [{\"role\":\"researcher\",\"instruction\":\"Kumpulkan info publik\"}] selesai.",
			wantCount:       1,
			wantFirstRole:   "researcher",
			wantInstrSubstr: "Kumpulkan info publik",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tasks []SubTask
			if err := parseJSONTasks(tt.input, &tasks); err != nil {
				t.Fatalf("parseJSONTasks failed unexpectedly: %v", err)
			}
			if len(tasks) != tt.wantCount {
				t.Fatalf("got %d tasks, want %d: %+v", len(tasks), tt.wantCount, tasks)
			}
			if tasks[0].Role != tt.wantFirstRole {
				t.Errorf("first role = %q, want %q", tasks[0].Role, tt.wantFirstRole)
			}
			if !strings.Contains(tasks[0].Instruction, tt.wantInstrSubstr) {
				t.Errorf("first instruction = %q, want substring %q", tasks[0].Instruction, tt.wantInstrSubstr)
			}
			if tt.wantCtxSubstr != "" && !strings.Contains(tasks[0].ContextData, tt.wantCtxSubstr) {
				t.Errorf("first context_data = %q, want substring %q", tasks[0].ContextData, tt.wantCtxSubstr)
			}
		})
	}
}

func TestParseJSONTasks_ActionableErrorOnInvalidInput(t *testing.T) {
	var tasks []SubTask
	err := parseJSONTasks("not valid json at all", &tasks)
	if err == nil {
		t.Fatalf("expected error for invalid JSON, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, `{"role": "analyst", "instruction": "..."}`) {
		t.Errorf("expected actionable guidance for single-task parameters in error message, got: %s", msg)
	}
}

func TestSubagentTool_ExecuteAcceptsNativeArrayAndObjectTasks(t *testing.T) {
	tempDir := t.TempDir()
	loader := NewMDLoader(tempDir)
	pb := NewPromptBuilder(loader)
	tr := tools.GetRegistry()

	mockProv := &mockSubagentProv{
		name:         "mock_parse_prov",
		defaultModel: "mock-model",
		models:       []string{"mock-model"},
	}
	pm := provider.NewManager()
	pm.Register(mockProv, 10)

	subTool := NewSubagentTool(pb, tr, pm)
	ctx := WithActiveModelInfo(context.Background(), "mock_parse_prov", "mock-model")

	// Native JSON array passed directly in args["tasks"]
	outArr, err := subTool.Execute(ctx, map[string]interface{}{
		"tasks": []interface{}{
			map[string]interface{}{
				"role":         "analyst",
				"instruction":  "Audit domain",
				"context_data": map[string]interface{}{"domain": "example.go.id"},
			},
		},
	})
	if err != nil {
		t.Fatalf("expected native array tasks to succeed, got error: %v", err)
	}
	if !strings.Contains(outArr, "HASIL 1 SUB-AGEN PARALEL") {
		t.Errorf("unexpected output for native array tasks: %s", outArr)
	}

	// Native single object passed in args["tasks"]
	outObj, err := subTool.Execute(ctx, map[string]interface{}{
		"tasks": map[string]interface{}{
			"role":        "analyst",
			"instruction": "Audit single object",
		},
	})
	if err != nil {
		t.Fatalf("expected native single object tasks to succeed, got error: %v", err)
	}
	if !strings.Contains(outObj, "HASIL 1 SUB-AGEN PARALEL") {
		t.Errorf("unexpected output for native object tasks: %s", outObj)
	}
}
