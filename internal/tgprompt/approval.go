package tgprompt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"goassistant/internal/storage"
	"goassistant/internal/tools"
	tele "gopkg.in/telebot.v3"
)

const defaultApprovalTimeout = 75 * time.Second

type pendingApproval struct {
	id      string
	chatID  int64
	userID  int64
	req     tools.ApprovalRequest
	baseTxt string
	msg     *tele.Message
	shared  bool // card rendered in the shared progress placeholder (not a standalone message)
	result  chan tools.ApprovalDecision
}

// ApprovalManager sends inline confirmation cards in the originating chat and
// resolves them via callback buttons. Decisions are bound to chatID + userID.
type ApprovalManager struct {
	bot       BotAPI
	db        *storage.DB
	channelID string
	timeout   time.Duration

	mu      sync.Mutex
	pending map[string]*pendingApproval
}

// NewApprovalManager creates a manager bound to a channel (e.g. telegram channel ID or "admin").
func NewApprovalManager(bot BotAPI, db *storage.DB, channelID string) *ApprovalManager {
	return &ApprovalManager{
		bot:       bot,
		db:        db,
		channelID: channelID,
		timeout:   defaultApprovalTimeout,
		pending:   make(map[string]*pendingApproval),
	}
}

// CardTarget lets the approval card reuse an existing message (e.g. the progress
// placeholder) instead of sending a separate message below it. Pause/Resume freeze
// progress updates while the confirmation card is shown.
type CardTarget struct {
	Msg    *tele.Message
	Pause  func()
	Resume func()
}

// ForUser returns a tools.ApprovalPrompter bound to a specific chat and user.
func (m *ApprovalManager) ForUser(chatID, userID int64) tools.ApprovalPrompter {
	return &userApprovalPrompter{m: m, chatID: chatID, userID: userID}
}

// ForUserWithCard returns a prompter that renders the confirmation card into an
// existing message (progress placeholder) via the given CardTarget.
func (m *ApprovalManager) ForUserWithCard(chatID, userID int64, card *CardTarget) tools.ApprovalPrompter {
	return &userApprovalPrompter{m: m, chatID: chatID, userID: userID, card: card}
}

// ClearForUser removes all persistent "selalu izinkan" rules for this user in this chat.
func (m *ApprovalManager) ClearForUser(chatID, userID int64) (int64, error) {
	if m == nil || m.db == nil || m.channelID == "" {
		return 0, nil
	}
	return m.db.ClearApprovalAllowlist(m.channelID, strconv.FormatInt(chatID, 10), strconv.FormatInt(userID, 10))
}

type userApprovalPrompter struct {
	m      *ApprovalManager
	chatID int64
	userID int64
	card   *CardTarget
}

func (u *userApprovalPrompter) PromptApproval(ctx context.Context, req tools.ApprovalRequest) (tools.ApprovalDecision, error) {
	return u.m.promptApproval(ctx, u.chatID, u.userID, u.card, req)
}

func (m *ApprovalManager) promptApproval(ctx context.Context, chatID, userID int64, target *CardTarget, req tools.ApprovalRequest) (tools.ApprovalDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m == nil || m.bot == nil {
		return tools.ApprovalDenied, fmt.Errorf("approval manager belum siap")
	}

	// Persistent "selalu izinkan" check (exact tool + command hash + user + chat).
	if m.db != nil && m.channelID != "" && req.ArgsHash != "" {
		if ok, err := m.db.IsApprovalAllowed(m.channelID, strconv.FormatInt(chatID, 10), strconv.FormatInt(userID, 10), req.Tool, req.ArgsHash); err == nil && ok {
			return tools.ApprovalAlways, nil
		}
	}

	id := randomApprovalID()
	risk := req.Risk
	if risk == "" {
		risk = "tinggi"
	}
	detail := req.Detail
	if len(detail) > 1500 {
		detail = detail[:1500] + "..."
	}
	var sb strings.Builder
	sb.WriteString("⚠️ <b>KONFIRMASI AKSI BERISIKO</b>\n\n")
	sb.WriteString(fmt.Sprintf("• <b>Tool:</b> <code>%s</code>\n", html.EscapeString(req.Tool)))
	sb.WriteString(fmt.Sprintf("• <b>Risiko:</b> <b>%s</b>\n", html.EscapeString(risk)))
	if req.Action != "" {
		sb.WriteString(fmt.Sprintf("• <b>Alasan:</b> %s\n", html.EscapeString(req.Action)))
	}
	sb.WriteString("\n<b>Aksi yang akan dijalankan:</b>\n")
	sb.WriteString(fmt.Sprintf("<pre>%s</pre>\n\n", html.EscapeString(detail)))
	sb.WriteString(fmt.Sprintf("<i>Konfirmasi hanya berlaku di chat ini dan kedaluwarsa dalam %d detik. Jika ditolak, aksi tidak dijalankan.</i>", int(m.timeout.Seconds())))
	baseTxt := sb.String()

	menu := &tele.ReplyMarkup{}
	btnOnce := menu.Data("✅ Izinkan Sekali", "apv_once_"+id)
	btnAlways := menu.Data("🔁 Selalu Izinkan", "apv_always_"+id)
	btnDeny := menu.Data("❌ Tolak", "apv_deny_"+id)
	menu.Inline(menu.Row(btnOnce, btnAlways), menu.Row(btnDeny))

	p := &pendingApproval{
		id:      id,
		chatID:  chatID,
		userID:  userID,
		req:     req,
		baseTxt: baseTxt,
		result:  make(chan tools.ApprovalDecision, 1),
	}

	m.mu.Lock()
	m.pending[id] = p
	m.mu.Unlock()

	var msg *tele.Message
	var err error
	paused := false
	sharedCard := false
	if target != nil && target.Msg != nil {
		if target.Pause != nil {
			target.Pause()
		}
		paused = true
		defer func() {
			if paused && target.Resume != nil {
				// Resume immediately redraws the progress message (card disappears).
				target.Resume()
			}
		}()
		msg, err = m.bot.Edit(target.Msg, baseTxt, tele.ModeHTML, menu)
		if err != nil {
			// Existing message might be gone; resume progress and fall back to a new card.
			log.Printf("⚠️ [Approval] Gagal memakai pesan progress sebagai kartu, kirim pesan baru: %v", err)
			if target.Resume != nil {
				target.Resume()
			}
			paused = false
			msg, err = m.bot.Send(&tele.Chat{ID: chatID}, baseTxt, tele.ModeHTML, menu)
		} else {
			sharedCard = true
		}
	} else {
		msg, err = m.bot.Send(&tele.Chat{ID: chatID}, baseTxt, tele.ModeHTML, menu)
	}
	if err != nil {
		m.removePending(id)
		return tools.ApprovalDenied, fmt.Errorf("gagal mengirim kartu konfirmasi: %w", err)
	}
	m.mu.Lock()
	if cur, ok := m.pending[id]; ok {
		cur.msg = msg
		cur.shared = sharedCard
	}
	m.mu.Unlock()

	timer := time.NewTimer(m.timeout)
	defer timer.Stop()

	select {
	case dec := <-p.result:
		return dec, nil
	case <-ctx.Done():
		if m.removePending(id) {
			m.clearCard(p)
		}
		return tools.ApprovalDenied, ctx.Err()
	case <-timer.C:
		if m.removePending(id) {
			m.clearCard(p)
		}
		return tools.ApprovalDenied, fmt.Errorf("waktu konfirmasi habis")
	}
}

func (m *ApprovalManager) removePending(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pending[id]; !ok {
		return false
	}
	delete(m.pending, id)
	return true
}

// clearCard removes a standalone approval card once it is resolved (confirmed,
// denied, cancelled or expired) so the chat stays focused on the running task.
// Shared cards live in the progress message, which is redrawn by Resume instead.
func (m *ApprovalManager) clearCard(p *pendingApproval) {
	if p == nil || p.msg == nil || p.shared {
		return
	}
	_ = m.bot.Delete(p.msg)
}

var reApprovalHTMLTags = regexp.MustCompile(`<[^>]+>`)

func plainApprovalText(s string) string {
	return strings.TrimSpace(reApprovalHTMLTags.ReplaceAllString(s, ""))
}

// HandleCallback processes apv_<once|always|deny>_<id> callback buttons.
// data must already have the telebot callback prefix stripped.
func (m *ApprovalManager) HandleCallback(c tele.Context, data string) error {
	if c == nil || c.Callback() == nil {
		return nil
	}
	payload := strings.TrimPrefix(data, "apv_")
	parts := strings.SplitN(payload, "_", 2)
	if len(parts) != 2 {
		return c.Respond(&tele.CallbackResponse{Text: "⚠️ Data konfirmasi tidak valid."})
	}
	action, id := parts[0], parts[1]
	if action != "once" && action != "always" && action != "deny" {
		return c.Respond(&tele.CallbackResponse{Text: "⚠️ Aksi konfirmasi tidak dikenal."})
	}

	m.mu.Lock()
	p, ok := m.pending[id]
	shared := false
	if ok {
		// Validate approver: only the original requester in the exact chat may confirm.
		if c.Chat() == nil || c.Sender() == nil || c.Chat().ID != p.chatID || c.Sender().ID != p.userID {
			m.mu.Unlock()
			return c.Respond(&tele.CallbackResponse{Text: "⛔ Hanya pemohon di chat ini yang dapat mengonfirmasi aksi ini.", ShowAlert: true})
		}
		shared = p.shared
		delete(m.pending, id)
	}
	m.mu.Unlock()
	if !ok {
		return c.Respond(&tele.CallbackResponse{Text: "⚠️ Konfirmasi sudah kedaluwarsa atau sudah diproses."})
	}

	approver := "pengguna"
	if s := c.Sender(); s != nil {
		if s.Username != "" {
			approver = "@" + s.Username
		} else if s.FirstName != "" {
			approver = s.FirstName
		}
	}

	decision := tools.ApprovalDenied
	var status string
	switch action {
	case "once":
		decision = tools.ApprovalOnce
		status = fmt.Sprintf("✅ <b>Diizinkan sekali</b> oleh %s.", html.EscapeString(approver))
	case "always":
		decision = tools.ApprovalAlways
		status = fmt.Sprintf("🔁 <b>Selalu diizinkan</b> untuk perintah ini di chat ini oleh %s.", html.EscapeString(approver))
		if m.db != nil && m.channelID != "" {
			if err := m.db.AddApprovalAllowlist(m.channelID, strconv.FormatInt(p.chatID, 10), strconv.FormatInt(p.userID, 10), p.req.Tool, p.req.ArgsHash, p.req.Detail); err != nil {
				log.Printf("⚠️ [Approval] Gagal menyimpan allowlist: %v", err)
			}
		}
	case "deny":
		status = fmt.Sprintf("❌ <b>Ditolak</b> oleh %s.", html.EscapeString(approver))
	}

	_ = c.Respond(&tele.CallbackResponse{Text: plainApprovalText(status)})
	if !shared {
		m.clearCard(p)
	}
	log.Printf("🛡️ [Approval] %s: tool=%s chat=%d user=%d action=%s hash=%s", decisionLabel(decision), p.req.Tool, p.chatID, p.userID, action, p.req.ArgsHash)

	select {
	case p.result <- decision:
	default:
	}
	return nil
}

func decisionLabel(d tools.ApprovalDecision) string {
	switch d {
	case tools.ApprovalOnce:
		return "ALLOW_ONCE"
	case tools.ApprovalAlways:
		return "ALLOW_ALWAYS"
	default:
		return "DENY"
	}
}

func randomApprovalID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b)
}
