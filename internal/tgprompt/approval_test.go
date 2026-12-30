package tgprompt

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goassistant/internal/storage"
	"goassistant/internal/tools"
	tele "gopkg.in/telebot.v3"
)

func TestApprovalManagerTimeout(t *testing.T) {
	bot := newMockBot()
	am := NewApprovalManager(bot, nil, "test-chan")
	am.timeout = 80 * time.Millisecond

	p := am.ForUser(1001, 2002)
	dec, err := p.PromptApproval(context.Background(), tools.ApprovalRequest{
		Tool:     "bash_exec",
		Action:   "Penghapusan file/folder",
		Detail:   "rm -Rf /tmp/x",
		Risk:     "tinggi",
		ArgsHash: "abc123",
	})
	if dec != tools.ApprovalDenied {
		t.Fatalf("expected denied, got %v", dec)
	}
	if err == nil || !strings.Contains(err.Error(), "habis") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if len(bot.sentMsgs) == 0 {
		t.Fatalf("expected approval card to be sent")
	}
	if len(bot.editedIDs) == 0 {
		t.Fatalf("expected card to be edited on timeout")
	}
}

func TestApprovalManagerUsesCardTarget(t *testing.T) {
	bot := newMockBot()
	am := NewApprovalManager(bot, nil, "test-chan")
	am.timeout = 80 * time.Millisecond

	paused, resumed := 0, 0
	placeholder := &tele.Message{ID: 77, Chat: &tele.Chat{ID: 1001}}
	p := am.ForUserWithCard(1001, 2002, &CardTarget{
		Msg:    placeholder,
		Pause:  func() { paused++ },
		Resume: func() { resumed++ },
	})
	dec, err := p.PromptApproval(context.Background(), tools.ApprovalRequest{
		Tool:     "bash_exec",
		Action:   "Penghapusan file/folder",
		Detail:   "rm -Rf /tmp/x",
		Risk:     "tinggi",
		ArgsHash: "abc123",
	})
	if dec != tools.ApprovalDenied || err == nil {
		t.Fatalf("expected denied timeout, got dec=%v err=%v", dec, err)
	}
	if len(bot.sentMsgs) != 0 {
		t.Fatalf("card target must reuse the placeholder, not send a new message")
	}
	if paused != 1 || resumed != 1 {
		t.Fatalf("expected progress paused and resumed once, got paused=%d resumed=%d", paused, resumed)
	}
	if len(bot.editedIDs) < 2 || bot.editedIDs[0] != 77 {
		t.Fatalf("expected placeholder to be edited into card and status, edited=%v", bot.editedIDs)
	}
}

func TestApprovalManagerAllowlistBypass(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "approval.db"))
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	defer db.Close()
	if err := db.AddApprovalAllowlist("chan1", "1001", "2002", "bash_exec", "hash1", "rm -Rf /tmp/x"); err != nil {
		t.Fatalf("allowlist: %v", err)
	}
	bot := newMockBot()
	am := NewApprovalManager(bot, db, "chan1")
	am.timeout = 200 * time.Millisecond

	p := am.ForUser(1001, 2002)
	dec, err := p.PromptApproval(context.Background(), tools.ApprovalRequest{
		Tool:     "bash_exec",
		Detail:   "rm -Rf /tmp/x",
		ArgsHash: "hash1",
	})
	if err != nil || dec != tools.ApprovalAlways {
		t.Fatalf("expected pre-approved always, got dec=%v err=%v", dec, err)
	}
	if len(bot.sentMsgs) != 0 {
		t.Fatalf("pre-approved action must not send a card")
	}
}
