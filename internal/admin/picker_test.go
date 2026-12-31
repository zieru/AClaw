package admin

import (
	"fmt"
	"testing"

	tele "gopkg.in/telebot.v3"
)

func TestPaginate(t *testing.T) {
	items := make([]string, 20)
	for i := range items {
		items[i] = fmt.Sprintf("m%d", i)
	}

	pg := Paginate(items, 0, 8)
	if pg.Page != 0 || pg.TotalPages != 3 || pg.Start != 0 || pg.End != 8 || len(pg.Items) != 8 {
		t.Fatalf("unexpected first page: %+v", pg)
	}
	if !pg.HasNext() || pg.HasPrev() {
		t.Fatalf("unexpected nav flags on page 0")
	}

	pg = Paginate(items, 2, 8)
	if pg.Page != 2 || pg.Start != 16 || pg.End != 20 || len(pg.Items) != 4 {
		t.Fatalf("unexpected last page: %+v", pg)
	}
	if pg.HasNext() || !pg.HasPrev() {
		t.Fatalf("unexpected nav flags on last page")
	}

	// Out-of-range pages are clamped, not rejected.
	if pg := Paginate(items, 99, 8); pg.Page != 2 {
		t.Fatalf("expected clamp to last page, got %d", pg.Page)
	}
	if pg := Paginate(items, -5, 8); pg.Page != 0 {
		t.Fatalf("expected clamp to first page, got %d", pg.Page)
	}

	// Empty slices stay on page 0 without panicking.
	empty := Paginate([]string{}, 0, 8)
	if empty.Total != 0 || empty.TotalPages != 0 || len(empty.Items) != 0 {
		t.Fatalf("unexpected empty page: %+v", empty)
	}
}

func TestTruncateRunes(t *testing.T) {
	// Must count runes, not bytes: emoji and multi-byte chars stay intact.
	in := "gemini-2.5-flash-preview-very-long"
	out := TruncateRunes(in, 20)
	if got := len([]rune(out)); got != 20 {
		t.Fatalf("expected 20 runes, got %d: %q", got, out)
	}
	if out[len(out)-3:] != "..." {
		t.Fatalf("expected ellipsis suffix, got %q", out)
	}
	if TruncateRunes("short", 20) != "short" {
		t.Fatalf("short strings must not change")
	}
	if TruncateRunes("👁️👁️👁️👁️👁️", 4) != "👁..." {
		t.Fatalf("unexpected emoji truncation: %q", TruncateRunes("👁️👁️👁️👁️👁️", 4))
	}
}

func TestParsePickerHelpers(t *testing.T) {
	if page, ok := ParsePickerPage("wiz_edm_p_2", "wiz_edm"); !ok || page != 2 {
		t.Fatalf("failed to parse page: %d %v", page, ok)
	}
	if _, ok := ParsePickerPage("wiz_edm_5", "wiz_edm"); ok {
		t.Fatalf("selection callback must not parse as page")
	}
	if idx, ok := ParsePickerIndex("wiz_edm_17", "wiz_edm_"); !ok || idx != 17 {
		t.Fatalf("failed to parse index: %d %v", idx, ok)
	}
	if _, ok := ParsePickerIndex("wiz_edm_p_1", "wiz_edm_"); ok {
		t.Fatalf("page callback must not parse as selection index")
	}
}

func TestBuildModelPickerRowsGlobalIndexAndNav(t *testing.T) {
	menu := &tele.ReplyMarkup{}
	models := make([]string, 20)
	for i := range models {
		models[i] = fmt.Sprintf("model-%02d", i)
	}

	res := BuildModelPickerRows(menu, models, ModelPickerOptions{
		Page:         1,
		PerPage:      8,
		Columns:      2,
		PagePrefix:   "test",
		NoopData:     "test_noop",
		StarDefault:  true,
		DefaultModel: "model-09",
		Data:         func(idx int, m string) string { return fmt.Sprintf("sel_%d", idx) },
	})

	if res.Page.Page != 1 || res.Page.Start != 8 || len(res.Page.Items) != 8 {
		t.Fatalf("unexpected page result: %+v", res.Page)
	}
	// 8 models / 2 columns = 4 rows + 1 nav row.
	if len(res.Rows) != 5 {
		t.Fatalf("expected 5 rows, got %d", len(res.Rows))
	}
	// First button on page 1 must carry global index 8 (not page-local 0).
	if got := res.Rows[0][0].Unique; got != "sel_8" {
		t.Fatalf("expected global index callback sel_8, got %q", got)
	}
	// Default model on page 1 gets starred label.
	if got := res.Rows[0][1].Text; got != "⭐ model-09" {
		t.Fatalf("expected starred label, got %q", got)
	}
	// Nav row has prev, page indicator, next.
	nav := res.Rows[4]
	if len(nav) != 3 {
		t.Fatalf("expected 3 nav buttons, got %d", len(nav))
	}
	if nav[0].Unique != "test_p_0" || nav[1].Text != "📄 2/3" || nav[2].Unique != "test_p_2" {
		t.Fatalf("unexpected nav: %q %q %q", nav[0].Unique, nav[1].Text, nav[2].Unique)
	}
}

func TestSplitModelSubprovider(t *testing.T) {
	cases := []struct {
		in       string
		prefix   string
		rest     string
		hasSlash bool
	}{
		{"ckey/3h15pm/CodeX-GPT-5.4", "ckey", "3h15pm/CodeX-GPT-5.4", true},
		{"ga/gemini-2.5-flash", "ga", "gemini-2.5-flash", true},
		{"gemini-2.5-flash", "", "gemini-2.5-flash", false},
		{"/leading", "", "/leading", false},
		{"trailing/", "", "trailing/", false},
	}
	for _, tc := range cases {
		prefix, rest, ok := SplitModelSubprovider(tc.in)
		if ok != tc.hasSlash || prefix != tc.prefix || rest != tc.rest {
			t.Errorf("SplitModelSubprovider(%q) = (%q,%q,%v), want (%q,%q,%v)",
				tc.in, prefix, rest, ok, tc.prefix, tc.rest, tc.hasSlash)
		}
	}
}

func TestGroupModelsBySubprovider(t *testing.T) {
	// No prefixed models: single ungrouped group, step not needed.
	flat := []string{"alpha", "beta", "gamma"}
	groups, hasSub := GroupModelsBySubprovider(flat)
	if hasSub || len(groups) != 1 || groups[0].Name != "" || len(groups[0].Models) != 3 {
		t.Fatalf("unexpected flat groups: %+v hasSub=%v", groups, hasSub)
	}
	if NeedsSubproviderStep(groups, hasSub) {
		t.Fatalf("flat provider must not show subprovider step")
	}

	// Mixed groups: named sorted alphabetically, ungrouped bucket last.
	mixed := []string{
		"ga/model-b",
		"plain-1",
		"ckey/3h15pm/model-a",
		"ckey/model-c",
		"plain-2",
	}
	groups, hasSub = GroupModelsBySubprovider(mixed)
	if !hasSub || len(groups) != 3 {
		t.Fatalf("expected 3 groups with subproviders, got %+v", groups)
	}
	if groups[0].Name != "ckey" || len(groups[0].Models) != 2 {
		t.Errorf("expected ckey group first with 2 models, got %+v", groups[0])
	}
	if groups[1].Name != "ga" || len(groups[1].Models) != 1 {
		t.Errorf("expected ga group second, got %+v", groups[1])
	}
	if groups[2].Name != "" || len(groups[2].Models) != 2 || groups[2].DisplayName() != "Tanpa Subprovider" {
		t.Errorf("expected ungrouped bucket last, got %+v", groups[2])
	}
	if !NeedsSubproviderStep(groups, hasSub) {
		t.Errorf("mixed groups should trigger subprovider step")
	}

	// All models share one prefix: no real choice, skip subprovider step.
	onePrefix := []string{"ckey/a", "ckey/b"}
	groups, hasSub = GroupModelsBySubprovider(onePrefix)
	if !hasSub || len(groups) != 1 || NeedsSubproviderStep(groups, hasSub) {
		t.Fatalf("single-prefix provider should skip subprovider step: %+v", groups)
	}

	// Empty input should not panic.
	groups, hasSub = GroupModelsBySubprovider(nil)
	if hasSub || len(groups) != 0 {
		t.Fatalf("expected empty groups, got %+v", groups)
	}
}

func TestSubproviderLabelsKeepGlobalIndex(t *testing.T) {
	models := []string{
		"alpha",
		"ckey/model-x",
		"ckey/model-y",
		"ga/model-z",
	}
	groups, hasSub := GroupModelsBySubprovider(models)
	if !hasSub || len(groups) != 3 {
		t.Fatalf("unexpected groups: %+v", groups)
	}
	// Ensure the global index map points to original list positions so
	// subprovider screens still select the right model.
	idxMap := ModelIndexByName(models)
	if idxMap["ckey/model-x"] != 1 || idxMap["ckey/model-y"] != 2 {
		t.Fatalf("unexpected global index map: %v", idxMap)
	}

	label := SubproviderModelLabel("ckey/model-x", "ckey/model-x", true, "", 28)
	if label != "⭐ model-x" {
		t.Fatalf("expected prefix stripped and default starred, got %q", label)
	}
	iconLabel := SubproviderModelLabel("ga/model-z", "", false, "👁️ ", 28)
	if iconLabel != "👁️ model-z" {
		t.Fatalf("expected icon + stripped label, got %q", iconLabel)
	}

	// Group rows select by group index, including navigable pages.
	menu := &tele.ReplyMarkup{}
	items := make([]ModelSubproviderGroup, 12)
	for i := range items {
		items[i] = ModelSubproviderGroup{Name: fmt.Sprintf("g%02d", i), Models: []string{fmt.Sprintf("g%02d/m", i)}}
	}
	res := BuildSubproviderGroupRows(menu, items, StringPickerOptions{
		Page:       1,
		PerPage:    8,
		Columns:    2,
		PagePrefix: "grp",
		NoopData:   "noop",
		Data:       func(idx int, _ string) string { return fmt.Sprintf("pick_%d", idx) },
	})
	if res.Page.Page != 1 || len(res.Page.Items) != 4 {
		t.Fatalf("unexpected group page: %+v", res.Page)
	}
	if got := res.Rows[0][0].Unique; got != "pick_8" {
		t.Fatalf("expected group global index 8, got %q", got)
	}
	if got := res.Rows[0][0].Text; got != "📁 g08 (1)" {
		t.Fatalf("unexpected group label: %q", got)
	}
}

func TestPickerNavSinglePageOmitsNav(t *testing.T) {
	menu := &tele.ReplyMarkup{}
	res := BuildModelPickerRows(menu, []string{"a", "b"}, ModelPickerOptions{
		Page:       0,
		PerPage:    8,
		PagePrefix: "x",
		Data:       func(idx int, m string) string { return fmt.Sprintf("s_%d", idx) },
	})
	if len(res.Rows) != 2 {
		t.Fatalf("expected only model rows without nav, got %d", len(res.Rows))
	}
}
