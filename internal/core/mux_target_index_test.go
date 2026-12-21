package core

import (
	"strconv"
	"testing"

	"dodo/internal/config"
)

// TestFindTabCanonicalRefsRejectLegacyNumericAndAtSyntax verifies that tab
// resolution uses canonical scoped refs (t<N>, w<N>:t<N>, tb_<hex>) and never
// silently guesses on bare numeric indexes or legacy @N selectors.
func TestFindTabCanonicalRefsRejectLegacyNumericAndAtSyntax(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		DaemonID:    "d-tabtarget",
		DaemonSock:  "/tmp/d-tabtarget.sock",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	if ws == nil {
		t.Fatal("expected active workspace")
	}
	firstID := ws.WorkspaceTab.ID

	// Open three more tabs, then close the first one so surviving tabs have IDs 2,3,4.
	for i := 0; i < 3; i++ {
		mgr.NewWorkspaceTabWithKind(PaneTerminal)
	}
	if err := mgr.CloseWorkspaceTab(ws.ID, firstID); err != nil {
		t.Fatalf("CloseWorkspaceTab failed: %v", err)
	}

	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	if len(ws.tabs) != 3 {
		t.Fatalf("expected 3 tabs after closing the first, got %d", len(ws.tabs))
	}

	// Canonical t<ID>, w<WS>:t<ID>, and tb_<UID> resolve deterministically.
	for _, tab := range ws.tabs {
		for _, spec := range []string{"t" + strconv.Itoa(tab.ID), tab.ScopeRef(ws.ID), tab.UID} {
			if got := mgr.findTabInWorkspaceLocked(ws, spec); got != tab {
				t.Fatalf("canonical spec %q should resolve to tab %d, got %+v", spec, tab.ID, got)
			}
		}
		// Legacy @ID and bare numeric selectors must be rejected.
		for _, legacy := range []string{"@" + strconv.Itoa(tab.ID), strconv.Itoa(tab.ID)} {
			if got := mgr.findTabInWorkspaceLocked(ws, legacy); got != nil {
				t.Fatalf("legacy spec %q must not resolve, got %+v", legacy, got)
			}
		}
	}

	// Unknown refs and titles resolve to nothing.
	if got := mgr.findTabInWorkspaceLocked(ws, "t99"); got != nil {
		t.Fatalf("expected no tab for t99, got %+v", got)
	}
	if got := mgr.findTabInWorkspaceLocked(ws, "no-such-title"); got != nil {
		t.Fatalf("expected no tab for an unknown title, got %+v", got)
	}
}
