package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"goassistant/internal/config"
	"goassistant/internal/provider"
	"goassistant/internal/tokensaver"
	"goassistant/internal/tools"
)

// SubTask represents a single task to be delegated to a sub-agent
type SubTask struct {
	Role        string `json:"role"`
	Instruction string `json:"instruction"`
	ContextData string `json:"context_data,omitempty"`
}

// UnmarshalJSON allows flexible decoding of SubTask fields (e.g. nested object/array in context_data,
// or common alias keys like task/prompt/context) so LLM tool calls don't fail on valid nested JSON.
func (t *SubTask) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}

	t.Role = rawJSONToString(raw["role"])
	t.Instruction = rawJSONToString(raw["instruction"])
	if t.Instruction == "" {
		if v := rawJSONToString(raw["task"]); v != "" {
			t.Instruction = v
		} else if v := rawJSONToString(raw["prompt"]); v != "" {
			t.Instruction = v
		}
	}
	t.ContextData = rawJSONToString(raw["context_data"])
	if t.ContextData == "" {
		if v := rawJSONToString(raw["context"]); v != "" {
			t.ContextData = v
		} else if v := rawJSONToString(raw["data"]); v != "" {
			t.ContextData = v
		}
	}
	return nil
}

func rawJSONToString(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	// For nested JSON objects, arrays, numbers, or booleans, preserve as compact JSON string.
	return trimmed
}

// SubTaskResult holds the result from a single sub-agent execution
type SubTaskResult struct {
	Role     string        `json:"role"`
	Output   string        `json:"output"`
	Thinking string        `json:"thinking,omitempty"`
	Error    string        `json:"error,omitempty"`
	Tokens   int           `json:"tokens"`
	Latency  time.Duration `json:"latency"`
	Success  bool          `json:"success"`
}

func cleanThinkingPreview(text string, maxLen int) string {
	clean := strings.TrimSpace(text)
	clean = strings.ReplaceAll(clean, "\n", " ")
	for strings.Contains(clean, "  ") {
		clean = strings.ReplaceAll(clean, "  ", " ")
	}
	if len(clean) > maxLen {
		clean = clean[:maxLen-3] + "..."
	}
	return clean
}

// SubagentTool implements tools.Tool for delegating subtasks to specialized subagents.
// Supports both single-task and parallel multi-task delegation for token efficiency.
type SubagentTool struct {
	promptBuilder   *PromptBuilder
	toolRegistry    *tools.Registry
	providerManager *provider.Manager
}

// NewSubagentTool creates a new subagent delegation tool
func NewSubagentTool(pb *PromptBuilder, tr *tools.Registry, pm *provider.Manager) *SubagentTool {
	return &SubagentTool{
		promptBuilder:   pb,
		toolRegistry:    tr,
		providerManager: pm,
	}
}

func (s *SubagentTool) Name() string {
	return "delegate_task"
}

func (s *SubagentTool) Description() string {
	return `Mendelegasikan sub-tugas ke sub-agen spesialis dengan konteks terisolasi.

SINGLE TASK (1 sub-agen — PALING DIREKOMENDASIKAN):
Langsung kirim parameter "role", "instruction", dan opsional "context_data". TIDAK PERLU menggunakan parameter "tasks".
Contoh: {"role": "analyst", "instruction": "Analisis data target", "context_data": "domain: example.go.id"}

PARALLEL MULTI-TASK (2+ sub-agen sekaligus):
Kirim parameter "tasks" berisi JSON array valid dari objek tugas.
Contoh: {"tasks": "[{\"role\":\"researcher\",\"instruction\":\"Cari info A\"},{\"role\":\"analyst\",\"instruction\":\"Analisis B\"}]"}

Contoh peran: 'coder', 'researcher', 'analyst', 'secretary', 'reviewer', 'writer', 'translator'.`
}

func (s *SubagentTool) Parameters() tools.ParametersSchema {
	return tools.ParametersSchema{
		Type: "object",
		Properties: map[string]tools.ParameterProperty{
			"role": {
				Type:        "string",
				Description: "Peran sub-agen untuk single task (contoh: 'coder', 'researcher', 'analyst'). Gunakan ini untuk 1 tugas.",
			},
			"instruction": {
				Type:        "string",
				Description: "Instruksi tugas spesifik untuk single task. Gunakan ini bersama 'role' untuk 1 tugas (tanpa perlu parameter 'tasks').",
			},
			"context_data": {
				Type:        "string",
				Description: "Data/konteks relevan yang dibutuhkan sub-agen (opsional).",
			},
			"model": {
				Type:        "string",
				Description: "Model AI spesifik untuk sub-tugas (opsional, biarkan kosong untuk mewarisi model aktif secara otomatis).",
			},
			"tasks": {
				Type:        "string",
				Description: "Khusus untuk 2+ sub-tugas paralel: JSON array string valid, contoh: [{\"role\":\"analyst\",\"instruction\":\"Analisis X\",\"context_data\":\"data X\"}]. Untuk 1 tugas saja, gunakan parameter 'role' dan 'instruction' langsung agar lebih sederhana.",
			},
		},
		Required: []string{},
	}
}

func (s *SubagentTool) Execute(ctx context.Context, args map[string]interface{}) (string, error) {
	modelOverride, _ := args["model"].(string)

	// Check if this is a parallel multi-task request (accepts string, native JSON array, or native JSON object)
	if rawTasks, exists := args["tasks"]; exists && rawTasks != nil {
		tasks, hasTasks, err := extractTasksArg(rawTasks)
		if err != nil {
			return "", fmt.Errorf("gagal parsing tasks JSON: %w", err)
		}
		if hasTasks {
			return s.executeParallelTasks(ctx, tasks, modelOverride)
		}
	}

	// Single task execution
	role, _ := args["role"].(string)
	if strings.TrimSpace(role) == "" {
		role = "general"
	}
	role = strings.ToLower(strings.TrimSpace(role))

	instruction, _ := args["instruction"].(string)
	if strings.TrimSpace(instruction) == "" {
		return "", fmt.Errorf("argumen 'instruction' wajib diisi untuk delegasi sub-agen (contoh: {\"role\": \"analyst\", \"instruction\": \"...\"})")
	}

	contextData := anyToString(args["context_data"])

	result := s.executeSingleTask(ctx, SubTask{
		Role:        role,
		Instruction: instruction,
		ContextData: contextData,
	}, modelOverride)

	if !result.Success {
		return "", fmt.Errorf("sub-agen @%s gagal: %s", role, result.Error)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("=== [HASIL SUB-AGEN @%s] ===\n", role))
	sb.WriteString(fmt.Sprintf("🎯 GOAL: %s\n", strings.TrimSpace(instruction)))
	if result.Thinking != "" {
		sb.WriteString(fmt.Sprintf("💭 PROSES PENALARAN (THINKING):\n%s\n", strings.TrimSpace(result.Thinking)))
	}
	sb.WriteString(fmt.Sprintf("📋 HASIL AKHIR:\n%s", strings.TrimSpace(result.Output)))

	return sb.String(), nil
}

// executeParallel runs multiple sub-tasks concurrently from a JSON string
func (s *SubagentTool) executeParallel(ctx context.Context, tasksJSON string, modelOverride string) (string, error) {
	var tasks []SubTask
	tasksJSON = strings.TrimSpace(tasksJSON)
	if err := parseJSONTasks(tasksJSON, &tasks); err != nil {
		return "", fmt.Errorf("gagal parsing tasks JSON: %w", err)
	}
	return s.executeParallelTasks(ctx, tasks, modelOverride)
}

// executeParallelTasks runs multiple parsed sub-tasks concurrently with semaphore control
func (s *SubagentTool) executeParallelTasks(ctx context.Context, tasks []SubTask, modelOverride string) (string, error) {
	if len(tasks) == 0 {
		return "", fmt.Errorf("array 'tasks' kosong")
	}

	// Get concurrency limit from config
	cfg := config.Get()
	maxParallel := 3
	if cfg != nil && cfg.SubAgent.MaxParallel > 0 {
		maxParallel = cfg.SubAgent.MaxParallel
	}
	if maxParallel > len(tasks) {
		maxParallel = len(tasks)
	}

	// Create semaphore for concurrency control
	sem := make(chan struct{}, maxParallel)
	results := make([]SubTaskResult, len(tasks))
	var wg sync.WaitGroup

	for i, task := range tasks {
		wg.Add(1)
		go func(idx int, t SubTask) {
			defer wg.Done()

			// Acquire semaphore with context cancellation awareness
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = SubTaskResult{
					Role:    t.Role,
					Error:   "dibatalkan: context canceled",
					Success: false,
				}
				return
			}

			results[idx] = s.executeSingleTask(ctx, t, modelOverride)
		}(i, task)
	}

	wg.Wait()

	// Aggregate results
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("=== [HASIL %d SUB-AGEN PARALEL] ===\n\n", len(tasks)))

	totalTokens := 0
	successCount := 0
	for i, result := range results {
		sb.WriteString(fmt.Sprintf("--- Sub-Agen #%d @%s ---\n", i+1, tasks[i].Role))
		sb.WriteString(fmt.Sprintf("🎯 GOAL: %s\n", strings.TrimSpace(tasks[i].Instruction)))
		if result.Thinking != "" {
			sb.WriteString(fmt.Sprintf("💭 PROSES PENALARAN (THINKING):\n%s\n", strings.TrimSpace(result.Thinking)))
		}
		if result.Success {
			successCount++
			sb.WriteString(fmt.Sprintf("📋 HASIL:\n%s", result.Output))
		} else {
			sb.WriteString(fmt.Sprintf("❌ Error: %s", result.Error))
		}
		totalTokens += result.Tokens
		sb.WriteString(fmt.Sprintf("\n[⚡ %s | 🪙 ~%d tokens]\n\n", result.Latency.Round(time.Millisecond), result.Tokens))
	}

	sb.WriteString(fmt.Sprintf("=== [RINGKASAN: %d/%d berhasil | ~%d total tokens] ===", successCount, len(tasks), totalTokens))

	if ctx.Err() != nil {
		return sb.String(), ctx.Err()
	}
	return sb.String(), nil
}

// executeSingleTask runs one sub-agent task with isolated context
func (s *SubagentTool) executeSingleTask(ctx context.Context, task SubTask, modelOverride string) SubTaskResult {
	start := time.Now()
	role := task.Role
	if role == "" {
		role = "general"
	}

	// Sanitize modelOverride (remove invalid strings like 'auto', '*/auto', role name, etc.)
	modelOverride = strings.TrimSpace(modelOverride)
	lowerModel := strings.ToLower(modelOverride)
	isInvalidModel := isPlaceholderModel(modelOverride) ||
		lowerModel == strings.ToLower(role) ||
		lowerModel == "analyst" ||
		lowerModel == "coder" ||
		lowerModel == "researcher" ||
		lowerModel == "secretary" ||
		lowerModel == "inspector" ||
		lowerModel == "vision" ||
		lowerModel == "general"

	if isInvalidModel {
		modelOverride = ""
	}

	// Get timeout and default provider/model from config
	cfg := config.Get()
	timeout := 75 * time.Second
	tokenBudget := 2048
	if cfg != nil {
		if cfg.SubAgent.TimeoutSeconds > 0 {
			timeout = time.Duration(cfg.SubAgent.TimeoutSeconds) * time.Second
		}
		if cfg.SubAgent.TokenBudgetPerTask > 0 {
			tokenBudget = cfg.SubAgent.TokenBudgetPerTask
		}
	}

	// Parse explicit provider:model override if provided (e.g. "openai:gpt-4o")
	preferredProv := ""
	if modelOverride != "" && strings.Contains(modelOverride, ":") && !strings.HasPrefix(strings.ToLower(modelOverride), "combo:") {
		parts := strings.SplitN(modelOverride, ":", 2)
		if strings.TrimSpace(parts[0]) != "" {
			preferredProv = strings.TrimSpace(parts[0])
		}
		candidateModel := strings.TrimSpace(parts[1])
		if isPlaceholderModel(candidateModel) {
			modelOverride = ""
		} else {
			modelOverride = candidateModel
		}
	}

	// Inherit active provider and model from parent context BEFORE falling back to config defaults
	parentProv, parentModel := GetActiveModelInfo(ctx)
	parentProv = strings.TrimSpace(parentProv)
	parentModel = strings.TrimSpace(parentModel)

	if preferredProv == "" || strings.EqualFold(preferredProv, "auto") || strings.EqualFold(preferredProv, "default") {
		if parentProv != "" && !strings.EqualFold(parentProv, "auto") && !strings.EqualFold(parentProv, "default") {
			preferredProv = parentProv
		} else if cfg != nil && cfg.Defaults.DefaultProvider != "" {
			preferredProv = cfg.Defaults.DefaultProvider
		}
	}

	// If modelOverride is still empty, resolve hierarchically while rejecting placeholders (auto, default, */auto):
	// 1. Parent active model (if concrete)
	// 2. Active provider's concrete DefaultModel or first concrete entry in Models()
	// 3. First non-scraper provider's concrete model
	// 4. Config default model (if concrete)
	if modelOverride == "" {
		if !isPlaceholderModel(parentModel) {
			modelOverride = parentModel
		} else if preferredProv != "" && s.providerManager != nil {
			if p, ok := s.providerManager.Get(preferredProv); ok && p != nil {
				modelOverride = firstConcreteProviderModel(p)
			}
		}
		if modelOverride == "" && s.providerManager != nil {
			for _, p := range s.providerManager.ListAll() {
				if p.Type() != "gemini_web" && p.Type() != "gemini_scrape" {
					if m := firstConcreteProviderModel(p); m != "" {
						modelOverride = m
						if preferredProv == "" {
							preferredProv = p.Name()
						}
						break
					}
				}
			}
		}
		if modelOverride == "" && cfg != nil && !isPlaceholderModel(cfg.Defaults.DefaultModel) {
			modelOverride = cfg.Defaults.DefaultModel
		}
	}

	// Clamp completion max_tokens to a safe limit (max 4096) to prevent provider rejection
	completionMaxTokens := tokenBudget
	if completionMaxTokens > 4096 {
		completionMaxTokens = 4096
	}
	if completionMaxTokens <= 0 {
		completionMaxTokens = 2048
	}

	// 1. Resolve tools for subagent (prevent recursive delegate_task)
	subagentAllowedMap := map[string]bool{
		"delegate_task": false, // Disallow nested subagent delegation
	}
	allowedTools := s.toolRegistry.ListAllowed(subagentAllowedMap)

	// 2. Build Isolated Subagent System Prompt (with tool guidelines for allowed tools)
	sysPrompt, err := s.promptBuilder.BuildSubagentPrompt(role, allowedTools)
	if err != nil || sysPrompt == "" {
		sysPrompt = fmt.Sprintf("Kamu adalah Sub-Agen Ahli dengan spesialisasi peran: %s.\nFokus hanya pada instruksi tugas yang didelegasikan kepadamu secara ringkas, akurat, dan langsung pada inti tugas.", role)
	}

	// 3. Prepare subagent user prompt with isolated context
	var userPromptBuilder strings.Builder
	userPromptBuilder.WriteString(fmt.Sprintf("### TUGAS SUB-AGEN (@%s):\n%s\n", role, task.Instruction))
	if strings.TrimSpace(task.ContextData) != "" {
		userPromptBuilder.WriteString("\n### KONTEKS TERISOLASI:\n")
		userPromptBuilder.WriteString(strings.TrimSpace(task.ContextData))
		userPromptBuilder.WriteString("\n")
	}

	messages := []provider.ChatMessage{
		{
			Role:    provider.RoleSystem,
			Content: sysPrompt,
		},
		{
			Role:    provider.RoleUser,
			Content: userPromptBuilder.String(),
		},
	}

	progress := GetProgressReporter(ctx)
	if progress != nil {
		shortInst := strings.TrimSpace(task.Instruction)
		shortInst = strings.ReplaceAll(shortInst, "\n", " ")
		for strings.Contains(shortInst, "  ") {
			shortInst = strings.ReplaceAll(shortInst, "  ", " ")
		}
		if len(shortInst) > 75 {
			shortInst = shortInst[:72] + "..."
		}
		progress(fmt.Sprintf("Sub-agen @%s: %s", role, shortInst))
	}

	// 4. Execute subagent inference loop (up to 3 turns)
	maxTurns := 3
	var finalOutput string
	var collectedThinking []string
	var collectedAttachments []string
	totalTokens := 0

	subCtx, subTimer, cancel := provider.WithIdleTimeout(ctx, timeout, fmt.Sprintf("subagent:%s", role))
	defer cancel()

	for turn := 0; turn < maxTurns; turn++ {
		keepRecent, minChars := toolHistorySettings()
		elideOldToolOutputs(messages, keepRecent, minChars)
		compressedMsgs, _ := tokensaver.CompressMessages(messages, "auto", tokenBudget*4)

		chatReq := provider.ChatRequest{
			Model:           modelOverride,
			Messages:        compressedMsgs,
			Tools:           allowedTools,
			Temperature:     0.5,
			MaxTokens:       completionMaxTokens,
			ThinkingEnabled: true,
			Stream:          true,
			OnProgress: func(status string) {
				subTimer.OnProgress(status)
				if progress != nil {
					progress(status)
				}
			},
			StreamCallback: func(chunk provider.StreamChunk) {
				subTimer.OnChunk(chunk)
			},
		}

		resp, err := s.providerManager.GenerateWithFallback(subCtx, preferredProv, chatReq)
		if err != nil {
			return SubTaskResult{
				Role:     role,
				Error:    fmt.Sprintf("gagal: %v", err),
				Thinking: strings.Join(collectedThinking, "\n\n"),
				Tokens:   totalTokens,
				Latency:  time.Since(start),
				Success:  false,
			}
		}

		totalTokens += resp.TotalTokens

		if resp.Thinking != "" {
			collectedThinking = append(collectedThinking, resp.Thinking)
			if progress != nil {
				thinkPreview := cleanThinkingPreview(resp.Thinking, 75)
				progress(fmt.Sprintf("Sub-agen @%s 💭 %s", role, thinkPreview))
			}
		}

		if len(resp.ToolCalls) == 0 {
			finalOutput = resp.Content
			break
		}

		// Handle subagent tool calls
		assistantMsg := provider.ChatMessage{
			Role:      provider.RoleAssistant,
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		}
		messages = append(messages, assistantMsg)

		for _, tc := range resp.ToolCalls {
			if tc.Name == "delegate_task" {
				continue // Guard against recursion
			}
			subTimer.Reset("subagent_tool_start")
			if progress != nil {
				subToolDesc := DescribeToolCall(tc.Name, tc.Arguments)
				progress(fmt.Sprintf("Sub-agen @%s 🔍 %s", role, subToolDesc))
			}
			if tc.Name == "browser" {
				if tc.Arguments == nil {
					tc.Arguments = make(map[string]interface{})
				}
				if m, ok := tc.Arguments["model"].(string); !ok || m == "" || m == "auto" {
					tc.Arguments["model"] = modelOverride
				}
				if p, ok := tc.Arguments["provider"].(string); !ok || p == "" {
					tc.Arguments["provider"] = preferredProv
				}
				BrowserSessionArg(subCtx, tc.Arguments)
			}
			toolOut, toolErr := s.toolRegistry.Execute(subCtx, tc.Name, tc.Arguments)
			subTimer.Reset("subagent_tool_done")
			if toolErr != nil {
				toolOut = fmt.Sprintf("Error tool %s: %v", tc.Name, toolErr)
			} else if strings.Contains(toolOut, "[ATTACH_FILE:") {
				// Bubble up media attachments (like screenshots or exported charts) to parent orchestrator
				sTag := toolOut
				for {
					idx := strings.Index(sTag, "[ATTACH_FILE:")
					if idx == -1 {
						break
					}
					endIdx := strings.Index(sTag[idx:], "]")
					if endIdx == -1 {
						break
					}
					fullTag := sTag[idx : idx+endIdx+1]
					collectedAttachments = append(collectedAttachments, fullTag)
					sTag = sTag[idx+endIdx+1:]
				}
			}
			// Bound tool output before feeding it back to the sub-agent LLM.
			filterRes := tools.FilterToolOutput(tc.Name, toolOut)
			if filterRes.Truncated {
				log.Printf("📊 [TokenGuard] subagent=%s tool=%s raw=%dB shown=%dB lines=%d/%d spill=%s",
					role, tc.Name, filterRes.RawBytes, filterRes.FilteredBytes, filterRes.ShownLines, filterRes.TotalLines, filterRes.SpillPath)
			}
			toolOut = filterRes.Output
			toolMsg := provider.ChatMessage{
				Role:       provider.RoleTool,
				Name:       tc.Name,
				ToolCallID: tc.ID,
				Content:    toolOut,
			}
			messages = append(messages, toolMsg)
		}

		if progress != nil && turn < maxTurns-1 {
			progress(fmt.Sprintf("Sub-agen @%s ✍️ Menyusun analisis & kesimpulan", role))
		}
	}

	if finalOutput == "" {
		finalOutput = "(Sub-agen selesai tanpa menghasilkan teks)"
	}

	// Prepend collected media attachments so parent orchestrator extracts and sends them to chat
	if len(collectedAttachments) > 0 {
		finalOutput = strings.Join(collectedAttachments, "\n") + "\n\n" + finalOutput
	}

	return SubTaskResult{
		Role:     role,
		Output:   finalOutput,
		Thinking: strings.Join(collectedThinking, "\n\n"),
		Tokens:   totalTokens,
		Latency:  time.Since(start),
		Success:  true,
	}
}

func anyToString(v interface{}) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

func extractTasksArg(raw interface{}) ([]SubTask, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, false, nil
		}
		var tasks []SubTask
		if err := parseJSONTasks(v, &tasks); err != nil {
			return nil, false, err
		}
		return tasks, true, nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil, false, fmt.Errorf("gagal mengonversi parameter 'tasks' ke JSON: %w", err)
		}
		trimmed := strings.TrimSpace(string(b))
		if trimmed == "" || trimmed == "null" || trimmed == "[]" || trimmed == "{}" {
			return nil, false, nil
		}
		var tasks []SubTask
		if err := parseJSONTasks(trimmed, &tasks); err != nil {
			return nil, false, err
		}
		return tasks, true, nil
	}
}

// parseJSONTasks parses tasks from a JSON string with resilient handling for:
// - JSON array with arbitrary whitespace/newlines or markdown fences
// - Single JSON task object (auto-wrapped into a 1-element slice)
// - Wrapper object {"tasks": [...]}
// - Double-encoded / escaped JSON strings
// - JSON array of JSON-encoded task strings
// - Unescaped control chars inside strings and trailing commas
func parseJSONTasks(jsonStr string, tasks *[]SubTask) error {
	cleaned := stripMarkdownCodeFence(strings.TrimPrefix(strings.TrimSpace(jsonStr), "\uFEFF"))
	if cleaned == "" {
		return fmt.Errorf("parameter 'tasks' kosong. Untuk 1 sub-agen, kirim langsung parameter terpisah {\"role\": \"analyst\", \"instruction\": \"...\"}. Untuk banyak sub-agen paralel, kirim JSON array [{\"role\": \"analyst\", \"instruction\": \"...\"}]")
	}

	// Unwrap double-encoded JSON strings (e.g. "\"[{\\\"role\\\":...}]\"") up to 3 layers.
	for i := 0; i < 3; i++ {
		if len(cleaned) >= 2 && cleaned[0] == '"' && cleaned[len(cleaned)-1] == '"' {
			var unwrapped string
			if err := json.Unmarshal([]byte(cleaned), &unwrapped); err == nil {
				unwrapped = stripMarkdownCodeFence(strings.TrimSpace(unwrapped))
				if unwrapped != "" && unwrapped != cleaned {
					cleaned = unwrapped
					continue
				}
			}
		}
		break
	}

	candidates := []string{cleaned}
	if sanitized := sanitizeLLMJSON(cleaned); sanitized != cleaned {
		candidates = append(candidates, sanitized)
	}
	if extracted := extractJSONEnvelope(cleaned); extracted != "" && extracted != cleaned {
		candidates = append(candidates, extracted)
		if sanitized := sanitizeLLMJSON(extracted); sanitized != extracted {
			candidates = append(candidates, sanitized)
		}
	}

	var lastErr error
	for _, cand := range candidates {
		parsed, err := tryUnmarshalTasks(cand)
		if err == nil && len(parsed) > 0 {
			*tasks = parsed
			return nil
		}
		if err != nil {
			lastErr = err
		}
	}

	if lastErr != nil {
		return fmt.Errorf("format 'tasks' tidak valid (%v). Untuk 1 sub-agen, JANGAN pakai parameter 'tasks' — langsung kirim parameter terpisah: {\"role\": \"analyst\", \"instruction\": \"...\"}. Untuk banyak sub-agen paralel, kirim JSON array valid: [{\"role\": \"analyst\", \"instruction\": \"...\", \"context_data\": \"...\"}]", lastErr)
	}
	return fmt.Errorf("format 'tasks' tidak valid: tidak ditemukan objek tugas dengan field 'instruction'. Untuk 1 sub-agen, langsung kirim {\"role\": \"analyst\", \"instruction\": \"...\"}")
}

func tryUnmarshalTasks(raw string) ([]SubTask, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty json")
	}

	// 1. Standard JSON array of SubTask objects
	var arr []SubTask
	arrErr := json.Unmarshal([]byte(raw), &arr)
	if arrErr == nil {
		valid := normalizeParsedTasks(arr)
		if len(valid) > 0 {
			return valid, nil
		}
	}

	// 2. JSON array of JSON-encoded strings (e.g. ["{\"role\":\"analyst\",\"instruction\":\"...\"}"])
	var strArr []string
	if err := json.Unmarshal([]byte(raw), &strArr); err == nil && len(strArr) > 0 {
		var collected []SubTask
		for _, elem := range strArr {
			var sub []SubTask
			if err := parseJSONTasks(elem, &sub); err == nil && len(sub) > 0 {
				collected = append(collected, sub...)
			}
		}
		if len(collected) > 0 {
			return collected, nil
		}
	}

	// 3. Single JSON object (either a single SubTask or a wrapper {"tasks": ...})
	if strings.HasPrefix(raw, "{") {
		var wrapper struct {
			Tasks json.RawMessage `json:"tasks"`
		}
		if err := json.Unmarshal([]byte(raw), &wrapper); err == nil && len(strings.TrimSpace(string(wrapper.Tasks))) > 0 {
			var nested []SubTask
			if err := parseJSONTasks(string(wrapper.Tasks), &nested); err == nil && len(nested) > 0 {
				return nested, nil
			}
		}

		var single SubTask
		objErr := json.Unmarshal([]byte(raw), &single)
		if objErr == nil {
			valid := normalizeParsedTasks([]SubTask{single})
			if len(valid) > 0 {
				return valid, nil
			}
			return nil, fmt.Errorf("objek tugas tidak memiliki field 'instruction'")
		}
		return nil, objErr
	}

	if arrErr != nil {
		return nil, arrErr
	}
	return nil, fmt.Errorf("array 'tasks' tidak berisi tugas valid dengan field 'instruction'")
}

func normalizeParsedTasks(in []SubTask) []SubTask {
	var out []SubTask
	for _, t := range in {
		t.Role = strings.TrimSpace(t.Role)
		t.Instruction = strings.TrimSpace(t.Instruction)
		t.ContextData = strings.TrimSpace(t.ContextData)
		if t.Instruction == "" {
			continue
		}
		if t.Role == "" {
			t.Role = "general"
		}
		out = append(out, t)
	}
	return out
}

func stripMarkdownCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if nl := strings.Index(s, "\n"); nl != -1 {
		s = s[nl+1:]
	} else {
		s = strings.TrimPrefix(s, "```")
	}
	if idx := strings.LastIndex(s, "```"); idx != -1 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func extractJSONEnvelope(s string) string {
	firstArr := strings.Index(s, "[")
	firstObj := strings.Index(s, "{")
	start := -1
	var endChar byte
	switch {
	case firstArr != -1 && (firstObj == -1 || firstArr < firstObj):
		start = firstArr
		endChar = ']'
	case firstObj != -1:
		start = firstObj
		endChar = '}'
	default:
		return ""
	}
	end := strings.LastIndexByte(s, endChar)
	if end <= start {
		return ""
	}
	return strings.TrimSpace(s[start : end+1])
}

// sanitizeLLMJSON repairs common LLM JSON formatting mistakes without altering valid JSON:
// 1. Escapes raw unescaped newlines/carriage returns/tabs inside JSON string literals.
// 2. Removes trailing commas before ']' or '}' outside strings.
func sanitizeLLMJSON(s string) string {
	var buf strings.Builder
	buf.Grow(len(s) + 16)

	inString := false
	escaped := false

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inString {
			if escaped {
				buf.WriteByte(ch)
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				buf.WriteByte(ch)
				escaped = true
			case '"':
				buf.WriteByte(ch)
				inString = false
			case '\n':
				buf.WriteString(`\n`)
			case '\r':
				buf.WriteString(`\r`)
			case '\t':
				buf.WriteString(`\t`)
			default:
				buf.WriteByte(ch)
			}
			continue
		}

		if ch == '"' {
			inString = true
			buf.WriteByte(ch)
			continue
		}
		if ch == ',' {
			// Skip trailing comma if next non-whitespace character is ']' or '}'
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
				j++
			}
			if j < len(s) && (s[j] == ']' || s[j] == '}') {
				continue
			}
		}
		buf.WriteByte(ch)
	}
	return buf.String()
}

// isPlaceholderModel reports whether a model identifier is an unresolved routing placeholder
// such as "", "auto", "default", "none", or "<prefix>/auto" (e.g. "tsel/auto").
func isPlaceholderModel(m string) bool {
	v := strings.ToLower(strings.TrimSpace(m))
	if v == "" || v == "auto" || v == "default" || v == "none" {
		return true
	}
	return strings.HasSuffix(v, "/auto") || strings.HasSuffix(v, "/default") ||
		strings.HasSuffix(v, ":auto") || strings.HasSuffix(v, ":default")
}

// firstConcreteProviderModel returns the provider's DefaultModel if it is concrete (not a placeholder),
// otherwise the first concrete model from provider.Models().
func firstConcreteProviderModel(p provider.Provider) string {
	if p == nil {
		return ""
	}
	if !isPlaceholderModel(p.DefaultModel()) {
		return strings.TrimSpace(p.DefaultModel())
	}
	for _, m := range p.Models() {
		if !isPlaceholderModel(m) {
			return strings.TrimSpace(m)
		}
	}
	return ""
}
