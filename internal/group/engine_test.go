package group

import (
	"path/filepath"
	"sync"
	"testing"
)

type recordingRuntime struct {
	mu         sync.Mutex
	dispatches []Dispatch
	events     []string
}

func (r *recordingRuntime) EnqueueDispatches(_ Group, _ Message, ds []Dispatch) {
	r.mu.Lock()
	r.dispatches = append(r.dispatches, ds...)
	r.mu.Unlock()
}

func (r *recordingRuntime) OnGroupEvent(evType, _, _, _, _ string) {
	r.mu.Lock()
	r.events = append(r.events, evType)
	r.mu.Unlock()
}

func TestEngineLoopGuardAndContinue(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "groups.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	rt := &recordingRuntime{}
	eng := NewEngine(store, rt)

	pol := DefaultPolicy()
	pol.MaxAgentHops = 3
	g, err := store.CreateGroup("auth-review", "Review auth middleware", 1, pol)
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	mA, err := store.AddMember(Member{GroupID: g.ID, Alias: "claude", AgentID: "claude", PaneUID: "pn_a"}, false)
	if err != nil {
		t.Fatalf("AddMember claude: %v", err)
	}
	mB, err := store.AddMember(Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", PaneUID: "pn_b"}, false)
	if err != nil {
		t.Fatalf("AddMember codex: %v", err)
	}

	// Hop 0: human pings @claude.
	res, err := eng.PostMessage(PostInput{
		GroupRef:   g.ID,
		SenderType: SenderHuman,
		Body:       "@claude start review",
	})
	if err != nil {
		t.Fatalf("PostMessage human: %v", err)
	}
	if len(res.Dispatches) != 1 || res.Dispatches[0].MemberID != mA.ID || res.Dispatches[0].HopDepth != 0 {
		t.Fatalf("unexpected initial dispatch: %+v", res.Dispatches)
	}

	// Simulate ping-pong across hops 1, 2, 3, then expect pause on hop 4 (> MaxAgentHops=3).
	d := res.Dispatches[0]
	for hop := 1; hop <= 3; hop++ {
		nextTarget := "@codex"
		nextMemberID := mB.ID
		if hop%2 == 0 {
			nextTarget = "@claude"
			nextMemberID = mA.ID
		}
		_, settled, ok, err := eng.SettleReply(SettleInput{
			DispatchID:    d.ID,
			Body:          nextTarget + " your turn",
			HandoffTo:     []string{nextTarget},
			CaptureSource: CaptureCLIReply,
		})
		if err != nil || !ok {
			t.Fatalf("hop %d settle failed: ok=%v err=%v", hop, ok, err)
		}
		if settled.Status != DispatchReplied {
			t.Fatalf("expected replied, got %s", settled.Status)
		}
		active, err := store.ActiveDispatches(g.ID)
		if err != nil {
			t.Fatalf("ActiveDispatches: %v", err)
		}
		if len(active) != 1 || active[0].MemberID != nextMemberID || active[0].HopDepth != hop {
			t.Fatalf("hop %d expected dispatch for %s hop=%d, got %+v", hop, nextMemberID, hop, active)
		}
		d = active[0]
	}

	// Hop 4 should trigger Loop Guard pause.
	_, _, ok, err := eng.SettleReply(SettleInput{
		DispatchID:    d.ID,
		Body:          "@claude one more round",
		HandoffTo:     []string{"claude"},
		CaptureSource: CaptureCLIReply,
	})
	if err != nil || !ok {
		t.Fatalf("hop 4 settle failed: ok=%v err=%v", ok, err)
	}
	gAfter, _ := store.GetGroup(g.ID)
	if !gAfter.LoopGuard.Paused || len(gAfter.LoopGuard.Pending) != 1 {
		t.Fatalf("expected loop paused with 1 pending trigger, got %+v", gAfter.LoopGuard)
	}
	active, _ := store.ActiveDispatches(g.ID)
	if len(active) != 0 {
		t.Fatalf("expected 0 active dispatches when paused, got %+v", active)
	}

	// ContinueLoop should resume and enqueue the deferred @claude dispatch.
	cres, err := eng.ContinueLoop(g.ID, 3)
	if err != nil {
		t.Fatalf("ContinueLoop: %v", err)
	}
	if len(cres.Dispatches) != 1 || cres.Dispatches[0].MemberAlias != "claude" {
		t.Fatalf("expected resumed dispatch for claude, got %+v", cres.Dispatches)
	}
	gResumed, _ := store.GetGroup(g.ID)
	if gResumed.LoopGuard.Paused || gResumed.LoopGuard.ConsecutiveHops != 0 {
		t.Fatalf("expected loop guard reset, got %+v", gResumed.LoopGuard)
	}
}

func TestSettleReplyExactlyOnceConcurrent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "groups.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	eng := NewEngine(store, nil)
	g, _ := store.CreateGroup("general", "", 1, DefaultPolicy())
	_, _ = store.AddMember(Member{GroupID: g.ID, Alias: "claude", AgentID: "claude", PaneUID: "pn_1"}, false)
	res, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@claude hello"})
	if err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	dispID := res.Dispatches[0].ID

	var wg sync.WaitGroup
	settledCount := 0
	var mu sync.Mutex
	sources := []string{CaptureCLIReply, CaptureHookStop, CapturePTYCapture}
	for _, src := range sources {
		wg.Add(1)
		go func(s string) {
			defer wg.Done()
			_, _, ok, err := eng.SettleReply(SettleInput{
				DispatchID:    dispID,
				Body:          "reply from " + s,
				CaptureSource: s,
			})
			if err != nil {
				t.Errorf("SettleReply(%s) error: %v", s, err)
			}
			if ok {
				mu.Lock()
				settledCount++
				mu.Unlock()
			}
		}(src)
	}
	wg.Wait()

	if settledCount != 1 {
		t.Fatalf("expected exactly 1 winning settlement, got %d", settledCount)
	}
	msgs, _ := store.ListMessages(g.ID, 0, 20)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages (trigger + 1 reply), got %d", len(msgs))
	}
}

func TestStoreRecoverOnReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "groups.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	eng := NewEngine(store, nil)
	g, _ := store.CreateGroup("general", "", 1, DefaultPolicy())
	_, _ = store.AddMember(Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", PaneUID: "pn_2"}, false)
	res, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@codex work"})
	if err != nil {
		t.Fatalf("PostMessage: %v", err)
	}
	dispID := res.Dispatches[0].ID
	_ = store.Close()

	store2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	defer store2.Close()
	if err := store2.Recover(); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	d, err := store2.GetDispatch(dispID)
	if err != nil {
		t.Fatalf("GetDispatch: %v", err)
	}
	if d.Status != DispatchFailed {
		t.Fatalf("expected recovered dispatch to be failed, got %s", d.Status)
	}
}
