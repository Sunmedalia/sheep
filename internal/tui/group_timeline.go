package tui

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

type groupMessageBlock struct {
	msg       group.Message
	top       int
	streaming bool
	body      []renderedLine
	attRows   int
	failures  []group.Dispatch
}

func (a *App) drawGroupTimeline(v *groupPaneView, g group.Group, msgs []group.Message, members []group.Member) {
	r := v.logRect
	bodyW := r.W - 4
	if v.renderW != bodyW || v.renderPalette != a.palette || v.renderASCII != a.ascii || len(v.rendered) > max(480, len(msgs)*2) || v.rendered == nil {
		v.rendered = make(map[string][]renderedLine)
		v.renderW, v.renderPalette, v.renderASCII = bodyW, a.palette, a.ascii
	}
	v.lastViewH = r.H
	if len(msgs) == 0 {
		v.lastTotal, v.scrollLines, v.anchorScroll = 0, 0, 0
		a.drawGroupWelcome(r, g, members)
		return
	}

	failures := make(map[string][]group.Dispatch)
	// Match the scope of group.checkRetry even when rounds interleave.
	type attemptKey struct {
		round        int64
		member, pane string
	}
	rounds := make(map[string]int64, len(msgs))
	for _, m := range msgs {
		rounds[m.Code] = m.RoundSeq
	}
	last := make(map[attemptKey]string)
	for _, d := range v.timelineDispatches {
		last[attemptKey{rounds[d.TriggerMsgCode], d.MemberID, d.PaneUID}] = d.ID
		if group.IsTerminalDispatchStatus(d.Status) && d.Status != group.DispatchReplied {
			failures[d.TriggerMsgCode] = append(failures[d.TriggerMsgCode], d)
		}
	}
	// Only lay out blocks here. Headers, hit targets and cell styles are
	// produced for the visible rows, even for a very long Markdown reply.
	showLoadEarlier := v.roundRef == "" && v.hasMoreHistory
	blocks := make([]groupMessageBlock, 0, len(msgs))
	total, anchor := 0, -1
	if showLoadEarlier {
		total = 1
	}
	for _, m := range msgs {
		if total > 0 && !(showLoadEarlier && total == 1) && m.SenderType != group.SenderSystem {
			total++
		}
		body, ok := v.rendered[m.Code]
		if !ok {
			switch m.SenderType {
			case group.SenderHuman:
				// The header already carries the timestamp.
				body = a.transcriptRows(core.TranscriptItem{Kind: core.ItemUser, Text: m.Body}, bodyW, "", false)
			case group.SenderAgent:
				body = a.transcriptRows(core.TranscriptItem{Kind: core.ItemAssistant, Text: m.Body}, bodyW, "", false)
			default:
				body = a.renderSimpleMarkdown(m.Body, bodyW)
			}
			v.rendered[m.Code] = body
		}
		attRows := 0
		if len(m.Attachments) > 0 {
			attRows = 1
		}
		b := groupMessageBlock{msg: m, top: total, body: body, attRows: attRows, failures: failures[m.Code]}
		blocks = append(blocks, b)
		if ((v.scrollLines > 0 && v.scrollLines == v.anchorScroll) || v.forceAnchor) && v.anchorCode == m.Code {
			anchor = max(0, total+min(v.anchorOffset, len(body)+b.attRows+len(b.failures)+1))
		}
		total += 1 + len(body) + b.attRows + len(b.failures)
	}
	// Drafts use dispatch IDs for layout only. They do not enter the
	// immutable message cache or expose copy/reply actions.
	for _, d := range v.timelineDispatches {
		if d.Status != group.DispatchWorking {
			continue
		}
		text := a.mgr.GroupReplyPreview(d)
		if text == "" {
			continue
		}
		body := a.transcriptRows(core.TranscriptItem{Kind: core.ItemAssistant, Text: text}, bodyW, "", true)
		total++
		blocks = append(blocks, groupMessageBlock{msg: group.Message{Code: d.ID, SenderAlias: d.MemberAlias, SenderType: group.SenderAgent}, top: total, body: body, streaming: true})
		total += 1 + len(body)
	}
	v.lastTotal = total
	maxScroll := max(0, total-r.H)
	if anchor >= 0 {
		v.scrollLines = maxScroll - anchor
	}
	v.forceAnchor = false
	v.scrollLines = min(maxScroll, max(0, v.scrollLines))
	start := maxScroll - v.scrollLines
	v.anchorCode, v.anchorScroll = "", v.scrollLines
	if showLoadEarlier && start == 0 && r.H > 0 {
		btnLabel := "↑ Load earlier messages..."
		if a.ascii {
			btnLabel = "^ Load earlier messages..."
		}
		if v.lastEarliestSeq > 1 {
			btnLabel += fmt.Sprintf(" (before #%d)", v.lastEarliestSeq)
		}
		rowRect := core.Rect{X: r.X + 1, Y: r.Y, W: max(0, r.W-2), H: 1}
		a.fill(rowRect, a.styles.Surface)
		a.put(rowRect.X+1, rowRect.Y, max(0, rowRect.W-2), a.fit(btnLabel, max(0, rowRect.W-2)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(rowRect, func() {
			a.loadEarlierGroupMessages(v)
		})
	}
	for _, b := range blocks {
		if b.top >= start+r.H {
			break
		}
		if b.top <= start {
			v.anchorCode, v.anchorOffset = b.msg.Code, start-b.top
		}
		y := r.Y + b.top - start
		if y+len(b.body)+b.attRows+len(b.failures) < r.Y {
			continue
		}
		if y >= r.Y && b.streaming {
			a.put(r.X+1, y, r.W-2, a.fit("@"+b.msg.SenderAlias+"  "+a.cleanASCII("Replying…"), r.W-2), a.styles.Base.Foreground(a.groupAliasColor(b.msg.SenderAlias)).Bold(true))
		} else if y >= r.Y {
			a.drawGroupMessageHeader(core.Rect{X: r.X + 1, Y: y, W: r.W - 2, H: 1}, v, b.msg)
		}
		y++
		bar := a.styles.Base.Foreground(a.groupAliasColor(b.msg.SenderAlias))
		for i := max(0, r.Y-y); i < len(b.body) && y+i < r.Y+r.H; i++ {
			line := b.body[i]
			if b.msg.SenderType == group.SenderAgent {
				a.put(r.X+1, y+i, 1, a.glyphs().v, bar)
			}
			if line.fill {
				a.fill(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, line.style)
			}
			a.drawRenderedLine(r.X+3, y+i, bodyW, line)
		}
		y += len(b.body)
		if b.attRows > 0 {
			if y >= r.Y && y < r.Y+r.H {
				if b.msg.SenderType == group.SenderAgent {
					a.put(r.X+1, y, 1, a.glyphs().v, bar)
				}
				a.drawGroupAttachments(core.Rect{X: r.X + 3, Y: y, W: bodyW, H: 1}, b.msg.Attachments)
			}
			y += b.attRows
		}
		for i, d := range b.failures {
			if y+i < r.Y || y+i >= r.Y+r.H {
				continue
			}
			latest := last[attemptKey{b.msg.RoundSeq, d.MemberID, d.PaneUID}] == d.ID
			retry := b.msg.SenderType == group.SenderHuman && latest && (d.Status == group.DispatchFailed || d.Status == group.DispatchTimeout)
			a.drawGroupFailure(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, b.msg, d, retry)
		}
	}
	if v.anchorCode == "" && showLoadEarlier && start == 0 && len(blocks) > 0 {
		// Pin the top "Load earlier messages..." banner when scrolled to row 0.
		v.anchorCode = blocks[0].msg.Code
		v.anchorOffset = -1
	}
	a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H, func(top int) {
		v.scrollLines = maxScroll - top
	})
}

func (a *App) drawGroupMessageHeader(r core.Rect, v *groupPaneView, m group.Message) {
	msgCopy := m
	openMenu := func() { a.openGroupMessageMenu(v, r, msgCopy) }
	// Register right-click across the full header row for message actions.
	a.registerRightClick(r, openMenu)

	name, style := "@"+m.SenderAlias, a.styles.Base.Foreground(a.groupAliasColor(m.SenderAlias)).Bold(true)
	switch m.SenderType {
	case group.SenderHuman:
		name, style = "You", a.styles.Accent.Bold(true)
	case group.SenderSystem:
		name, style = "System", a.styles.Muted
	case group.SenderAgent:
		if m.SenderPaneUID != "" {
			name += " " + a.caretRight()
		}
	}
	meta := fmt.Sprintf("#%d", m.GroupSeq)
	room := r.W - displayWidth(name) - 4
	if m.Intent != "" {
		room -= len(m.Intent) + 2
	}
	if room >= len(meta)+7 {
		meta += "  " + m.CreatedAt.Local().Format("15:04")
	}
	if m.ReplyToCode != "" {
		ref := fmt.Sprintf("re #%d  ", m.ReplyToSeq)
		if room >= len(meta)+len(ref) {
			meta = ref + meta
		}
	}
	if m.SenderType == group.SenderAgent && m.CaptureSource != "" {
		src := strings.ReplaceAll(m.CaptureSource, "_", " ")
		if m.CaptureSource == group.CaptureCLIReply {
			src = "CLI"
		}
		if room >= displayWidth(meta)+displayWidth(src)+2 {
			meta = src + "  " + meta
		}
	}
	end := r.X + r.W
	if room >= displayWidth(meta) {
		mw := displayWidth(meta)
		end -= mw
		a.put(end, r.Y, mw, meta, a.styles.Muted)
		a.registerClick(core.Rect{X: end, Y: r.Y, W: mw, H: 1}, openMenu)
		end -= 2
	}
	nw := a.put(r.X, r.Y, end-r.X, a.fit(name, end-r.X), style)
	if m.SenderType == group.SenderAgent && m.SenderPaneUID != "" && nw > 0 {
		a.registerClick(core.Rect{X: r.X, Y: r.Y, W: nw, H: 1}, func() { a.focusPaneByUID(m.SenderPaneUID) })
	}
	x := r.X + nw
	if m.Intent != "" {
		st := a.styles.Info
		switch m.Intent {
		case "decision":
			st = a.styles.Success.Bold(true)
		case group.IntentCritique:
			st = a.styles.Warning.Bold(true)
		case group.IntentCouncil:
			st = a.styles.Accent.Bold(true)
		}
		x += a.put(x, r.Y, end-x, "  "+m.Intent, st)
	}
	if len(m.Mentions) > 0 && m.Intent != "decision" && (m.SenderType == group.SenderHuman || m.Intent == "handoff") && end-x > 5 {
		text := "  " + a.arrowRight() + " @" + strings.Join(m.Mentions, " @")
		a.put(x, r.Y, end-x, a.fit(text, end-x), a.styles.Muted)
	}
}

func (a *App) drawGroupAttachments(r core.Rect, refs []group.FileRef) {
	if r.W <= 0 || len(refs) == 0 {
		return
	}
	x := r.X
	end := r.X + r.W
	for i, ref := range refs {
		if x >= end {
			break
		}
		label := formatGroupFileRef(ref)
		avail := end - x
		lw := displayWidth(label)
		remaining := len(refs) - i - 1
		more := ""
		if remaining > 0 {
			more = fmt.Sprintf(" +%d", remaining)
		}
		if i > 0 && lw > avail {
			overflow := fmt.Sprintf("+%d", len(refs)-i)
			if displayWidth(overflow) <= avail {
				a.put(x, r.Y, avail, overflow, a.styles.Muted)
			}
			break
		}
		fitW := avail
		if remaining > 0 && lw+2+displayWidth(overflowCountLabel(remaining)) > avail && i > 0 {
			overflow := overflowCountLabel(len(refs) - i)
			if displayWidth(overflow) <= avail {
				a.put(x, r.Y, avail, overflow, a.styles.Muted)
			}
			break
		}
		if i == 0 && remaining > 0 && lw+displayWidth(more) > avail && avail > displayWidth(more)+4 {
			fitW = avail - displayWidth(more)
		}
		drawn := a.fit(label, fitW)
		n := a.put(x, r.Y, fitW, drawn, a.styles.Info)
		captured := ref
		a.registerClick(core.Rect{X: x, Y: r.Y, W: n, H: 1}, func() {
			a.openGroupFileRef(captured)
		})
		x += n
		if i == 0 && remaining > 0 && lw+displayWidth(more) > avail {
			if end-x >= displayWidth(more) {
				a.put(x, r.Y, end-x, more, a.styles.Muted)
			}
			break
		}
		if remaining > 0 {
			x += 2
		}
	}
}

func overflowCountLabel(n int) string {
	return fmt.Sprintf("+%d", n)
}

func formatGroupFileRef(ref group.FileRef) string {
	if ref.StartLine > 0 && ref.EndLine > ref.StartLine {
		return fmt.Sprintf("@%s:L%d-L%d", ref.Path, ref.StartLine, ref.EndLine)
	}
	if ref.StartLine > 0 {
		return fmt.Sprintf("@%s:L%d", ref.Path, ref.StartLine)
	}
	return "@" + ref.Path
}

func resolveGroupFileRef(wsRoot, raw string) (relSlash string, exists bool, safe bool) {
	wsRoot = strings.TrimSpace(wsRoot)
	raw = strings.TrimSpace(raw)
	if wsRoot == "" || raw == "" || strings.ContainsRune(raw, 0) {
		return "", false, false
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) || filepath.IsAbs(raw) || stdpath.IsAbs(raw) {
		return "", false, false
	}
	slashRaw := strings.ReplaceAll(raw, `\`, "/")
	for _, seg := range strings.Split(slashRaw, "/") {
		if seg == ".." {
			return "", false, false
		}
	}
	if !filepath.IsLocal(filepath.FromSlash(slashRaw)) {
		return "", false, false
	}
	cleanSlash := stdpath.Clean(slashRaw)
	if cleanSlash == "." || cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") {
		return "", false, false
	}
	rootCanon, err := filepath.EvalSymlinks(wsRoot)
	if err != nil {
		return "", false, false
	}
	// Check intermediate path components for broken/escaping symlinks too.
	cur := rootCanon
	for _, seg := range strings.Split(cleanSlash, "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		if linfo, lerr := os.Lstat(cur); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			resolvedLink, serr := filepath.EvalSymlinks(cur)
			if serr != nil {
				return "", false, false
			}
			relLink, rerr := filepath.Rel(rootCanon, resolvedLink)
			if rerr != nil || relLink == ".." || strings.HasPrefix(relLink, ".."+string(filepath.Separator)) {
				return "", false, false
			}
		}
	}
	joined := filepath.Join(rootCanon, filepath.FromSlash(cleanSlash))
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		if linfo, lerr := os.Lstat(joined); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return "", false, false
		}
		return cleanSlash, false, true
	}
	rel, err := filepath.Rel(rootCanon, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return filepath.ToSlash(rel), false, true
	}
	return filepath.ToSlash(rel), true, true
}

func (a *App) openGroupFileRef(ref group.FileRef) {
	ws := a.currentWorkspace()
	if ws == nil {
		a.Toast("Workspace unavailable")
		return
	}
	rel, exists, safe := resolveGroupFileRef(ws.Root, ref.Path)
	if !safe {
		a.Toast("Invalid file reference: " + ref.Path)
		return
	}
	if !exists {
		a.Toast("File not found: " + ref.Path)
		return
	}
	fp := a.focusKind(core.PaneFiles)
	if fp == nil {
		a.Toast("Files preview unavailable")
		return
	}
	fc := paneFilesCtrl(ws, fp)
	if fc == nil {
		a.Toast("Files preview unavailable")
		return
	}
	fv := a.filesView(fp.ID)
	a.focus = FocusFiles
	a.recordMRUFile(ws.Root, rel)
	targetLine := 0
	if ref.StartLine > 0 {
		targetLine = ref.StartLine - 1
	}
	a.openFileAsync(fc, fp.ID, rel, func() {
		if fc.Snapshot().LoadErr != "" {
			return
		}
		fv.syncOpenedFile(rel)
		fv.focusTree = false
		fv.codeLine = targetLine
		fv.codeScroll = max(0, targetLine-3)
		fv.followCode = true
		fv.horizScroll = 0
		fv.selAnchor = -1
		if ref.StartLine > 0 && isMarkdownFile(rel) {
			fv.mdRawMode = true
		}
	})
}

func (a *App) drawGroupFailure(r core.Rect, m group.Message, d group.Dispatch, retry bool) {
	w := r.W
	if retry && w >= 20 {
		w -= 8
		btn := core.Rect{X: r.X + w + 1, Y: r.Y, W: 7, H: 1}
		a.put(btn.X, btn.Y, btn.W, "[Retry]", a.styles.Accent.Bold(true))
		a.registerClick(btn, func() {
			eng, err := a.mgr.GroupEngine()
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.confirmGroupDispatchRetry(eng, m, d)
		})
	}
	st := a.styles.Danger
	if d.Status == group.DispatchCancelled {
		st = a.styles.Muted
	}
	label := "! @" + d.MemberAlias + " " + d.Status
	if d.ErrorText != "" {
		label += a.dotSep() + d.ErrorText
	}
	a.put(r.X, r.Y, w, a.fit(label, w), st)
}

func (a *App) drawGroupWelcome(r core.Rect, g group.Group, members []group.Member) {
	title, hint := "Invite your first agent", "Use /add to attach a pane or launch an agent."
	action := func() { a.openGroupAddMemberModal(g.ID) }
	if len(members) > 0 {
		title = "Start a discussion"
		hint = "Mention @" + members[0].Alias + " or @all to send a request."
		action = nil
	}
	w := r.W - 4
	lines := wrapText(hint, w)
	y := r.Y + max(0, (r.H-len(lines)-1)/3)
	x := r.X + 2
	n := a.put(x, y, w, a.fit(title, w), a.styles.Accent.Bold(true))
	a.registerClick(core.Rect{X: x, Y: y, W: n, H: 1}, action)
	for _, line := range lines {
		y++
		if y >= r.Y+r.H {
			break
		}
		a.put(x, y, w, line, a.styles.Muted)
	}
}
