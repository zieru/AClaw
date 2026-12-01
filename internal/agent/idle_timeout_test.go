package agent

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goassistant/internal/config"
	"goassistant/internal/memory"
	"goassistant/internal/provider"
	"goassistant/internal/storage"
	"goassistant/internal/tools"
)

// mockThinkingStreamProvider simulates an AI model that streams thinking/reasoning chunks
// for a configurable duration before emitting final content.
type mockThinkingStreamProvider struct {
	name             string
	thinkingSteps    int
	thinkingInterval time.Duration
	silentDuration   time.Duration
}

func (m *mockThinkingStreamProvider) Name() string                     { return m.name }
func (m *mockThinkingStreamProvider) Type() string                     { return "mock" }
func (m *mockThinkingStreamProvider) DefaultModel() string             { return "mock-thinking-model" }
func (m *mockThinkingStreamProvider) Models() []string                 { return []string{"mock-thinking-model"} }
func (m *mockThinkingStreamProvider) SetHTTPClient(client interface{}) {}

func (m *mockThinkingStreamProvider) GenerateChat(ctx context.Context, req provider.ChatRequest) (*provider.ChatResponse, error) {
	return m.GenerateChatStream(ctx, req)
}

func (m *mockThinkingStreamProvider) GenerateChatStream(ctx context.Context, req provider.ChatRequest) (*provider.ChatResponse, error) {
	if m.silentDuration > 0 {
		select {
		case <-time.After(m.silentDuration):
			return &provider.ChatResponse{Content: "late response"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	var thinkBuf strings.Builder
	for i := 0; i < m.thinkingSteps; i++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(m.thinkingInterval):
			chunkText := "sedang menganalisis langkah... "
			thinkBuf.WriteString(chunkText)
			if req.Stream && req.StreamCallback != nil {
				req.StreamCallback(provider.StreamChunk{Thinking: chunkText})
			}
		}
	}

	finalText := "Analisis selesai dengan sukses!"
	if req.Stream && req.StreamCallback != nil {
		req.StreamCallback(provider.StreamChunk{Content: finalText})
		req.StreamCallback(provider.StreamChunk{Done: true})
	}

	return &provider.ChatResponse{
		Content:  finalText,
		Thinking: thinkBuf.String(),
	}, nil
}

func TestProcessMessage_LongThinkingStreamExceedsHandlerTimeoutSucceeds(t *testing.T) {
	tempDir := t.TempDir()
	db, err := storage.Open(filepath.Join(tempDir, "test_thinking.db"))
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer db.Close()

	sm := memory.NewSessionManager(db)
	mm := memory.NewManager(db, config.MemoryConfig{}, nil, nil)
	loader := NewMDLoader(tempDir)
	pb := NewPromptBuilder(loader)
	tr := tools.GetRegistry()

	pm := provider.NewManager()
	// Simulate thinking stream lasting 450ms (15 chunks x 30ms) while handler idle timeout is only 150ms
	// (equivalent to 200s thinking with 5s chunks exceeding 90s/180s timeout).
	mockP := &mockThinkingStreamProvider{
		name:             "mock_long_thinking",
		thinkingSteps:    15,
		thinkingInterval: 30 * time.Millisecond,
	}
	pm.Register(mockP, 1)

	orch := NewOrchestrator(db, sm, mm, pb, tr, pm)

	ctx, idleTimer, cancel := provider.WithIdleTimeout(context.Background(), 150*time.Millisecond, "test_telegram_handler")
	defer cancel()

	var thinkingReceived strings.Builder
	var contentReceived strings.Builder

	resp, err := orch.ProcessMessage(ctx, UserRequest{
		ChannelType:   "telegram",
		ChannelID:     "tg_think_chan",
		ChatID:        "chat_think_1",
		UserID:        "user_think_1",
		UserName:      "TestUser",
		UserPrompt:    "Pikirkan masalah kompleks ini",
		PreferredProv: "mock_long_thinking",
		OnProgress: func(status string) {
			idleTimer.OnProgress(status)
		},
		OnStreamChunk: func(chunk provider.StreamChunk) {
			idleTimer.OnChunk(chunk)
			if chunk.Thinking != "" {
				thinkingReceived.WriteString(chunk.Thinking)
			}
			if chunk.Content != "" {
				contentReceived.WriteString(chunk.Content)
			}
		},
	})

	if err != nil {
		t.Fatalf("expected long thinking stream to succeed without timeout, got error: %v", err)
	}
	if resp == nil || !strings.Contains(resp.Text, "Analisis selesai dengan sukses!") {
		t.Fatalf("expected final response text, got: %+v", resp)
	}
	if thinkingReceived.Len() == 0 {
		t.Errorf("expected thinking chunks to be streamed")
	}
	if !strings.Contains(contentReceived.String(), "Analisis selesai dengan sukses!") {
		t.Errorf("expected content chunks to be streamed, got: %q", contentReceived.String())
	}
}

func TestProcessMessage_TotalSilenceStillTimesOut(t *testing.T) {
	tempDir := t.TempDir()
	db, err := storage.Open(filepath.Join(tempDir, "test_silence.db"))
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer db.Close()

	sm := memory.NewSessionManager(db)
	mm := memory.NewManager(db, config.MemoryConfig{}, nil, nil)
	loader := NewMDLoader(tempDir)
	pb := NewPromptBuilder(loader)
	tr := tools.GetRegistry()

	pm := provider.NewManager()
	mockP := &mockThinkingStreamProvider{
		name:           "mock_silent_prov",
		silentDuration: 2 * time.Second,
	}
	pm.Register(mockP, 1)

	orch := NewOrchestrator(db, sm, mm, pb, tr, pm)

	ctx, idleTimer, cancel := provider.WithIdleTimeout(context.Background(), 150*time.Millisecond, "test_silent_handler")
	defer cancel()

	_, err = orch.ProcessMessage(ctx, UserRequest{
		ChannelType:   "telegram",
		ChannelID:     "tg_silent_chan",
		ChatID:        "chat_silent_1",
		UserID:        "user_silent_1",
		UserName:      "TestUser",
		UserPrompt:    "Halo?",
		PreferredProv: "mock_silent_prov",
		OnProgress: func(status string) {
			idleTimer.OnProgress(status)
		},
		OnStreamChunk: func(chunk provider.StreamChunk) {
			idleTimer.OnChunk(chunk)
		},
	})

	if err == nil {
		t.Fatalf("expected timeout error when provider is completely silent, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(strings.ToLower(err.Error()), "deadline") {
		t.Fatalf("expected context.DeadlineExceeded error, got: %v", err)
	}
}

func TestProcessMessage_ManualCancelDuringThinkingWorks(t *testing.T) {
	tempDir := t.TempDir()
	db, err := storage.Open(filepath.Join(tempDir, "test_cancel.db"))
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer db.Close()

	sm := memory.NewSessionManager(db)
	mm := memory.NewManager(db, config.MemoryConfig{}, nil, nil)
	loader := NewMDLoader(tempDir)
	pb := NewPromptBuilder(loader)
	tr := tools.GetRegistry()

	pm := provider.NewManager()
	mockP := &mockThinkingStreamProvider{
		name:             "mock_cancel_thinking",
		thinkingSteps:    100,
		thinkingInterval: 30 * time.Millisecond,
	}
	pm.Register(mockP, 1)

	orch := NewOrchestrator(db, sm, mm, pb, tr, pm)

	ctx, idleTimer, cancel := provider.WithIdleTimeout(context.Background(), 5*time.Second, "test_cancel_handler")
	defer cancel()

	// Cancel manually after 120ms while AI is actively thinking
	go func() {
		time.Sleep(120 * time.Millisecond)
		cancel()
	}()

	_, err = orch.ProcessMessage(ctx, UserRequest{
		ChannelType:   "telegram",
		ChannelID:     "tg_cancel_chan",
		ChatID:        "chat_cancel_1",
		UserID:        "user_cancel_1",
		UserName:      "TestUser",
		UserPrompt:    "Berpikir sangat lama",
		PreferredProv: "mock_cancel_thinking",
		OnProgress: func(status string) {
			idleTimer.OnProgress(status)
		},
		OnStreamChunk: func(chunk provider.StreamChunk) {
			idleTimer.OnChunk(chunk)
		},
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on manual cancel during thinking, got: %v", err)
	}
}

func TestSubagent_LongThinkingStreamSucceeds(t *testing.T) {
	tempDir := t.TempDir()
	loader := NewMDLoader(tempDir)
	pb := NewPromptBuilder(loader)
	tr := tools.GetRegistry()

	pm := provider.NewManager()
	mockP := &mockThinkingStreamProvider{
		name:             "mock_subagent_thinking",
		thinkingSteps:    12,
		thinkingInterval: 30 * time.Millisecond,
	}
	pm.Register(mockP, 1)

	subTool := NewSubagentTool(pb, tr, pm)

	// Parent idle timeout is 140ms, while subagent thinking lasts 360ms (> 140ms).
	parentCtx, _, cancel := provider.WithIdleTimeout(context.Background(), 140*time.Millisecond, "test_subagent_parent")
	defer cancel()
	parentCtx = WithActiveModelInfo(parentCtx, "mock_subagent_thinking", "mock-thinking-model")

	res := subTool.executeSingleTask(parentCtx, SubTask{
		Role:        "analyst",
		Instruction: "Analisis data mendalam",
	}, "")

	if !res.Success {
		t.Fatalf("expected subagent thinking stream to succeed, got error: %s", res.Error)
	}
	if !strings.Contains(res.Output, "Analisis selesai dengan sukses!") {
		t.Fatalf("unexpected subagent output: %q", res.Output)
	}
}
