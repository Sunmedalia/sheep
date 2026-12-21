package core

import (
	"strings"

	"dodo/internal/group"
)

// Codex and AGY may run in a sandbox. Only collect the explicitly
// delimited answer for this dispatch, never the terminal's surrounding text.
func markedGroupReply(id, before, after string) string {
	body, complete := parseMarkedGroupReply(id, before, after)
	if !complete {
		return ""
	}
	return body
}

func hasCodexFooter(lines []string) bool {
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "›") || strings.Contains(line, "esc to interrupt") {
			return true
		}
	}
	return false
}

func parseMarkedGroupReply(id, before, after string) (string, bool) {
	start, end := "BEGIN-"+id, "END-"+id
	if id == "" || strings.Contains(before, start) || !strings.Contains(after, start) {
		return "", false
	}
	var lines []string
	opened, closed := false, false
	codexBullet := false
	clean := strings.ReplaceAll(ansiEscapeRe.ReplaceAllString(after, ""), "\r\n", "\n")
	if tag := `dispatch="` + id + `"`; strings.Contains(clean, tag) {
		if idx := strings.Index(clean, tag); idx >= 0 {
			rest := clean[idx:]
			if endTag := strings.Index(rest, "</group_context>"); endTag >= 0 {
				clean = rest[endTag+len("</group_context>"):]
			} else {
				// Codex may collapse a long echoed prompt or wrap </group_context>.
				// Jump to an assistant bullet marker line when present, or skip the
				// dispatch header line if no prompt instruction text leaked into rest.
				found := false
				offset := 0
				for _, line := range strings.SplitAfter(rest, "\n") {
					trimmed := strings.TrimSpace(line)
					if (strings.HasPrefix(trimmed, "• ") || strings.HasPrefix(trimmed, "● ")) &&
						strings.Trim(trimmed, " │┃●•><▸·`*") == start {
						clean = rest[offset:]
						found = true
						break
					}
					offset += len(line)
				}
				if !found {
					if !strings.Contains(rest, "Dodo captures your final answer") &&
						!strings.Contains(rest, "alone first") &&
						!strings.Contains(rest, "alone last") {
						if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
							clean = rest[nl+1:]
							found = true
						}
					}
				}
				if !found {
					return "", false
				}
			}
		}
	}
	for _, line := range strings.Split(clean, "\n") {
		label := strings.Trim(strings.TrimSpace(line), " │┃●•><▸·`*")
		switch label {
		case start:
			if opened {
				// Codex can move an unfinished frame into scrollback while
				// repainting. Only restart after visible UI chrome. Two
				// completed replies or nested markers remain ambiguous.
				if closed || !hasCodexFooter(lines) {
					return "", false
				}
				lines = lines[:0]
			}
			opened = true
			codexBullet = strings.HasPrefix(strings.TrimSpace(line), "• ")
		case end:
			if !opened || closed {
				return "", false
			}
			closed = true
		default:
			if opened && !closed {
				if codexBullet {
					line = strings.TrimPrefix(line, "  ")
				}
				lines = append(lines, line)
			}
		}
	}
	if !closed {
		// A live screen also contains the spinner, input box and footer.
		// Only show the part above them while the answer is incomplete.
		for i, line := range lines {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "›") || strings.Contains(t, "esc to interrupt") || isChromeOrDividerLine(t) {
				lines = lines[:i]
				break
			}
		}
	}
	body := strings.TrimSpace(strings.Join(lines, "\n"))
	if body == "" || len(body) > group.MaxMessageBytes || strings.Contains(body, "</group_context>") {
		return "", false
	}
	return body, closed
}

func (d *groupDispatcher) updateGroupPreview(uid, id, body string) {
	d.mu.Lock()
	entry, ok := d.pendingCtx[uid]
	changed := ok && entry.dispatchID == id && entry.preview != body
	if changed {
		entry.preview = body
		d.pendingCtx[uid] = entry
	}
	d.mu.Unlock()
	if changed {
		d.mgr.emitStreamPaint()
	}
}

// GroupReplyPreview is transient. It is never stored, sent to peers, or used
// as the parent of a reply. Cancellation removes it with the pending turn.
func (m *WorkspaceManager) GroupReplyPreview(dispatch group.Dispatch) string {
	m.groups.mu.Lock()
	d := m.groups.dispatcher
	m.groups.mu.Unlock()
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if entry, ok := d.pendingCtx[dispatch.PaneUID]; ok && entry.dispatchID == dispatch.ID {
		return entry.preview
	}
	return ""
}
