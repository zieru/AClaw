package admin

import (
	"fmt"
	"sort"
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

// StringPickerOptions configures a paginated picker over arbitrary string items
// (subprovider names, group labels, etc.).
type StringPickerOptions struct {
	Page       int
	PerPage    int
	Columns    int
	PagePrefix string
	NoopData   string
	PageData   func(page int) string
	PrevData   func(page int) string
	NextData   func(page int) string
	PrevLabel  string
	NextLabel  string
	// Label builds the button label for item at global index. Optional; defaults
	// to the item string itself.
	Label func(globalIndex int, item string) string
	// Data builds the callback payload for item at global index. Required.
	Data func(globalIndex int, item string) string
}

// BuildStringPickerRows paginates items and returns model-like rows plus the
// navigation row, sharing layout rules with BuildModelPickerRows.
func BuildStringPickerRows(menu *tele.ReplyMarkup, items []string, opts StringPickerOptions) ModelPickerResult {
	pg := Paginate(items, opts.Page, opts.PerPage)

	columns := opts.Columns
	if columns <= 0 {
		columns = 1
	}

	var rows []tele.Row
	var curRow []tele.Btn

	for i, item := range pg.Items {
		globalIdx := pg.Start + i
		label := item
		if opts.Label != nil {
			label = opts.Label(globalIdx, item)
		}
		data := ""
		if opts.Data != nil {
			data = opts.Data(globalIdx, item)
		}
		curRow = append(curRow, menu.Data(label, data))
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

// BuildModelPickerRows slices models into the requested page and appends model
// buttons (Columns per row, default 1) followed by the navigation row to rows.
func BuildModelPickerRows(menu *tele.ReplyMarkup, models []string, opts ModelPickerOptions) ModelPickerResult {
	labelFn := opts.Label
	if labelFn == nil {
		maxRunes := opts.LabelMaxRunes
		if maxRunes <= 0 {
			maxRunes = 28
		}
		labelFn = func(globalIdx int, m string) string {
			return ModelPickerLabel(m, opts.DefaultModel, opts.StarDefault, opts.Icon, maxRunes)
		}
	}
	return BuildStringPickerRows(menu, models, StringPickerOptions{
		Page:       opts.Page,
		PerPage:    opts.PerPage,
		Columns:    opts.Columns,
		PagePrefix: opts.PagePrefix,
		NoopData:   opts.NoopData,
		PageData:   opts.PageData,
		PrevData:   opts.PrevData,
		NextData:   opts.NextData,
		PrevLabel:  opts.PrevLabel,
		NextLabel:  opts.NextLabel,
		Label:      labelFn,
		Data:       opts.Data,
	})
}

// ModelPickerLabel builds the default label for a model button.
func ModelPickerLabel(model, defaultModel string, starDefault bool, icon string, maxRunes int) string {
	label := TruncateRunes(model, maxRunes)
	if starDefault && defaultModel != "" && strings.EqualFold(model, defaultModel) {
		label = "⭐ " + label
	}
	if icon != "" {
		label = icon + label
	}
	return label
}

// SplitModelSubprovider splits a model name like "ckey/3h15pm/CodeX-GPT-5.4"
// into ("ckey", "3h15pm/CodeX-GPT-5.4", true). Models without a non-empty
// prefix before "/" return ok=false.
func SplitModelSubprovider(model string) (prefix, rest string, ok bool) {
	idx := strings.Index(model, "/")
	if idx <= 0 || idx >= len(model)-1 {
		return "", model, false
	}
	return model[:idx], model[idx+1:], true
}

// ModelSubproviderGroup is a set of models sharing the same first path segment
// (empty Name means models without a subprovider prefix).
type ModelSubproviderGroup struct {
	Name   string
	Models []string
}

// DisplayName returns a human-friendly name for a subprovider group.
func (g ModelSubproviderGroup) DisplayName() string {
	if g.Name == "" {
		return "Tanpa Subprovider"
	}
	return g.Name
}

// GroupModelsBySubprovider groups models by their first "/" segment. When no
// model has a subprovider prefix, hasSub is false and a single ungrouped group
// is returned. Named groups are sorted alphabetically; the ungrouped bucket is
// placed last when present.
func GroupModelsBySubprovider(models []string) (groups []ModelSubproviderGroup, hasSub bool) {
	if len(models) == 0 {
		return nil, false
	}
	byName := make(map[string]int)
	for _, m := range models {
		prefix, _, ok := SplitModelSubprovider(m)
		if ok {
			hasSub = true
		}
		key := ""
		if ok {
			key = prefix
		}
		idx, exists := byName[key]
		if !exists {
			idx = len(groups)
			byName[key] = idx
			groups = append(groups, ModelSubproviderGroup{Name: key})
		}
		groups[idx].Models = append(groups[idx].Models, m)
	}
	if !hasSub {
		if groups == nil {
			groups = []ModelSubproviderGroup{{Models: append([]string(nil), models...)}}
		}
		return groups, false
	}
	sort.SliceStable(groups, func(i, j int) bool {
		// Ungrouped ("") always sorts last.
		if groups[i].Name == "" {
			return false
		}
		if groups[j].Name == "" {
			return true
		}
		return groups[i].Name < groups[j].Name
	})
	return groups, true
}

// NeedsSubproviderStep reports whether a subprovider selection screen adds
// value: there must be at least one prefixed model and more than one group.
// If every model lives under the same prefix there is nothing to choose.
func NeedsSubproviderStep(groups []ModelSubproviderGroup, hasSub bool) bool {
	return hasSub && len(groups) > 1
}

// ModelIndexByName returns the first-occurrence index of each model in models,
// used to keep selection callbacks mapped to the full provider model list even
// when displaying a subprovider subset.
func ModelIndexByName(models []string) map[string]int {
	idxMap := make(map[string]int, len(models))
	for i, m := range models {
		if _, exists := idxMap[m]; !exists {
			idxMap[m] = i
		}
	}
	return idxMap
}

// SubproviderModelLabel builds the label for a model inside a subprovider view:
// the subprovider prefix is stripped, then the label is truncated and optionally
// starred when it matches defaultModel.
func SubproviderModelLabel(model, defaultModel string, starDefault bool, icon string, maxRunes int) string {
	_, rest, ok := SplitModelSubprovider(model)
	display := model
	if ok {
		display = rest
	}
	label := TruncateRunes(display, maxRunes)
	if starDefault && defaultModel != "" && strings.EqualFold(model, defaultModel) {
		label = "⭐ " + label
	}
	if icon != "" {
		label = icon + label
	}
	return label
}

// SubproviderGroupItems returns display labels for group buttons.
func SubproviderGroupItems(groups []ModelSubproviderGroup) []string {
	items := make([]string, len(groups))
	for i, g := range groups {
		icon := "📁"
		if g.Name == "" {
			icon = "📄"
		}
		items[i] = fmt.Sprintf("%s %s (%d)", icon, g.DisplayName(), len(g.Models))
	}
	return items
}

// BuildSubproviderGroupRows renders the subprovider selection screen.
// groupData builds the callback for choosing a group at its global index.
func BuildSubproviderGroupRows(menu *tele.ReplyMarkup, groups []ModelSubproviderGroup, opts StringPickerOptions) ModelPickerResult {
	items := SubproviderGroupItems(groups)
	if opts.Label == nil {
		opts.Label = func(globalIdx int, item string) string {
			return TruncateRunes(item, 40)
		}
	}
	groupData := opts.Data
	opts.Data = func(globalIdx int, _ string) string {
		if groupData != nil {
			return groupData(globalIdx, groups[globalIdx].DisplayName())
		}
		return ""
	}
	return BuildStringPickerRows(menu, items, opts)
}
