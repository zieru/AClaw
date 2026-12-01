package provider

import (
	"context"
	"log"
	"sync"
	"time"
)

type idleTimerContextKey struct{}

// IdleTimer manages an idle-based timeout on a context.
// The countdown only runs when no stream chunks or progress updates arrive
// AND while the timer is not paused (e.g. during AI thinking/reasoning).
type IdleTimer struct {
	mu           sync.Mutex
	label        string
	timeout      time.Duration
	timer        *time.Timer
	gen          uint64
	paused       bool
	stopped      bool
	deadline     time.Time
	lastResetLog time.Time
	onExpire     func()
	parentTimer  *IdleTimer
}

type idleContext struct {
	parent context.Context
	done   chan struct{}
	mu     sync.Mutex
	err    error
	timer  *IdleTimer
}

func (c *idleContext) Deadline() (time.Time, bool) {
	pDeadline, pOK := c.parent.Deadline()
	if c.timer == nil {
		return pDeadline, pOK
	}
	tDeadline, tOK := c.timer.Deadline()
	if !tOK {
		return pDeadline, pOK
	}
	if pOK && pDeadline.Before(tDeadline) {
		return pDeadline, true
	}
	return tDeadline, true
}

func (c *idleContext) Done() <-chan struct{} {
	return c.done
}

func (c *idleContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *idleContext) Value(key any) any {
	if key == (idleTimerContextKey{}) {
		return c.timer
	}
	return c.parent.Value(key)
}

func (c *idleContext) finish(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	if err == nil {
		err = context.Canceled
	}
	c.err = err
	close(c.done)
	c.mu.Unlock()
}

// IdleTimerFromContext returns the IdleTimer attached to ctx, if any.
func IdleTimerFromContext(ctx context.Context) *IdleTimer {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(idleTimerContextKey{}).(*IdleTimer)
	return t
}

// WithIdleTimeout returns a derived context that times out with context.DeadlineExceeded
// only after `timeout` elapses with no Reset/OnChunk/OnProgress activity and while not paused.
// Calling the returned CancelFunc immediately cancels the context with context.Canceled.
func WithIdleTimeout(parent context.Context, timeout time.Duration, label string) (context.Context, *IdleTimer, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if label == "" {
		label = "default"
	}

	ictx := &idleContext{
		parent: parent,
		done:   make(chan struct{}),
	}

	t := &IdleTimer{
		label:       label,
		timeout:     timeout,
		parentTimer: IdleTimerFromContext(parent),
		onExpire: func() {
			ictx.finish(context.DeadlineExceeded)
		},
	}
	ictx.timer = t

	// If parent is already done, finish immediately.
	if err := parent.Err(); err != nil {
		t.stopped = true
		ictx.finish(err)
		return ictx, t, func() {}
	}

	// Start initial idle timer if timeout > 0.
	if timeout > 0 {
		t.gen = 1
		myGen := t.gen
		t.deadline = time.Now().Add(timeout)
		t.timer = time.AfterFunc(timeout, func() {
			t.handleExpire(myGen)
		})
	}

	// Propagate parent cancellation/deadline to this context.
	if parent.Done() != nil {
		go func() {
			select {
			case <-parent.Done():
				t.Stop()
				ictx.finish(parent.Err())
			case <-ictx.done:
			}
		}()
	}

	cancel := func() {
		t.Stop()
		ictx.finish(context.Canceled)
	}

	return ictx, t, cancel
}

func (t *IdleTimer) handleExpire(gen uint64) {
	t.mu.Lock()
	if t.stopped || t.paused || t.gen != gen {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	onExpire := t.onExpire
	label := t.label
	timeout := t.timeout
	t.mu.Unlock()

	log.Printf("⏱️ [IdleTimeout:%s] Timeout karena idle selama %v tanpa chunk/progress", label, timeout)
	if onExpire != nil {
		onExpire()
	}
}

// Deadline returns the approximate current idle expiration time if the timer is actively running.
// When paused (e.g. during thinking) or stopped, ok is false.
func (t *IdleTimer) Deadline() (time.Time, bool) {
	if t == nil {
		return time.Time{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped || t.paused || t.timeout <= 0 {
		return time.Time{}, false
	}
	return t.deadline, true
}

// IsPaused reports whether the idle timer is currently paused (e.g. during thinking).
func (t *IdleTimer) IsPaused() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.paused
}

// Stop permanently stops the idle timer without canceling the context.
func (t *IdleTimer) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.stopped = true
	t.gen++
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.mu.Unlock()
}

// Pause pauses the idle timer (e.g. while AI is actively thinking).
// Also propagates pause to any parent IdleTimer.
func (t *IdleTimer) Pause(reason string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.stopped {
		parent := t.parentTimer
		t.mu.Unlock()
		if parent != nil {
			parent.Pause(reason)
		}
		return
	}
	wasPaused := t.paused
	if !wasPaused {
		t.paused = true
		t.gen++
		if t.timer != nil {
			t.timer.Stop()
			t.timer = nil
		}
	}
	label := t.label
	parent := t.parentTimer
	t.mu.Unlock()

	if !wasPaused {
		log.Printf("⏸️ [IdleTimeout:%s] Timer di-pause (%s)", label, reason)
	}
	if parent != nil {
		parent.Pause(reason)
	}
}

// Resume resumes the idle timer after thinking finishes, resetting the full idle window.
// Also propagates resume to any parent IdleTimer.
func (t *IdleTimer) Resume(reason string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.stopped {
		parent := t.parentTimer
		t.mu.Unlock()
		if parent != nil {
			parent.Resume(reason)
		}
		return
	}
	wasPaused := t.paused
	t.paused = false
	if t.timeout > 0 {
		t.gen++
		myGen := t.gen
		if t.timer != nil {
			t.timer.Stop()
		}
		t.deadline = time.Now().Add(t.timeout)
		t.timer = time.AfterFunc(t.timeout, func() {
			t.handleExpire(myGen)
		})
	}
	label := t.label
	timeout := t.timeout
	parent := t.parentTimer
	t.mu.Unlock()

	if wasPaused {
		log.Printf("▶️ [IdleTimeout:%s] Timer di-resume & di-reset ke %v (%s)", label, timeout, reason)
	}
	if parent != nil {
		parent.Resume(reason)
	}
}

// Reset resets the idle countdown to the full timeout duration (when not paused).
// While paused, Reset keeps the timer paused and logs throttled activity for thinking.
// Also propagates reset to any parent IdleTimer.
func (t *IdleTimer) Reset(reason string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.stopped {
		parent := t.parentTimer
		t.mu.Unlock()
		if parent != nil {
			parent.Reset(reason)
		}
		return
	}

	now := time.Now()
	shouldLog := false
	paused := t.paused
	if !paused && t.timeout > 0 {
		t.gen++
		myGen := t.gen
		if t.timer != nil {
			t.timer.Stop()
		}
		t.deadline = now.Add(t.timeout)
		t.timer = time.AfterFunc(t.timeout, func() {
			t.handleExpire(myGen)
		})
	}
	if now.Sub(t.lastResetLog) >= 5*time.Second {
		t.lastResetLog = now
		shouldLog = true
	}
	label := t.label
	timeout := t.timeout
	parent := t.parentTimer
	t.mu.Unlock()

	if shouldLog {
		if paused {
			log.Printf("🔄 [IdleTimeout:%s] Aktivitas diterima saat paused (%s)", label, reason)
		} else {
			log.Printf("🔄 [IdleTimeout:%s] Timer di-reset ke %v (%s)", label, timeout, reason)
		}
	}
	if parent != nil {
		parent.Reset(reason)
	}
}

// OnChunk handles an incoming StreamChunk:
// - Thinking chunks pause the idle timer (and record activity while paused).
// - Content chunks resume the idle timer (if paused) or reset it.
// - Done chunks resume/reset the idle timer.
func (t *IdleTimer) OnChunk(chunk StreamChunk) {
	if t == nil {
		return
	}
	if chunk.Thinking != "" && chunk.Content == "" {
		if !t.IsPaused() {
			t.Pause("thinking_chunk")
		} else {
			t.Reset("thinking_chunk")
		}
		return
	}
	if chunk.Content != "" {
		if t.IsPaused() {
			t.Resume("thinking_finished_content")
		} else {
			t.Reset("content_chunk")
		}
		return
	}
	if chunk.Done {
		if t.IsPaused() {
			t.Resume("stream_done")
		} else {
			t.Reset("stream_done")
		}
	}
}

// OnProgress resets the idle timer when a progress status update is emitted.
func (t *IdleTimer) OnProgress(status string) {
	if t == nil {
		return
	}
	t.Reset("progress")
}

// WrapProgressCallback wraps an OnProgress callback so every progress update resets the IdleTimer.
func WrapProgressCallback(timer *IdleTimer, cb func(string)) func(string) {
	if timer == nil {
		return cb
	}
	return func(status string) {
		timer.OnProgress(status)
		if cb != nil {
			cb(status)
		}
	}
}

// WrapStreamCallback wraps a StreamCallback so every chunk updates the IdleTimer (pausing on thinking, resuming/resetting on content).
func WrapStreamCallback(timer *IdleTimer, cb StreamCallback) StreamCallback {
	if timer == nil {
		return cb
	}
	return func(chunk StreamChunk) {
		timer.OnChunk(chunk)
		if cb != nil {
			cb(chunk)
		}
	}
}
