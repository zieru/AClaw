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
	if len(bot.editedIDs) != 0 {
		t.Fatalf("standalone card must not be edited into a status message, edited=%v", bot.editedIDs)
	}
	if len(bot.deletedIDs) == 0 {
		t.Fatalf("expected standalone card to be deleted on timeout")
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
	if len(bot.editedIDs) != 1 || bot.editedIDs[0] != 77 {
		t.Fatalf("expected placeholder to be edited into card only once (resume redraws progress), edited=%v", bot.editedIDs)
	}
	if len(bot.deletedIDs) != 0 {
		t.Fatalf("shared progress message must not be deleted, deleted=%v", bot.deletedIDs)
	}
}

type mockApprovalCtx struct {
	tele.Context
	chat   *tele.Chat
	sender *tele.User
	cb     *tele.Callback
	toast  string
}

func (c *mockApprovalCtx) Callback() *tele.Callback { return c.cb }
func (c *mockApprovalCtx) Chat() *tele.Chat         { return c.chat }
func (c *mockApprovalCtx) Sender() *tele.User       { return c.sender }
func (c *mockApprovalCtx) Respond(opts ...*tele.CallbackResponse) error {
	for _, r := range opts {
		if r != nil {
			c.toast = r.Text
		}
	}
	return nil
}

func waitForCondition(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met before timeout")
}

func TestApprovalManagerSharedCardRemovedOnDecision(t *testing.T) {
	bot := newMockBot()
	am := NewApprovalManager(bot, nil, "test-chan")
	am.timeout = 5 * time.Second

	paused, resumed := 0, 0
	placeholder := &tele.Message{ID: 88, Chat: &tele.Chat{ID: 1001}}
	p := am.ForUserWithCard(1001, 2002, &CardTarget{
		Msg:    placeholder,
		Pause:  func() { paused++ },
		Resume: func() { resumed++ },
	})
	decCh := make(chan tools.ApprovalDecision, 1)
	go func() {
		dec, _ := p.PromptApproval(context.Background(), tools.ApprovalRequest{
			Tool: "bash_exec", Detail: "rm -Rf /tmp/x", ArgsHash: "h1",
		})
		decCh <- dec
	}()

	waitForCondition(t, func() bool {
		am.mu.Lock()
		defer am.mu.Unlock()
		return len(am.pending) == 1
	})
	am.mu.Lock()
	var id string
	for k := range am.pending {
		id = k
	}
	am.mu.Unlock()

	ctx := &mockApprovalCtx{
		chat:   &tele.Chat{ID: 1001},
		sender: &tele.User{ID: 2002, Username: "zieru"},
		cb:     &tele.Callback{Data: "apv_once_" + id},
	}
	if err := am.HandleCallback(ctx, "apv_once_"+id); err != nil {
		t.Fatalf("callback error: %v", err)
	}
	select {
	case dec := <-decCh:
		if dec != tools.ApprovalOnce {
			t.Fatalf("expected once, got %v", dec)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("prompt did not resolve")
	}
	if paused != 1 || resumed != 1 {
		t.Errorf("expected paused=1 resumed=1, got %d/%d", paused, resumed)
	}
	bot.mu.Lock()
	defer bot.mu.Unlock()
	if len(bot.editedIDs) != 1 || bot.editedIDs[0] != 88 {
		t.Errorf("card must be shown in placeholder and not left as status, edited=%v", bot.editedIDs)
	}
	if len(bot.deletedIDs) != 0 {
		t.Errorf("shared placeholder must not be deleted, deleted=%v", bot.deletedIDs)
	}
}

func TestApprovalManagerStandaloneCardDeletedOnDecision(t *testing.T) {
	bot := newMockBot()
	am := NewApprovalManager(bot, nil, "test-chan")
	am.timeout = 5 * time.Second

	p := am.ForUser(1001, 2002)
	decCh := make(chan tools.ApprovalDecision, 1)
	go func() {
		dec, _ := p.PromptApproval(context.Background(), tools.ApprovalRequest{
			Tool: "bash_exec", Detail: "rm -Rf /tmp/x", ArgsHash: "h2",
		})
		decCh <- dec
	}()
	waitForCondition(t, func() bool {
		am.mu.Lock()
		defer am.mu.Unlock()
		return len(am.pending) == 1
	})
	am.mu.Lock()
	var id string
	for k := range am.pending {
		id = k
	}
	am.mu.Unlock()

	ctx := &mockApprovalCtx{
		chat:   &tele.Chat{ID: 1001},
		sender: &tele.User{ID: 2002, Username: "zieru"},
		cb:     &tele.Callback{Data: "apv_deny_" + id},
	}
	if err := am.HandleCallback(ctx, "apv_deny_"+id); err != nil {
		t.Fatalf("callback error: %v", err)
	}
	select {
	case dec := <-decCh:
		if dec != tools.ApprovalDenied {
			t.Fatalf("expected denied, got %v", dec)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("prompt did not resolve")
	}
	if !strings.Contains(ctx.toast, "Ditolak") || strings.Contains(ctx.toast, "<b>") {
		t.Errorf("expected plain toast with Ditolak, got %q", ctx.toast)
	}
	bot.mu.Lock()
	defer bot.mu.Unlock()
	if len(bot.deletedIDs) != 1 || bot.deletedIDs[0] != bot.sentMsgs[0].ID {
		t.Errorf("standalone card must be deleted after decision, deleted=%v sent=%d", bot.deletedIDs, len(bot.sentMsgs))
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
