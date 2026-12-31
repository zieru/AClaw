package agent

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"goassistant/internal/config"
	"goassistant/internal/memory"
	"goassistant/internal/provider"
	"goassistant/internal/storage"
	"goassistant/internal/tools"
)

func TestParseTaskOutcome(t *testing.T) {
	done := "Selesai mengerjakan.\n\n```json\n{\"status\":\"done\",\"summary\":\"Semua beres\",\"next_step\":\"\"}\n```"
	out, display, ok := parseTaskOutcome(done)
	if !ok || out.Status != "done" || out.Summary != "Semua beres" {
		t.Fatalf("unexpected done parse: ok=%v out=%+v", ok, out)
	}
	if strings.Contains(display, "```") || !strings.Contains(display, "Selesai mengerjakan") {
		t.Errorf("marker should be stripped from display, got %q", display)
	}

	cont := "Masih lanjut.\n```json\n{\"status\": \"continue\", \"summary\": \"Langkah 1 beres\", \"next_step\": \"Langkah 2\"}\n```"
	out, _, ok = parseTaskOutcome(cont)
	if !ok || out.Status != "continue" || out.NextStep != "Langkah 2" {
		t.Fatalf("unexpected continue parse: ok=%v out=%+v", ok, out)
	}

	raw := "Butuh izin.\n{\"status\":\"blocked\",\"summary\":\"Minta akses\"}"
	out, _, ok = parseTaskOutcome(raw)
	if !ok || out.Status != "blocked" || out.Summary != "Minta akses" {
		t.Fatalf("unexpected raw parse: ok=%v out=%+v", ok, out)
	}

	out, display, ok = parseTaskOutcome("Jawaban biasa tanpa penanda")
	if ok || out.Status != "done" || display != "Jawaban biasa tanpa penanda" {
		t.Fatalf("plain answer should default done: ok=%v out=%+v display=%q", ok, out, display)
	}
}

func TestBuildTaskRoundPrompt(t *testing.T) {
	task := &storage.AutonomousTaskRecord{
		ID:        "task-test",
		Goal:      "Cek log server",
		MaxRounds: 5,
		MaxTokens: 1000,
	}
	p1 := buildTaskRoundPrompt(task, 1)
	if !strings.Contains(p1, "Cek log server") || !strings.Contains(p1, "next_step") {
		t.Errorf("initial prompt missing goal or outcome instruction")
	}
	if !strings.Contains(p1, "Ronde ini: 1/5") {
		t.Errorf("initial prompt missing budget line")
	}
	task.LastSummary = "Sudah cek /var/log"
	task.NextStep = "Ringkas error"
	p2 := buildTaskRoundPrompt(task, 2)
	if !strings.Contains(p2, "LANJUTKAN") || !strings.Contains(p2, "Sudah cek /var/log") || !strings.Contains(p2, "Ringkas error") {
		t.Errorf("continuation prompt missing checkpoint context: %s", p2)
	}
}

type scriptedTaskProvider struct {
	mu       sync.Mutex
	requests []provider.ChatRequest
	replies  []string
}

func (p *scriptedTaskProvider) Name() string              { return "mock_task_runner_prov" }
func (p *scriptedTaskProvider) Type() string              { return "mock" }
func (p *scriptedTaskProvider) DefaultModel() string      { return "mock-task-model" }
func (p *scriptedTaskProvider) Models() []string          { return []string{"mock-task-model"} }
func (p *scriptedTaskProvider) SetHTTPClient(interface{}) {}

func (p *scriptedTaskProvider) GenerateChat(ctx context.Context, req provider.ChatRequest) (*provider.ChatResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, req)
	idx := len(p.requests) - 1
	content := ""
	if idx < len(p.replies) {
		content = p.replies[idx]
	} else if len(p.replies) > 0 {
		content = p.replies[len(p.replies)-1]
	}
	return &provider.ChatResponse{
		Content:          content,
		Model:            "mock-task-model",
		PromptTokens:     50,
		CompletionTokens: 50,
		TotalTokens:      100,
	}, nil
}

func setupTaskRunnerTest(t *testing.T, providerReplies []string) (*TaskRunner, *scriptedTaskProvider, *storage.DB, *[]string, *sync.Mutex) {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	sm := memory.NewSessionManager(db)
	mm := memory.NewManager(db, config.MemoryConfig{}, nil, nil)
	loader := NewMDLoader(t.TempDir())
	pb := NewPromptBuilder(loader)
	tr := &tools.Registry{}
	pm := provider.GetManager()
	p := &scriptedTaskProvider{replies: providerReplies}
	pm.Register(p, 1000)
	orch := NewOrchestrator(db, sm, mm, pb, tr, pm)

	var notices []string
	var noticeMu sync.Mutex
	runner := NewTaskRunner(db, orch, func(channelType, channelID, chatID, text string) error {
		noticeMu.Lock()
		notices = append(notices, text)
		noticeMu.Unlock()
		return nil
	})
	return runner, p, db, &notices, &noticeMu
}

func waitTaskStatus(t *testing.T, db *storage.DB, id, want string, timeout time.Duration) *storage.AutonomousTaskRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rec, err := db.GetAutonomousTask(id)
		if err == nil && rec != nil && rec.Status == want {
			return rec
		}
		time.Sleep(20 * time.Millisecond)
	}
	rec, _ := db.GetAutonomousTask(id)
	t.Fatalf("task %s did not reach status %s (current=%+v)", id, want, rec)
	return nil
}

func TestTaskRunnerAutonomousContinuation(t *testing.T) {
	runner, p, db, notices, noticeMu := setupTaskRunnerTest(t, []string{
		"Ronde 1 selesai cek log.\n```json\n{\"status\":\"continue\",\"summary\":\"Log sudah dicek\",\"next_step\":\"Tulis ringkasan final\"}\n```",
		"Ronde 2 final.\n```json\n{\"status\":\"done\",\"summary\":\"Ringkasan final selesai\",\"next_step\":\"\"}\n```",
	})

	rec, err := runner.Submit(TaskSubmitRequest{
		ChannelType: "telegram",
		ChannelID:   "chan1",
		ChatID:      "chat1",
		UserID:      "user1",
		UserName:    "tester",
		Goal:        "Cek log lalu ringkas",
		MaxRounds:   3,
		MaxTokens:   10000,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}

	final := waitTaskStatus(t, db, rec.ID, storage.TaskStatusCompleted, 8*time.Second)
	if final.RoundsUsed != 2 {
		t.Errorf("expected 2 rounds, got %d", final.RoundsUsed)
	}
	if final.TokensUsed != 200 {
		t.Errorf("expected 200 tokens, got %d", final.TokensUsed)
	}
	if !strings.Contains(final.Result, "Ringkasan final selesai") {
		t.Errorf("unexpected final result: %q", final.Result)
	}
	steps, err := db.ListAutonomousTaskSteps(rec.ID)
	if err != nil || len(steps) != 2 {
		t.Fatalf("expected 2 step checkpoints, got %d err=%v", len(steps), err)
	}
	if steps[0].Status != "continue" || steps[1].Status != "done" {
		t.Errorf("unexpected step statuses: %+v", steps)
	}

	p.mu.Lock()
	reqCount := len(p.requests)
	lastReq := p.requests[len(p.requests)-1]
	p.mu.Unlock()
	if reqCount != 2 {
		t.Fatalf("expected 2 LLM rounds, got %d", reqCount)
	}
	joined := ""
	for _, m := range lastReq.Messages {
		joined += m.Content + "\n"
	}
	if !strings.Contains(joined, "LANJUTKAN TUGAS OTONOM") || !strings.Contains(joined, "Tulis ringkasan final") {
		t.Errorf("second round prompt should continue with checkpoint context")
	}

	noticeMu.Lock()
	defer noticeMu.Unlock()
	all := strings.Join(*notices, "\n---\n")
	if !strings.Contains(all, "SELESAI") || !strings.Contains(all, "Ringkasan final selesai") {
		t.Errorf("expected final completion notification, got: %s", all)
	}
	if !strings.Contains(all, "ronde 1/3") && !strings.Contains(all, "Ronde") && !strings.Contains(all, "ronde") {
		t.Errorf("expected progress notification for round 1")
	}
}

func TestTaskRunnerCancelTask(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "cancel.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	runner := &TaskRunner{db: db, running: make(map[string]context.CancelFunc)}
	rec := &storage.AutonomousTaskRecord{
		ID: "task-cancel", ChannelType: "telegram", ChannelID: "chan1", ChatID: "chat1",
		UserID: "u1", Goal: "test", Status: storage.TaskStatusPending, MaxRounds: 3,
	}
	if err := db.CreateAutonomousTask(rec); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := runner.CancelTask("chan1", "chat1", "task-cancel"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	got, _ := db.GetAutonomousTask("task-cancel")
	if got == nil || got.Status != storage.TaskStatusCancelled {
		t.Fatalf("expected cancelled status, got %+v", got)
	}
	if err := runner.CancelTask("other-chan", "chat1", "task-cancel"); err == nil {
		t.Errorf("cancel from another channel must fail")
	}
}
