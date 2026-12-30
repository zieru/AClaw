package tools

import "context"

// ApprovalDecision represents the user's decision on a sensitive tool action.
type ApprovalDecision int

const (
	ApprovalDenied ApprovalDecision = iota
	ApprovalOnce
	ApprovalAlways
)

// ApprovalRequest describes a sensitive action that requires explicit user confirmation.
type ApprovalRequest struct {
	Tool     string
	Action   string // ringkasan singkat alasan/aksi berisiko
	Detail   string // detail persis (mis. command) yang akan dieksekusi
	Risk     string // rendah | sedang | tinggi | kritis
	ArgsHash string // hash argumen yang disetujui (anti-TOCTOU)
}

// ApprovalPrompter defines the interface for asking the user to confirm a sensitive action.
type ApprovalPrompter interface {
	PromptApproval(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
}

type approvalPrompterKey struct{}
type approvalDisabledKey struct{}

// WithApprovalPrompter attaches an ApprovalPrompter to the context.
func WithApprovalPrompter(ctx context.Context, p ApprovalPrompter) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, approvalPrompterKey{}, p)
}

// GetApprovalPrompter extracts an ApprovalPrompter from the context.
func GetApprovalPrompter(ctx context.Context) ApprovalPrompter {
	if ctx == nil {
		return nil
	}
	if p, ok := ctx.Value(approvalPrompterKey{}).(ApprovalPrompter); ok {
		return p
	}
	return nil
}

// WithApprovalDisabled marks the context so the approval gate is bypassed (e.g. GraPARI-only channels).
func WithApprovalDisabled(ctx context.Context) context.Context {
	return context.WithValue(ctx, approvalDisabledKey{}, true)
}

// IsApprovalDisabled reports whether the approval gate is bypassed for this context.
func IsApprovalDisabled(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(approvalDisabledKey{}).(bool)
	return v
}

// PasswordPrompter defines the interface for prompting passwords interactively
// out-of-band (e.g. via Telegram ForceReply dialog) without leaking to AI.
type PasswordPrompter interface {
	PromptPassword(ctx context.Context, title, description string) (password string, finish func(), err error)
}

type passwordPrompterKey struct{}

// WithPasswordPrompter attaches a PasswordPrompter to the context
func WithPasswordPrompter(ctx context.Context, p PasswordPrompter) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, passwordPrompterKey{}, p)
}

// GetPasswordPrompter extracts a PasswordPrompter from the context
func GetPasswordPrompter(ctx context.Context) PasswordPrompter {
	if ctx == nil {
		return nil
	}
	if p, ok := ctx.Value(passwordPrompterKey{}).(PasswordPrompter); ok {
		return p
	}
	return nil
}
