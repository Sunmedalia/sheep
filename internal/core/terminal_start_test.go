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

func TestInteractiveTerminalStartupDoesNotBlock(t *testing.T) {
	b := &delayedShell{LocalBackend: workspace.NewLocalBackend(), entered: make(chan struct{}), release: make(chan struct{}), pipe: newPipeTermBackend(nil), writes: make(chan string, 8)}
	m := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), Backend: b})
	defer m.Close()
	seed := NewWorkspaceManager(ManagerOptions{Root: m.Root(), Config: config.Default(), SkipTermPTY: true})
	seed.FocusKind(PaneTerminal)
	snap := seed.DumpWorkbenchSnapshot(nil)
	seed.Close()
	result := make(chan error, 1)
	go func() {
		_, err := m.RestoreWorkbenchSnapshotWithOptions(context.Background(), snap, RestoreOptions{AsyncViews: true})
		result <- err
	}()
	select {
	case <-b.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no PTY launch")
	}
	select {
	case err := <-result:
		if err != nil {
			close(b.release)
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(b.release)
		t.Fatal("layout blocked by PTY startup")
	}
	close(b.release)
}

func BenchmarkTerminalWake(b *testing.B) {
	for _, n := range []int{1, 10, 30} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			m := NewWorkspaceManager(ManagerOptions{Root: b.TempDir(), Config: config.Default(), SkipTermPTY: true})
			defer m.Close()
			var tab *TerminalTab
			for range n {
				p, _ := m.newTabIn(0, PaneTerminal, true, terminalSpawnOpts{})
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
