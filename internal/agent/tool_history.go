package agent

import (
	"fmt"
	"regexp"
	"strings"

	"goassistant/internal/config"
	"goassistant/internal/provider"
)

const elidedToolPrefix = "[OUTPUT_TOOL_DISEMBUNYIKAN]"

var reSpillPathNotice = regexp.MustCompile(`Output lengkap[^\]]*disimpan di: ([^\s\]]+)`)

func toolHistorySettings() (keepRecent int, minChars int) {
	keepRecent = 2
	minChars = 400
	cfg := config.Get()
	if cfg == nil {
		return keepRecent, minChars
	}
	if cfg.ToolOutput.KeepRecentResults > 0 {
		keepRecent = cfg.ToolOutput.KeepRecentResults
	}
	return keepRecent, minChars
}

// elideOldToolOutputs hides the content of older tool result messages in-place
// so they are not re-billed to the LLM on every subsequent turn. The most recent
// keepRecent tool results stay intact. Returns the number of messages elided.
func elideOldToolOutputs(messages []provider.ChatMessage, keepRecent, minChars int) int {
	if cfg := config.Get(); cfg != nil && cfg.ToolOutput.DisableElideOld {
		return 0
	}
	if len(messages) == 0 {
		return 0
	}
	if keepRecent < 0 {
		keepRecent = 0
	}
	var toolIdxs []int
	for i := range messages {
		if messages[i].Role == provider.RoleTool {
			toolIdxs = append(toolIdxs, i)
		}
	}
	if len(toolIdxs) <= keepRecent {
		return 0
	}
	elided := 0
	for _, idx := range toolIdxs[:len(toolIdxs)-keepRecent] {
		content := messages[idx].Content
		if len(content) <= minChars || strings.HasPrefix(content, elidedToolPrefix) {
			continue
		}
		name := messages[idx].Name
		if name == "" {
			name = "tool"
		}
		lineCount := strings.Count(content, "\n") + 1
		snippet := ""
		for _, ln := range strings.Split(content, "\n") {
			ln = strings.TrimSpace(ln)
			if ln == "" {
				continue
			}
			snippet = ln
			break
		}
		if len(snippet) > 160 {
			snippet = snippet[:160] + "..."
		}

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("%s Output %s sebelumnya disembunyikan dari riwayat untuk hemat token: %d karakter, %d baris.", elidedToolPrefix, name, len(content), lineCount))
		if m := reSpillPathNotice.FindStringSubmatch(content); len(m) == 2 {
			sb.WriteString(fmt.Sprintf(" Output lengkap tersimpan di: %s (gunakan grep/head/sed -n untuk bagian tertentu).", m[1]))
		} else {
			sb.WriteString(" Jalankan ulang tool yang relevan bila detailnya masih dibutuhkan.")
		}
		if snippet != "" {
			sb.WriteString(fmt.Sprintf(" Cuplikan awal: %s", snippet))
		}
		messages[idx].Content = sb.String()
		elided++
	}
	return elided
}
