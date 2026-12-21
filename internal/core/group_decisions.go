package core

import (
	"fmt"
	"html"
	"strings"

	"dodo/internal/group"
)

const (
	groupDecisionsMaxBytes   = 2048
	groupDecisionsFetchLimit = 100
	groupDecisionsHeader     = "\n<group_decisions>\nPinned human decisions (authoritative; follow unless superseded):\n"
	groupDecisionsFooter     = "</group_decisions>\n"
)

type pinnedDecisionsResult struct {
	block    string
	injected map[int64]bool
}

func (d *groupDispatcher) renderPinnedDecisions(g group.Group, trigger group.Message, pol group.GroupPolicy) pinnedDecisionsResult {
	if d == nil || d.engine == nil || trigger.GroupSeq <= 1 {
		return pinnedDecisionsResult{}
	}
	quota := min(pol.ContextMaxBytes/5, groupDecisionsMaxBytes)
	remaining := quota - len(groupDecisionsHeader) - len(groupDecisionsFooter)
	if quota <= 0 || remaining <= 0 {
		return pinnedDecisionsResult{}
	}
	msgs, total, err := d.engine.Store().PinnedDecisions(g.ID, trigger.GroupSeq, groupDecisionsFetchLimit)
	if err != nil || len(msgs) == 0 {
		return pinnedDecisionsResult{}
	}

	var entries []string
	injected := make(map[int64]bool, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		open := fmt.Sprintf("<decision seq=\"%d\" round=\"#%d\" code=\"%s\" from=\"@%s\">\n", m.GroupSeq, m.RoundSeq, m.Code, m.SenderAlias)
		closeTag := "\n</decision>\n"
		omittedReserve := 0
		if omittedAfter := total - (len(entries) + 1); omittedAfter > 0 {
			omittedReserve = len(fmt.Sprintf("(%d earlier decision(s) omitted)\n", omittedAfter))
		}
		escaped := html.EscapeString(m.Body)
		fullLen := len(open) + len(escaped) + len(closeTag)
		if fullLen+omittedReserve <= remaining {
			entries = append(entries, open+escaped+closeTag)
			injected[m.GroupSeq] = true
			remaining -= fullLen
			continue
		}
		if len(entries) == 0 {
			limit := remaining - omittedReserve - len(open) - len(closeTag)
			if limit < 32 {
				return pinnedDecisionsResult{}
			}
			entry := open + escapedGroupBody(m.Body, limit) + closeTag
			entries = append(entries, entry)
			injected[m.GroupSeq] = true
			remaining -= len(entry)
		}
		break
	}
	if len(entries) == 0 {
		return pinnedDecisionsResult{}
	}

	var b strings.Builder
	b.WriteString(groupDecisionsHeader)
	if omitted := total - len(entries); omitted > 0 {
		fmt.Fprintf(&b, "(%d earlier decision(s) omitted)\n", omitted)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		b.WriteString(entries[i])
	}
	b.WriteString(groupDecisionsFooter)
	return pinnedDecisionsResult{block: b.String(), injected: injected}
}
