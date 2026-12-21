package terminal

import (
	"sync"
	"sync/atomic"
)

const defaultRawRingBytes = 256 * 1024 // 256 KiB circular raw PTY history

type rawOutputSub struct {
	ch      chan []byte
	dropped atomic.Bool
	once    sync.Once
}

func (s *Session) appendRawOutput(p []byte) {
	if s == nil || len(p) == 0 {
		return
	}
	s.rawMu.Lock()
	defer s.rawMu.Unlock()
	if s.rawClosed {
		return
	}
	if s.rawRing == nil {
		s.rawRing = make([]byte, defaultRawRingBytes)
	}
	capN := len(s.rawRing)
	if len(p) >= capN {
		copy(s.rawRing, p[len(p)-capN:])
		s.rawRingPos = 0
		s.rawRingFull = true
	} else {
		end := s.rawRingPos + len(p)
		if end <= capN {
			copy(s.rawRing[s.rawRingPos:], p)
			s.rawRingPos = end
			if s.rawRingPos == capN {
				s.rawRingPos = 0
				s.rawRingFull = true
			}
		} else {
			first := capN - s.rawRingPos
			copy(s.rawRing[s.rawRingPos:], p[:first])
			copy(s.rawRing[0:], p[first:])
			s.rawRingPos = len(p) - first
			s.rawRingFull = true
		}
	}
	if len(s.rawSubs) == 0 {
		return
	}
	// Make a single immutable copy shared across subscribers.
	chunk := make([]byte, len(p))
	copy(chunk, p)
	for _, sub := range s.rawSubs {
		select {
		case sub.ch <- chunk:
		default:
			// Slow consumer: drop oldest buffered chunk and enqueue latest so
			// PTY Feed never blocks on a stalled WebSocket client.
			sub.dropped.Store(true)
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- chunk:
			default:
			}
		}
	}
}

func (s *Session) snapshotRawRingLocked() []byte {
	if len(s.rawRing) == 0 {
		return nil
	}
	if !s.rawRingFull {
		if s.rawRingPos == 0 {
			return nil
		}
		out := make([]byte, s.rawRingPos)
		copy(out, s.rawRing[:s.rawRingPos])
		return out
	}
	capN := len(s.rawRing)
	out := make([]byte, capN)
	tail := capN - s.rawRingPos
	copy(out[:tail], s.rawRing[s.rawRingPos:])
	copy(out[tail:], s.rawRing[:s.rawRingPos])
	return out
}

// SubscribeRawOutput returns a snapshot of recent raw PTY bytes and a live
// channel receiving subsequent output chunks. Call unsub to release resources.
// rawMu is strictly a leaf lock and never calls back into Session or VT.
func (s *Session) SubscribeRawOutput() (snapshot []byte, ch <-chan []byte, unsub func()) {
	if s == nil {
		closed := make(chan []byte)
		close(closed)
		return nil, closed, func() {}
	}
	s.rawMu.Lock()
	snapshot = s.snapshotRawRingLocked()
	if s.rawClosed {
		s.rawMu.Unlock()
		closed := make(chan []byte)
		close(closed)
		return snapshot, closed, func() {}
	}
	if s.rawSubs == nil {
		s.rawSubs = make(map[uint64]*rawOutputSub)
	}
	sub := &rawOutputSub{ch: make(chan []byte, 64)}
	s.rawNextID++
	id := s.rawNextID
	s.rawSubs[id] = sub
	s.rawMu.Unlock()

	var unsubOnce sync.Once
	unsub = func() {
		unsubOnce.Do(func() {
			s.rawMu.Lock()
			if cur, ok := s.rawSubs[id]; ok {
				delete(s.rawSubs, id)
				cur.once.Do(func() { close(cur.ch) })
			}
			s.rawMu.Unlock()
		})
	}
	return snapshot, sub.ch, unsub
}

// closeRawSubscribers marks raw streaming closed and terminates all active
// subscriber channels. Must be called from teardown without holding rawMu.
func (s *Session) closeRawSubscribers() {
	if s == nil {
		return
	}
	s.rawMu.Lock()
	if s.rawClosed {
		s.rawMu.Unlock()
		return
	}
	s.rawClosed = true
	for id, sub := range s.rawSubs {
		delete(s.rawSubs, id)
		sub.once.Do(func() { close(sub.ch) })
	}
	s.rawMu.Unlock()
}

// WriteRawInput enqueues raw terminal bytes (e.g. from xterm.js onData) directly
// into the PTY input loop while keeping interaction/submit/interrupt tracking in sync.
func (s *Session) WriteRawInput(data []byte) error {
	if s == nil || len(data) == 0 {
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	isBracketed := len(cp) >= 12 && string(cp[:6]) == "\x1b[200~"
	hasEnter := false
	if !isBracketed {
		for _, b := range cp {
			if b == '\r' {
				hasEnter = true
				break
			}
		}
	}
	if !hasEnter && !isInterruptInput(cp) {
		s.NoteInteraction()
	}
	return s.enqueuePrompt(inputJob{payload: cp}, hasEnter)
}
