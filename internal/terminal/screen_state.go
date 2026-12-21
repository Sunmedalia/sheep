package terminal

import (
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultScreenBlockQuietDuration is the minimum terminal output silence
	// before heuristic screen classification activates, avoiding transient
	// false positives while an agent is actively streaming output.
	DefaultScreenBlockQuietDuration = 450 * time.Millisecond

	defaultScreenScanLines = 16
)

// ScreenAgentState represents an inferred interactive state classified directly
// from a terminal pane's visible bottom rows without requiring agent hooks.
type ScreenAgentState struct {
	State      string  `json:"state"`                // "blocked" | "unknown"
	Kind       string  `json:"kind,omitempty"`       // "permission" | "confirm" | "question" | "input"
	Source     string  `json:"source"`               // always "screen"
	Confidence float64 `json:"confidence,omitempty"` // 0.0..1.0
	PromptLine string  `json:"promptLine,omitempty"` // concise summary of matched prompt
	Agent      string  `json:"agent,omitempty"`      // detected CLI agent family when known
}

// ScreenClassifyOptions tunes heuristic screen-based approval detection.
type ScreenClassifyOptions struct {
	Agent         string        // detected agent ID (e.g. "claude", "codex", "gemini", "aider", "")
	QuietFor      time.Duration // elapsed silence since last PTY output
	MinQuiet      time.Duration // override debounce threshold (0 = DefaultScreenBlockQuietDuration)
	BypassQuiet   bool          // skip debounce check (used by tests or synchronous explicit inspection)
	CommandActive bool          // true when foreground child process is running (!shellIdle)
}

var (
	// Anchored interactive [y/n] / (Y/n) / (Y)es/(N)o prompts at end of a line.
	ynPromptSuffixRe = regexp.MustCompile(`(?i)(\[\s*[yn]\s*/\s*[yn](?:\s*/\s*[a-z]+)*\s*\]|\(\s*[yn]\s*/\s*[yn](?:\s*/\s*[a-z]+)*\s*\)|\(\s*y\s*\)es\s*/\s*\(\s*n\s*\)o|\byes\s*/\s*no\b\s*[:?]?)\s*$`)
	// Numbered menu choices such as "1. Yes", "2. Yes, allow all", "3. No".
	numberedChoiceRe = regexp.MustCompile(`(?i)^(?:[❯›▸▶>*•\-]\s*)?[1-4][.)]\s+(yes\b|no\b|allow\b|approve\b|always\b|deny\b|reject\b|cancel\b|skip\b|accept\b|decline\b|don'?t\b|never\b|run\b|proceed\b|continue\b|trust\b|quit\b|exit\b)`)
	// Cursor-highlighted menu item without number, e.g. "❯ Allow once", "▸ Yes".
	cursorChoiceRe = regexp.MustCompile(`(?i)^[❯›▸▶●◉]\s*(yes\b|no\b|allow\b|approve\b|always\b|deny\b|reject\b|cancel\b|accept\b|decline\b|proceed\b|continue\b|run\b|confirm\b|trust\b|quit\b|exit\b)`)
	// Log timestamp or code-like line prefixes that indicate non-interactive output.
	logPrefixRe  = regexp.MustCompile(`^\d{4}[-/]\d{2}[-/]\d{2}[T ]\d{2}:\d{2}|^(INFO|WARN|WARNING|ERROR|DEBUG|TRACE)\b`)
	codePrefixRe = regexp.MustCompile(`^(//|/\*|\*|#include|import |package |func |def |class |const |let |var |return |if |for |while |type |struct |fmt\.|console\.|print\(|echo )`)
)

// ClassifyScreenState inspects the bottom visible lines of a terminal viewport
// and determines whether an interactive CLI agent or tool is blocked waiting
// for user approval or confirmation.
//
// False-positive guardrails:
//  1. Requires CommandActive (foreground child running; never fires on idle shell).
//  2. Enforces quiet debounce (>= 450ms silence) unless BypassQuiet is set.
//  3. Scans only the bottom viewport window, ignores fenced code blocks / diffs / logs,
//     and requires structured multi-cue evidence (prompt header + action options, or
//     an explicit anchored final-line interactive confirmation prompt).
func ClassifyScreenState(lines []string, opts ScreenClassifyOptions) ScreenAgentState {
	if !opts.CommandActive || len(lines) == 0 {
		return ScreenAgentState{State: "unknown", Source: "screen", Agent: opts.Agent}
	}
	if !opts.BypassQuiet {
		minQuiet := opts.MinQuiet
		if minQuiet <= 0 {
			minQuiet = DefaultScreenBlockQuietDuration
		}
		if opts.QuietFor < minQuiet {
			return ScreenAgentState{State: "unknown", Source: "screen", Agent: opts.Agent}
		}
	}

	// Collect up to the last defaultScreenScanLines non-empty lines, tracking
	// whether we are inside a markdown fenced code block.
	inFence := false
	filtered := make([]screenScanLine, 0, len(lines))
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		clean, hasBox, hasCaret := stripBoxChrome(trimmed)
		if clean == "" {
			continue
		}
		filtered = append(filtered, screenScanLine{
			raw:      trimmed,
			clean:    clean,
			low:      strings.ToLower(clean),
			hasBox:   hasBox,
			hasCaret: hasCaret,
		})
	}
	if len(filtered) == 0 {
		return ScreenAgentState{State: "unknown", Source: "screen", Agent: opts.Agent}
	}
	if len(filtered) > defaultScreenScanLines {
		filtered = filtered[len(filtered)-defaultScreenScanLines:]
	}

	// Guard: if the bottom window looks predominantly like source code, diffs, or logs, bail out.
	codeOrDiffCount := 0
	for _, sl := range filtered {
		if looksLikeCodeOrLog(sl.clean) {
			codeOrDiffCount++
		}
	}
	if len(filtered) >= 4 && codeOrDiffCount*2 >= len(filtered) {
		return ScreenAgentState{State: "unknown", Source: "screen", Agent: opts.Agent}
	}

	// Signal accumulators across the bottom window.
	var (
		promptHeader   string
		hasHeaderCue   bool
		hasFooterHint  bool
		hasBoxChrome   bool
		choiceCount    int
		hasAllowWord   bool
		hasDenyWord    bool
		hasExplicitYN  bool
		ynPromptLine   string
		hasInputPrompt bool
		inputPrompt    string
	)

	for i, sl := range filtered {
		if looksLikeCodeOrLog(sl.clean) {
			continue
		}
		if sl.hasBox {
			hasBoxChrome = true
		}

		if isApprovalHeaderLine(sl.low) {
			hasHeaderCue = true
			if promptHeader == "" {
				promptHeader = sl.clean
			}
		}
		if isModalFooterHint(sl.low) {
			hasFooterHint = true
		}
		if numberedChoiceRe.MatchString(sl.clean) || cursorChoiceRe.MatchString(sl.clean) {
			choiceCount++
			if containsAny(sl.low, "yes", "allow", "approve", "accept", "always", "proceed", "continue", "trust") {
				hasAllowWord = true
			}
			if containsAny(sl.low, "no", "deny", "reject", "cancel", "decline", "never", "skip", "don't", "quit", "exit") {
				hasDenyWord = true
			}
		}
		// Inline option bar (e.g. "[a] Allow once  [A] Always  [r] Reject" or "Approve (y) / Reject (n)").
		if isInlineApprovalBar(sl.low) {
			hasAllowWord = true
			hasDenyWord = true
			choiceCount += 2
		}

		// Anchored [y/n] / (Y/n) prompt must appear near the very bottom (last 3 non-empty lines).
		if i >= len(filtered)-3 && ynPromptSuffixRe.MatchString(sl.clean) {
			hasExplicitYN = true
			ynPromptLine = sl.clean
		}

		// Credential / passphrase prompt strictly on the last non-empty line.
		if i == len(filtered)-1 && isInteractiveSecretPrompt(sl.low) {
			hasInputPrompt = true
			inputPrompt = sl.clean
		}
	}

	// Rule 1: Strong structured approval menu (Claude Code / Codex / Gemini CLI / OpenCode / AGY / Amp / Pi).
	// Requires at least 2 interactive options (with allow + deny polarity) plus a header, footer hint, or box chrome.
	if choiceCount >= 2 && hasAllowWord && hasDenyWord && (hasHeaderCue || hasFooterHint || hasBoxChrome) {
		conf := 0.90
		if hasHeaderCue && hasFooterHint {
			conf = 0.96
		}
		summary := promptHeader
		if summary == "" {
			summary = pickBestSummaryLine(filtered)
		}
		return ScreenAgentState{
			State:      "blocked",
			Kind:       "permission",
			Source:     "screen",
			Confidence: conf,
			PromptLine: truncatePromptLine(summary),
			Agent:      opts.Agent,
		}
	}

	// Rule 2: Explicit header + at least one cursor/numbered option (e.g. narrow terminal truncating options).
	if hasHeaderCue && choiceCount >= 1 && (hasFooterHint || hasBoxChrome || opts.Agent != "") {
		return ScreenAgentState{
			State:      "blocked",
			Kind:       "permission",
			Source:     "screen",
			Confidence: 0.85,
			PromptLine: truncatePromptLine(promptHeader),
			Agent:      opts.Agent,
		}
	}

	// Rule 3: Anchored bottom [y/N] / (Y/n) / (Y)es/(N)o confirmation (e.g. Aider, git, npm, sudo, generic CLI).
	if hasExplicitYN {
		kind := "confirm"
		if opts.Agent != "" || containsAny(strings.ToLower(ynPromptLine), "allow", "approve", "permission") {
			kind = "permission"
		}
		return ScreenAgentState{
			State:      "blocked",
			Kind:       kind,
			Source:     "screen",
			Confidence: 0.88,
			PromptLine: truncatePromptLine(ynPromptLine),
			Agent:      opts.Agent,
		}
	}

	// Rule 4: Final-line password/passphrase prompt (e.g. sudo / ssh).
	if hasInputPrompt {
		return ScreenAgentState{
			State:      "blocked",
			Kind:       "input",
			Source:     "screen",
			Confidence: 0.82,
			PromptLine: truncatePromptLine(inputPrompt),
			Agent:      opts.Agent,
		}
	}

	return ScreenAgentState{State: "unknown", Source: "screen", Agent: opts.Agent}
}

func stripBoxChrome(s string) (clean string, hasBox bool, hasCaret bool) {
	// Trim surrounding Unicode box-drawing borders while noting their presence.
	trimmed := strings.TrimFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) {
			return true
		}
		if isBoxDrawingRune(r) {
			hasBox = true
			return true
		}
		return false
	})
	if trimmed == "" {
		return "", hasBox, false
	}
	for _, r := range trimmed {
		if r == '❯' || r == '›' || r == '▸' || r == '▶' || r == '●' || r == '◉' {
			hasCaret = true
			break
		}
	}
	return strings.TrimSpace(trimmed), hasBox, hasCaret
}

func isBoxDrawingRune(r rune) bool {
	return (r >= 0x2500 && r <= 0x257F) || r == '▎' || r == '▍' || r == '▌' || r == '▕'
}

func looksLikeCodeOrLog(clean string) bool {
	if clean == "" {
		return false
	}
	if logPrefixRe.MatchString(clean) || codePrefixRe.MatchString(clean) {
		return true
	}
	// Unified diff lines (`+foo`, `-bar`, `@@ ... @@`).
	if strings.HasPrefix(clean, "@@ ") || strings.HasPrefix(clean, "diff --git ") {
		return true
	}
	if (strings.HasPrefix(clean, "+") || strings.HasPrefix(clean, "-")) && len(clean) > 2 && clean[1] != ' ' {
		return true
	}
	// Quoted string literals in prose/code discussing prompts (e.g. `"Allow once? [y/n]"`).
	if (strings.HasPrefix(clean, "\"") && strings.HasSuffix(clean, "\"")) ||
		(strings.HasPrefix(clean, "`") && strings.HasSuffix(clean, "`")) {
		return true
	}
	return false
}

func isApprovalHeaderLine(low string) bool {
	cues := []string{
		"do you want to",
		"would you like to",
		"would you like me to",
		"allow this",
		"allow tool",
		"approve this",
		"approve command",
		"approve execution",
		"permission required",
		"permission requested",
		"needs your approval",
		"waiting for approval",
		"waiting for confirmation",
		"confirm execution",
		"run this command",
		"execute this command",
		"apply this edit",
		"apply changes?",
		"proceed?",
		"allow once",
		"allow for this session",
		"don't ask again",
		"grant permission",
		"do you trust",
		"trust this folder",
		"trust this directory",
		"trust this project",
		"trust this workspace",
		"trust the contents",
	}
	for _, cue := range cues {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func isModalFooterHint(low string) bool {
	cues := []string{
		"esc to cancel",
		"press esc",
		"enter to confirm",
		"enter to select",
		"↑/↓",
		"ctrl+c to cancel",
		"tab to switch",
	}
	for _, cue := range cues {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func isInlineApprovalBar(low string) bool {
	hasPos := containsAny(low, "allow", "approve", "accept", "(y)", "[y]", "[a]")
	hasNeg := containsAny(low, "deny", "reject", "decline", "cancel", "(n)", "[n]", "[r]")
	if !hasPos || !hasNeg {
		return false
	}
	// Avoid matching ordinary sentences that merely contain both words; require short UI-like bar.
	return len(low) <= 96 && (strings.ContainsAny(low, "[]()/·|") || strings.Contains(low, "  "))
}

func isInteractiveSecretPrompt(low string) bool {
	if len(low) > 80 {
		return false
	}
	return strings.HasSuffix(low, "password:") ||
		strings.HasPrefix(low, "password for ") && strings.HasSuffix(low, ":") ||
		strings.HasPrefix(low, "enter passphrase") && strings.HasSuffix(low, ":") ||
		strings.HasPrefix(low, "[sudo] password")
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

type screenScanLine struct {
	raw      string
	clean    string
	low      string
	hasBox   bool
	hasCaret bool
}

func pickBestSummaryLine(lines []screenScanLine) string {
	for _, sl := range lines {
		if strings.Contains(sl.clean, "?") {
			return sl.clean
		}
	}
	return lines[0].clean
}

func truncatePromptLine(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 120 {
		return strings.ToValidUTF8(s[:120], "") + "…"
	}
	return s
}
