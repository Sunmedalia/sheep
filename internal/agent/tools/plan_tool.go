package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/acp"
)

// UpdatePlanTool lets the agent maintain a structured checklist displayed live
// in the Dodo Agent Panel (reusing acpBlockPlan rendering).
type UpdatePlanTool struct{}

func (UpdatePlanTool) Name() string   { return "update_plan" }
func (UpdatePlanTool) Kind() string   { return "think" }
func (UpdatePlanTool) ReadOnly() bool { return false }
func (UpdatePlanTool) Description() string {
	return "Replace the user's live progress checklist with the full ordered entries list. Call at start, at each step transition (batched with the next tool call), and when all steps complete."
}
func (UpdatePlanTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "entries": {
      "type": "array",
      "description": "Full ordered list of plan steps. Each call replaces the entire checklist.",
      "items": {
        "type": "object",
        "properties": {
          "content": {"type": "string", "description": "Short imperative step description"},
          "status": {"type": "string", "enum": ["pending", "in_progress", "completed"], "description": "Step state: mark completed immediately when done, keep one active step in_progress, rest pending"},
          "priority": {"type": "string", "enum": ["high", "medium", "low"]}
        },
        "required": ["content", "status"]
      }
    }
  },
  "required": ["entries"]
}`)
}

func normalizePlanStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "complete", "done", "finished":
		return "completed"
	case "in_progress", "in-progress", "in progress", "active", "running", "working":
		return "in_progress"
	default:
		return "pending"
	}
}

func (UpdatePlanTool) Execute(_ context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Entries []acp.PlanEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || in.Entries == nil {
		return ToolOutput{IsError: true, Text: "update_plan requires valid JSON with \"entries\" array."}
	}
	clean := make([]acp.PlanEntry, 0, len(in.Entries))
	done := 0
	var activeStep, nextPending string
	for _, e := range in.Entries {
		c := strings.Join(strings.Fields(e.Content), " ")
		if c == "" {
			continue
		}
		st := normalizePlanStatus(e.Status)
		switch st {
		case "completed":
			done++
		case "in_progress":
			if activeStep == "" {
				activeStep = c
			}
		case "pending":
			if nextPending == "" {
				nextPending = c
			}
		}
		clean = append(clean, acp.PlanEntry{
			Content:  c,
			Priority: e.Priority,
			Status:   st,
		})
	}
	if ec != nil && ec.OnPlanUpdate != nil {
		ec.OnPlanUpdate(clean)
	}
	if len(clean) == 0 {
		return ToolOutput{
			Title: "Plan cleared",
			Text:  "Plan cleared.",
		}
	}
	if done == len(clean) {
		return ToolOutput{
			Title: fmt.Sprintf("Plan completed (%d/%d)", done, len(clean)),
			Text:  fmt.Sprintf("Plan updated: %d/%d completed.", done, len(clean)),
		}
	}
	var detail strings.Builder
	fmt.Fprintf(&detail, "Plan updated: %d/%d completed", done, len(clean))
	if activeStep != "" {
		fmt.Fprintf(&detail, "; in_progress: %q", activeStep)
	}
	if nextPending != "" {
		fmt.Fprintf(&detail, "; next: %q", nextPending)
	}
	detail.WriteByte('.')
	return ToolOutput{
		Title: fmt.Sprintf("Plan updated (%d/%d completed)", done, len(clean)),
		Text:  detail.String(),
	}
}

// SpawnSubagentTool delegates narrow, isolated sub-tasks (explore / review / verify)
// to child Harness runs so the primary context window stays clean and focused.
type SpawnSubagentTool struct{}

// Subagent step budget defaults. Reaching the cap triggers a tool-free wrap-up
// report rather than discarding the investigation.
const (
	DefaultSubagentMaxSteps = 16
	MaxSubagentMaxSteps     = 32
)

func (SpawnSubagentTool) Name() string   { return "spawn_subagent" }
func (SpawnSubagentTool) Kind() string   { return "think" }
func (SpawnSubagentTool) ReadOnly() bool { return true }
func (SpawnSubagentTool) Description() string {
	return "Delegate a focused read-only investigation, code review, or test verification task to an isolated subagent with a clean context window. Returns a concise structured report."
}
func (SpawnSubagentTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "role": {
      "type": "string",
      "enum": ["explore", "review", "verify"],
      "description": "explore=codebase scouting (read-only), review=diff/bug audit (read-only), verify=run read-only checks/tests"
    },
    "prompt": {"type": "string", "description": "Clear, self-contained task description and expected summary format"},
    "max_steps": {"type": "integer", "description": "Optional step cap (default 16, max 32). When reached, the subagent writes a final report from the evidence gathered so far."}
  },
  "required": ["role", "prompt"]
}`)
}

func (SpawnSubagentTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Role     string `json:"role"`
		Prompt   string `json:"prompt"`
		MaxSteps int    `json:"max_steps"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Prompt) == "" {
		return ToolOutput{IsError: true, Text: "spawn_subagent requires \"role\" and non-empty \"prompt\"."}
	}
	if !ec.AllowSubagent || ec.SpawnSubagent == nil {
		return ToolOutput{IsError: true, Text: "subagent delegation is not available in this context (nested subagents are disabled)."}
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	switch role {
	case "explore", "review", "verify":
	default:
		return ToolOutput{IsError: true, Text: fmt.Sprintf("unsupported subagent role %q (expected explore, review, or verify)", in.Role)}
	}
	maxSteps := in.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultSubagentMaxSteps
	}
	if maxSteps > MaxSubagentMaxSteps {
		maxSteps = MaxSubagentMaxSteps
	}
	report, err := ec.SpawnSubagent(ctx, SubagentRequest{
		Role:     role,
		Prompt:   strings.TrimSpace(in.Prompt),
		MaxSteps: maxSteps,
	})
	var result struct{ Status string }
	if json.Unmarshal([]byte(report), &result) == nil && result.Status != "" {
		return ToolOutput{IsError: err != nil || result.Status == "failed" || result.Status == "cancelled", Title: fmt.Sprintf("Subagent[%s] %s", role, result.Status), Text: report}
	}
	if err != nil {
		return ToolOutput{
			IsError: true,
			Title:   fmt.Sprintf("Subagent[%s] failed", role),
			Text:    fmt.Sprintf("Subagent[%s] failed: %v", role, err),
		}
	}
	shaped, spill := ShapeOutput(report, ec.ScratchDir, "subagent-"+role, 16*1024)
	return ToolOutput{
		Title:     fmt.Sprintf("Subagent[%s] completed", role),
		Text:      shaped,
		SpillPath: spill,
	}
}
