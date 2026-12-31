package tools

import (
	"context"
	"strings"
	"testing"
)

type discStub struct {
	name string
	desc string
	ps   ParametersSchema
}

func (s *discStub) Name() string                 { return s.name }
func (s *discStub) Description() string          { return s.desc }
func (s *discStub) Parameters() ParametersSchema { return s.ps }
func (s *discStub) Execute(context.Context, map[string]interface{}) (string, error) {
	return "ok", nil
}

func TestCategoryOfTool(t *testing.T) {
	cases := map[string]string{
		"get_current_time":             "datetime",
		"send_file":                    "files",
		"g3a_search_grapari_knowledge": "grapari",
		"search_telkomsel_web":         "grapari",
		"g3a_run_sql":                  "analytics",
		"g3a_query_analytics":          "analytics",
		"visit_performance":            "analytics",
		"pptx_tool":                    "office",
		"some_unknown_mcp":             "some",
	}
	for name, want := range cases {
		if got := CategoryOfTool(name); got != want {
			t.Errorf("CategoryOfTool(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestNormalizeCategoryAliases(t *testing.T) {
	cases := map[string]string{
		"file":       "files",
		"File":       "files",
		"ppt":        "office",
		"presentasi": "office",
		"data":       "analytics",
		"analytics":  "analytics",
		"sop":        "grapari",
		"waktu":      "datetime",
		"unknown":    "unknown",
		"":           "",
	}
	for in, want := range cases {
		if got := NormalizeCategory(in); got != want {
			t.Errorf("NormalizeCategory(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiscoverToolScopedToAllowedAndReturnsGuidelines(t *testing.T) {
	allowed := []Tool{
		&discStub{name: "pptx_tool", desc: "Buat pptx"},
		&discStub{name: "g3a_run_sql", desc: "SQL data"},
	}
	toolsMD := "1. **Analitik (`g3a_run_sql`)**:\nATURAN ANALITIK RAHASIA\n\n2. **PPT (`pptx_tool`)**:\nATURAN PPT RAHASIA\n\n3. **Browser (`browser`)**:\nATURAN BROWSER\n"
	d := NewDiscoverTool(allowed, toolsMD)

	cats := d.AvailableCategories()
	if strings.Join(cats, ",") != "analytics,office" {
		t.Fatalf("AvailableCategories = %v, want analytics,office", cats)
	}
	if d.HasCategory("browser") {
		t.Fatal("category browser must not exist when no permitted browser tool")
	}

	out, err := d.Execute(context.Background(), map[string]interface{}{"category": "analytics"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "g3a_run_sql") || !strings.Contains(out, "ATURAN ANALITIK RAHASIA") {
		t.Fatalf("analytics output missing tool/guideline: %s", out)
	}
	if strings.Contains(out, "ATURAN BROWSER") || strings.Contains(out, "ATURAN PPT RAHASIA") {
		t.Fatalf("analytics output leaked unrelated guideline: %s", out)
	}

	unknown, _ := d.Execute(context.Background(), map[string]interface{}{"category": "browser"})
	if !strings.Contains(unknown, "tidak tersedia") {
		t.Fatalf("unknown category should report unavailable: %s", unknown)
	}
}

func TestDiscoverToolEmptyCategoryListsDirectory(t *testing.T) {
	allowed := []Tool{
		&discStub{name: "web_search", desc: "Cari web"},
		&discStub{name: "send_file", desc: "Kirim file"},
	}
	d := NewDiscoverTool(allowed, "")
	out, err := d.Execute(context.Background(), map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"web", "files", "web_search", "send_file"} {
		if !strings.Contains(out, want) {
			t.Fatalf("directory missing %q: %s", want, out)
		}
	}
}
