package tui

import (
	"sync"
	"time"

	"dodo/internal/core"
)

// A tab can occur at most once in the FIFO, even when a frame or mux
// capture drains it before the event loop handles its wakeup.
type readyTabQueue struct {
	mu     sync.Mutex
	tabs   []*core.TerminalTab
	queued map[*core.TerminalTab]bool
}

func (q *readyTabQueue) add(tab *core.TerminalTab) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.queued == nil {
		q.queued = make(map[*core.TerminalTab]bool)
	}
	if !q.queued[tab] {
		q.queued[tab] = true
		q.tabs = append(q.tabs, tab)
	}
}

func (q *readyTabQueue) pop() (*core.TerminalTab, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.tabs) == 0 {
		return nil, false
	}
	t := q.tabs[0]
	delete(q.queued, t)
	q.tabs[0] = nil
	if len(q.tabs) == 1 {
		q.tabs = q.tabs[:0]
	} else {
		q.tabs = q.tabs[1:]
	}
	return t, true
}

func (a *App) drainReadyTabs() bool {
	start := time.Now()
	for {
		tab, ok := a.readyTabs.pop()
		if !ok {
			return false
		}
		if tab == nil {
			if a.mgr.DrainAllTerminals(core.DefaultTerminalDrainBytes) {
				a.readyTabs.add(nil)
				return true
			}
		} else {
			drained, more := a.mgr.DrainReadyTab(tab)
			if drained {
				a.NotifyTerm()
			}
			if more {
				a.readyTabs.add(tab)
				return true
			}
		}
		if time.Since(start) >= 2*time.Millisecond {
			return true
		}
	}
}
