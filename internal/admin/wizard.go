package admin

import (
	"context"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	bf "goassistant/internal/bifrost"
	"goassistant/internal/provider"
	"goassistant/internal/proxy"
	"goassistant/internal/storage"
	tele "gopkg.in/telebot.v3"
)

type WizardStep int

const (
	StepNone WizardStep = iota
	StepChooseType
	StepCustomDetails
	StepEnterAPIKey
	StepSelectDefaultModel
	StepEnterGeminiWebAuth
	StepEditBaseURL
	StepEditAddKeys
	StepEditReplaceKeys
	StepEditCustomModel
	StepEditProxyGroup
)

type WizardSession struct {
	Step              WizardStep
	IsEditing         bool
	EditingProviderID string
	ModelPage         int
	ID                string
	Name              string
	Type              string
	BaseURL           string
	APIKeys           []string
	DetectedModels    []string
	DefaultModel      string
	UpdatedAt         time.Time
}

type ProviderWizard struct {
	mu              sync.RWMutex
	sessions        map[int64]*WizardSession
	db              *storage.DB
	providerManager *provider.Manager
	proxyPool       *proxy.Pool
	bot             *tele.Bot
}

func NewProviderWizard(db *storage.DB, pm *provider.Manager, pool *proxy.Pool, bot *tele.Bot) *ProviderWizard {
	return &ProviderWizard{
		sessions:        make(map[int64]*WizardSession),
		db:              db,
		providerManager: pm,
		proxyPool:       pool,
		bot:             bot,
	}
}

// StartWizard launches the interactive setup wizard for creating a new provider
func (w *ProviderWizard) StartWizard(c tele.Context) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.Lock()
	w.sessions[userID] = &WizardSession{
		Step:      StepChooseType,
		UpdatedAt: time.Now(),
	}
	w.mu.Unlock()

	text := "🧙‍♂️ <b>SETUP WIZARD PROVIDER AI</b> (Langkah 1/3)\n\n" +
		"Pilih jenis provider yang ingin Anda hubungkan ke GoAssistant:"

	menu := &tele.ReplyMarkup{}
	btn9Router := menu.Data("⚡ 9Router Gateway", "wiz_type_9router")
	btnDahl := menu.Data("🌐 Dahl Inference", "wiz_type_dahl")
	btnOpenAI := menu.Data("🟢 OpenAI Official", "wiz_type_openai")
	btnDeepSeek := menu.Data("🤖 DeepSeek Official", "wiz_type_deepseek")
	btnGroq := menu.Data("🚀 Groq (Llama 3.3)", "wiz_type_groq")
	btnGemini := menu.Data("✨ Google Gemini", "wiz_type_gemini")
	btnGeminiWeb := menu.Data("🌐 Gemini Web (gemini-web2api)", "wiz_type_gemini_web")
	btnClaude := menu.Data("🧠 Anthropic Claude", "wiz_type_anthropic")
	btnOllama := menu.Data("🦙 Ollama Local", "wiz_type_ollama")
	btnCustom := menu.Data("⚙️ Custom Endpoint", "wiz_type_custom")
	btnCancel := menu.Data("❌ Batal", "wiz_cancel")

	menu.Inline(
		menu.Row(btn9Router, btnDahl),
		menu.Row(btnOpenAI, btnDeepSeek),
		menu.Row(btnGroq, btnGemini),
		menu.Row(btnGeminiWeb, btnClaude),
		menu.Row(btnOllama, btnCustom),
		menu.Row(btnCancel),
	)

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

// StartEditWizard launches the interactive editor for existing providers
func (w *ProviderWizard) StartEditWizard(c tele.Context, targetProvID string) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID

	if targetProvID != "" {
		p, err := w.db.GetProvider(targetProvID)
		if err != nil || p == nil {
			return c.Reply(fmt.Sprintf("❌ Provider dengan ID '<code>%s</code>' tidak ditemukan.", html.EscapeString(targetProvID)), tele.ModeHTML)
		}
		w.mu.Lock()
		w.sessions[userID] = &WizardSession{
			IsEditing:         true,
			EditingProviderID: p.ID,
			UpdatedAt:         time.Now(),
		}
		w.mu.Unlock()
		return w.RenderProviderEditDashboard(c, p)
	}

	// Show list of existing providers to choose from
	providers, err := w.db.ListProviders()
	if err != nil || len(providers) == 0 {
		return c.Reply("⚠️ Belum ada provider AI yang terdaftar. Gunakan tombol <b>🧙‍♂️ Setup Wizard</b> untuk menambahkan provider baru.", tele.ModeHTML)
	}

	w.mu.Lock()
	w.sessions[userID] = &WizardSession{
		IsEditing: true,
		UpdatedAt: time.Now(),
	}
	w.mu.Unlock()

	text := "✏️ <b>WIZARD EDIT PROVIDER AI</b>\n\nPilih provider yang ingin Anda ubah konfigurasinya:"

	menu := &tele.ReplyMarkup{}
	var rows []tele.Row

	for _, p := range providers {
		provCopy := p
		statusIcon := "🟢"
		if !provCopy.IsActive {
			statusIcon = "🔴"
		}
		btn := menu.Data(fmt.Sprintf("%s %s (%s)", statusIcon, provCopy.Name, provCopy.ID), fmt.Sprintf("wiz_ed_pick_%s", provCopy.ID))
		rows = append(rows, menu.Row(btn))
	}

	btnCancel := menu.Data("⬅️ Kembali ke Menu Provider", "menu_providers")
	rows = append(rows, menu.Row(btnCancel))
	menu.Inline(rows...)

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

// RenderProviderEditDashboard displays the full interactive edit options for a provider
func (w *ProviderWizard) RenderProviderEditDashboard(c tele.Context, p *storage.ProviderRecord) error {
	statusText := "🟢 <b>Aktif</b>"
	if !p.IsActive {
		statusText = "🔴 <b>Nonaktif</b>"
	}

	keyCount := len(p.APIKeys)
	if keyCount == 0 && p.APIKey != "" {
		keyCount = 1
	}

	proxyStatus := "⚪ <i>Direct / Off</i>"
	if p.ProxyEnabled {
		grp := p.ProxyGroup
		if grp == "" {
			grp = "default"
		}
		proxyStatus = fmt.Sprintf("🟢 <b>Aktif</b> (Group: <code>%s</code>)", html.EscapeString(grp))
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🛠️ <b>EDIT PROVIDER: %s</b> (<code>%s</code>)\n\n", html.EscapeString(p.Name), html.EscapeString(p.ID)))
	sb.WriteString(fmt.Sprintf("• <b>Status:</b> %s\n", statusText))
	sb.WriteString(fmt.Sprintf("• <b>Tipe:</b> <code>%s</code>\n", html.EscapeString(p.Type)))
	sb.WriteString(fmt.Sprintf("• <b>Default Model:</b> <code>%s</code>\n", html.EscapeString(p.DefaultModel)))
	sb.WriteString(fmt.Sprintf("• <b>Model:</b> %d model (%d aktif | %d nonaktif)\n", len(p.Models), len(p.EnabledModels()), len(p.DisabledModels)))
	sb.WriteString(fmt.Sprintf("• <b>Key Pool:</b> %d key (Strategi: <code>%s</code>)\n", keyCount, html.EscapeString(p.KeyStrategy)))
	sb.WriteString(fmt.Sprintf("• <b>Proxy Upstream:</b> %s\n", proxyStatus))
	if p.BaseURL != "" {
		sb.WriteString(fmt.Sprintf("• <b>Base URL:</b> <code>%s</code>\n", html.EscapeString(p.BaseURL)))
	}
	sb.WriteString("\nPilih pengaturan yang ingin diubah:")

	menu := &tele.ReplyMarkup{}
	btnDetect := menu.Data("🔄 Auto-Detect Models", "wiz_ed_detect")
	btnDefMod := menu.Data("⭐ Ganti Default Model", "wiz_ed_defmod")
	btnModels := menu.Data("🎛️ On/Off Model", "wiz_ed_models")
	btnKeysRep := menu.Data("🔑 Ganti Semua Key", "wiz_ed_keys_rep")
	btnKeysAdd := menu.Data("➕ Tambah Key", "wiz_ed_keys_add")
	btnKeyStrat := menu.Data("🔀 Strategi Key", "wiz_ed_keystrat")
	btnBaseURL := menu.Data("🌐 Ubah Base URL", "wiz_ed_baseurl")
	btnProxy := menu.Data("🛡️ Set Proxy Pool", "wiz_ed_proxy")
	btnToggle := menu.Data("🔘 Toggle Aktif/Nonaktif", "wiz_ed_toggle")
	btnDel := menu.Data("🗑️ Hapus Provider", "wiz_ed_del")
	btnBack := menu.Data("⬅️ Selesai / Kembali", "menu_providers")

	rows := []tele.Row{
		menu.Row(btnDetect, btnDefMod),
		menu.Row(btnModels, btnKeyStrat),
		menu.Row(btnKeysRep, btnKeysAdd),
		menu.Row(btnBaseURL, btnProxy),
		menu.Row(btnToggle, btnDel),
	}

	if p.Type == "gemini_web" || p.Type == "gemini_scrape" {
		btnUpdateGemini := menu.Data("📦 Update gemini-web2api", "wiz_gemini_update")
		btnTestGemini := menu.Data("🧪 Test Runner", "wiz_gemini_test")
		rows = append(rows, menu.Row(btnUpdateGemini, btnTestGemini))
	}

	rows = append(rows, menu.Row(btnBack))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// HandleTypeSelect processes provider type choice for setup wizard
func (w *ProviderWizard) HandleTypeSelect(c tele.Context, pType string) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.Lock()
	sess, exists := w.sessions[userID]
	if !exists {
		sess = &WizardSession{UpdatedAt: time.Now()}
		w.sessions[userID] = sess
	}
	sess.Type = strings.ToLower(pType)
	sess.UpdatedAt = time.Now()
	w.mu.Unlock()

	switch sess.Type {
	case "9router":
		sess.ID = "9router"
		sess.Name = "9Router Gateway"
		sess.BaseURL = "https://api.9router.com/v1"
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "dahl":
		sess.ID = "dahl"
		sess.Name = "Dahl Inference"
		sess.BaseURL = "https://inference.dahl.global/v1"
		sess.DefaultModel = "MiniMaxAI/MiniMax-M2.7"
		sess.DetectedModels = []string{"MiniMaxAI/MiniMax-M2.7", "deepseek-ai/DeepSeek-V4-Flash-0731"}
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "openai":
		sess.ID = "openai"
		sess.Name = "OpenAI Official"
		sess.BaseURL = "https://api.openai.com/v1"
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "deepseek":
		sess.ID = "deepseek"
		sess.Name = "DeepSeek Official"
		sess.BaseURL = "https://api.deepseek.com/v1"
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "groq":
		sess.ID = "groq"
		sess.Name = "Groq Cloud"
		sess.BaseURL = "https://api.groq.com/openai/v1"
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "gemini":
		sess.ID = "gemini"
		sess.Name = "Google Gemini"
		sess.BaseURL = "https://generativelanguage.googleapis.com"
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "gemini_web", "gemini_scrape":
		sess.ID = "gemini_web"
		sess.Name = "Gemini Web (gemini-web2api)"
		sess.Type = "gemini_web"
		sess.BaseURL = "https://gemini.google.com"
		sess.Step = StepEnterGeminiWebAuth
		sess.DetectedModels = []string{
			"gemini-3.5-flash-thinking",
			"gemini-3.6-flash",
			"gemini-3.7-flash",
			"gemini-auto",
			"gemini-flash-lite",
			"gemini-3.1-pro",
		}
		sess.DefaultModel = "gemini-3.5-flash-thinking"
		return w.promptGeminiWebAuth(c, sess)

	case "anthropic":
		sess.ID = "anthropic"
		sess.Name = "Anthropic Claude"
		sess.BaseURL = "https://api.anthropic.com"
		sess.Step = StepEnterAPIKey
		return w.promptAPIKey(c, sess)

	case "ollama":
		sess.ID = "ollama"
		sess.Name = "Ollama Local"
		sess.BaseURL = "http://localhost:11434/v1"
		sess.APIKeys = []string{""}
		return w.autoDiscoverAndPromptModels(c, sess)

	case "custom":
		sess.Step = StepCustomDetails
		text := "⚙️ <b>CUSTOM PROVIDER SETUP</b>\n\n" +
			"Kirimkan format identitas provider dengan format:\n" +
			"<code>id|Nama Provider|Base_URL</code>\n\n" +
			"<b>Contoh:</b>\n" +
			"<code>together|Together AI|https://api.together.xyz/v1</code>\n" +
			"<code>vllm|Local vLLM Server|http://192.168.1.100:8000/v1</code>"
		return c.EditOrSend(text, tele.ModeHTML)
	}

	return nil
}

func (w *ProviderWizard) promptGeminiWebAuth(c tele.Context, sess *WizardSession) error {
	text := "🌐 <b>SETUP GEMINI WEB (gemini-web2api)</b>\n\n" +
		"Provider ini menggunakan integrasi <b>gemini-web2api</b> (File IPC):\n\n" +
		"✨ <b>Zero Authentication (Bebas Login):</b>\n" +
		"• Model <code>gemini-3.5-flash-thinking</code>, <code>gemini-3.6-flash</code>, dan lainnya dapat langsung digunakan tanpa akun Google.\n\n" +
		"🍪 <b>Cookie Google (Opsional):</b>\n" +
		"• Jika Anda memiliki langganan <b>Gemini Advanced</b> dan ingin model Pro, Anda dapat mengirimkan cookie <code>__Secure-1PSID</code> atau teks cookie.\n\n" +
		"Pilih <b>Aktifkan Langsung (Zero Auth)</b> untuk segera mulai, atau kirimkan cookie Anda:"

	menu := &tele.ReplyMarkup{}
	btnZero := menu.Data("⚡ Aktifkan Langsung (Zero Auth)", "wiz_gemini_activate_zero")
	btnCancel := menu.Data("❌ Batal Setup", "wiz_cancel")
	menu.Inline(menu.Row(btnZero), menu.Row(btnCancel))

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

func (w *ProviderWizard) promptAPIKey(c tele.Context, sess *WizardSession) error {
	tip := "💡 <i>Tips: Anda dapat mengirim lebih dari 1 key (pisahkan dengan koma atau baris baru) untuk mengaktifkan fitur rotasi & failover otomatis.</i>"
	if sess.Type == "dahl" {
		tip = "💡 <i>Tips Dahl: Dapatkan API Key di <a href=\"https://inference.dahl.global/account\">https://inference.dahl.global/account</a> dan pastikan saldo/token telah dialokasikan di <a href=\"https://inference.dahl.global/docs/tokens/\">Token Pool</a>.</i>"
	}
	text := fmt.Sprintf("🔑 <b>MASUKKAN API KEY</b> (%s)\n\n"+
		"Silakan kirimkan API Key untuk <b>%s</b>.\n\n"+
		"%s",
		html.EscapeString(sess.Name), html.EscapeString(sess.Name), tip)

	menu := &tele.ReplyMarkup{}
	btnCancel := menu.Data("❌ Batal Setup", "wiz_cancel")
	menu.Inline(menu.Row(btnCancel))

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

// HandleTextMessage handles text sent during wizard state (Setup & Edit)
func (w *ProviderWizard) HandleTextMessage(c tele.Context) (bool, error) {
	if c.Sender() == nil {
		return false, nil
	}
	userID := c.Sender().ID

	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.Step == StepNone {
		return false, nil // Not in wizard mode
	}

	msgText := strings.TrimSpace(c.Text())
	if msgText == "/cancel" || strings.EqualFold(msgText, "batal") {
		provID := sess.EditingProviderID
		w.CancelWizard(userID)
		if sess.IsEditing && provID != "" {
			p, _ := w.db.GetProvider(provID)
			if p != nil {
				return true, w.RenderProviderEditDashboard(c, p)
			}
		}
		return true, c.Reply("❌ Operasi wizard dibatalkan.")
	}

	switch sess.Step {
	case StepEnterGeminiWebAuth:
		_ = c.Notify(tele.Typing)
		if strings.EqualFold(msgText, "skip") || strings.EqualFold(msgText, "zero") || msgText == "-" {
			sess.APIKeys = []string{""}
			return true, w.finishWizard(c, sess)
		}

		parsedCookies, err := provider.ParseGoogleAuthInput(msgText)
		var rawCookieStr string
		if err != nil {
			rawCookieStr = msgText
		} else {
			var cookieParts []string
			for k, v := range parsedCookies {
				cookieParts = append(cookieParts, fmt.Sprintf("%s=%s", k, v))
			}
			rawCookieStr = strings.Join(cookieParts, "; ")
		}

		sess.APIKeys = []string{rawCookieStr}
		return true, w.finishWizard(c, sess)

	case StepCustomDetails:
		parts := strings.Split(msgText, "|")
		if len(parts) < 3 {
			return true, c.Reply("⚠️ Format salah! Gunakan: <code>id|Nama|BaseURL</code>\nContoh: <code>myai|My AI|https://api.myai.com/v1</code>", tele.ModeHTML)
		}
		sess.ID = strings.TrimSpace(parts[0])
		sess.Name = strings.TrimSpace(parts[1])
		rawBaseURL := strings.TrimSpace(parts[2])
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/")
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/chat/completions")
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/chat")
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/completions")
		sess.BaseURL = rawBaseURL
		sess.Step = StepEnterAPIKey
		return true, w.promptAPIKey(c, sess)

	case StepEnterAPIKey:
		rawKeys := strings.FieldsFunc(msgText, func(r rune) bool {
			return r == ',' || r == '\n' || r == ';'
		})
		var cleanKeys []string
		for _, k := range rawKeys {
			k = strings.TrimSpace(k)
			if k != "" {
				cleanKeys = append(cleanKeys, k)
			}
		}

		if len(cleanKeys) == 0 {
			cleanKeys = []string{msgText}
		}
		sess.APIKeys = cleanKeys
		return true, w.autoDiscoverAndPromptModels(c, sess)

	case StepSelectDefaultModel:
		sess.DefaultModel = msgText
		return true, w.finishWizard(c, sess)

	case StepEditBaseURL:
		p, err := w.db.GetProvider(sess.EditingProviderID)
		if err != nil || p == nil {
			w.CancelWizard(userID)
			return true, c.Reply("❌ Provider tidak ditemukan.")
		}
		rawBaseURL := strings.TrimSpace(msgText)
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/")
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/chat/completions")
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/chat")
		rawBaseURL = strings.TrimSuffix(rawBaseURL, "/completions")
		p.BaseURL = rawBaseURL
		_ = w.db.SaveProvider(p)
		w.syncProviderToManager(p)
		sess.Step = StepNone
		_ = c.Reply(fmt.Sprintf("✅ Base URL untuk <b>%s</b> berhasil diubah ke: <code>%s</code>", html.EscapeString(p.Name), html.EscapeString(p.BaseURL)), tele.ModeHTML)
		return true, w.RenderProviderEditDashboard(c, p)

	case StepEditReplaceKeys:
		p, err := w.db.GetProvider(sess.EditingProviderID)
		if err != nil || p == nil {
			w.CancelWizard(userID)
			return true, c.Reply("❌ Provider tidak ditemukan.")
		}
		rawKeys := strings.FieldsFunc(msgText, func(r rune) bool {
			return r == ',' || r == '\n' || r == ';'
		})
		var cleanKeys []string
		for _, k := range rawKeys {
			k = strings.TrimSpace(k)
			if k != "" {
				cleanKeys = append(cleanKeys, k)
			}
		}
		if len(cleanKeys) == 0 {
			cleanKeys = []string{msgText}
		}
		p.APIKeys = cleanKeys
		p.APIKey = cleanKeys[0]
		_ = w.db.SaveProvider(p)
		w.syncProviderToManager(p)
		sess.Step = StepNone
		_ = c.Reply(fmt.Sprintf("✅ Key pool untuk <b>%s</b> berhasil diganti (%d key aktif)!", html.EscapeString(p.Name), len(p.APIKeys)), tele.ModeHTML)
		return true, w.RenderProviderEditDashboard(c, p)

	case StepEditAddKeys:
		p, err := w.db.GetProvider(sess.EditingProviderID)
		if err != nil || p == nil {
			w.CancelWizard(userID)
			return true, c.Reply("❌ Provider tidak ditemukan.")
		}
		rawKeys := strings.FieldsFunc(msgText, func(r rune) bool {
			return r == ',' || r == '\n' || r == ';'
		})
		addedCount := 0
		for _, k := range rawKeys {
			k = strings.TrimSpace(k)
			if k != "" && !contains(p.APIKeys, k) {
				p.APIKeys = append(p.APIKeys, k)
				addedCount++
			}
		}
		if len(p.APIKeys) > 0 && p.APIKey == "" {
			p.APIKey = p.APIKeys[0]
		}
		_ = w.db.SaveProvider(p)
		w.syncProviderToManager(p)
		sess.Step = StepNone
		_ = c.Reply(fmt.Sprintf("✅ Berhasil menambahkan %d key baru ke <b>%s</b>! Total pool: %d key.", addedCount, html.EscapeString(p.Name), len(p.APIKeys)), tele.ModeHTML)
		return true, w.RenderProviderEditDashboard(c, p)

	case StepEditCustomModel:
		p, err := w.db.GetProvider(sess.EditingProviderID)
		if err != nil || p == nil {
			w.CancelWizard(userID)
			return true, c.Reply("❌ Provider tidak ditemukan.")
		}
		p.DefaultModel = msgText
		if !contains(p.Models, msgText) {
			p.Models = append(p.Models, msgText)
		}
		_ = w.db.SaveProvider(p)
		w.syncProviderToManager(p)
		sess.Step = StepNone
		_ = c.Reply(fmt.Sprintf("✅ Default model untuk <b>%s</b> diset ke: <code>%s</code>", html.EscapeString(p.Name), html.EscapeString(p.DefaultModel)), tele.ModeHTML)
		return true, w.RenderProviderEditDashboard(c, p)

	case StepEditProxyGroup:
		p, err := w.db.GetProvider(sess.EditingProviderID)
		if err != nil || p == nil {
			w.CancelWizard(userID)
			return true, c.Reply("❌ Provider tidak ditemukan.")
		}
		p.ProxyEnabled = true
		p.ProxyGroup = strings.ToLower(msgText)
		_ = w.db.SaveProvider(p)
		w.syncProviderToManager(p)
		sess.Step = StepNone
		_ = c.Reply(fmt.Sprintf("✅ Proxy pool group untuk <b>%s</b> diset ke <code>%s</code>!", html.EscapeString(p.Name), html.EscapeString(p.ProxyGroup)), tele.ModeHTML)
		return true, w.RenderProviderEditDashboard(c, p)
	}

	return false, nil
}

func (w *ProviderWizard) autoDiscoverAndPromptModels(c tele.Context, sess *WizardSession) error {
	_ = c.Notify(tele.Typing)
	_ = c.Send("🔍 <i>Menghubungi endpoint /models untuk mendeteksi model yang tersedia...</i>", tele.ModeHTML)

	firstKey := ""
	if len(sess.APIKeys) > 0 {
		firstKey = sess.APIKeys[0]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	detected, err := provider.FetchRemoteModels(ctx, sess.Type, sess.BaseURL, firstKey, nil)
	if err != nil || len(detected) == 0 {
		// Fallback default list
		sess.DetectedModels = []string{"gpt-4o-mini", "gpt-4o", "deepseek-chat"}
		if sess.Type == "gemini" {
			sess.DetectedModels = []string{"gemini-2.0-flash", "gemini-1.5-pro", "gemini-1.5-flash"}
		} else if sess.Type == "anthropic" {
			sess.DetectedModels = []string{"claude-3-5-sonnet-20241022", "claude-3-5-haiku-20241022"}
		}
	} else {
		sess.DetectedModels = detected
	}

	sess.Step = StepSelectDefaultModel
	return w.renderDetectedModelPicker(c, sess, -1, 0)
}

// renderDetectedModelPicker renders the default-model picker for a provider
// being created. Providers whose models use subprovider prefixes get a
// subprovider chooser first (groupIdx < 0); flat providers go straight to the
// paginated model list.
func (w *ProviderWizard) renderDetectedModelPicker(c tele.Context, sess *WizardSession, groupIdx, page int) error {
	groups, hasSub := GroupModelsBySubprovider(sess.DetectedModels)
	if NeedsSubproviderStep(groups, hasSub) {
		if groupIdx < 0 {
			return w.renderDetectedModelGroups(c, sess, groups, page)
		}
		if groupIdx >= len(groups) {
			groupIdx = 0
		}
		return w.renderDetectedModelGroupModels(c, sess, groups, groupIdx, page)
	}

	menu := &tele.ReplyMarkup{}
	res := BuildModelPickerRows(menu, sess.DetectedModels, ModelPickerOptions{
		Page:          page,
		PerPage:       DefaultPickerPerPage,
		Columns:       2,
		LabelMaxRunes: 32,
		PagePrefix:    "wiz_sel",
		NoopData:      "wiz_noop",
		PageData:      func(p int) string { return fmt.Sprintf("wiz_sel_p_%d", p) },
		Data:          func(globalIdx int, model string) string { return fmt.Sprintf("wiz_sel_%d", globalIdx) },
	})

	var sb strings.Builder
	sb.WriteString("🎉 <b>DETEKSI MODEL BERHASIL!</b>\n\n")
	sb.WriteString(fmt.Sprintf("Ditemukan <b>%d model</b> aktif di endpoint <code>%s</code>.\n", res.Page.Total, html.EscapeString(sess.BaseURL)))
	if res.Page.TotalPages > 1 {
		sb.WriteString(fmt.Sprintf("Halaman <code>%d/%d</code>\n", res.Page.Page+1, res.Page.TotalPages))
	}
	sb.WriteString("\nPilih salah satu model di bawah sebagai <b>Default Model</b> (atau ketik nama model khusus):")

	rows := res.Rows
	btnCancel := menu.Data("❌ Batal", "wiz_cancel")
	rows = append(rows, menu.Row(btnCancel))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// renderDetectedModelGroups renders the subprovider chooser during setup.
func (w *ProviderWizard) renderDetectedModelGroups(c tele.Context, sess *WizardSession, groups []ModelSubproviderGroup, page int) error {
	menu := &tele.ReplyMarkup{}
	res := BuildSubproviderGroupRows(menu, groups, StringPickerOptions{
		Page:       page,
		PerPage:    DefaultPickerPerPage,
		Columns:    2,
		PagePrefix: "wiz_sel_gp",
		NoopData:   "wiz_noop",
		PageData:   func(p int) string { return fmt.Sprintf("wiz_sel_gp_%d", p) },
		Data:       func(idx int, _ string) string { return fmt.Sprintf("wiz_sel_g_%d", idx) },
	})

	var sb strings.Builder
	sb.WriteString("🎉 <b>DETEKSI MODEL BERHASIL!</b>\n\n")
	sb.WriteString(fmt.Sprintf("Ditemukan <b>%d model</b> dalam <b>%d subprovider</b> di endpoint <code>%s</code>.\n", len(sess.DetectedModels), len(groups), html.EscapeString(sess.BaseURL)))
	if res.Page.TotalPages > 1 {
		sb.WriteString(fmt.Sprintf("Halaman <code>%d/%d</code>\n", res.Page.Page+1, res.Page.TotalPages))
	}
	sb.WriteString("\nPilih <b>subprovider</b> terlebih dahulu, lalu pilih model (atau ketik nama model khusus):")

	rows := res.Rows
	btnCancel := menu.Data("❌ Batal", "wiz_cancel")
	rows = append(rows, menu.Row(btnCancel))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// renderDetectedModelGroupModels renders models inside one subprovider group.
func (w *ProviderWizard) renderDetectedModelGroupModels(c tele.Context, sess *WizardSession, groups []ModelSubproviderGroup, groupIdx, page int) error {
	group := groups[groupIdx]
	idxMap := ModelIndexByName(sess.DetectedModels)

	menu := &tele.ReplyMarkup{}
	res := BuildModelPickerRows(menu, group.Models, ModelPickerOptions{
		Page:          page,
		PerPage:       DefaultPickerPerPage,
		Columns:       2,
		LabelMaxRunes: 32,
		PagePrefix:    "wiz_sel_mg",
		NoopData:      "wiz_noop",
		PageData:      func(p int) string { return fmt.Sprintf("wiz_sel_mg_%d_%d", groupIdx, p) },
		Label: func(_ int, m string) string {
			return SubproviderModelLabel(m, "", false, "", 32)
		},
		Data: func(_ int, m string) string {
			return fmt.Sprintf("wiz_sel_%d", idxMap[m])
		},
	})

	var sb strings.Builder
	sb.WriteString("🎉 <b>DETEKSI MODEL BERHASIL!</b>\n\n")
	sb.WriteString(fmt.Sprintf("Endpoint: <code>%s</code>\n", html.EscapeString(sess.BaseURL)))
	sb.WriteString(fmt.Sprintf("Subprovider: 📁 <b>%s</b> (%d model)\n", html.EscapeString(group.DisplayName()), len(group.Models)))
	if res.Page.TotalPages > 1 {
		sb.WriteString(fmt.Sprintf("Halaman <code>%d/%d</code>\n", res.Page.Page+1, res.Page.TotalPages))
	}
	sb.WriteString("\nPilih salah satu model di bawah sebagai <b>Default Model</b> (atau ketik nama model khusus):")

	rows := res.Rows
	btnGroups := menu.Data("⬅️ Pilih Subprovider", "wiz_sel_gp_0")
	btnCancel := menu.Data("❌ Batal", "wiz_cancel")
	rows = append(rows, menu.Row(btnGroups), menu.Row(btnCancel))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// loadSetupModelPickerSession returns the active setup wizard session if it is
// still waiting for a default model choice.
func (w *ProviderWizard) loadSetupModelPickerSession(c tele.Context) (*WizardSession, error) {
	if c.Sender() == nil {
		return nil, nil
	}
	w.mu.RLock()
	sess, exists := w.sessions[c.Sender().ID]
	w.mu.RUnlock()
	if !exists || sess.Step != StepSelectDefaultModel || len(sess.DetectedModels) == 0 {
		return nil, c.Reply("⚠️ Sesi wizard sudah berakhir. Ketik <code>/wizard</code> untuk mulai kembali.", tele.ModeHTML)
	}
	return sess, nil
}

// HandleModelPage navigates the flat default-model picker during setup.
func (w *ProviderWizard) HandleModelPage(c tele.Context, page int) error {
	sess, errReply := w.loadSetupModelPickerSession(c)
	if errReply != nil || sess == nil {
		return errReply
	}
	return w.renderDetectedModelPicker(c, sess, -1, page)
}

// HandleModelGroupPage paginates the subprovider chooser during setup.
func (w *ProviderWizard) HandleModelGroupPage(c tele.Context, page int) error {
	sess, errReply := w.loadSetupModelPickerSession(c)
	if errReply != nil || sess == nil {
		return errReply
	}
	return w.renderDetectedModelPicker(c, sess, -1, page)
}

// HandleModelGroup selects a subprovider during setup and shows its models.
func (w *ProviderWizard) HandleModelGroup(c tele.Context, groupIdx int) error {
	sess, errReply := w.loadSetupModelPickerSession(c)
	if errReply != nil || sess == nil {
		return errReply
	}
	return w.renderDetectedModelPicker(c, sess, groupIdx, 0)
}

// HandleModelGroupModelsPage paginates models inside a subprovider during setup.
func (w *ProviderWizard) HandleModelGroupModelsPage(c tele.Context, groupIdx, page int) error {
	sess, errReply := w.loadSetupModelPickerSession(c)
	if errReply != nil || sess == nil {
		return errReply
	}
	return w.renderDetectedModelPicker(c, sess, groupIdx, page)
}

// HandleModelSelect processes model chosen from button during setup wizard
func (w *ProviderWizard) HandleModelSelect(c tele.Context, modelIndex int) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.Step != StepSelectDefaultModel {
		return c.Reply("⚠️ Sesi wizard sudah berakhir. Ketik <code>/wizard</code> untuk mulai kembali.", tele.ModeHTML)
	}

	if modelIndex >= 0 && modelIndex < len(sess.DetectedModels) {
		sess.DefaultModel = sess.DetectedModels[modelIndex]
	} else if len(sess.DetectedModels) > 0 {
		sess.DefaultModel = sess.DetectedModels[0]
	} else {
		sess.DefaultModel = "gpt-4o-mini"
	}

	return w.finishWizard(c, sess)
}

func (w *ProviderWizard) finishWizard(c tele.Context, sess *WizardSession) error {
	firstKey := ""
	if len(sess.APIKeys) > 0 {
		firstKey = sess.APIKeys[0]
	}

	record := &storage.ProviderRecord{
		ID:           sess.ID,
		Name:         sess.Name,
		Type:         sess.Type,
		BaseURL:      sess.BaseURL,
		APIKey:       firstKey,
		APIKeys:      sess.APIKeys,
		DefaultModel: sess.DefaultModel,
		Models:       sess.DetectedModels,
		Strategy:     "failsafe",
		KeyStrategy:  "round-robin",
		IsActive:     true,
		Priority:     10,
	}

	if err := w.db.SaveProvider(record); err != nil {
		return c.Send(fmt.Sprintf("❌ Gagal menyimpan ke database: %v", html.EscapeString(err.Error())))
	}

	w.syncProviderToManager(record)
	w.CancelWizard(c.Sender().ID)

	text := fmt.Sprintf("✅ <b>PROVIDER BERHASIL DIAKTIFKAN!</b>\n\n"+
		"🤖 <b>Nama:</b> %s (<code>%s</code>)\n"+
		"🌐 <b>Tipe:</b> <code>%s</code>\n"+
		"⭐ <b>Default Model:</b> <code>%s</code>\n"+
		"📦 <b>Model Terdaftar:</b> %d model\n"+
		"🔑 <b>Key Pool:</b> %d key aktif (Rotasi: <code>round-robin</code>)\n\n"+
		"<i>Provider siap digunakan oleh seluruh bot & channel!</i>",
		html.EscapeString(record.Name), html.EscapeString(record.ID),
		html.EscapeString(record.Type), html.EscapeString(record.DefaultModel),
		len(record.Models), len(record.APIKeys))

	return c.EditOrSend(text, BackToMenuKeyboard(), tele.ModeHTML)
}

// --- Edit Provider Actions ---

// HandleEditAutoDetect runs auto-detect for an existing provider
func (w *ProviderWizard) HandleEditAutoDetect(c tele.Context, providerID string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	_ = c.Notify(tele.Typing)
	_ = c.Send(fmt.Sprintf("🔍 <i>Mendeteksi model dari %s di <code>%s/models</code>...</i>", html.EscapeString(p.Name), html.EscapeString(p.BaseURL)), tele.ModeHTML)

	firstKey := p.APIKey
	if len(p.APIKeys) > 0 {
		firstKey = p.APIKeys[0]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	detected, err := provider.FetchRemoteModels(ctx, p.Type, p.BaseURL, firstKey, nil)
	if err != nil || len(detected) == 0 {
		return c.Reply(fmt.Sprintf("❌ Gagal mendeteksi model: %v", err))
	}

	p.Models = detected
	if p.DefaultModel == "" || !contains(detected, p.DefaultModel) {
		p.DefaultModel = detected[0]
	}

	_ = w.db.SaveProvider(p)
	w.syncProviderToManager(p)

	_ = c.Reply(fmt.Sprintf("🎉 <b>BERHASIL!</b> Ditemukan <b>%d model</b> untuk <b>%s</b>. Default model saat ini: <code>%s</code>", len(detected), html.EscapeString(p.Name), html.EscapeString(p.DefaultModel)), tele.ModeHTML)
	return w.RenderProviderEditDashboard(c, p)
}

// defaultModelsForProvider returns the model list used by the default-model
// picker, falling back to sane defaults when the provider has none registered.
func defaultModelsForProvider(p *storage.ProviderRecord) []string {
	models := append([]string(nil), p.Models...)
	if len(models) == 0 && p.DefaultModel != "" {
		models = []string{p.DefaultModel}
	}
	if len(models) == 0 {
		models = []string{"gpt-4o-mini", "gpt-4o", "deepseek-chat"}
	}
	return models
}

// HandleEditPickDefaultModel shows buttons of registered models to choose a default model
func (w *ProviderWizard) HandleEditPickDefaultModel(c tele.Context, providerID string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	models := defaultModelsForProvider(p)

	if c.Sender() != nil {
		w.mu.Lock()
		w.sessions[c.Sender().ID] = &WizardSession{
			IsEditing:         true,
			EditingProviderID: p.ID,
			Step:              StepEditCustomModel,
			DetectedModels:    models,
			UpdatedAt:         time.Now(),
		}
		w.mu.Unlock()
	}

	return w.renderEditDefaultModelPicker(c, p, models, -1, 0)
}

// renderEditDefaultModelPicker renders the edit-provider default model picker.
// When the provider's models use subprovider prefixes (e.g. "ckey/", "ga/"),
// it first shows a subprovider chooser (groupIdx < 0) and then paginates the
// models inside the chosen subprovider. Providers without prefixed models skip
// the subprovider step entirely.
func (w *ProviderWizard) renderEditDefaultModelPicker(c tele.Context, p *storage.ProviderRecord, models []string, groupIdx, page int) error {
	groups, hasSub := GroupModelsBySubprovider(models)
	if NeedsSubproviderStep(groups, hasSub) {
		if groupIdx < 0 {
			return w.renderEditDefaultModelGroups(c, p, models, groups, page)
		}
		if groupIdx >= len(groups) {
			groupIdx = 0
		}
		return w.renderEditDefaultModelGroupModels(c, p, models, groups, groupIdx, page)
	}

	menu := &tele.ReplyMarkup{}
	res := BuildModelPickerRows(menu, models, ModelPickerOptions{
		Page:          page,
		PerPage:       DefaultPickerPerPage,
		Columns:       2,
		LabelMaxRunes: 30,
		PagePrefix:    "wiz_edm",
		NoopData:      "wiz_noop",
		PageData:      func(pg int) string { return fmt.Sprintf("wiz_edm_p_%d", pg) },
		StarDefault:   true,
		DefaultModel:  p.DefaultModel,
		Data:          func(globalIdx int, model string) string { return fmt.Sprintf("wiz_edm_%d", globalIdx) },
	})

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("⭐ <b>PILIH DEFAULT MODEL UNTUK %s</b>\n\n", html.EscapeString(p.Name)))
	sb.WriteString(fmt.Sprintf("Default Model saat ini: <code>%s</code>\n", html.EscapeString(p.DefaultModel)))
	if res.Page.TotalPages > 1 {
		sb.WriteString(fmt.Sprintf("Halaman <code>%d/%d</code> (Total: <code>%d model</code>)\n", res.Page.Page+1, res.Page.TotalPages, res.Page.Total))
	}
	sb.WriteString("\nPilih model baru dari tombol di bawah, atau ketik nama model khusus di chat:")

	rows := res.Rows
	btnBack := menu.Data("⬅️ Batal / Kembali", fmt.Sprintf("wiz_ed_pick_%s", p.ID))
	rows = append(rows, menu.Row(btnBack))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// renderEditDefaultModelGroups renders the subprovider chooser for the edit
// default model dialog.
func (w *ProviderWizard) renderEditDefaultModelGroups(c tele.Context, p *storage.ProviderRecord, models []string, groups []ModelSubproviderGroup, page int) error {
	menu := &tele.ReplyMarkup{}
	res := BuildSubproviderGroupRows(menu, groups, StringPickerOptions{
		Page:       page,
		PerPage:    DefaultPickerPerPage,
		Columns:    2,
		PagePrefix: "wiz_edm_gp",
		NoopData:   "wiz_noop",
		PageData:   func(pg int) string { return fmt.Sprintf("wiz_edm_gp_%d", pg) },
		Data:       func(idx int, _ string) string { return fmt.Sprintf("wiz_edm_g_%d", idx) },
	})

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("⭐ <b>PILIH DEFAULT MODEL UNTUK %s</b>\n\n", html.EscapeString(p.Name)))
	sb.WriteString(fmt.Sprintf("Default Model saat ini: <code>%s</code>\n", html.EscapeString(p.DefaultModel)))
	sb.WriteString(fmt.Sprintf("Total: <code>%d model</code> dalam <code>%d subprovider</code>\n", len(models), len(groups)))
	if res.Page.TotalPages > 1 {
		sb.WriteString(fmt.Sprintf("Halaman <code>%d/%d</code>\n", res.Page.Page+1, res.Page.TotalPages))
	}
	sb.WriteString("\nPilih <b>subprovider</b> terlebih dahulu, atau ketik nama model lengkap di chat:")

	rows := res.Rows
	btnBack := menu.Data("⬅️ Batal / Kembali", fmt.Sprintf("wiz_ed_pick_%s", p.ID))
	rows = append(rows, menu.Row(btnBack))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// renderEditDefaultModelGroupModels renders paginated models inside one
// subprovider group. Labels strip the subprovider prefix for readability while
// selection callbacks keep the global index in the full model list.
func (w *ProviderWizard) renderEditDefaultModelGroupModels(c tele.Context, p *storage.ProviderRecord, models []string, groups []ModelSubproviderGroup, groupIdx, page int) error {
	group := groups[groupIdx]
	idxMap := ModelIndexByName(models)

	menu := &tele.ReplyMarkup{}
	res := BuildModelPickerRows(menu, group.Models, ModelPickerOptions{
		Page:          page,
		PerPage:       DefaultPickerPerPage,
		Columns:       2,
		LabelMaxRunes: 30,
		PagePrefix:    "wiz_edm_mg",
		NoopData:      "wiz_noop",
		PageData:      func(pg int) string { return fmt.Sprintf("wiz_edm_mg_%d_%d", groupIdx, pg) },
		PrevData:      func(pg int) string { return fmt.Sprintf("wiz_edm_mg_%d_%d", groupIdx, pg) },
		NextData:      func(pg int) string { return fmt.Sprintf("wiz_edm_mg_%d_%d", groupIdx, pg) },
		Label: func(_ int, m string) string {
			return SubproviderModelLabel(m, p.DefaultModel, true, "", 30)
		},
		Data: func(_ int, m string) string {
			return fmt.Sprintf("wiz_edm_%d", idxMap[m])
		},
	})

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("⭐ <b>PILIH DEFAULT MODEL UNTUK %s</b>\n\n", html.EscapeString(p.Name)))
	sb.WriteString(fmt.Sprintf("Default Model saat ini: <code>%s</code>\n", html.EscapeString(p.DefaultModel)))
	sb.WriteString(fmt.Sprintf("Subprovider: 📁 <b>%s</b> (%d model)\n", html.EscapeString(group.DisplayName()), len(group.Models)))
	if res.Page.TotalPages > 1 {
		sb.WriteString(fmt.Sprintf("Halaman <code>%d/%d</code>\n", res.Page.Page+1, res.Page.TotalPages))
	}
	sb.WriteString("\nPilih model dari tombol di bawah, atau ketik nama model khusus di chat:")

	rows := res.Rows
	btnGroups := menu.Data("⬅️ Pilih Subprovider", "wiz_edm_gp_0")
	btnBack := menu.Data("❌ Batal / Kembali", fmt.Sprintf("wiz_ed_pick_%s", p.ID))
	rows = append(rows, menu.Row(btnGroups), menu.Row(btnBack))
	menu.Inline(rows...)

	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// loadEditDefaultPickerContext loads the active provider and model list for the
// edit-provider default model picker.
func (w *ProviderWizard) loadEditDefaultPickerContext(c tele.Context) (*storage.ProviderRecord, []string, error) {
	if c.Sender() == nil {
		return nil, nil, nil
	}
	w.mu.RLock()
	sess, exists := w.sessions[c.Sender().ID]
	w.mu.RUnlock()
	if !exists || sess.EditingProviderID == "" {
		return nil, nil, c.Reply("⚠️ Sesi edit telah berakhir. Gunakan <code>/editprovider</code>.", tele.ModeHTML)
	}
	p, err := w.db.GetProvider(sess.EditingProviderID)
	if err != nil || p == nil {
		return nil, nil, c.Reply("❌ Provider tidak ditemukan.")
	}
	models := sess.DetectedModels
	if len(models) == 0 {
		models = defaultModelsForProvider(p)
	}
	return p, models, nil
}

// HandleEditPickDefaultModelPage navigates the flat or subprovider-group-list
// default model picker.
func (w *ProviderWizard) HandleEditPickDefaultModelPage(c tele.Context, page int) error {
	p, models, errReply := w.loadEditDefaultPickerContext(c)
	if errReply != nil || p == nil {
		return errReply
	}
	return w.renderEditDefaultModelPicker(c, p, models, -1, page)
}

// HandleEditPickDefaultModelGroup selects a subprovider and shows its models.
func (w *ProviderWizard) HandleEditPickDefaultModelGroup(c tele.Context, groupIdx int) error {
	p, models, errReply := w.loadEditDefaultPickerContext(c)
	if errReply != nil || p == nil {
		return errReply
	}
	return w.renderEditDefaultModelPicker(c, p, models, groupIdx, 0)
}

// HandleEditPickDefaultModelGroupModelsPage paginates models inside a subprovider.
func (w *ProviderWizard) HandleEditPickDefaultModelGroupModelsPage(c tele.Context, groupIdx, page int) error {
	p, models, errReply := w.loadEditDefaultPickerContext(c)
	if errReply != nil || p == nil {
		return errReply
	}
	return w.renderEditDefaultModelPicker(c, p, models, groupIdx, page)
}

// HandleEditSetDefaultModel updates the default model from button index
func (w *ProviderWizard) HandleEditSetDefaultModel(c tele.Context, modelIndex int) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.EditingProviderID == "" {
		return c.Reply("⚠️ Sesi edit telah berakhir. Gunakan <code>/editprovider</code>.", tele.ModeHTML)
	}

	p, err := w.db.GetProvider(sess.EditingProviderID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	models := p.Models
	if len(sess.DetectedModels) > 0 {
		models = sess.DetectedModels
	}

	if modelIndex >= 0 && modelIndex < len(models) {
		p.DefaultModel = models[modelIndex]
	}

	_ = w.db.SaveProvider(p)
	w.syncProviderToManager(p)

	w.mu.Lock()
	sess.Step = StepNone
	w.mu.Unlock()

	_ = c.Reply(fmt.Sprintf("✅ Default model untuk <b>%s</b> berhasil diset ke <code>%s</code>!", html.EscapeString(p.Name), html.EscapeString(p.DefaultModel)), tele.ModeHTML)
	return w.RenderProviderEditDashboard(c, p)
}

// HandleEditKeyStrategyMenu shows options for key rotation strategy
func (w *ProviderWizard) HandleEditKeyStrategyMenu(c tele.Context, providerID string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	text := fmt.Sprintf("🔀 <b>STRATEGI ROTASI KEY: %s</b>\n\n"+
		"Strategi saat ini: <code>%s</code>\n\n"+
		"• <b>Round-Robin:</b> Membagi beban request merata ke setiap key secara berurutan.\n"+
		"• <b>Failover:</b> Selalu menggunakan key utama, baru beralih ke key berikutnya jika limit/error.\n"+
		"• <b>Random:</b> Memilih key secara acak untuk setiap request.\n\n"+
		"Pilih strategi baru:", html.EscapeString(p.Name), html.EscapeString(p.KeyStrategy))

	menu := &tele.ReplyMarkup{}
	btnRR := menu.Data("🔄 Round-Robin", "wiz_ed_strat_rr")
	btnFO := menu.Data("🛡️ Failover", "wiz_ed_strat_fo")
	btnRD := menu.Data("🎲 Random", "wiz_ed_strat_rd")
	btnBack := menu.Data("⬅️ Batal / Kembali", fmt.Sprintf("wiz_ed_pick_%s", p.ID))

	menu.Inline(
		menu.Row(btnRR, btnFO),
		menu.Row(btnRD),
		menu.Row(btnBack),
	)

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

// HandleEditSetKeyStrategy sets strategy and updates provider
func (w *ProviderWizard) HandleEditSetKeyStrategy(c tele.Context, providerID string, strat string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	p.KeyStrategy = strat
	_ = w.db.SaveProvider(p)
	w.syncProviderToManager(p)

	_ = c.Reply(fmt.Sprintf("✅ Strategi key untuk <b>%s</b> berhasil diubah ke: <code>%s</code>", html.EscapeString(p.Name), strat), tele.ModeHTML)
	return w.RenderProviderEditDashboard(c, p)
}

// HandleEditProxyMenu shows proxy configuration menu
func (w *ProviderWizard) HandleEditProxyMenu(c tele.Context, providerID string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	text := fmt.Sprintf("🛡️ <b>PROXY POOL: %s</b>\n\n"+
		"Status proxy saat ini: %s\n\n"+
		"Pilih opsi proxy untuk provider ini:",
		html.EscapeString(p.Name),
		map[bool]string{true: fmt.Sprintf("🟢 Aktif (Group: <code>%s</code>)", p.ProxyGroup), false: "⚪ Direct (Nonaktif)"}[p.ProxyEnabled])

	menu := &tele.ReplyMarkup{}
	btnOff := menu.Data("⚪ Direct / Nonaktifkan Proxy", "wiz_ed_px_off")
	btnDef := menu.Data("🌐 Gunakan Group 'default'", "wiz_ed_px_def")
	btnCust := menu.Data("✏️ Ketik Nama Group Khusus", "wiz_ed_px_cust")
	btnBack := menu.Data("⬅️ Batal / Kembali", fmt.Sprintf("wiz_ed_pick_%s", p.ID))

	menu.Inline(
		menu.Row(btnOff),
		menu.Row(btnDef, btnCust),
		menu.Row(btnBack),
	)

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

// HandleEditToggleActive toggles active status
func (w *ProviderWizard) HandleEditToggleActive(c tele.Context, providerID string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	p.IsActive = !p.IsActive
	_ = w.db.SaveProvider(p)
	w.syncProviderToManager(p)

	statusStr := "Diaktifkan 🟢"
	if !p.IsActive {
		statusStr = "Dinonaktifkan 🔴"
	}
	_ = c.Reply(fmt.Sprintf("✅ Provider <b>%s</b> berhasil <b>%s</b>!", html.EscapeString(p.Name), statusStr), tele.ModeHTML)
	return w.RenderProviderEditDashboard(c, p)
}

// HandleEditDeletePrompt asks for delete confirmation
func (w *ProviderWizard) HandleEditDeletePrompt(c tele.Context, providerID string) error {
	p, err := w.db.GetProvider(providerID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	text := fmt.Sprintf("⚠️ <b>KONFIRMASI HAPUS PROVIDER</b>\n\n"+
		"Apakah Anda yakin ingin menghapus provider <b>%s</b> (<code>%s</code>)?\n\n"+
		"<i>Tindakan ini permanen dan akan menghapus key pool serta pendaftaran model terkait.</i>",
		html.EscapeString(p.Name), html.EscapeString(p.ID))

	menu := &tele.ReplyMarkup{}
	btnYes := menu.Data("🗑️ Ya, Hapus Sekarang", fmt.Sprintf("wiz_ed_del_yes_%s", p.ID))
	btnNo := menu.Data("❌ Batal", fmt.Sprintf("wiz_ed_pick_%s", p.ID))

	menu.Inline(
		menu.Row(btnYes),
		menu.Row(btnNo),
	)

	return c.EditOrSend(text, menu, tele.ModeHTML)
}

// HandleEditDeleteConfirm executes deletion
func (w *ProviderWizard) HandleEditDeleteConfirm(c tele.Context, providerID string) error {
	p, _ := w.db.GetProvider(providerID)
	if p != nil {
		_ = w.db.DeleteProvider(providerID)
		w.providerManager.Unregister(p.Name)
	}

	if c.Sender() != nil {
		w.CancelWizard(c.Sender().ID)
	}

	_ = c.Reply(fmt.Sprintf("🗑️ Provider <b>%s</b> berhasil dihapus dari sistem.", html.EscapeString(providerID)), tele.ModeHTML)
	return w.StartEditWizard(c, "")
}

// PromptEditStep sets session step and prompts text input
func (w *ProviderWizard) PromptEditStep(c tele.Context, providerID string, step WizardStep, promptMsg string) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.Lock()
	w.sessions[userID] = &WizardSession{
		IsEditing:         true,
		EditingProviderID: providerID,
		Step:              step,
		UpdatedAt:         time.Now(),
	}
	w.mu.Unlock()

	menu := &tele.ReplyMarkup{}
	btnCancel := menu.Data("❌ Batal", fmt.Sprintf("wiz_ed_pick_%s", providerID))
	menu.Inline(menu.Row(btnCancel))

	return c.EditOrSend(promptMsg, menu, tele.ModeHTML)
}

func (w *ProviderWizard) syncProviderToManager(p *storage.ProviderRecord) {
	if p.Type == "gemini_web" || p.Type == "gemini_scrape" {
		if !p.IsActive {
			w.providerManager.Unregister(p.Name)
			w.providerManager.Unregister(p.ID)
			return
		}
		keys := p.APIKeys
		if len(keys) == 0 && p.APIKey != "" {
			keys = []string{p.APIKey}
		}
		models := p.EnabledModels()
		if len(models) == 0 && p.DefaultModel != "" {
			models = []string{p.DefaultModel}
		}
		authData := p.APIKey
		if len(keys) > 0 {
			authData = strings.Join(keys, "; ")
		}
		webInst := provider.NewGeminiWebProvider(p.Name, authData, p.DefaultModel, models)
		if w.db != nil {
			provID := p.ID
			webInst.SetOnCookieUpdate(func(provName, newCookies string, cookieMap map[string]string) {
				pRec, err := w.db.GetProvider(provID)
				if err != nil || pRec == nil {
					pRec, _ = w.db.GetProvider(provName)
				}
				if pRec != nil {
					pRec.APIKey = newCookies
					pRec.APIKeys = []string{newCookies}
					_ = w.db.SaveProvider(pRec)
				}
			})
		}
		if p.ProxyEnabled && w.proxyPool != nil {
			proxyClient := w.proxyPool.NewHTTPClientForGroup(p.ProxyGroup, 90*time.Second)
			webInst.SetHTTPClient(proxyClient)
		}
		w.providerManager.RegisterWithID(p.ID, webInst, p.Priority)
		return
	}

	// When the Bifrost gateway owns routing, just notify it to re-read the DB
	// instead of registering into the legacy manager.
	if bf.Enabled() {
		if !p.IsActive {
			w.providerManager.Unregister(p.Name)
			bf.SyncProviders()
			return
		}
		bf.SyncProviders()
		w.providerManager.RegisterWithID(p.ID, bf.NewGatewayProvider(bf.GetClient(), p), p.Priority)
		return
	}
	if !p.IsActive {
		w.providerManager.Unregister(p.Name)
		return
	}

	keys := p.APIKeys
	if len(keys) == 0 && p.APIKey != "" {
		keys = []string{p.APIKey}
	}

	models := p.EnabledModels()
	if len(models) == 0 && p.DefaultModel != "" {
		models = []string{p.DefaultModel}
	}
}

// CancelWizard clears state
func (w *ProviderWizard) CancelWizard(userID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.sessions, userID)
}

// GetSession returns active session
func (w *ProviderWizard) GetSession(userID int64) (*WizardSession, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	s, ok := w.sessions[userID]
	return s, ok
}

func contains(slice []string, val string) bool {
	for _, item := range slice {
		if item == val {
			return true
		}
	}
	return false
}

const modelsTogglePerPage = 6

// RenderModelToggleDashboard displays interactive on/off toggle buttons for all models of a provider
func (w *ProviderWizard) RenderModelToggleDashboard(c tele.Context, p *storage.ProviderRecord, page int) error {
	if p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	allModels := p.Models
	if len(allModels) == 0 && p.DefaultModel != "" {
		allModels = []string{p.DefaultModel}
	}
	totalModels := len(allModels)
	totalPages := (totalModels + modelsTogglePerPage - 1) / modelsTogglePerPage
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}

	if c.Sender() != nil {
		w.mu.Lock()
		sess, ok := w.sessions[c.Sender().ID]
		if !ok {
			sess = &WizardSession{
				IsEditing:         true,
				EditingProviderID: p.ID,
				UpdatedAt:         time.Now(),
			}
			w.sessions[c.Sender().ID] = sess
		}
		sess.EditingProviderID = p.ID
		sess.ModelPage = page
		w.mu.Unlock()
	}

	startIdx := page * modelsTogglePerPage
	endIdx := startIdx + modelsTogglePerPage
	if endIdx > totalModels {
		endIdx = totalModels
	}

	enabledCount := len(p.EnabledModels())
	disabledCount := totalModels - enabledCount
	if disabledCount < 0 {
		disabledCount = 0
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🎛️ <b>KELOLA ON/OFF MODEL: %s</b> (<code>%s</code>)\n\n", html.EscapeString(p.Name), html.EscapeString(p.ID)))
	sb.WriteString(fmt.Sprintf("• <b>Total Model:</b> %d model\n", totalModels))
	sb.WriteString(fmt.Sprintf("• <b>Status:</b> 🟢 %d Aktif | 🔴 %d Nonaktif\n", enabledCount, disabledCount))
	sb.WriteString(fmt.Sprintf("• <b>Default Model:</b> <code>%s</code> ⭐\n\n", html.EscapeString(p.DefaultModel)))
	sb.WriteString("💡 <i>Klik tombol model untuk On (🟢) / Off (🔴).\nModel yang di-OFF-kan tidak akan muncul di combo wizard, switchmodel (/model), maupun failover resilient cycle.</i>\n\n")

	menu := &tele.ReplyMarkup{}
	var rows []tele.Row

	for i := startIdx; i < endIdx; i++ {
		mName := allModels[i]
		isEnabled := p.IsModelEnabled(mName)
		icon := "🟢"
		if !isEnabled {
			icon = "🔴"
		}
		label := fmt.Sprintf("%s %s", icon, mName)
		if strings.EqualFold(mName, p.DefaultModel) {
			label += " ⭐"
		}
		if len(label) > 40 {
			label = label[:37] + "..."
		}
		btn := menu.Data(label, fmt.Sprintf("wiz_mod_tog_%d", i))
		rows = append(rows, menu.Row(btn))
	}

	// Bulk actions: Aktifkan Semua / Nonaktifkan Semua
	btnAllOn := menu.Data("🟢 Aktifkan Semua", "wiz_mod_allon")
	btnAllOff := menu.Data("🔴 Nonaktifkan Semua", "wiz_mod_alloff")
	rows = append(rows, menu.Row(btnAllOn, btnAllOff))

	// Pagination
	if totalPages > 1 {
		var navBtns []tele.Btn
		if page > 0 {
			navBtns = append(navBtns, menu.Data("◀️ Sebelumnya", fmt.Sprintf("wiz_mod_p_%d", page-1)))
		}
		navBtns = append(navBtns, menu.Data(fmt.Sprintf("📄 %d/%d", page+1, totalPages), "wiz_mod_noop"))
		if page < totalPages-1 {
			navBtns = append(navBtns, menu.Data("Berikutnya ▶️", fmt.Sprintf("wiz_mod_p_%d", page+1)))
		}
		rows = append(rows, menu.Row(navBtns...))
	}

	// Back to provider edit dashboard
	btnBack := menu.Data("⬅️ Kembali ke Edit Provider", fmt.Sprintf("wiz_ed_pick_%s", p.ID))
	rows = append(rows, menu.Row(btnBack))

	menu.Inline(rows...)
	return c.EditOrSend(sb.String(), menu, tele.ModeHTML)
}

// HandleEditModelsMenu opens the model toggle dashboard
func (w *ProviderWizard) HandleEditModelsMenu(c tele.Context) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.EditingProviderID == "" {
		return c.Reply("⚠️ Sesi edit telah berakhir. Gunakan <code>/editprovider</code>.", tele.ModeHTML)
	}

	p, err := w.db.GetProvider(sess.EditingProviderID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	return w.RenderModelToggleDashboard(c, p, 0)
}

// HandleEditToggleModel toggles the enabled state of a model from its index in p.Models
func (w *ProviderWizard) HandleEditToggleModel(c tele.Context, modelIndex int) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.EditingProviderID == "" {
		return c.Reply("⚠️ Sesi edit telah berakhir. Gunakan <code>/editprovider</code>.", tele.ModeHTML)
	}

	p, err := w.db.GetProvider(sess.EditingProviderID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	allModels := p.Models
	if len(allModels) == 0 && p.DefaultModel != "" {
		allModels = []string{p.DefaultModel}
	}

	if modelIndex >= 0 && modelIndex < len(allModels) {
		targetModel := allModels[modelIndex]
		p.ToggleModel(targetModel)
		_ = w.db.SaveProvider(p)
		w.syncProviderToManager(p)
	}

	return w.RenderModelToggleDashboard(c, p, sess.ModelPage)
}

// HandleEditAllModelsState bulk enables or disables all models
func (w *ProviderWizard) HandleEditAllModelsState(c tele.Context, enableAll bool) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.EditingProviderID == "" {
		return c.Reply("⚠️ Sesi edit telah berakhir. Gunakan <code>/editprovider</code>.", tele.ModeHTML)
	}

	p, err := w.db.GetProvider(sess.EditingProviderID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	p.SetAllModelsState(enableAll)
	_ = w.db.SaveProvider(p)
	w.syncProviderToManager(p)

	return w.RenderModelToggleDashboard(c, p, sess.ModelPage)
}

// HandleEditModelsPage handles pagination in model toggle dashboard
func (w *ProviderWizard) HandleEditModelsPage(c tele.Context, page int) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.RLock()
	sess, exists := w.sessions[userID]
	w.mu.RUnlock()

	if !exists || sess.EditingProviderID == "" {
		return c.Reply("⚠️ Sesi edit telah berakhir. Gunakan <code>/editprovider</code>.", tele.ModeHTML)
	}

	p, err := w.db.GetProvider(sess.EditingProviderID)
	if err != nil || p == nil {
		return c.Reply("❌ Provider tidak ditemukan.")
	}

	return w.RenderModelToggleDashboard(c, p, page)
}

// HandleGeminiActivateZero completes wizard setup with zero-auth for gemini_web
func (w *ProviderWizard) HandleGeminiActivateZero(c tele.Context) error {
	if c.Sender() == nil {
		return nil
	}
	userID := c.Sender().ID
	w.mu.Lock()
	sess, exists := w.sessions[userID]
	w.mu.Unlock()

	if !exists {
		return c.Reply("❌ Sesi wizard telah kedaluwarsa. Silakan mulai ulang dari menu provider.")
	}

	sess.APIKeys = []string{""}
	return w.finishWizard(c, sess)
}
