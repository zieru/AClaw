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
