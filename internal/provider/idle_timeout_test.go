package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdleTimeout_LongThinkingExceedsTimeoutSucceeds(t *testing.T) {
	idleDur := 150 * time.Millisecond
	ctx, timer, cancel := WithIdleTimeout(context.Background(), idleDur, "test_thinking")
	defer cancel()

	// Emit thinking chunks every 40ms for 440ms (~3x longer than idleDur)
	for i := 0; i < 11; i++ {
		if ctx.Err() != nil {
			t.Fatalf("context expired prematurely during thinking at step %d: %v", i, ctx.Err())
		}
		timer.OnChunk(StreamChunk{Thinking: "step thinking... "})
		if !timer.IsPaused() {
			t.Fatalf("expected timer to be paused during thinking at step %d", i)
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Thinking finishes and content starts arriving -> timer must resume
	timer.OnChunk(StreamChunk{Content: "Final answer"})
	if timer.IsPaused() {
		t.Fatalf("expected timer to resume when content chunk arrives after thinking")
	}
	timer.OnChunk(StreamChunk{Done: true})

	if ctx.Err() != nil {
		t.Fatalf("expected context to remain valid after thinking stream completed, got: %v", ctx.Err())
	}
}

func TestIdleTimeout_TotalSilenceTimesOut(t *testing.T) {
	idleDur := 120 * time.Millisecond
	ctx, _, cancel := WithIdleTimeout(context.Background(), idleDur, "test_silence")
	defer cancel()

	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got: %v", ctx.Err())
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("expected context to time out after %v of silence", idleDur)
	}
}

func TestIdleTimeout_ManualCancelWorksDuringThinking(t *testing.T) {
	ctx, timer, cancel := WithIdleTimeout(context.Background(), 2*time.Second, "test_cancel")

	// Enter paused thinking state
	timer.OnChunk(StreamChunk{Thinking: "deep reasoning..."})
	if !timer.IsPaused() {
		t.Fatalf("expected timer to be paused during thinking")
	}

	// Manual user cancel must work immediately even when paused
	cancel()

	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("expected context.Canceled on manual cancel, got: %v", ctx.Err())
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatalf("manual cancel did not cancel context promptly")
	}
}

func TestIdleTimeout_ParentChildPropagation(t *testing.T) {
	parentCtx, parentTimer, parentCancel := WithIdleTimeout(context.Background(), 150*time.Millisecond, "parent_handler")
	defer parentCancel()

	childCtx, childTimer, childCancel := WithIdleTimeout(parentCtx, 100*time.Millisecond, "child_attempt")
	defer childCancel()

	// Thinking chunks on child for 360ms (> both 100ms child and 150ms parent)
	for i := 0; i < 9; i++ {
		childTimer.OnChunk(StreamChunk{Thinking: "reasoning..."})
		if !parentTimer.IsPaused() {
			t.Fatalf("expected parent timer to be paused when child is thinking")
		}
		time.Sleep(40 * time.Millisecond)
		if parentCtx.Err() != nil || childCtx.Err() != nil {
			t.Fatalf("context expired prematurely: parent=%v child=%v", parentCtx.Err(), childCtx.Err())
		}
	}

	// Content arrives -> both resume
	childTimer.OnChunk(StreamChunk{Content: "Done!"})
	if parentTimer.IsPaused() || childTimer.IsPaused() {
		t.Fatalf("expected both parent and child timers to resume after thinking")
	}
}

func TestIdleTimeout_StreamingThinkingFilterBinding(t *testing.T) {
	idleDur := 120 * time.Millisecond
	ctx, timer, cancel := WithIdleTimeout(context.Background(), idleDur, "test_filter")
	defer cancel()

	var gotThinking, gotContent strings.Builder
	filter := NewStreamingThinkingFilter(func(chunk StreamChunk) {
		if chunk.Thinking != "" {
			gotThinking.WriteString(chunk.Thinking)
		}
		if chunk.Content != "" {
			gotContent.WriteString(chunk.Content)
		}
	})
	filter.BindIdleTimer(timer)

	// Enter <think> block
	filter.Feed("<think>", "")
	if !filter.IsThinking() || !timer.IsPaused() {
		t.Fatalf("expected filter.IsThinking() and timer.IsPaused() to be true after <think>")
	}

	// Stay in thinking for 300ms (> 120ms idleDur)
	for i := 0; i < 6; i++ {
		filter.Feed("analyzing... ", "")
		time.Sleep(50 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatalf("context expired while inside <think> block: %v", ctx.Err())
		}
	}

	// Close </think> block -> timer must resume
	filter.Feed("</think>Hello user!", "")
	filter.Flush()

	if filter.IsThinking() || timer.IsPaused() {
		t.Fatalf("expected filter.IsThinking() and timer.IsPaused() to be false after </think>")
	}
	if ctx.Err() != nil {
		t.Fatalf("expected valid context right after </think>, got: %v", ctx.Err())
	}
	if !strings.Contains(gotContent.String(), "Hello user!") {
		t.Fatalf("expected content 'Hello user!', got %q", gotContent.String())
	}

	// Now go completely silent after thinking finished -> should time out after idleDur
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded after post-thinking silence, got: %v", ctx.Err())
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("expected idle timer to expire after thinking finished and stream went silent")
	}
}

func TestIdleTimeout_OnProgressResetsTimer(t *testing.T) {
	idleDur := 120 * time.Millisecond
	ctx, timer, cancel := WithIdleTimeout(context.Background(), idleDur, "test_progress")
	defer cancel()

	// Emit progress every 50ms for 300ms (> 120ms idleDur)
	for i := 0; i < 6; i++ {
		timer.OnProgress("working...")
		time.Sleep(50 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatalf("context expired despite active OnProgress updates: %v", ctx.Err())
		}
	}

	// Stop progress -> should time out
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded after progress stopped, got: %v", ctx.Err())
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("expected idle timer to expire after progress stopped")
	}
}

func TestGeminiWeb_IdleTimeoutResetsOnEventsAndPausesOnThinking(t *testing.T) {
	tmpDir := t.TempDir()
	mockScript := filepath.Join(tmpDir, "mock_runner.sh")
	// Script emits thinking events every 40ms for 400ms (> 150ms idle timeout), then content chunks, then done.
	shCode := `#!/bin/sh
OUT="$4"
for i in 1 2 3 4 5 6 7 8 9 10; do
  printf '{"type":"thinking","thinking":"think %s "}\n' "$i" >> "$OUT"
  sleep 0.04
done
printf '{"type":"chunk","delta":"Halo "}\n' >> "$OUT"
sleep 0.04
printf '{"type":"chunk","delta":"dari "}\n' >> "$OUT"
sleep 0.04
printf '{"type":"chunk","delta":"Gemini!"}\n' >> "$OUT"
sleep 0.04
printf '{"type":"done","content":"Halo dari Gemini!","total_tokens":10}\n' >> "$OUT"
`
	if err := os.WriteFile(mockScript, []byte(shCode), 0755); err != nil {
		t.Fatalf("failed to write mock runner: %v", err)
	}

	p := NewGeminiWebProvider("gemini_web", "", "gemini-3.5-flash-thinking", nil)
	p.ipcDir = tmpDir
	p.pythonBin = "/bin/sh"
	p.runnerPath = mockScript
	p.readIdleTimeout = 150 * time.Millisecond

	ctx, _, cancel := WithIdleTimeout(context.Background(), 200*time.Millisecond, "test_gemini_web")
	defer cancel()

	var thinkingChunks, contentChunks int
	resp, err := p.GenerateChatStream(ctx, ChatRequest{
		Model:  "gemini-3.5-flash-thinking",
		Stream: true,
		Messages: []ChatMessage{
			{Role: RoleUser, Content: "Test thinking"},
		},
		StreamCallback: func(chunk StreamChunk) {
			if chunk.Thinking != "" {
				thinkingChunks++
			}
			if chunk.Content != "" {
				contentChunks++
			}
		},
	})
	if err != nil {
		t.Fatalf("expected gemini_web thinking stream longer than idle timeout to succeed, got error: %v", err)
	}
	if resp == nil || resp.Content != "Halo dari Gemini!" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if thinkingChunks == 0 || contentChunks == 0 {
		t.Errorf("expected both thinking (%d) and content (%d) chunks", thinkingChunks, contentChunks)
	}
}

func TestGeminiWeb_IdleTimeoutExpiresOnSilence(t *testing.T) {
	tmpDir := t.TempDir()
	mockScript := filepath.Join(tmpDir, "silent_runner.sh")
	shCode := `#!/bin/sh
sleep 2
`
	if err := os.WriteFile(mockScript, []byte(shCode), 0755); err != nil {
		t.Fatalf("failed to write silent runner: %v", err)
	}

	p := NewGeminiWebProvider("gemini_web", "", "gemini-3.5-flash-thinking", nil)
	p.ipcDir = tmpDir
	p.pythonBin = "/bin/sh"
	p.runnerPath = mockScript
	p.readIdleTimeout = 120 * time.Millisecond

	_, err := p.GenerateChatStream(context.Background(), ChatRequest{
		Model:  "gemini-3.5-flash-thinking",
		Stream: true,
		Messages: []ChatMessage{
			{Role: RoleUser, Content: "Test silence"},
		},
	})
	if err == nil {
		t.Fatalf("expected timeout error on silent runner, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on silent runner, got: %v", err)
	}
}
