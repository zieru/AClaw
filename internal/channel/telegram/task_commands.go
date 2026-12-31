package telegram

import (
	"fmt"
	"html"
	"strconv"
	"strings"

	"goassistant/internal/agent"
	tele "gopkg.in/telebot.v3"
)

func parseTaskCommandArgs(text, cmd string) string {
	t := strings.TrimSpace(text)
	lower := strings.ToLower(t)
	if !strings.HasPrefix(lower, cmd) {
		return ""
	}
	rest := t[len(cmd):]
	if strings.HasPrefix(rest, "@") {
		if sp := strings.IndexAny(rest, " \n\t"); sp >= 0 {
			rest = rest[sp:]
		} else {
			rest = ""
		}
	}
	return strings.TrimSpace(rest)
}

func taskStatusEmoji(status string) string {
	switch status {
	case "completed":
		return "✅"
	case "failed":
		return "❌"
	case "cancelled":
		return "🛑"
	case "blocked":
		return "⏸️"
	case "budget_exceeded":
		return "💸"
	case "max_rounds":
		return "🏁"
	case "running":
		return "⏳"
	default:
		return "🕓"
	}
}

func (a *BotAdapter) handleTask(c tele.Context) error {
	runner := agent.GetTaskRunner()
	if runner == nil {
		return c.Send("⚠️ TaskRunner otonom belum aktif di server ini.", tele.ModeHTML)
	}
	goal := parseTaskCommandArgs(c.Text(), "/task")
	if goal == "" {
		return c.Send("📌 <b>Cara pakai:</b>\n<code>/task [tujuan lengkap]</code>\n\nContoh:\n<code>/task Cek log error terbaru di /var/log lalu ringkas penyebabnya</code>", tele.ModeHTML)
	}
	rec, err := runner.Submit(agent.TaskSubmitRequest{
		ChannelType: "telegram",
		ChannelID:   a.channelID,
		ChatID:      strconv.FormatInt(c.Chat().ID, 10),
		UserID:      strconv.FormatInt(c.Sender().ID, 10),
		UserName:    c.Sender().Username,
		Goal:        goal,
	})
	if err != nil {
		return c.Send(fmt.Sprintf("❌ Gagal memulai tugas otonom: %v", html.EscapeString(err.Error())), tele.ModeHTML)
	}
	text := fmt.Sprintf("🚀 <b>TUGAS OTONOM DIMULAI</b>\n\n• ID: <code>%s</code>\n• Tujuan: %s\n• Maks ronde: %d\n• Budget token: %d\n\nTugas berjalan di latar belakang. Pantau dengan /tasks atau hentikan dengan /taskstop %s.",
		html.EscapeString(rec.ID), html.EscapeString(goal), rec.MaxRounds, rec.MaxTokens, html.EscapeString(rec.ID))
	return c.Send(text, tele.ModeHTML)
}

func (a *BotAdapter) handleTasks(c tele.Context) error {
	runner := agent.GetTaskRunner()
	if runner == nil {
		return c.Send("⚠️ TaskRunner otonom belum aktif di server ini.", tele.ModeHTML)
	}
	list, err := runner.ListTasks(a.channelID, strconv.FormatInt(c.Chat().ID, 10), 8)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ Gagal mengambil daftar tugas: %v", err), tele.ModeHTML)
	}
	if len(list) == 0 {
		return c.Send("ℹ️ Belum ada tugas otonom di chat ini. Mulai dengan <code>/task [tujuan]</code>.", tele.ModeHTML)
	}
	var sb strings.Builder
	sb.WriteString("🤖 <b>DAFTAR TUGAS OTONOM</b>\n\n")
	for _, t := range list {
		sb.WriteString(fmt.Sprintf("%s <code>%s</code> • %s • ronde %d/%d • ~%d token\n",
			taskStatusEmoji(t.Status), html.EscapeString(t.ID), html.EscapeString(strings.ToUpper(t.Status)), t.RoundsUsed, t.MaxRounds, t.TokensUsed))
		sb.WriteString(fmt.Sprintf("   Tujuan: %s\n", html.EscapeString(truncateRunes(t.Goal, 90))))
		if strings.TrimSpace(t.Result) != "" {
			sb.WriteString(fmt.Sprintf("   Hasil: %s\n", html.EscapeString(truncateRunes(t.Result, 140))))
		}
		sb.WriteString("\n")
	}
	return c.Send(sb.String(), tele.ModeHTML)
}

func (a *BotAdapter) handleTaskStop(c tele.Context) error {
	runner := agent.GetTaskRunner()
	if runner == nil {
		return c.Send("⚠️ TaskRunner otonom belum aktif di server ini.", tele.ModeHTML)
	}
	id := parseTaskCommandArgs(c.Text(), "/taskstop")
	if id == "" {
		return c.Send("📌 <b>Cara pakai:</b> <code>/taskstop [task-id]</code>\nLihat ID di /tasks.", tele.ModeHTML)
	}
	if err := runner.CancelTask(a.channelID, strconv.FormatInt(c.Chat().ID, 10), id); err != nil {
		return c.Send(fmt.Sprintf("❌ %v", html.EscapeString(err.Error())), tele.ModeHTML)
	}
	return c.Send(fmt.Sprintf("🛑 Tugas <code>%s</code> dibatalkan.", html.EscapeString(id)), tele.ModeHTML)
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "..."
}
