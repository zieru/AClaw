package tools

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Tool exposure categories. Categories group tools so the model can discover
// and activate them on demand instead of receiving every schema on every turn.
// Permission filtering still happens in the orchestrator; this only controls
// which permitted tools are exposed to the LLM.
var categoryOrder = []string{
	"analytics", "grapari", "office", "browser", "web", "system", "files", "memory", "datetime",
}

var categoryLabels = map[string]string{
	"analytics": "query data/visit/chart (g3a, visit_performance)",
	"grapari":   "SOP & pencarian GraPARI/Telkomsel",
	"office":    "baca/edit/buat PowerPoint (.pptx)",
	"browser":   "automasi browser otonom",
	"web":       "web search & HTTP request",
	"system":    "terminal server & password aman",
	"files":     "kirim file/gambar ke chat",
	"memory":    "memori jangka panjang pengguna",
	"datetime":  "waktu & tanggal sekarang",
}

var toolCategoryOverrides = map[string]string{
	"get_current_time":             "datetime",
	"send_file":                    "files",
	"web_search":                   "web",
	"http_request":                 "web",
	"browser":                      "browser",
	"bash_exec":                    "system",
	"ask_password":                 "system",
	"user_memory":                  "memory",
	"pptx_tool":                    "office",
	"visit_performance":            "analytics",
	"g3a_search_grapari_knowledge": "grapari",
	"search_telkomsel_web":         "grapari",
}

// CategoryOfTool maps a tool name to its discovery category.
// Explicit overrides win; MCP tools (e.g. g3a_*) fall back to their server prefix.
func CategoryOfTool(name string) string {
	name = strings.TrimSpace(name)
	if c, ok := toolCategoryOverrides[name]; ok {
		return c
	}
	if strings.HasPrefix(name, "g3a_") {
		return "analytics"
	}
	if i := strings.Index(name, "_"); i > 0 {
		return strings.ToLower(name[:i])
	}
	return "other"
}

var categoryAliases = map[string]string{
	"file":       "files",
	"berkas":     "files",
	"upload":     "files",
	"ppt":        "office",
	"pptx":       "office",
	"powerpoint": "office",
	"presentasi": "office",
	"data":       "analytics",
	"analytic":   "analytics",
	"analysis":   "analytics",
	"visit":      "analytics",
	"g3a":        "analytics",
	"chart":      "analytics",
	"sop":        "grapari",
	"telkomsel":  "grapari",
	"terminal":   "system",
	"bash":       "system",
	"shell":      "system",
	"password":   "system",
	"memori":     "memory",
	"waktu":      "datetime",
	"time":       "datetime",
	"date":       "datetime",
	"search":     "web",
	"internet":   "web",
	"http":       "web",
}

// NormalizeCategory lowercases/trims a category argument and maps common
// singular/typo aliases (e.g. "file" -> "files") to canonical categories.
func NormalizeCategory(v interface{}) string {
	cat := ""
	switch x := v.(type) {
	case string:
		cat = strings.ToLower(strings.TrimSpace(x))
	case []interface{}:
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				cat = strings.ToLower(strings.TrimSpace(s))
				break
			}
		}
	}
	if alias, ok := categoryAliases[cat]; ok {
		return alias
	}
	return cat
}

var guidelineSectionSplitter = regexp.MustCompile(`(?m)^(\d+\.\s+\*\*.*?\*\*:?)`)

// GuidelinesForTools extracts TOOLS.md sections that mention any of the given tool names.
func GuidelinesForTools(toolsMD string, toolNames []string) string {
	if strings.TrimSpace(toolsMD) == "" || len(toolNames) == 0 {
		return ""
	}
	names := make([]string, 0, len(toolNames))
	for _, n := range toolNames {
		if s := strings.ToLower(strings.TrimSpace(n)); s != "" {
			names = append(names, s)
		}
	}
	parts := guidelineSectionSplitter.Split(toolsMD, -1)
	headers := guidelineSectionSplitter.FindAllString(toolsMD, -1)
	if len(headers) == 0 {
		return strings.TrimSpace(toolsMD)
	}
	var kept []string
	for i, h := range headers {
		body := ""
		if i+1 < len(parts) {
			body = parts[i+1]
		}
		full := h + body
		lower := strings.ToLower(full)
		for _, n := range names {
			if strings.Contains(lower, n) {
				kept = append(kept, strings.TrimSpace(full))
				break
			}
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n\n"))
}

// DiscoverTool is a meta-tool that lists and activates tool categories on demand.
// It only ever knows about tools that were already allowed for the channel.
type DiscoverTool struct {
	allowed    []Tool
	byCategory map[string][]Tool
	guidelines string
}

// NewDiscoverTool builds a discovery tool scoped to the channel's allowed tools.
func NewDiscoverTool(allowed []Tool, toolsMD string) *DiscoverTool {
	sorted := append([]Tool(nil), allowed...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name() < sorted[j].Name() })

	byCategory := make(map[string][]Tool)
	for _, t := range sorted {
		cat := CategoryOfTool(t.Name())
		byCategory[cat] = append(byCategory[cat], t)
	}
	return &DiscoverTool{
		allowed:    sorted,
		byCategory: byCategory,
		guidelines: toolsMD,
	}
}

func (t *DiscoverTool) Name() string { return "discover_tools" }

func (t *DiscoverTool) Description() string {
	var cats []string
	for _, c := range t.AvailableCategories() {
		label := categoryLabels[c]
		if label == "" {
			label = "tool kategori " + c
		}
		cats = append(cats, fmt.Sprintf("%s (%s)", c, label))
	}
	return "Tampilkan dan aktifkan tool yang belum aktif di konteks. Panggil ini dulu sebelum " +
		"memakai kemampuan di luar tool yang sedang tersedia. Kategori tersedia: " +
		strings.Join(cats, "; ") + "."
}

func (t *DiscoverTool) Parameters() ParametersSchema {
	return ParametersSchema{
		Type: "object",
		Properties: map[string]ParameterProperty{
			"category": {
				Type:        "string",
				Description: "Kategori tool yang ingin diaktifkan. Kosongkan untuk melihat daftar kategori.",
				Enum:        t.AvailableCategories(),
			},
		},
	}
}

// AvailableCategories returns categories that actually have allowed tools,
// with the canonical order first and unknown MCP prefixes afterwards.
func (t *DiscoverTool) AvailableCategories() []string {
	seen := make(map[string]bool)
	var out []string
	for _, c := range categoryOrder {
		if len(t.byCategory[c]) > 0 {
			out = append(out, c)
			seen[c] = true
		}
	}
	var extras []string
	for c := range t.byCategory {
		if !seen[c] {
			extras = append(extras, c)
		}
	}
	sort.Strings(extras)
	return append(out, extras...)
}

func (t *DiscoverTool) HasCategory(cat string) bool {
	return len(t.byCategory[strings.ToLower(strings.TrimSpace(cat))]) > 0
}

func (t *DiscoverTool) ToolsInCategory(cat string) []Tool {
	return t.byCategory[strings.ToLower(strings.TrimSpace(cat))]
}

func truncateOneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	if max <= 1 {
		return s[:max]
	}
	return strings.TrimSpace(s[:max-1]) + "…"
}

func formatToolParams(t Tool) string {
	ps := t.Parameters()
	if len(ps.Properties) == 0 {
		return ""
	}
	required := make(map[string]bool)
	for _, r := range ps.Required {
		required[r] = true
	}
	keys := make([]string, 0, len(ps.Properties))
	for k := range ps.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		p := ps.Properties[k]
		req := "opsional"
		if required[k] {
			req = "wajib"
		}
		part := fmt.Sprintf("%s (%s, %s)", k, p.Type, req)
		if len(p.Enum) > 0 {
			part += fmt.Sprintf(" [%s]", strings.Join(p.Enum, "|"))
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

func (t *DiscoverTool) Execute(ctx context.Context, args map[string]interface{}) (string, error) {
	cat := NormalizeCategory(args["category"])
	if cat == "" {
		var sb strings.Builder
		sb.WriteString("Kategori tool yang tersedia (panggil discover_tools(category=\"<nama>\") untuk mengaktifkan):\n")
		for _, c := range t.AvailableCategories() {
			label := categoryLabels[c]
			if label == "" {
				label = "tool kategori " + c
			}
			var names []string
			for _, tool := range t.byCategory[c] {
				names = append(names, tool.Name())
			}
			sb.WriteString(fmt.Sprintf("- **%s** — %s: %s\n", c, label, strings.Join(names, ", ")))
		}
		return strings.TrimSpace(sb.String()), nil
	}

	items := t.byCategory[cat]
	if len(items) == 0 {
		return fmt.Sprintf("Kategori '%s' tidak tersedia. Kategori yang tersedia: %s", cat, strings.Join(t.AvailableCategories(), ", ")), nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Kategori '%s' aktif. Tool berikut sekarang tersedia dan skemanya dikirim pada giliran berikutnya:\n", cat))
	var names []string
	for _, tool := range items {
		names = append(names, tool.Name())
		sb.WriteString(fmt.Sprintf("- `%s`: %s", tool.Name(), truncateOneLine(tool.Description(), 220)))
		if params := formatToolParams(tool); params != "" {
			sb.WriteString(fmt.Sprintf(" | Parameter: %s", params))
		}
		sb.WriteString("\n")
	}

	if guide := GuidelinesForTools(t.guidelines, names); guide != "" {
		sb.WriteString("\n### Panduan Penggunaan\n")
		sb.WriteString(guide)
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String()), nil
}
