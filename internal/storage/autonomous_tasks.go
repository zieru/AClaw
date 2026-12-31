package storage

import (
	"database/sql"
	"errors"
	"time"
)

// AutonomousTaskRecord is a durable background task executed by the Phase 2 TaskRunner.
type AutonomousTaskRecord struct {
	ID          string    `json:"id"`
	ChannelType string    `json:"channel_type"`
	ChannelID   string    `json:"channel_id"`
	ChatID      string    `json:"chat_id"`
	UserID      string    `json:"user_id"`
	UserName    string    `json:"user_name"`
	Goal        string    `json:"goal"`
	Status      string    `json:"status"`
	MaxRounds   int       `json:"max_rounds"`
	MaxTokens   int       `json:"max_tokens"`
	RoundsUsed  int       `json:"rounds_used"`
	TokensUsed  int       `json:"tokens_used"`
	CurrentStep string    `json:"current_step"`
	LastSummary string    `json:"last_summary"`
	NextStep    string    `json:"next_step"`
	Result      string    `json:"result"`
	Error       string    `json:"error"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AutonomousTaskStepRecord stores the outcome of one autonomous round (checkpoint log).
type AutonomousTaskStepRecord struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"task_id"`
	RoundNo   int       `json:"round_no"`
	Status    string    `json:"status"`
	Summary   string    `json:"summary"`
	Tokens    int       `json:"tokens"`
	CreatedAt time.Time `json:"created_at"`
}

// Autonomous task statuses.
const (
	TaskStatusPending        = "pending"
	TaskStatusRunning        = "running"
	TaskStatusCompleted      = "completed"
	TaskStatusFailed         = "failed"
	TaskStatusCancelled      = "cancelled"
	TaskStatusBlocked        = "blocked"
	TaskStatusBudgetExceeded = "budget_exceeded"
	TaskStatusMaxRounds      = "max_rounds"
)

const taskColumns = `id, channel_type, channel_id, chat_id, user_id, user_name, goal, status, max_rounds, max_tokens, rounds_used, tokens_used, current_step, last_summary, next_step, result, error, created_at, updated_at`

func scanAutonomousTask(scanner interface {
	Scan(dest ...interface{}) error
}) (*AutonomousTaskRecord, error) {
	var t AutonomousTaskRecord
	err := scanner.Scan(
		&t.ID, &t.ChannelType, &t.ChannelID, &t.ChatID, &t.UserID, &t.UserName,
		&t.Goal, &t.Status, &t.MaxRounds, &t.MaxTokens, &t.RoundsUsed, &t.TokensUsed,
		&t.CurrentStep, &t.LastSummary, &t.NextStep, &t.Result, &t.Error,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateAutonomousTask inserts a new task record.
func (d *DB) CreateAutonomousTask(t *AutonomousTaskRecord) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO autonomous_tasks
		(id, channel_type, channel_id, chat_id, user_id, user_name, goal, status, max_rounds, max_tokens, rounds_used, tokens_used, current_step, last_summary, next_step, result, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.ChannelType, t.ChannelID, t.ChatID, t.UserID, t.UserName, t.Goal,
		t.Status, t.MaxRounds, t.MaxTokens, t.RoundsUsed, t.TokensUsed,
		t.CurrentStep, t.LastSummary, t.NextStep, t.Result, t.Error,
	)
	return err
}

// UpdateAutonomousTask persists mutable fields of a task record.
func (d *DB) UpdateAutonomousTask(t *AutonomousTaskRecord) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`UPDATE autonomous_tasks SET
		status=?, rounds_used=?, tokens_used=?, current_step=?, last_summary=?, next_step=?, result=?, error=?, updated_at=CURRENT_TIMESTAMP
		WHERE id=?`,
		t.Status, t.RoundsUsed, t.TokensUsed, t.CurrentStep, t.LastSummary, t.NextStep, t.Result, t.Error, t.ID,
	)
	return err
}

// GetAutonomousTask fetches a task by ID (returns nil, nil if not found).
func (d *DB) GetAutonomousTask(id string) (*AutonomousTaskRecord, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	row := d.db.QueryRow("SELECT "+taskColumns+" FROM autonomous_tasks WHERE id=?", id)
	t, err := scanAutonomousTask(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return t, nil
}

// ListAutonomousTasks returns recent tasks for a channel+chat (newest first).
func (d *DB) ListAutonomousTasks(channelID, chatID string, limit int) ([]AutonomousTaskRecord, error) {
	if limit <= 0 {
		limit = 10
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.db.Query("SELECT "+taskColumns+" FROM autonomous_tasks WHERE channel_id=? AND chat_id=? ORDER BY created_at DESC LIMIT ?", channelID, chatID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []AutonomousTaskRecord
	for rows.Next() {
		t, err := scanAutonomousTask(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *t)
	}
	return list, rows.Err()
}

// ListActiveAutonomousTasks returns pending/running tasks (used for resume on startup).
func (d *DB) ListActiveAutonomousTasks() ([]AutonomousTaskRecord, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.db.Query("SELECT " + taskColumns + " FROM autonomous_tasks WHERE status IN ('pending','running') ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []AutonomousTaskRecord
	for rows.Next() {
		t, err := scanAutonomousTask(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *t)
	}
	return list, rows.Err()
}

// AddAutonomousTaskStep appends one round checkpoint entry.
func (d *DB) AddAutonomousTaskStep(step *AutonomousTaskStepRecord) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.db.Exec(`INSERT INTO autonomous_task_steps (task_id, round_no, status, summary, tokens) VALUES (?, ?, ?, ?, ?)`,
		step.TaskID, step.RoundNo, step.Status, step.Summary, step.Tokens)
	return err
}

// ListAutonomousTaskSteps returns all round checkpoints for a task in order.
func (d *DB) ListAutonomousTaskSteps(taskID string) ([]AutonomousTaskStepRecord, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rows, err := d.db.Query("SELECT id, task_id, round_no, status, summary, tokens, created_at FROM autonomous_task_steps WHERE task_id=? ORDER BY id ASC", taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []AutonomousTaskStepRecord
	for rows.Next() {
		var s AutonomousTaskStepRecord
		if err := rows.Scan(&s.ID, &s.TaskID, &s.RoundNo, &s.Status, &s.Summary, &s.Tokens, &s.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}
