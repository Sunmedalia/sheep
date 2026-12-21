package terminal

import (
	"os/exec"
	"strings"
	"testing"
)

func runShellHook(t *testing.T, shell, before, after string) string {
	t.Helper()
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skip(shell + " unavailable")
	}
	script, err := ShellInitScript(shell)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--noprofile", "--norc"}
	if shell == "zsh" {
		args = []string{"-f"}
	}
	cmd := exec.CommandContext(t.Context(), path, append(args, "-c", before+"\n"+script+"\n"+after)...)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/bin:/usr/bin"}
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v %q", shell, err, b)
	}
	return string(b)
}

func TestBashPreservesDebugAndPrompt(t *testing.T) {
	out := runShellHook(t, "bash", `PS1='>'
trap 'prior=1' DEBUG
original=$'x=first\n# preserve this comment\ny=last'
PROMPT_COMMAND=$original`, `
trap -p DEBUG
if (( BASH_VERSINFO[0]>5 || (BASH_VERSINFO[0]==5 && BASH_VERSINFO[1]>=1) )); then
  [[ "${PROMPT_COMMAND[1]}" == "$original" ]] || exit 2
else
  [[ "$PROMPT_COMMAND" == *"$original"* ]] || exit 3
fi
__dodo_precmd_end
__dodo_precmd_end
printf '%s' "$PS1"`)
	if !strings.Contains(out, "prior=1") || strings.Count(out, "133;B") != 1 {
		t.Fatalf("trap/PS1: %q", out)
	}
}

func TestBashPreexecFramework(t *testing.T) {
	out := runShellHook(t, "bash", `PS1='>'
preexec_functions=(other)
trap 'prior=1' DEBUG`, `
trap -p DEBUG
[[ "${preexec_functions[*]}" == 'other __dodo_preexec' ]] || exit 2
__dodo_precmd_end
__dodo_preexec
__dodo_preexec
false
__dodo_precmd_start
true`)
	if !strings.Contains(out, "prior=1") || strings.Count(out, "133;C") != 1 || strings.Count(out, "133;D;1") != 1 {
		t.Fatalf("preexec: %q", out)
	}
}

func TestZshRecoversCommandState(t *testing.T) {
	out := runShellHook(t, "zsh", "PROMPT='>'", `
__dodo_precmd
__dodo_preexec
unset __dodo_cmd_started __dodo_pending
false
__dodo_precmd
__dodo_precmd
print -nP "$PROMPT"`)
	if strings.Count(out, "133;A") != 3 || strings.Count(out, "133;C") != 1 || strings.Count(out, "133;D;1") != 1 || strings.Count(out, "\033]133;B\a") != 1 {
		t.Fatalf("markers: %q", out)
	}
}

func TestBashPromptArrayOrder(t *testing.T) {
	out := runShellHook(t, "bash", `
if (( BASH_VERSINFO[0]<5 || (BASH_VERSINFO[0]==5 && BASH_VERSINFO[1]<1) )); then exit 0; fi
PROMPT_COMMAND=('first "$?"' $'second\n# unchanged')
old=("${PROMPT_COMMAND[@]}")`, `
[[ "${#PROMPT_COMMAND[@]}" == 4 &&
   "${PROMPT_COMMAND[0]}" == __dodo_precmd_start &&
   "${PROMPT_COMMAND[1]}" == "${old[0]}" &&
   "${PROMPT_COMMAND[2]}" == "${old[1]}" &&
   "${PROMPT_COMMAND[3]}" == __dodo_precmd_end ]] || exit 1
`)
	if out != "" {
		t.Fatalf("unexpected prompt output %q", out)
	}
}

func TestZshDiagnosesLostSequence(t *testing.T) {
	out := runShellHook(t, "zsh", "", `
__dodo_preexec
unset __dodo_command_seq
false
__dodo_precmd
__dodo_precmd
`)
	if strings.Count(out, "inconsistent OSC 133") != 1 || strings.Count(out, "133;D;1") != 1 || strings.Count(out, "133;A") != 2 {
		t.Fatalf("recovery: %q", out)
	}
}

func TestZshLostCounterBetweenCommands(t *testing.T) {
	out := runShellHook(t, "zsh", "", `
__dodo_precmd
unset __dodo_command_seq
__dodo_precmd
__dodo_preexec
true
__dodo_precmd
unset __dodo_command_seq
__dodo_preexec
false
__dodo_precmd
`)
	if strings.Count(out, "133;C") != 2 || strings.Count(out, "133;D;") != 2 || strings.Count(out, "133;D;1") != 1 || strings.Count(out, "133;D;0") != 1 {
		t.Fatalf("unpaired markers %q", out)
	}
}
