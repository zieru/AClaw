package agent

import (
	"sort"
	"sync"

	"goassistant/internal/tools"
)

// coreExposedTools are always exposed (when permitted) because they are cheap
// and frequently needed in normal conversation.
var coreExposedTools = map[string]bool{
	"get_current_time": true,
}

// ToolExposure tracks which tool categories are active per session.
// Sticky until the session is reset (no TTL); keyed by session ID.
type ToolExposure struct {
	mu       sync.Mutex
	sessions map[string]map[string]bool
}

func NewToolExposure() *ToolExposure {
	return &ToolExposure{sessions: make(map[string]map[string]bool)}
}

// Groups returns a copy of active categories for the session.
func (e *ToolExposure) Groups(sessionID string) map[string]bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]bool)
	for k, v := range e.sessions[sessionID] {
		out[k] = v
	}
	return out
}

// Activate marks a category active for the session.
func (e *ToolExposure) Activate(sessionID, category string) {
	if sessionID == "" || category == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions[sessionID] == nil {
		e.sessions[sessionID] = make(map[string]bool)
	}
	e.sessions[sessionID][category] = true
}

// Reset clears all active categories for a session.
func (e *ToolExposure) Reset(sessionID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.sessions, sessionID)
}

// buildExposedTools filters permitted tools down to core + active categories,
// then appends the discovery meta-tool. Ordering is deterministic.
func buildExposedTools(permitted []tools.Tool, activeGroups map[string]bool, discover *tools.DiscoverTool) []tools.Tool {
	sorted := append([]tools.Tool(nil), permitted...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name() < sorted[j].Name() })

	out := make([]tools.Tool, 0, len(sorted)+1)
	for _, t := range sorted {
		name := t.Name()
		if coreExposedTools[name] || activeGroups[tools.CategoryOfTool(name)] {
			out = append(out, t)
		}
	}
	if discover != nil {
		out = append(out, discover)
	}
	return out
}

func hasToolNamed(list []tools.Tool, name string) bool {
	for _, t := range list {
		if t.Name() == name {
			return true
		}
	}
	return false
}
