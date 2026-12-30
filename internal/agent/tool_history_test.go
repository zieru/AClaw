package agent

import (
	"strings"
	"testing"

	"goassistant/internal/provider"
)

func TestElideOldToolOutputsKeepsRecent(t *testing.T) {
	big := strings.Repeat("baris output panjang\n", 60)
	spillTool := "[OUTPUT DIPOTONG]...\n" + big + "\n[Output lengkap (500 baris, 12345 byte) disimpan di: /tmp/aclaw/toolout-abc.log — baca bagian tertentu dengan grep/head/sed -n, JANGAN ulangi perintah yang sama]\n"

	messages := []provider.ChatMessage{
		{Role: provider.RoleUser, Content: "halo"},
		{Role: provider.RoleTool, Name: "bash_exec", Content: spillTool},
		{Role: provider.RoleAssistant, Content: "ok"},
		{Role: provider.RoleTool, Name: "bash_exec", Content: big},
		{Role: provider.RoleAssistant, Content: "ok2"},
		{Role: provider.RoleTool, Name: "bash_exec", Content: big},
		{Role: provider.RoleTool, Name: "bash_exec", Content: "pendek"},
	}

	elided := elideOldToolOutputs(messages, 2, 400)
	if elided != 2 {
		t.Fatalf("expected exactly 2 elided messages, got %d", elided)
	}
	if !strings.HasPrefix(messages[3].Content, elidedToolPrefix) {
		t.Errorf("expected second stale tool result to be elided")
	}
	first := messages[1].Content
	if !strings.HasPrefix(first, elidedToolPrefix) {
		t.Errorf("expected elided placeholder, got: %s", first)
	}
	if !strings.Contains(first, "/tmp/aclaw/toolout-abc.log") {
		t.Errorf("placeholder must preserve spill file path, got: %s", first)
	}
	if !strings.Contains(first, "bash_exec") {
		t.Errorf("placeholder must mention tool name")
	}
	// Recent two tool results remain intact.
	if messages[5].Content != big || messages[6].Content != "pendek" {
		t.Errorf("recent tool results must not be elided")
	}
	// Idempotent: running again must not re-elide.
	if again := elideOldToolOutputs(messages, 2, 400); again != 0 {
		t.Errorf("expected 0 elided on second run, got %d", again)
	}
}
