package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"goassistant/internal/config"
	"goassistant/internal/storage"
)

// TaskNotifier dispatches a message to the chat where an autonomous task originated.
type TaskNotifier func(channelType, channelID, chatID, text string) error

// TaskSubmitRequest describes a new autonomous background task.
type TaskSubmitRequest struct {
	ChannelType string
	ChannelID   string
	ChatID      string
	UserID      string
	UserName    string
	Goal        string
	MaxRounds   int
	MaxTokens   int
}

// TaskRunner executes goal-oriented autonomous loops in the background with
// budgets, checkpoints and structured round outcomes (Phase 2).
type TaskRunner struct {
	db     *storage.DB
	orch   *Orchestrator
	notify TaskNotifier
	sem    chan struct{}

	mu      sync.Mutex
	running map[string]context.CancelFunc
	stopped bool
	wg      sync.WaitGroup
}

var (
	taskRunnerMu      sync.RWMutex
	defaultTaskRunner *TaskRunner
)

// SetTaskRunner registers the process-wide TaskRunner used by channel commands.
func SetTaskRunner(r *TaskRunner) {
	taskRunnerMu.Lock()
	defaultTaskRunner = r
	taskRunnerMu.Unlock()
}

// GetTaskRunner returns the process-wide TaskRunner (may be nil).
func GetTaskRunner() *TaskRunner {
	taskRunnerMu.RLock()
	defer taskRunnerMu.RUnlock()
	return defaultTaskRunner
}

type taskRunnerSettings struct {
	Enabled         bool
	MaxRounds       int
	MaxTokens       int
	Timeout         time.Duration
	MaxConcurrent   int
	ProgressUpdates bool
}

func currentTaskRunnerSettings() taskRunnerSettings {
	s := taskRunnerSettings{
		Enabled:         true,
		MaxRounds:       5,
		MaxTokens:       30000,
		Timeout:         10 * time.Minute,
		MaxConcurrent:   2,
		ProgressUpdates: true,
	}
	if cfg := config.Get(); cfg != nil {
		a := cfg.Autonomous
		s.Enabled = a.Enabled
		if a.MaxRounds > 0 {
			s.MaxRounds = a.MaxRounds
		}
		if a.MaxTokens > 0 {
			s.MaxTokens = a.MaxTokens
		}
		if a.TimeoutSeconds > 0 {
			s.Timeout = time.Duration(a.TimeoutSeconds) * time.Second
		}
		if a.MaxConcurrent > 0 {
			s.MaxConcurrent = a.MaxConcurrent
		}
		s.ProgressUpdates = a.ProgressUpdates
	}
	return s
}

// NewTaskRunner creates a TaskRunner bound to the DB, orchestrator and notifier.
func NewTaskRunner(db *storage.DB, orch *Orchestrator, notify TaskNotifier) *TaskRunner {
	s := currentTaskRunnerSettings()
	if s.MaxConcurrent < 1 {
		s.MaxConcurrent = 1
	}
	return &TaskRunner{
		db:      db,
		orch:    orch,
		notify:  notify,
		sem:     make(chan struct{}, s.MaxConcurrent),
		running: make(map[string]context.CancelFunc),
	}
}

func newTaskID() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("task-%x", time.Now().UnixNano()&0xffffffffff)
	}
	return "task-" + hex.EncodeToString(b)
}

func truncateForChat(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "..."
}

// Submit creates a durable task and starts executing it in the background.
func (r *TaskRunner) Submit(req TaskSubmitRequest) (*storage.AutonomousTaskRecord, error) {
	if r == nil || r.db == nil || r.orch == nil {
		return nil, fmt.Errorf("task runner belum siap")
	}
	goal := strings.TrimSpace(req.Goal)
	if goal == "" {
		return nil, fmt.Errorf("tujuan tugas tidak boleh kosong")
	}
	s := currentTaskRunnerSettings()
	maxRounds := req.MaxRounds
	if maxRounds <= 0 {
		maxRounds = s.MaxRounds
	}
	if maxRounds > 20 {
		maxRounds = 20
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = s.MaxTokens
	}

	task := &storage.AutonomousTaskRecord{
		ID:          newTaskID(),
		ChannelType: req.ChannelType,
		ChannelID:   req.ChannelID,
		ChatID:      req.ChatID,
		UserID:      req.UserID,
		UserName:    req.UserName,
		Goal:        goal,
		Status:      storage.TaskStatusPending,
		MaxRounds:   maxRounds,
		MaxTokens:   maxTokens,
	}
	if err := r.db.CreateAutonomousTask(task); err != nil {
		return nil, fmt.Errorf("gagal menyimpan tugas: %w", err)
	}
	r.launch(task.ID)
	return task, nil
}

// Start resumes pending/running tasks left over from a previous process.
func (r *TaskRunner) Start(ctx context.Context) {
	if r == nil || r.db == nil {
		return
	}
	tasks, err := r.db.ListActiveAutonomousTasks()
	if err != nil {
		log.Printf("⚠️ [TaskRunner] Gagal memuat tugas aktif: %v", err)
		return
	}
	if len(tasks) > 0 {
		log.Printf("🤖 [TaskRunner] Melanjutkan %d tugas otonom yang belum selesai", len(tasks))
	}
	for _, t := range tasks {
		r.launch(t.ID)
	}
}

// Stop cancels all running task goroutines; unfinished tasks stay resumable.
func (r *TaskRunner) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.stopped = true
	for _, cancel := range r.running {
		cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *TaskRunner) isStopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

func (r *TaskRunner) launch(id string) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.running[id] = cancel
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		defer func() {
			r.mu.Lock()
			delete(r.running, id)
			r.mu.Unlock()
			cancel()
		}()
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		case <-ctx.Done():
			return
		}
		r.run(ctx, id)
	}()
}

// CancelTask marks a task cancelled (only if it belongs to the given channel+chat).
func (r *TaskRunner) CancelTask(channelID, chatID, taskID string) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("task runner belum siap")
	}
	t, err := r.db.GetAutonomousTask(taskID)
	if err != nil {
		return err
	}
	if t == nil || t.ChannelID != channelID || t.ChatID != chatID {
		return fmt.Errorf("tugas %s tidak ditemukan di chat ini", taskID)
	}
	switch t.Status {
	case storage.TaskStatusCompleted, storage.TaskStatusFailed, storage.TaskStatusCancelled,
		storage.TaskStatusBudgetExceeded, storage.TaskStatusMaxRounds, storage.TaskStatusBlocked:
		return fmt.Errorf("tugas %s sudah selesai (status: %s)", taskID, t.Status)
	}
	t.Status = storage.TaskStatusCancelled
	t.CurrentStep = "Dibatalkan pengguna"
	if err := r.db.UpdateAutonomousTask(t); err != nil {
		return err
	}
	r.mu.Lock()
	if cancel, ok := r.running[taskID]; ok {
		cancel()
	}
	r.mu.Unlock()
	return nil
}

// ListTasks returns recent tasks for the chat.
func (r *TaskRunner) ListTasks(channelID, chatID string, limit int) ([]storage.AutonomousTaskRecord, error) {
	if r == nil || r.db == nil {
		return nil, nil
	}
	return r.db.ListAutonomousTasks(channelID, chatID, limit)
}

// GetTask returns a single task record.
func (r *TaskRunner) GetTask(taskID string) (*storage.AutonomousTaskRecord, error) {
	if r == nil || r.db == nil {
		return nil, nil
	}
	return r.db.GetAutonomousTask(taskID)
}

func (r *TaskRunner) sendNotice(task *storage.AutonomousTaskRecord, text string) {
	if r.notify == nil || task == nil {
		return
	}
	if err := r.notify(task.ChannelType, task.ChannelID, task.ChatID, text); err != nil {
		log.Printf("⚠️ [TaskRunner] Gagal mengirim notifikasi tugas %s: %v", task.ID, err)
	}
}

func (r *TaskRunner) notifyProgress(task *storage.AutonomousTaskRecord, round int, summary string) {
	if !currentTaskRunnerSettings().ProgressUpdates {
		return
	}
	msg := fmt.Sprintf("⏳ Tugas otonom %s (ronde %d/%d): %s", task.ID, round, task.MaxRounds, truncateForChat(summary, 350))
	r.sendNotice(task, msg)
}

func taskStatusLabel(status string) string {
	switch status {
	case storage.TaskStatusCompleted:
		return "✅ SELESAI"
	case storage.TaskStatusFailed:
		return "❌ GAGAL"
	case storage.TaskStatusCancelled:
		return "🛑 DIBATALKAN"
	case storage.TaskStatusBlocked:
		return "⏸️ BUTUH INPUT PENGGUNA"
	case storage.TaskStatusBudgetExceeded:
		return "💸 BUDGET TOKEN HABIS"
	case storage.TaskStatusMaxRounds:
		return "🏁 BATAS RONDE TERCAPAI"
	default:
		return "ℹ️ " + strings.ToUpper(status)
	}
}

func (r *TaskRunner) finish(task *storage.AutonomousTaskRecord, status, errMsg, result string) {
	task.Status = status
	task.Error = errMsg
	if strings.TrimSpace(result) != "" {
		task.Result = result
	}
	if err := r.db.UpdateAutonomousTask(task); err != nil {
		log.Printf("⚠️ [TaskRunner] Gagal menyimpan status akhir %s: %v", task.ID, err)
	}
	var sb strings.Builder
	sb.WriteString(taskStatusLabel(status))
	sb.WriteString(fmt.Sprintf("\nTask ID: %s\nTujuan: %s\n", task.ID, truncateForChat(task.Goal, 300)))
	if strings.TrimSpace(task.Result) != "" {
		sb.WriteString("\nHasil:\n")
		sb.WriteString(truncateForChat(task.Result, 3000))
		sb.WriteString("\n")
	}
	if strings.TrimSpace(errMsg) != "" {
		sb.WriteString("\nKendala: ")
		sb.WriteString(truncateForChat(errMsg, 500))
		sb.WriteString("\n")
	}
	sb.WriteString(fmt.Sprintf("\n(ronde %d/%d, token ~%d/%d)", task.RoundsUsed, task.MaxRounds, task.TokensUsed, task.MaxTokens))
	r.sendNotice(task, sb.String())
	log.Printf("🤖 [TaskRunner] %s selesai: id=%s status=%s rounds=%d tokens=%d", taskStatusLabel(status), task.ID, status, task.RoundsUsed, task.TokensUsed)
}

func (r *TaskRunner) run(parent context.Context, id string) {
	task, err := r.db.GetAutonomousTask(id)
	if err != nil || task == nil {
		return
	}
	switch task.Status {
	case storage.TaskStatusCancelled, storage.TaskStatusCompleted, storage.TaskStatusFailed,
		storage.TaskStatusBlocked, storage.TaskStatusBudgetExceeded, storage.TaskStatusMaxRounds:
		return
	}

	s := currentTaskRunnerSettings()
	taskCtx, cancel := context.WithTimeout(parent, s.Timeout)
	defer cancel()

	for {
		if taskCtx.Err() != nil {
			r.handleContextAbort(task, taskCtx)
			return
		}
		if task.RoundsUsed >= task.MaxRounds {
			r.finish(task, storage.TaskStatusMaxRounds, "", task.Result)
			return
		}

		round := task.RoundsUsed + 1
		task.Status = storage.TaskStatusRunning
		task.CurrentStep = fmt.Sprintf("Ronde %d/%d", round, task.MaxRounds)
		_ = r.db.UpdateAutonomousTask(task)

		prompt := buildTaskRoundPrompt(task, round)
		req := UserRequest{
			ChannelType: task.ChannelType,
			ChannelID:   task.ChannelID,
			ChannelName: "Autonomous TaskRunner",
			ChatID:      task.ChatID,
			UserID:      task.UserID,
			UserName:    task.UserName,
			UserPrompt:  prompt,
		}
		log.Printf("🤖 [TaskRunner] id=%s ronde=%d/%d token=%d/%d", task.ID, round, task.MaxRounds, task.TokensUsed, task.MaxTokens)

		resp, procErr := r.orch.ProcessMessage(taskCtx, req)
		if procErr != nil {
			// Cancelled by user: DB already holds cancelled status.
			if cur, _ := r.db.GetAutonomousTask(id); cur != nil && cur.Status == storage.TaskStatusCancelled {
				return
			}
			if r.isStopped() {
				return // leave task active so it resumes after restart
			}
			status := storage.TaskStatusFailed
			errMsg := procErr.Error()
			if taskCtx.Err() == context.DeadlineExceeded {
				status = storage.TaskStatusFailed
				errMsg = fmt.Sprintf("waktu tugas habis (%s): %v", s.Timeout, procErr)
			}
			r.finish(task, status, errMsg, task.Result)
			return
		}
		if cur, _ := r.db.GetAutonomousTask(id); cur != nil && cur.Status == storage.TaskStatusCancelled {
			return
		}

		roundTokens := 0
		answer := ""
		if resp != nil {
			roundTokens = resp.TotalTokens
			if roundTokens == 0 {
				roundTokens = resp.PromptTokens + resp.CompletionTokens + resp.ThinkingTokens
			}
			answer = resp.Text
		}
		task.TokensUsed += roundTokens
		task.RoundsUsed = round

		outcome, displayText, parsed := parseTaskOutcome(answer)
		summary := strings.TrimSpace(outcome.Summary)
		if summary == "" {
			summary = truncateForChat(displayText, 300)
		}
		stepStatus := outcome.Status
		if !parsed || stepStatus == "" {
			stepStatus = "done"
			outcome.Status = "done"
		}
		_ = r.db.AddAutonomousTaskStep(&storage.AutonomousTaskStepRecord{
			TaskID:  task.ID,
			RoundNo: round,
			Status:  stepStatus,
			Summary: summary,
			Tokens:  roundTokens,
		})
		task.LastSummary = summary

		switch outcome.Status {
		case "continue":
			task.NextStep = strings.TrimSpace(outcome.NextStep)
			if task.MaxTokens > 0 && task.TokensUsed >= task.MaxTokens {
				r.finish(task, storage.TaskStatusBudgetExceeded, fmt.Sprintf("menggunakan %d token (batas %d)", task.TokensUsed, task.MaxTokens), nonEmpty(task.LastSummary, displayText))
				return
			}
			if round >= task.MaxRounds {
				r.finish(task, storage.TaskStatusMaxRounds, "", nonEmpty(summary, displayText))
				return
			}
			task.CurrentStep = nonEmpty(task.NextStep, "Melanjutkan ronde berikutnya")
			if err := r.db.UpdateAutonomousTask(task); err != nil {
				log.Printf("⚠️ [TaskRunner] Gagal checkpoint tugas %s: %v", task.ID, err)
			}
			r.notifyProgress(task, round, summary)
			continue

		case "blocked":
			result := strings.TrimSpace(displayText)
			if result == "" {
				result = summary
			}
			r.finish(task, storage.TaskStatusBlocked, "", result)
			return

		default: // done
			result := strings.TrimSpace(outcome.Summary)
			if result != "" && displayText != "" && len(displayText) > len(result)+40 {
				result = result + "\n\n" + displayText
			} else if result == "" {
				result = displayText
			}
			r.finish(task, storage.TaskStatusCompleted, "", result)
			return
		}
	}
}

func (r *TaskRunner) handleContextAbort(task *storage.AutonomousTaskRecord, ctx context.Context) {
	if cur, _ := r.db.GetAutonomousTask(task.ID); cur != nil && cur.Status == storage.TaskStatusCancelled {
		return
	}
	if r.isStopped() {
		return
	}
	errMsg := ctx.Err().Error()
	if ctx.Err() == context.DeadlineExceeded {
		errMsg = "batas waktu tugas habis"
	}
	r.finish(task, storage.TaskStatusFailed, errMsg, task.Result)
}

func nonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Structured outcome parsing
// ---------------------------------------------------------------------------

type taskOutcome struct {
	Status   string `json:"status"`
	Summary  string `json:"summary"`
	NextStep string `json:"next_step"`
}

var (
	reTaskFence   = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\})\\s*```")
	reTaskRawJSON = regexp.MustCompile(`(?s)\{[^{}]*"status"\s*:[^{}]*\}`)
)

func normalizeTaskStatus(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "_")
	s = strings.ReplaceAll(s, " ", "_")
	switch s {
	case "done", "complete", "completed", "finished", "selesai":
		return "done"
	case "continue", "continuing", "next", "in_progress", "lanjut", "lanjutkan":
		return "continue"
	case "blocked", "need_input", "need_help", "waiting", "waiting_input", "ask_user", "terblokir":
		return "blocked"
	}
	return ""
}

// parseTaskOutcome extracts the structured JSON outcome block from a round answer
// and returns the answer with the marker block stripped for display.
func parseTaskOutcome(answer string) (taskOutcome, string, bool) {
	var out taskOutcome
	display := answer

	// 1) Prefer the last fenced JSON block with a valid status.
	fences := reTaskFence.FindAllStringSubmatchIndex(answer, -1)
	for i := len(fences) - 1; i >= 0; i-- {
		m := fences[i]
		jsonText := answer[m[2]:m[3]]
		var candidate taskOutcome
		if err := json.Unmarshal([]byte(jsonText), &candidate); err == nil {
			if st := normalizeTaskStatus(candidate.Status); st != "" {
				candidate.Status = st
				display = strings.TrimSpace(answer[:m[0]] + "\n" + answer[m[1]:])
				display = strings.TrimSpace(display)
				return candidate, display, true
			}
		}
	}

	// 2) Fallback: last raw JSON object containing "status".
	raws := reTaskRawJSON.FindAllString(answer, -1)
	for i := len(raws) - 1; i >= 0; i-- {
		var candidate taskOutcome
		if err := json.Unmarshal([]byte(raws[i]), &candidate); err == nil {
			if st := normalizeTaskStatus(candidate.Status); st != "" {
				candidate.Status = st
				display = strings.TrimSpace(reTaskRawJSON.ReplaceAllString(answer, ""))
				return candidate, display, true
			}
		}
	}

	out.Status = "done"
	return out, strings.TrimSpace(display), false
}

// ---------------------------------------------------------------------------
// Round prompt builders
// ---------------------------------------------------------------------------

func taskBudgetLine(task *storage.AutonomousTaskRecord, round int) string {
	remaining := task.MaxTokens - task.TokensUsed
	if remaining < 0 {
		remaining = 0
	}
	if task.MaxTokens <= 0 {
		return fmt.Sprintf("Ronde ini: %d/%d (tanpa batas token eksplisit).", round, task.MaxRounds)
	}
	return fmt.Sprintf("Ronde ini: %d/%d. Sisa budget token: %d (terpakai %d dari %d).", round, task.MaxRounds, remaining, task.TokensUsed, task.MaxTokens)
}

const taskOutcomeInstruction = `Di akhir jawabanmu, WAJIB sertakan TEPAT SATU blok kode JSON sebagai penanda status otonom:
` + "```json" + `
{"status":"done|continue|blocked","summary":"ringkasan hasil atau progres singkat","next_step":"langkah konkret berikutnya jika continue"}
` + "```" + `
Arti status:
- "continue": tugas belum selesai dan akan dilanjutkan otomatis di ronde berikutnya; isi next_step dengan langkah konkret.
- "done": tugas sudah tuntas; summary berisi hasil akhir yang lengkap.
- "blocked": butuh input/izin pengguna yang tidak bisa diputuskan sendiri; summary jelaskan apa yang dibutuhkan.
Jangan menulis teks penting setelah blok JSON. Semua aksi berisiko tetap tunduk pada kebijakan keamanan sistem.`

func buildTaskRoundPrompt(task *storage.AutonomousTaskRecord, round int) string {
	var sb strings.Builder
	if round <= 1 || strings.TrimSpace(task.LastSummary) == "" {
		sb.WriteString("Kamu sedang menjalankan TUGAS OTONOM di latar belakang.\n")
		sb.WriteString("Task ID: " + task.ID + "\n")
		sb.WriteString("Tujuan:\n" + task.Goal + "\n\n")
		sb.WriteString("Aturan eksekusi otonom:\n")
		sb.WriteString("1. Kerjakan tugas ini sampai tuntas menggunakan tool yang tersedia. Jangan berhenti hanya dengan menarasikan rencana; langsung eksekusi.\n")
		sb.WriteString("2. Jangan menanyakan hal yang bisa kamu putuskan sendiri. Tandai blocked hanya jika benar-benar butuh data/izin pengguna.\n")
		sb.WriteString("3. Jangan mengulang pekerjaan yang sudah selesai; periksa hasil sebelumnya dan lanjutkan langkah berikutnya.\n")
		sb.WriteString("4. " + taskBudgetLine(task, round) + "\n\n")
		sb.WriteString(taskOutcomeInstruction)
		return sb.String()
	}

	sb.WriteString(fmt.Sprintf("LANJUTKAN TUGAS OTONOM (Task ID: %s) — ronde %d/%d.\n", task.ID, round, task.MaxRounds))
	sb.WriteString("Tujuan awal:\n" + task.Goal + "\n\n")
	sb.WriteString("Progres terakhir:\n" + nonEmpty(task.LastSummary, "(belum ada)") + "\n\n")
	if strings.TrimSpace(task.NextStep) != "" {
		sb.WriteString("Langkah berikutnya yang direncanakan:\n" + task.NextStep + "\n\n")
	} else {
		sb.WriteString("Lanjutkan langsung dari progres terakhir menuju tujuan akhir.\n\n")
	}
	sb.WriteString("Aturan: jangan mengulang pekerjaan yang sudah selesai, eksekusi langsung langkah berikutnya dengan tool, dan " + taskBudgetLine(task, round) + "\n\n")
	sb.WriteString(taskOutcomeInstruction)
	return sb.String()
}
