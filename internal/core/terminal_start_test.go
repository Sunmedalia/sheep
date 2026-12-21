package core

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
)

type delayedShell struct {
	*workspace.LocalBackend
	entered, release chan struct{}
	pipe             *pipeTermBackend
	writes           chan string
	fail             bool
}

func (b *delayedShell) StartTerminalWithOptions(ctx context.Context, o terminal.StartOptions) (*terminal.Session, error) {
	close(b.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.release:
	}
	if b.fail {
		return nil, errors.New("start failed")
	}
	return terminal.StartBackendWithOptions(&shellIO{b.pipe, b.writes}, o)
}

type shellIO struct {
	*pipeTermBackend
	writes chan string
}

func (b *shellIO) Write(p []byte) (int, error) { b.writes <- string(p); return len(p), nil }

func TestInteractiveTerminalStartup(t *testing.T) {
	for _, scenario := range []string{"input", "close", "failure", "restore"} {
		t.Run(scenario, func(t *testing.T) {
			b := &delayedShell{LocalBackend: workspace.NewLocalBackend(), entered: make(chan struct{}), release: make(chan struct{}), pipe: newPipeTermBackend(nil), writes: make(chan string, 8), fail: scenario == "failure"}
			m := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), Backend: b})
			defer m.Close()
			m.SetUIAttached(true)
			result := make(chan *Pane, 1)
			var snap = m.DumpWorkbenchSnapshot(nil)
			if scenario == "restore" {
				seed := NewWorkspaceManager(ManagerOptions{Root: m.Root(), Config: config.Default(), SkipTermPTY: true})
				seed.FocusKind(PaneTerminal)
				snap = seed.DumpWorkbenchSnapshot(nil)
				seed.Close()
			}
			go func() {
				if scenario == "restore" {
					_, err := m.RestoreWorkbenchSnapshotWithOptions(context.Background(), snap, RestoreOptions{AsyncViews: true})
					if err != nil {
						t.Error(err)
					}
				} else {
					m.FocusKindIn(0, 0, PaneTerminal)
				}
				result <- m.ViewSnapshotFor(0, 0).ActivePane
			}()
			select {
			case <-b.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("no PTY launch")
			}
			var p *Pane
			select {
			case p = <-result:
			case <-time.After(2 * time.Second):
				close(b.release)
				t.Fatal("layout blocked by PTY startup")
			}
			tab := p.ActiveTerminal()
			tab.VTMu.Lock()
			ok := tab.Session == nil && tab.SendInputLocked(uv.Key{Code: 'a', Text: "a"}, "") && tab.SendInputLocked(uv.Key{}, "bc")
			tab.VTMu.Unlock()
			if !ok {
				t.Fatal("startup input rejected")
			}
			if scenario == "close" {
				if err := m.ClosePane(p.ID); err != nil {
					t.Fatal(err)
				}
			}
			close(b.release)
			switch scenario {
			case "close":
				select {
				case <-b.pipe.closeCh:
				case <-time.After(3 * time.Second):
					t.Fatal("leaked late session")
				}
			case "failure":
				deadline := time.Now().Add(3 * time.Second)
				for !tab.IsExited() && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if !tab.IsExited() || tab.ActiveSession() != nil {
					t.Fatal("failed session published")
				}
			default:
				for _, want := range []string{"a", "bc"} {
					select {
					case got := <-b.writes:
						if got != want {
							t.Fatalf("write %q, want %q", got, want)
						}
					case <-time.After(3 * time.Second):
						t.Fatal("lost input")
					}
				}
			}
		})
	}
}

func BenchmarkTerminalWake(b *testing.B) {
	for _, n := range []int{1, 10, 30} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			m := NewWorkspaceManager(ManagerOptions{Root: b.TempDir(), Config: config.Default(), SkipTermPTY: true})
			defer m.Close()
			var tab *TerminalTab
			for range n {
				p, _ := m.NewWorkspaceTabIn(0, PaneTerminal, true)
				tab = p.ActiveTerminal()
			}
			b.Run("scan", func(b *testing.B) {
				for b.Loop() {
					m.DrainAllTerminals(DefaultTerminalDrainBytes)
				}
			})
			b.Run("targeted", func(b *testing.B) {
				for b.Loop() {
					m.DrainReadyTab(tab)
				}
			})
		})
	}
}

func TestStartupInputOverflowCancelsBatch(t *testing.T) {
	tab := &TerminalTab{startingAt: time.Now()}
	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	for range 128 {
		if !tab.SendInputLocked(uv.Key{Code: 'a'}, "") {
			t.Fatal("early rejection")
		}
	}
	if tab.SendInputLocked(uv.Key{Code: 'b'}, "") || tab.SendInputLocked(uv.Key{Code: uv.KeyEnter}, "") || len(tab.pendingInput) != 0 {
		t.Fatal("overflow retained partial command")
	}
}
