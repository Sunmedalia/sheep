package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/group"
)

const (
	defaultLifecycleEventHistory = 2048
	defaultOutputEventHistory    = 256
)

type muxEventRing struct {
	buf   []daemon.MuxEvent
	cap   int
	start int
	count int
}

func newMuxEventRing(capacity int) muxEventRing {
	if capacity <= 0 {
		capacity = 256
	}
	return muxEventRing{
		buf: make([]daemon.MuxEvent, capacity),
		cap: capacity,
	}
}

func (r *muxEventRing) Append(ev daemon.MuxEvent) {
	if r.cap <= 0 {
		return
	}
	if r.count < r.cap {
		r.buf[(r.start+r.count)%r.cap] = ev
		r.count++
		return
	}
	r.buf[r.start] = ev
	r.start = (r.start + 1) % r.cap
}

func (r *muxEventRing) Since(sinceSeq uint64, paneID int) []daemon.MuxEvent {
	if r.count == 0 {
		return nil
	}
	out := make([]daemon.MuxEvent, 0, min(r.count, 64))
	for i := 0; i < r.count; i++ {
		ev := r.buf[(r.start+i)%r.cap]
		if ev.Seq <= sinceSeq {
			continue
		}
		if paneID > 0 && ev.PaneID != paneID {
			continue
		}
		out = append(out, ev)
	}
	return out
}

type muxSubscriber struct {
	paneID int // 0 = all panes; >0 = only events for this pane
	ch     chan daemon.MuxEvent
}

// muxEventBus provides lightweight, non-blocking fan-out plus bounded replay
// history for workspace/pane/agent lifecycle and output notifications so
// muxWait and ModeSubscribe never busy-poll and cross-process callers can
// resume deterministically via --since-seq.
type muxEventBus struct {
	mu            sync.RWMutex
	subs          map[uint64]*muxSubscriber
	nextID        uint64
	seq           atomic.Uint64
	history       muxEventRing // non-pane.output lifecycle/hook/inbox events
	outputHistory muxEventRing // high-frequency pane.output events kept isolated
}

func newMuxEventBus() *muxEventBus {
	return &muxEventBus{
		subs:          make(map[uint64]*muxSubscriber),
		history:       newMuxEventRing(defaultLifecycleEventHistory),
		outputHistory: newMuxEventRing(defaultOutputEventHistory),
	}
}

func (b *muxEventBus) CurrentSeq() uint64 {
	if b == nil {
		return 0
	}
	return b.seq.Load()
}

func (b *muxEventBus) Publish(ev daemon.MuxEvent) {
	if b == nil {
		return
	}
	if ev.TimestampMs == 0 {
		ev.TimestampMs = time.Now().UnixMilli()
	}
	b.mu.Lock()
	ev.Seq = b.seq.Add(1)
	if ev.Type == "pane.output" {
		b.outputHistory.Append(ev)
	} else {
		b.history.Append(ev)
	}
	for _, sub := range b.subs {
		if sub.paneID > 0 && ev.PaneID != sub.paneID {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Slow subscriber: drop oldest item and enqueue latest so waiters always wake.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
	b.mu.Unlock()
}

func (b *muxEventBus) Subscribe(paneID, bufSize int) (<-chan daemon.MuxEvent, func()) {
	_, ch, cancel := b.SubscribeWithReplay(paneID, bufSize, 0, false, false)
	return ch, cancel
}

// SubscribeWithReplay atomically snapshots buffered events with Seq > sinceSeq
// (when replay is true) and registers a live subscriber channel so no events
// are lost or duplicated between replay and live streaming.
func (b *muxEventBus) SubscribeWithReplay(paneID, bufSize int, sinceSeq uint64, replay, includeOutput bool) ([]daemon.MuxEvent, <-chan daemon.MuxEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &muxSubscriber{
		paneID: paneID,
		ch:     make(chan daemon.MuxEvent, bufSize),
	}
	b.mu.Lock()
	var backfilled []daemon.MuxEvent
	if replay {
		life := b.history.Since(sinceSeq, paneID)
		if includeOutput {
			outEvs := b.outputHistory.Since(sinceSeq, paneID)
			backfilled = mergeEventsBySeq(life, outEvs)
		} else {
			backfilled = life
		}
	}
	b.nextID++
	id := b.nextID
	b.subs[id] = sub
	b.mu.Unlock()
	cancel := func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
	return backfilled, sub.ch, cancel
}

func mergeEventsBySeq(a, b []daemon.MuxEvent) []daemon.MuxEvent {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make([]daemon.MuxEvent, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i].Seq <= b[j].Seq {
			out = append(out, a[i])
			i++
		} else {
			out = append(out, b[j])
			j++
		}
	}
	out = append(out, a[i:]...)
	out = append(out, b[j:]...)
	return out
}

func (m *WorkspaceManager) publishEvent(ev daemon.MuxEvent) {
	if m != nil && m.events != nil {
		if ev.WorkspaceRef == "" && ev.WorkspaceID > 0 {
			ev.WorkspaceRef = WorkspaceRef(ev.WorkspaceID)
		}
		if ev.TabRef == "" && ev.WorkspaceID > 0 && ev.TabID > 0 {
			ev.TabRef = TabRef(ev.WorkspaceID, ev.TabID)
		}
		if ev.PaneRef == "" && ev.WorkspaceID > 0 && ev.TabID > 0 && ev.PaneID > 0 {
			ev.PaneRef = PaneRef(ev.WorkspaceID, ev.TabID, ev.PaneID)
		}
		m.events.Publish(ev)
		if ev.Type == "pane.closed" && ev.PaneUID != "" {
			m.notifyGroupPaneClosed(ev.PaneUID)
		}
		if ev.Type == "pane.created" && m.inbox != nil {
			// Panes created by this process are owned by it (every new
			// workspace/tab creates its panes through pane.created).
			m.noteInboxPanes(ev.PaneUID, ev.PaneRef)
		}
		if strings.HasSuffix(ev.Type, ".closed") && m.inbox != nil {
			// Callers often hold m.mu; sweep asynchronously once it is released.
			go m.sweepDeadPaneInbox()
		}
	}
}

// HandleSubscribeRPC implements daemon.Server.SetSubscribeHandler for
// `dodo mux events` and `dodo mux follow`.
func (m *WorkspaceManager) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	var req daemon.MuxSubscribeRequest
	if err := decodeOptionalJSON(payload, &req); err != nil {
		return invalidControl(err.Error())
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "events"
	}
	switch kind {
	case "events":
		return m.handleSubscribeEvents(ctx, req, emit)
	case "pty_raw":
		return m.handleSubscribePTYRaw(ctx, req, emit)
	default:
		return invalidControl("unknown subscribe kind " + req.Kind)
	}
}

func (m *WorkspaceManager) handleSubscribeEvents(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	filterPaneID := 0
	if strings.TrimSpace(req.Target) != "" {
		target := m.preResolveAgentPredicate(req.Target)
		m.mu.RLock()
		_, p, err := m.resolveTargetLocked(target)
		if err != nil {
			m.mu.RUnlock()
			return err
		}
		if p != nil {
			filterPaneID = p.ID
		}
		m.mu.RUnlock()
	}
	typeFilter := make(map[string]bool, len(req.Types))
	for _, t := range req.Types {
		t = strings.TrimSpace(t)
		if t != "" {
			typeFilter[t] = true
		}
	}

	replay := req.Replay || req.SinceSeq > 0 || req.NoFollow
	includeOutput := len(typeFilter) == 0 || typeFilter["pane.output"]
	replayed, evCh, unsub := m.events.SubscribeWithReplay(filterPaneID, 128, req.SinceSeq, replay, includeOutput)
	defer unsub()

	// Complete handshake immediately after validation so quiet streams don't time out.
	if err := emit(nil); err != nil {
		return err
	}

	emitted := 0
	var lastEmittedSeq uint64
	emitEvent := func(ev daemon.MuxEvent) (bool, error) {
		if filterPaneID > 0 && ev.PaneID != filterPaneID {
			return false, nil
		}
		if len(typeFilter) > 0 && !typeFilter[ev.Type] {
			return false, nil
		}
		if ev.Seq > 0 && ev.Seq <= lastEmittedSeq {
			return false, nil
		}
		if strings.HasPrefix(ev.Type, "group.") && (strings.TrimSpace(req.CallerPaneUID) != "" || strings.TrimSpace(req.CallerPaneRef) != "") {
			eng, _, gerr := m.groupEngine()
			if gerr != nil {
				return false, nil
			}
			memberships, callerUID, operator, cerr := m.groupCallerInfo(eng.Store(), group.Request{
				CallerPaneUID: req.CallerPaneUID,
				CallerPaneRef: req.CallerPaneRef,
			})
			if cerr != nil {
				return false, nil
			}
			if !operator {
				if ev.GroupID == "" {
					return false, nil
				}
				ownAlias := ""
				joined := false
				for _, mem := range memberships {
					if mem.GroupID == ev.GroupID {
						joined = true
						ownAlias = mem.Alias
						break
					}
				}
				if !joined {
					return false, nil
				}
				if blind, berr := eng.Store().HasBlindActiveDispatchForPane(ev.GroupID, callerUID); berr != nil || blind {
					return false, nil
				}
				if ev.Type == "group.dispatch" && ev.GroupAlias != ownAlias {
					return false, nil
				}
			}
		}
		raw, err := json.Marshal(ev)
		if err != nil {
			return false, nil
		}
		if err := emit(raw); err != nil {
			return true, err
		}
		if ev.Seq > lastEmittedSeq {
			lastEmittedSeq = ev.Seq
		}
		emitted++
		if req.Limit > 0 && emitted >= req.Limit {
			return true, nil
		}
		return false, nil
	}

	for _, ev := range replayed {
		done, err := emitEvent(ev)
		if done || err != nil {
			return err
		}
	}
	if req.NoFollow {
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-evCh:
			done, err := emitEvent(ev)
			if done || err != nil {
				return err
			}
		}
	}
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
