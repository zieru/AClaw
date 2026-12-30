package tools

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestFilterToolOutputShortUnchanged(t *testing.T) {
	in := "STDOUT:\nhello\nworld\n"
	res := FilterToolOutput("bash_exec", in)
	if res.Truncated {
		t.Fatalf("short output must not be truncated")
	}
	if res.Output != in {
		t.Errorf("short output changed:\n got: %q\nwant: %q", res.Output, in)
	}
	if res.SpillPath != "" {
		t.Errorf("short output must not spill")
	}
}

func TestFilterToolOutputHeadTailAndSpill(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("STDOUT:\n")
	for i := 1; i <= 500; i++ {
		if i == 250 {
			sb.WriteString("ERROR: something failed in the middle\n")
		} else {
			sb.WriteString(fmt.Sprintf("line %d isi output biasa\n", i))
		}
	}
	sb.WriteString("TAIL_MARKER_FINAL_ERROR\n")
	raw := sb.String()

	res := FilterToolOutput("bash_exec", raw)
	if !res.Truncated {
		t.Fatalf("expected truncated output")
	}
	if res.TotalLines <= 160 {
		t.Fatalf("expected >160 total lines, got %d", res.TotalLines)
	}
	if !strings.Contains(res.Output, "line 1 isi output biasa") {
		t.Errorf("expected head lines to be preserved")
	}
	if !strings.Contains(res.Output, "TAIL_MARKER_FINAL_ERROR") {
		t.Errorf("expected tail lines (errors at end) to be preserved")
	}
	if !strings.Contains(res.Output, "OUTPUT DIPOTONG") {
		t.Errorf("expected truncation notice")
	}
	if !strings.Contains(res.Output, "ERROR: something failed in the middle") {
		t.Errorf("expected important middle error line to be extracted")
	}
	if res.SpillPath == "" {
		t.Fatalf("expected spill file path")
	}
	if !strings.Contains(res.Output, res.SpillPath) {
		t.Errorf("filtered output must mention spill path")
	}
	defer os.Remove(res.SpillPath)

	data, err := os.ReadFile(res.SpillPath)
	if err != nil {
		t.Fatalf("spill file unreadable: %v", err)
	}
	if string(data) != raw {
		t.Errorf("spill file must contain full raw output")
	}
	info, err := os.Stat(res.SpillPath)
	if err != nil {
		t.Fatalf("stat spill: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("spill file must be 0600, got %o", info.Mode().Perm())
	}
	if res.FilteredBytes >= res.RawBytes {
		t.Errorf("filtered should be smaller: raw=%d filtered=%d", res.RawBytes, res.FilteredBytes)
	}
}

func TestFilterToolOutputLongLineCapped(t *testing.T) {
	raw := strings.Repeat("x", 5000) + "\n"
	res := FilterToolOutput("web_fetch", raw)
	if !res.Truncated {
		t.Fatalf("expected long line to be capped")
	}
	if strings.Count(res.Output, "x") > 600 {
		t.Errorf("long line not capped: len=%d", len(res.Output))
	}
	if !strings.Contains(res.Output, "baris dipotong") {
		t.Errorf("expected line-cap marker")
	}
	if res.SpillPath != "" {
		_ = os.Remove(res.SpillPath)
	}
}
