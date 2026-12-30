package storage

import (
	"path/filepath"
	"testing"
)

func TestApprovalAllowlist(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "approval.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	ok, err := db.IsApprovalAllowed("chan1", "chat1", "user1", "bash_exec", "hash1")
	if err != nil || ok {
		t.Fatalf("expected not allowed initially: ok=%v err=%v", ok, err)
	}
	if err := db.AddApprovalAllowlist("chan1", "chat1", "user1", "bash_exec", "hash1", "rm -rf /tmp/x"); err != nil {
		t.Fatalf("add: %v", err)
	}
	ok, err = db.IsApprovalAllowed("chan1", "chat1", "user1", "bash_exec", "hash1")
	if err != nil || !ok {
		t.Fatalf("expected allowed: ok=%v err=%v", ok, err)
	}
	// Different user/chat/hash must not match.
	if ok, _ := db.IsApprovalAllowed("chan1", "chat1", "user2", "bash_exec", "hash1"); ok {
		t.Errorf("allowlist must be scoped per user")
	}
	if ok, _ := db.IsApprovalAllowed("chan1", "chat1", "user1", "bash_exec", "hash2"); ok {
		t.Errorf("allowlist must be scoped per exact command hash")
	}
	n, err := db.ClearApprovalAllowlist("chan1", "chat1", "user1")
	if err != nil || n != 1 {
		t.Fatalf("clear: n=%d err=%v", n, err)
	}
	if ok, _ := db.IsApprovalAllowed("chan1", "chat1", "user1", "bash_exec", "hash1"); ok {
		t.Errorf("expected cleared")
	}
}
