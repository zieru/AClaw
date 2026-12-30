package admin

import (
	"fmt"
	"strconv"
	"strings"

	tele "gopkg.in/telebot.v3"
)

// DefaultPickerPerPage is the unified page size for paginated inline pickers.
const DefaultPickerPerPage = 8

const (
	defaultPrevLabel = "⬅️ Prev"
	defaultNextLabel = "Next ➡️"
	pageLabelFormat  = "📄 %d/%d"
)

// PickerPage holds the result of slicing a list for one page.
type PickerPage[T any] struct {
	Items      []T
	Page       int
	Start      int
	End        int
	Total      int
	TotalPages int
}

func (p PickerPage[T]) HasPrev() bool { return p.Page > 0 }
func (p PickerPage[T]) HasNext() bool { return p.Page+1 < p.TotalPages }

// Paginate clamps page into [0, totalPages-1] and returns the page slice plus
// the global offset of its first item.
func Paginate[T any](items []T, page, perPage int) PickerPage[T] {
	total := len(items)
	if perPage <= 0 {
		perPage = DefaultPickerPerPage
	}

	// Keep an empty collection on page 0 with TotalPages=0 so callers can render
	// an "empty" message instead of weird page numbers.
	if total == 0 {
		return PickerPage[T]{Page: 0, TotalPages: 0, Total: 0}
	}

	totalPages := (total + perPage - 1) / perPage
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}

	start := page * perPage
	end := start + perPage
	if end > total {
		end = total
	}

	return PickerPage[T]{
		Items:      items[start:end],
		Page:       page,
		Start:      start,
		End:        end,
		Total:      total,
		TotalPages: totalPages,
	}
}

// TruncateRunes truncates s to maxRunes (counting runes, not bytes) and appends
// "..." when truncation happened. maxRunes includes the ellipsis budget.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

// PickerPageData builds the default callback data for a picker page button:
// "<pagePrefix>_p_<page>".
func PickerPageData(pagePrefix string, page int) string {
	return fmt.Sprintf("%s_p_%d", pagePrefix, page)
}

// ParsePickerPage parses callback data of the form "<pagePrefix>_p_<page>".
func ParsePickerPage(data, pagePrefix string) (int, bool) {
	full := pagePrefix + "_p_"
	if !strings.HasPrefix(data, full) {
		return 0, false
	}
	page, err := strconv.Atoi(strings.TrimPrefix(data, full))
	if err != nil || page < 0 {
		return 0, false
	}
	return page, true
}

// ParsePickerIndex parses callback data of the form "<selectPrefix><index>".
func ParsePickerIndex(data, selectPrefix string) (int, bool) {
	if !strings.HasPrefix(data, selectPrefix) {
		return 0, false
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(data, selectPrefix))
	if err != nil || idx < 0 {
		return 0, false
	}
	return idx, true
}

// PickerNavOptions configures the Prev / page / Next navigation row.
type PickerNavOptions struct {
	PagePrefix string
	NoopData   string
	PrevLabel  string
	NextLabel  string
	// PageData overrides the default "<PagePrefix>_p_<page>" callback builder.
	PageData func(page int) string
	// PrevData / NextData override the callback builder for a single direction
	// (used by legacy callbacks such as mod_p_prev_<x>_<page>).
	PrevData func(page int) string
	NextData func(page int) string
}

func (o PickerNavOptions) pageData(page int) string {
	if o.PageData != nil {
		return o.PageData(page)
	}
	return PickerPageData(o.PagePrefix, page)
}

func (o PickerNavOptions) prevData(page int) string {
	if o.PrevData != nil {
		return o.PrevData(page)
	}
	return o.pageData(page)
}

func (o PickerNavOptions) nextData(page int) string {
	if o.NextData != nil {
		return o.NextData(page)
	}
	return o.pageData(page)
}

// PickerNavRow returns the navigation row for a paginated keyboard. The bool is
// false when there is only a single page (no navigation row needed).
func PickerNavRow(menu *tele.ReplyMarkup, page, totalPages int, opts PickerNavOptions) (tele.Row, bool) {
	if totalPages <= 1 {
		return nil, false
	}
	prevLabel := opts.PrevLabel
	if prevLabel == "" {
		prevLabel = defaultPrevLabel
	}
	nextLabel := opts.NextLabel
	if nextLabel == "" {
		nextLabel = defaultNextLabel
	}
	noop := opts.NoopData
	if noop == "" {
		noop = "picker_noop"
	}

	var btns []tele.Btn
	if page > 0 {
		btns = append(btns, menu.Data(prevLabel, opts.prevData(page-1)))
	}
	btns = append(btns, menu.Data(fmt.Sprintf(pageLabelFormat, page+1, totalPages), noop))
	if page+1 < totalPages {
		btns = append(btns, menu.Data(nextLabel, opts.nextData(page+1)))
	}
	return menu.Row(btns...), true
}

// ModelPickerOptions configures the shared model-selection keyboard builder.
// Every dialog that asks the user to pick a model should use this so page size,
// row layout, label truncation and navigation stay consistent.
type ModelPickerOptions struct {
	Page          int
	PerPage       int
	Columns       int
	LabelMaxRunes int
	PagePrefix    string
	NoopData      string
	PageData      func(page int) string
	PrevData      func(page int) string
	NextData      func(page int) string
	PrevLabel     string
	NextLabel     string
	// StarDefault prefixes "⭐ " on models matching DefaultModel (case-insensitive).
	StarDefault  bool
	DefaultModel string
	// Icon is prepended to each model label (e.g. "👁️ ").
	Icon string
	// Label overrides the default model label builder entirely.
	Label func(globalIndex int, model string) string
	// Data builds the selection callback payload for a model. It receives the
	// global model index (not the page-local index). Required.
	Data func(globalIndex int, model string) string
}

// ModelPickerResult is the output of BuildModelPickerRows.
type ModelPickerResult struct {
	Page PickerPage[string]
	Rows []tele.Row
}

// BuildModelPickerRows slices models into the requested page and appends model
// buttons (Columns per row, default 1) followed by the navigation row to rows.
func BuildModelPickerRows(menu *tele.ReplyMarkup, models []string, opts ModelPickerOptions) ModelPickerResult {
	pg := Paginate(models, opts.Page, opts.PerPage)

	columns := opts.Columns
	if columns <= 0 {
		columns = 1
	}
	maxRunes := opts.LabelMaxRunes
	if maxRunes <= 0 {
		maxRunes = 28
	}

	var rows []tele.Row
	var curRow []tele.Btn

	for i, m := range pg.Items {
		globalIdx := pg.Start + i
		label := ""
		if opts.Label != nil {
			label = opts.Label(globalIdx, m)
		} else {
			label = TruncateRunes(m, maxRunes)
			if opts.StarDefault && opts.DefaultModel != "" && strings.EqualFold(m, opts.DefaultModel) {
				label = "⭐ " + label
			}
			if opts.Icon != "" {
				label = opts.Icon + label
			}
		}

		data := ""
		if opts.Data != nil {
			data = opts.Data(globalIdx, m)
		}
		btn := menu.Data(label, data)
		curRow = append(curRow, btn)
		if len(curRow) == columns {
			rows = append(rows, menu.Row(curRow...))
			curRow = nil
		}
	}
	if len(curRow) > 0 {
		rows = append(rows, menu.Row(curRow...))
	}

	if navRow, ok := PickerNavRow(menu, pg.Page, pg.TotalPages, PickerNavOptions{
		PagePrefix: opts.PagePrefix,
		NoopData:   opts.NoopData,
		PrevLabel:  opts.PrevLabel,
		NextLabel:  opts.NextLabel,
		PageData:   opts.PageData,
		PrevData:   opts.PrevData,
		NextData:   opts.NextData,
	}); ok {
		rows = append(rows, navRow)
	}

	return ModelPickerResult{Page: pg, Rows: rows}
}
