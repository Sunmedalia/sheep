package terminal

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	uv "github.com/charmbracelet/ultraviolet"
)

const (
	// ShellStatePrompt indicates the shell is rendering or sitting at a prompt (OSC 133;A / 133;D).
	ShellStatePrompt = "prompt"
	// ShellStateInput indicates the shell is ready for or receiving command input (OSC 133;B).
	ShellStateInput = "input"
	// ShellStateRunning indicates a command is executing in the shell (OSC 133;C).
	ShellStateRunning = "running"

	maxCapturedLastCmdLines = 5000
)

// OSC133Snapshot is a thread-safe snapshot of shell integration state.
type OSC133Snapshot struct {
	Supported    bool   `json:"supported"`
	State        string `json:"state,omitempty"`
	CmdSeq       uint64 `json:"cmdSeq,omitempty"`
	HasExitCode  bool   `json:"hasExitCode,omitempty"`
	LastExitCode int    `json:"lastExitCode,omitempty"`
}

type osc133Tracker struct {
	mu                 sync.RWMutex
	supported          bool
	state              string
	cmdSeq             uint64
	hasExitCode        bool
	lastExitCode       int
	cmdStartAbsRow     int
	cmdStartFeedSeq    uint64
	hasCmdStart        bool
	hasLastCmd         bool
	lastCmdPlain       []string
	lastCmdANSI        []string
	lastCmdPlainJoined []string
	lastCmdANSIJoined  []string
	promptRows         []int
}

const maxRecordedPromptRows = 1000

func (o *osc133Tracker) snapshot() OSC133Snapshot {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return OSC133Snapshot{
		Supported:    o.supported,
		State:        o.state,
		CmdSeq:       o.cmdSeq,
		HasExitCode:  o.hasExitCode,
		LastExitCode: o.lastExitCode,
	}
}

func (o *osc133Tracker) reset() {
	o.mu.Lock()
	o.supported = false
	o.state = ""
	o.hasExitCode = false
	o.lastExitCode = 0
	o.cmdStartAbsRow = 0
	o.cmdStartFeedSeq = 0
	o.hasCmdStart = false
	o.hasLastCmd = false
	o.lastCmdPlain = nil
	o.lastCmdANSI = nil
	o.lastCmdPlainJoined = nil
	o.lastCmdANSIJoined = nil
	o.promptRows = nil
	o.mu.Unlock()
}

// remapRows translates recorded promptRows and cmdStartAbsRow across primary
// screen width reflow using the oldAbsRow -> newAbsRow mapping (offset by
// sbStart lines evicted from scrollback).
func (o *osc133Tracker) remapRows(oldToNew []int, sbStart int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.promptRows) > 0 {
		remapped := make([]int, 0, len(o.promptRows))
		last := -1
		for _, oldR := range o.promptRows {
			if oldR < 0 || oldR >= len(oldToNew) {
				continue
			}
			nr := oldToNew[oldR] - sbStart
			if nr < 0 || nr == last {
				continue
			}
			remapped = append(remapped, nr)
			last = nr
		}
		o.promptRows = remapped
	}
	if o.hasCmdStart {
		if o.cmdStartAbsRow >= 0 && o.cmdStartAbsRow < len(oldToNew) {
			nr := oldToNew[o.cmdStartAbsRow] - sbStart
			if nr < 0 {
				nr = 0
			}
			o.cmdStartAbsRow = nr
		} else {
			o.hasCmdStart = false
		}
	}
}

// PromptRows returns recorded absolute row indices of OSC 133;A prompt markers
// for Copy Mode prompt-to-prompt jumping.
func (s *Session) PromptRows() []int {
	if s == nil {
		return nil
	}
	s.osc133.mu.RLock()
	out := append([]int(nil), s.osc133.promptRows...)
	s.osc133.mu.RUnlock()
	return out
}

// OSC133State returns a thread-safe snapshot of the session's OSC 133 shell
// integration state.
func (s *Session) OSC133State() OSC133Snapshot {
	if s == nil {
		return OSC133Snapshot{}
	}
	return s.osc133.snapshot()
}

func (s *Session) currentAbsCursorRow() (absRow int, col int) {
	if s == nil || s.VT == nil {
		return 0, 0
	}
	sbLen := 0
	if !s.AltScreen {
		if sb := s.VT.Scrollback(); sb != nil {
			sbLen = sb.Len()
		}
	}
	pos := s.VT.CursorPosition()
	return sbLen + pos.Y, pos.X
}

func (s *Session) captureAbsRowRange(startAbs, endAbs int, includeANSI, raw, joinWrapped bool) []string {
	if s == nil || s.VT == nil || s.AltScreen {
		return nil
	}
	v := s.VT
	w, h := v.Width(), v.Height()
	sbLen := 0
	if sb := v.Scrollback(); sb != nil {
		sbLen = sb.Len()
	}
	maxAbs := sbLen + max(0, h)
	if startAbs < 0 {
		startAbs = 0
	}
	if endAbs > maxAbs {
		endAbs = maxAbs
	}
	if startAbs >= endAbs {
		return []string{}
	}
	if endAbs-startAbs > maxCapturedLastCmdLines {
		startAbs = endAbs - maxCapturedLastCmdLines
	}

	var lines []string
	prevWrapped := false
	for absRow := startAbs; absRow < endAbs; absRow++ {
		var rowFn func(x int) *uv.Cell
		if absRow < sbLen {
			r := absRow
			rowFn = func(x int) *uv.Cell { return v.ScrollbackCellAt(x, r) }
		} else {
			r := absRow - sbLen
			rowFn = func(x int) *uv.Cell { return v.CellAt(x, r) }
		}
		rendered, wrapped := renderCaptureRowWithWrap(w, includeANSI, raw, rowFn)
		if joinWrapped && prevWrapped && len(lines) > 0 {
			lines[len(lines)-1] += rendered
		} else {
			lines = append(lines, rendered)
		}
		prevWrapped = wrapped
	}
	if !raw {
		for len(lines) > 0 && strings.TrimSpace(stripANSIForTrim(lines[len(lines)-1], includeANSI)) == "" {
			lines = lines[:len(lines)-1]
		}
	}
	return lines
}

// handleOSC133 processes FinalTerm / Kitty / Ghostty / WezTerm OSC 133 shell
// integration sequences (133;A, 133;B, 133;C, 133;D[;exitcode]).
func (s *Session) handleOSC133(data []byte) bool {
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return true
	}
	if strings.HasPrefix(raw, "133;") {
		raw = raw[4:]
	} else if raw == "133" {
		return true
	}
	parts := strings.Split(raw, ";")
	if len(parts) == 0 || parts[0] == "" {
		return true
	}
	marker := parts[0]

	switch marker {
	case "A":
		absRow, _ := s.currentAbsCursorRow()
		s.osc133.mu.Lock()
		s.osc133.supported = true
		s.osc133.state = ShellStatePrompt
		if len(s.osc133.promptRows) == 0 || s.osc133.promptRows[len(s.osc133.promptRows)-1] != absRow {
			if len(s.osc133.promptRows) >= maxRecordedPromptRows {
				copy(s.osc133.promptRows, s.osc133.promptRows[1:])
				s.osc133.promptRows[len(s.osc133.promptRows)-1] = absRow
			} else {
				s.osc133.promptRows = append(s.osc133.promptRows, absRow)
			}
		}
		s.osc133.mu.Unlock()
		s.ClearProgress()
	case "B":
		s.osc133.mu.Lock()
		s.osc133.supported = true
		s.osc133.state = ShellStateInput
		s.osc133.mu.Unlock()
		s.ClearProgress()
	case "C":
		startRow, _ := s.currentAbsCursorRow()
		startFeed := s.CurrentFeedSeq()
		s.osc133.mu.Lock()
		s.osc133.supported = true
		s.osc133.state = ShellStateRunning
		s.osc133.cmdStartAbsRow = startRow
		s.osc133.cmdStartFeedSeq = startFeed
		s.osc133.hasCmdStart = true
		s.osc133.mu.Unlock()
	case "D":
		exitCode := 0
		hasCode := false
		if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
			if code, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
				exitCode = code
				hasCode = true
			}
		}
		endRow, endCol := s.currentAbsCursorRow()
		if endCol > 0 {
			endRow++
		}
		s.osc133.mu.Lock()
		s.osc133.supported = true
		s.osc133.state = ShellStatePrompt
		s.osc133.cmdSeq++
		if hasCode {
			s.osc133.hasExitCode = true
			s.osc133.lastExitCode = exitCode
		}
		startRow := s.osc133.cmdStartAbsRow
		startFeed := s.osc133.cmdStartFeedSeq
		hasStart := s.osc133.hasCmdStart
		s.osc133.hasCmdStart = false
		s.osc133.mu.Unlock()
		s.ClearProgress()

		if hasStart {
			// When scrollback is already at capacity, evicted top lines keep sb.Len()
			// constant so endRow <= startRow even though output scrolled; fall back
			// to the live viewport up to the cursor instead of returning empty output.
			sbLen := 0
			if !s.AltScreen && s.VT != nil {
				if sb := s.VT.Scrollback(); sb != nil {
					sbLen = sb.Len()
				}
			}
			if endRow <= startRow && s.scrollbackSize > 0 && sbLen >= s.scrollbackSize && s.CurrentFeedSeq() > startFeed {
				startRow = sbLen
			}
			if endRow >= startRow {
				plain := s.captureAbsRowRange(startRow, endRow, false, false, false)
				ansiLines := s.captureAbsRowRange(startRow, endRow, true, false, false)
				plainJoined := s.captureAbsRowRange(startRow, endRow, false, false, true)
				ansiJoined := s.captureAbsRowRange(startRow, endRow, true, false, true)
				s.osc133.mu.Lock()
				s.osc133.lastCmdPlain = plain
				s.osc133.lastCmdANSI = ansiLines
				s.osc133.lastCmdPlainJoined = plainJoined
				s.osc133.lastCmdANSIJoined = ansiJoined
				s.osc133.hasLastCmd = true
				s.osc133.mu.Unlock()
			}
		}
		if s.onCommandFinished != nil {
			s.onCommandFinished(exitCode, hasCode)
		}
	}
	return true
}

func (s *Session) lastCommandLines(opts CaptureOptions) ([]string, bool) {
	s.osc133.mu.RLock()
	running := s.osc133.state == ShellStateRunning && s.osc133.hasCmdStart
	startRow := s.osc133.cmdStartAbsRow
	hasLast := s.osc133.hasLastCmd
	var cached []string
	if hasLast {
		switch {
		case opts.ANSI && opts.JoinWrapped:
			cached = append([]string(nil), s.osc133.lastCmdANSIJoined...)
		case opts.ANSI:
			cached = append([]string(nil), s.osc133.lastCmdANSI...)
		case opts.JoinWrapped:
			cached = append([]string(nil), s.osc133.lastCmdPlainJoined...)
		default:
			cached = append([]string(nil), s.osc133.lastCmdPlain...)
		}
	}
	s.osc133.mu.RUnlock()

	if running {
		endRow, endCol := s.currentAbsCursorRow()
		if endCol > 0 {
			endRow++
		}
		return s.captureAbsRowRange(startRow, endRow, opts.ANSI, opts.Raw, opts.JoinWrapped), true
	}
	if hasLast {
		return cached, true
	}
	return nil, false
}

// ShellInitScript returns a lightweight, idempotent shell integration snippet
// emitting OSC 133 (prompt/command/exit markers) and OSC 7 (live working dir).
func ShellInitScript(shell string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "zsh":
		return `# Dodo Mux shell integration for zsh (OSC 133 + OSC 7)
if [[ -z "${__DODO_SHELL_INTEGRATION:-}" ]]; then
  __DODO_SHELL_INTEGRATION=1
  __dodo_osc7() {
    printf '\033]7;file://%s%s\033\\' "${HOST:-localhost}" "$PWD"
  }
  typeset -gi __dodo_command_seq=0 __dodo_prompt_seq=0 __dodo_pending=0
  __dodo_precmd() {
    local ec=$?
    # A prompt redraw has no matching C. Only complete an outstanding command.
    local pending=${__dodo_pending:-0}
    if (( ! ${+__dodo_pending} )); then
      print -ru2 -- 'dodo: missing OSC 133 pending state, checking command sequence'
      pending=$(( ${__dodo_command_seq:-0} == ${__dodo_prompt_seq:-0} + 1 ))
      typeset -gi __dodo_pending=0
    fi
    if (( ! ${+__dodo_command_seq} || ! ${+__dodo_prompt_seq} ||
          __dodo_command_seq != __dodo_prompt_seq + pending )); then
      print -ru2 -- 'dodo: inconsistent OSC 133 command state, resynchronizing'
      typeset -gi __dodo_command_seq=0 __dodo_prompt_seq=0
    fi
    if (( pending )); then
      printf '\033]133;D;%d\033\\' "$ec"
      __dodo_pending=0
      __dodo_prompt_seq=$__dodo_command_seq
    fi
    __dodo_osc7
    printf '\033]133;A\033\\'
  }
  __dodo_preexec() {
    __dodo_pending=1
    __dodo_command_seq=$(( ${__dodo_command_seq:-0} + 1 ))
    printf '\033]133;C\033\\'
  }
  autoload -Uz add-zsh-hook
  add-zsh-hook precmd __dodo_precmd
  add-zsh-hook preexec __dodo_preexec
  if [[ "${PROMPT:-}" != *$'\033]133;B'* && "${PROMPT:-}" != *'\e]133;B'* ]]; then
    PROMPT="${PROMPT:-}"$'%{\e]133;B\a%}'
  fi
fi
`, nil

	case "bash":
		return `# Dodo Mux shell integration for bash (OSC 133 + OSC 7)
if [[ -z "${__DODO_SHELL_INTEGRATION:-}" ]]; then
  __DODO_SHELL_INTEGRATION=1
  __dodo_in_prompt=1
  __dodo_cmd_started=0
  __dodo_osc7() {
    printf '\033]7;file://%s%s\033\\' "${HOSTNAME:-localhost}" "$PWD"
  }
  __dodo_preexec() {
    [[ "$__dodo_in_prompt" -eq 1 || "$BASH_SUBSHELL" -ne 0 ]] && return 0
    [[ "$BASH_COMMAND" == "__dodo_precmd"* ]] && return 0
    if [[ "$__dodo_cmd_started" -eq 0 ]]; then
      __dodo_cmd_started=1
      printf '\033]133;C\033\\'
    fi
  }
  __dodo_precmd_start() {
    local ec=$?
    __dodo_in_prompt=1
    if [[ "$__dodo_cmd_started" -eq 1 ]]; then
      printf '\033]133;D;%d\033\\' "$ec"
      __dodo_cmd_started=0
    fi
    return "$ec"
  }
  __dodo_mark_input() {
    local marker='\[\e]133;B\a\]'
    if [[ "${PS1:-}" != *"$marker"* && "${PS1:-}" != *$'\033]133;B'* ]]; then
      PS1="${PS1:-}$marker"
    fi
  }
  __dodo_precmd_end() {
    __dodo_osc7
    printf '\033]133;A\033\\'
    __dodo_mark_input
    __dodo_cmd_started=0
    __dodo_in_prompt=0
  }
  __dodo_precmd() {
    __dodo_precmd_start
    __dodo_precmd_end
  }
  # Prefer bash-preexec. PROMPT_COMMAND alone cannot signal command start.
  # With an unrelated DEBUG trap, keep prompt/cwd reporting only.
  if [[ "$(declare -p preexec_functions 2>/dev/null)" == "declare -a "* ]]; then
    if [[ " ${preexec_functions[*]:-} " != *" __dodo_preexec "* ]]; then
      preexec_functions+=(__dodo_preexec)
    fi
  elif [[ -z "$(trap -p DEBUG)" ]]; then
    trap '__dodo_preexec' DEBUG
  fi
  if [[ "${PROMPT_COMMAND[*]:-}" != *"__dodo_precmd"* ]]; then
    if (( BASH_VERSINFO[0] > 5 || (BASH_VERSINFO[0] == 5 && BASH_VERSINFO[1] >= 1) )); then
      # Also preserves a multiline scalar as a single array element.
      PROMPT_COMMAND=(__dodo_precmd_start "${PROMPT_COMMAND[@]}" __dodo_precmd_end)
    elif [[ -n "${PROMPT_COMMAND:-}" ]]; then
      # Older Bash runs only entry zero. Keep its text intact, including
      # embedded newlines and trailing comments, without reparsing with eval.
      PROMPT_COMMAND=$'__dodo_precmd_start\n'"${PROMPT_COMMAND}"$'\n__dodo_precmd_end'
    else
      PROMPT_COMMAND="__dodo_precmd"
    fi
  fi
  __dodo_mark_input
fi
`, nil

	case "fish":
		return `# Dodo Mux shell integration for fish (OSC 133 + OSC 7)
if not set -q __DODO_SHELL_INTEGRATION
  set -g __DODO_SHELL_INTEGRATION 1
  function __dodo_osc7 --on-variable PWD
    printf '\033]7;file://%s%s\033\\' (hostname) "$PWD"
  end
  function __dodo_preexec --on-event fish_preexec
    set -g __dodo_cmd_started 1
    printf '\033]133;C\033\\'
  end
  function __dodo_postexec --on-event fish_postexec
    set -l ec $status
    if set -q __dodo_cmd_started
      printf '\033]133;D;%d\033\\' $ec
      set -e __dodo_cmd_started
    end
  end
  function __dodo_prompt --on-event fish_prompt
    __dodo_osc7
    printf '\033]133;A\033\\'
  end
end
`, nil

	case "pwsh", "powershell":
		return `# Dodo Mux shell integration for PowerShell (OSC 133 + OSC 7)
if (-not $global:__DodoShellIntegration) {
  $global:__DodoShellIntegration = $true
  $global:__DodoOrigPrompt = $function:prompt
  function global:prompt {
    $ec = $LASTEXITCODE
    if ($null -eq $ec) { $ec = 0 }
    $esc = [char]27
    $out = "${esc}]133;D;${ec}${esc}\"
    $cwd = (Get-Location).ProviderPath
    $out += "${esc}]7;file://$($env:COMPUTERNAME)/$($cwd -replace '\\','/')${esc}\"
    $out += "${esc}]133;A${esc}\"
    if ($global:__DodoOrigPrompt) { $out += (& $global:__DodoOrigPrompt) } else { $out += "PS $cwd> " }
    $out += "${esc}]133;B${esc}\"
    return $out
  }
}
`, nil

	default:
		return "", fmt.Errorf("unsupported shell %q (supported: zsh, bash, fish, pwsh)", shell)
	}
}
