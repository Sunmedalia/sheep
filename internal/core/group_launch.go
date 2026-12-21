package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"dodo/internal/config"
)

// GroupLaunchOptions describes per-session settings for a newly spawned agent.
// Existing panes keep the configuration of their running process.
func GroupLaunchOptions(agent string) (model bool, efforts []string) {
	switch agent {
	case config.NativeAgentID:
		return true, []string{"off", "low", "medium", "high", "max"}
	case "agy":
		return true, []string{"none", "low", "medium", "high", "xhigh", "max"}
	case "pi":
		return true, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	case "claude":
		return true, []string{"low", "medium", "high", "xhigh", "max"}
	case "codex":
		return true, []string{"minimal", "low", "medium", "high", "xhigh"}
	case "grok":
		return true, []string{"low", "medium", "high"}
	case "copilot":
		return true, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
	case "omp":
		return true, []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "auto"}
	case "cline":
		return true, []string{"none", "low", "medium", "high", "xhigh"}
	case "amp":
		return true, []string{"low", "medium", "high", "xhigh", "max"}
	case "kimi":
		return true, []string{"on", "off"}
	case "droid":
		return true, []string{"low", "medium", "high"}
	case "opencode", "gemini", "aider", "qwen", "cursor", "kiro", "kilo", "goose":
		return true, nil
	}
	return false, nil
}

// Codex can advertise additional levels per model in its local catalog.
// Only offer those levels when the selected model explicitly lists them.
func GroupEffortSupported(agent, level string) bool {
	_, levels := GroupLaunchOptions(agent)
	if agent == "codex" && (level == "max" || level == "ultra" || level == "persistent" || level == "none") {
		return true
	}
	return slices.Contains(levels, level)
}

// Empty is reserved for members created before privilege selection existed.
func groupPrivilegeArgs(agent, mode string) ([]string, error) {
	if mode == "" {
		return nil, nil
	}
	if agent == "codex" {
		switch mode {
		case "full":
			return []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never"}, nil
		case "workspace-write", "read-only":
			return []string{"--sandbox", mode, "--ask-for-approval", "on-request"}, nil
		case "default":
			return nil, nil
		}
	}
	return nil, fmt.Errorf("unsupported privilege mode %q for %s", mode, agent)
}

func groupLaunchArgs(agent, model, effort string) ([]string, error) {
	supportsModel, _ := GroupLaunchOptions(agent)
	if model != "" && (!supportsModel || strings.HasPrefix(model, "-") || strings.ContainsAny(model, "\x00\r\n")) {
		return nil, fmt.Errorf("unsupported model for %s", agent)
	}
	if effort != "" && !GroupEffortSupported(agent, effort) {
		return nil, fmt.Errorf("unsupported effort %q for %s", effort, agent)
	}
	if agent == config.NativeAgentID {
		return nil, nil
	}
	var args []string
	switch agent {
	case "droid":
		return nil, nil // runtime settings overlay
	case "goose":
		return []string{"session"}, nil // GOOSE_MODEL
	case "kiro":
		args = append(args, "chat")
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		switch agent {
		case "codex":
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		case "copilot":
			args = append(args, "--reasoning-effort", effort)
		case "omp":
			args = append(args, "--thinking="+effort)
		case "kimi":
			if effort == "on" {
				args = append(args, "--thinking")
			} else {
				args = append(args, "--no-thinking")
			}
		case "pi", "cline":
			args = append(args, "--thinking", effort)
		default:
			args = append(args, "--effort", effort)
		}
	}
	return args, nil
}

// New OpenCode builds expose the interactive model flag on mini. Older
// versions accept it on the root command. Never substitute the one-shot run.
func openCodeInteractiveArgs(ctx context.Context, bin string, args []string) []string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	help := exec.CommandContext(ctx, bin, "--help")
	help.WaitDelay = time.Second
	out, err := help.Output()
	if err == nil && !strings.Contains(string(out), "--model") && strings.Contains(string(out), "mini ") {
		return append([]string{"mini"}, args...)
	}
	return args
}

func droidGroupSettings(model, effort string) (string, error) {
	settings := map[string]string{}
	if model != "" {
		settings["model"] = model
	}
	if effort != "" {
		settings["reasoningEffort"] = effort
	}
	f, err := os.CreateTemp("", "dodo-droid-*.json")
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(map[string]any{"sessionDefaultSettings": settings})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
