package tools

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"goassistant/internal/config"
)

const (
	defaultOutputMaxLines   = 160
	defaultOutputMaxLineLen = 500
	defaultSpillDir         = "/tmp/aclaw"
	defaultSpillTTL         = 24 * time.Hour
	maxMiddleErrorLines     = 12
)

// OutputFilterResult describes what FilterToolOutput did to a tool output.
type OutputFilterResult struct {
	Output        string
	RawBytes      int
	FilteredBytes int
	Truncated     bool
	SpillPath     string
	TotalLines    int
	ShownLines    int
}

// SpillNoticeFormat is the human-readable marker placed in filtered output when the
// full raw output is saved to a file. Other components parse the path from it.
const SpillNoticeFormat = "[Output lengkap (%d baris, %d byte) disimpan di: %s — baca bagian tertentu dengan grep/head/sed -n, JANGAN ulangi perintah yang sama]"

var (
	reImportantMiddleLine = regexp.MustCompile(`(?i)\b(error|fatal|panic|exception|failed|failure|denied|forbidden|not found|traceback|cannot|tidak ditemukan|gagal)\b`)
	spillCleanupMu        sync.Mutex
	lastSpillCleanup      time.Time
)

type outputFilterSettings struct {
	MaxLines   int
	MaxLineLen int
	SpillDir   string
	SpillTTL   time.Duration
	SpillOn    bool
}

func currentOutputFilterSettings() outputFilterSettings {
	s := outputFilterSettings{
		MaxLines:   defaultOutputMaxLines,
		MaxLineLen: defaultOutputMaxLineLen,
		SpillDir:   defaultSpillDir,
		SpillTTL:   defaultSpillTTL,
		SpillOn:    true,
	}
	cfg := config.Get()
	if cfg == nil {
		return s
	}
	to := cfg.ToolOutput
	if to.MaxLines > 0 {
		s.MaxLines = to.MaxLines
	}
	if to.MaxLineLen > 0 {
		s.MaxLineLen = to.MaxLineLen
	}
	if strings.TrimSpace(to.SpillDir) != "" {
		s.SpillDir = to.SpillDir
	}
	if to.SpillTTLHours > 0 {
		s.SpillTTL = time.Duration(to.SpillTTLHours) * time.Hour
	}
	s.SpillOn = !to.DisableSpill
	return s
}

// FilterToolOutput bounds a tool output before it is fed to the LLM:
//   - caps overly long single lines,
//   - if larger than MaxLines: keeps head + tail and pulls important error lines from the middle,
//   - spills the full raw output to a private file and tells the LLM how to inspect it.
func FilterToolOutput(toolName, output string) OutputFilterResult {
	res := OutputFilterResult{Output: output, RawBytes: len(output)}
	if output == "" {
		return res
	}
	s := currentOutputFilterSettings()

	// Preserve line structure; drop only a single trailing newline for counting.
	trimmed := strings.TrimSuffix(output, "\n")
	lines := strings.Split(trimmed, "\n")
	totalLines := len(lines)

	// 1) Cap individual long lines.
	lineTruncated := 0
	for i, ln := range lines {
		if len(ln) > s.MaxLineLen {
			lines[i] = ln[:s.MaxLineLen] + fmt.Sprintf("…[baris dipotong, total %d karakter]", len(ln))
			lineTruncated++
		}
	}

	truncated := lineTruncated > 0
	var sb strings.Builder

	if totalLines > s.MaxLines {
		truncated = true
		headCount := s.MaxLines * 65 / 100
		if headCount < 1 {
			headCount = 1
		}
		tailCount := s.MaxLines - headCount
		if tailCount < 0 {
			tailCount = 0
		}
		head := lines[:headCount]
		tailStart := totalLines - tailCount
		middle := lines[headCount:tailStart]

		// Collect important error lines from the middle (bounded).
		var middleErrors []string
		if len(middle) > 0 {
			step := 1
			if len(middle) > 5000 {
				step = len(middle) / 2000
			}
			for i := 0; i < len(middle) && len(middleErrors) < maxMiddleErrorLines; i += step {
				if reImportantMiddleLine.MatchString(middle[i]) {
					lineNo := headCount + i + 1
					middleErrors = append(middleErrors, fmt.Sprintf("%d: %s", lineNo, middle[i]))
				}
			}
		}

		for _, ln := range head {
			sb.WriteString(ln)
			sb.WriteString("\n")
		}
		sb.WriteString(fmt.Sprintf("...[OUTPUT DIPOTONG: total %d baris, menampilkan %d baris awal + %d baris akhir + %d baris error tengah]...\n",
			totalLines, headCount, tailCount, len(middleErrors)))
		if len(middleErrors) > 0 {
			sb.WriteString("[Baris penting dari bagian tengah:]\n")
			for _, e := range middleErrors {
				sb.WriteString(e)
				sb.WriteString("\n")
			}
		}
		if tailCount > 0 {
			for _, ln := range lines[tailStart:] {
				sb.WriteString(ln)
				sb.WriteString("\n")
			}
		}
		res.ShownLines = headCount + tailCount + len(middleErrors)
	} else {
		for _, ln := range lines {
			sb.WriteString(ln)
			sb.WriteString("\n")
		}
		res.ShownLines = totalLines
		if lineTruncated > 0 {
			sb.WriteString(fmt.Sprintf("...[%d baris panjang dipotong ke maks %d karakter]...\n", lineTruncated, s.MaxLineLen))
		}
	}
	res.TotalLines = totalLines

	// 2) Spill full raw output when truncation happened.
	if truncated && s.SpillOn {
		if path, err := spillOutput(s.SpillDir, toolName, output, s.SpillTTL); err == nil {
			res.SpillPath = path
			sb.WriteString(fmt.Sprintf(SpillNoticeFormat+"\n", totalLines, len(output), path))
		}
	}
	if truncated && res.SpillPath == "" {
		sb.WriteString("...[output asli tidak disimpan; persempit perintah dengan grep/head/tail/sed -n]...\n")
	}

	out := sb.String()
	// Keep a single trailing newline like typical command output.
	out = strings.TrimRight(out, "\n") + "\n"
	res.Output = out
	res.FilteredBytes = len(out)
	res.Truncated = truncated
	return res
}

func sanitizeToolName(name string) string {
	var sb strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			sb.WriteRune(r)
		}
	}
	s := sb.String()
	if len(s) > 24 {
		s = s[:24]
	}
	if s == "" {
		return "tool"
	}
	return s
}

func randomSpillSuffix() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b)
}

func spillOutput(dir, toolName, content string, ttl time.Duration) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	cleanupOldSpills(dir, ttl)

	name := fmt.Sprintf("toolout-%s-%d-%s.log", sanitizeToolName(toolName), time.Now().UnixMilli(), randomSpillSuffix())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	// Enforce permissions explicitly (umask may alter them).
	_ = os.Chmod(path, 0o600)
	return path, nil
}

func cleanupOldSpills(dir string, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	spillCleanupMu.Lock()
	if time.Since(lastSpillCleanup) < time.Hour {
		spillCleanupMu.Unlock()
		return
	}
	lastSpillCleanup = time.Now()
	spillCleanupMu.Unlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-ttl)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "toolout-") || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
