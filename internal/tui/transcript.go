package tui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type streamingThinkingState struct {
	width            int
	frozenByteOffset int
	frozenPrefix     string
	frozenLines      []string
}

type cachedExplorationGroup struct {
	explores  int
	reads     int
	searches  int
	running   int
	animFrame int
	durLabel  string
	activeKey string
	expanded  bool
	palette   Palette
	ascii     bool
	rows      []renderedLine
	plainLine []string
}

type cachedBlock struct {
	item          core.TranscriptItem
	streaming     bool
	width         int
	palette       Palette
	rows          []renderedLine
	plainLines    []string
	codeBlocks    []fencedCodeBlock
	mdState       *streamingMarkdownState
	thinkState    *streamingThinkingState
	lastAnimFrame int
	lastDur       string
}

type transcriptBlock struct {
	id         string
	itemID     string
	renderW    int
	groupChild bool
	groupLast  bool
	start      int
	rows       []renderedLine
	plainLines []string
}

func renderedLinePlainText(line renderedLine) string {
	txt := line.text
	if txt == "" && len(line.runs) > 0 {
		var sb strings.Builder
		for _, rn := range line.runs {
			sb.WriteString(rn.text)
		}
		txt = sb.String()
	}
	// Match the 1-cell left margin used by drawRenderedLine(r.X+1, ...).
	return " " + txt
}

func buildPlainLines(rows []renderedLine) []string {
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = renderedLinePlainText(row)
	}
	return out
}

func wrapThinkingIncremental(text string, bodyW int, state *streamingThinkingState) []string {
	norm := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if norm == "" {
		if state != nil {
			*state = streamingThinkingState{width: bodyW}
		}
		return nil
	}
	if state == nil {
		return wrapWordText(norm, bodyW)
	}
	if state.width != bodyW || state.frozenByteOffset > len(norm) || !strings.HasPrefix(norm, state.frozenPrefix) {
		*state = streamingThinkingState{width: bodyW}
	}
	tail := norm[state.frozenByteOffset:]
	if nl := strings.LastIndexByte(tail, '\n'); nl >= 0 {
		chunk := tail[:nl]
		state.frozenLines = append(state.frozenLines, wrapWordText(chunk, bodyW)...)
		state.frozenByteOffset += nl + 1
		state.frozenPrefix = norm[:state.frozenByteOffset]
		tail = norm[state.frozenByteOffset:]
	}
	var tailLines []string
	if tail != "" {
		tailLines = wrapWordText(tail, bodyW)
	}
	out := make([]string, len(state.frozenLines)+len(tailLines))
	copy(out, state.frozenLines)
	copy(out[len(state.frozenLines):], tailLines)
	return out
}

func (v *agentPaneView) toggle(ag *core.AgentController, id string) {
	v.toggleWithJump(ag, id, true)
}

func (v *agentPaneView) toggleWithJump(ag *core.AgentController, id string, jump bool) {
	if id == "" || strings.HasPrefix(id, "code:") {
		return
	}
	if v.blockRows != nil {
		if screenRow, visible := v.blockRows[id]; visible {
			v.anchorBlockID = id
			v.anchorScreenY = screenRow
			// Already visible on screen: toggle cleanly in place without yanking to row 1.
			jump = false
		}
	}
	if strings.HasPrefix(id, "group:") {
		if v.expanded == nil {
			v.expanded = map[string]bool{}
		}
		v.expanded[id] = !v.expanded[id]
	} else {
		ag.ToggleItem(id)
	}
	v.selected = id
	if jump {
		v.jump = true
	}
}

func (v *agentPaneView) hasBlock(id string) bool {
	for _, b := range v.blocks {
		if b == id {
			return true
		}
	}
	return false
}

func (v *agentPaneView) selectCopyTarget(key string) {
	if len(v.copyTargets) == 0 {
		return
	}
	i := -1
	for k, id := range v.copyTargets {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		i = len(v.copyTargets) - 1
	} else if key == "{" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.copyTargets)-1)
	}
	v.selected = v.copyTargets[i]
	v.jump = true
}

func (v *agentPaneView) selectBlock(key string) {
	if len(v.blocks) == 0 {
		return
	}
	i := -1
	for k, id := range v.blocks {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		// Start from the most recent block regardless of [ or ] when nothing is selected yet.
		i = len(v.blocks) - 1
	} else if key == "[" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.blocks)-1)
	}
	v.selected = v.blocks[i]
	v.jump = true
}

const (
	thinkingStreamPreviewLines = 6
	toolDetailMaxPreviewLines  = 24
	toolDetailHeadLines        = 18
	toolDetailTailLines        = 4
)

func exploration(it core.TranscriptItem) bool {
	if it.Kind != core.ItemToolCall || (it.ToolStatus != "done" && it.ToolStatus != "running") {
		return false
	}
	switch it.ToolName {
	case "Read", "ReadMany", "FileInfo", "Glob", "Grep", "ListDir", "Outline", "Git", "web_search", "web_fetch":
		return true
	}
	return false
}

func isReadExplorationTool(name string) bool {
	switch name {
	case "Read", "ReadMany", "FileInfo", "Outline":
		return true
	}
	return false
}

func isSearchExplorationTool(name string) bool {
	switch name {
	case "Glob", "Grep", "ListDir", "web_search", "web_fetch":
		return true
	}
	return false
}

// explorationGroupRange computes the contiguous exploration group starting at
// items[start], bridging only over finished thinking blocks that are collapsed
// or hidden under thinkMode. Shared by both transcript rendering and copy/yank.
func explorationGroupRange(items []core.TranscriptItem, start int, thinkMode string) (end, explores, reads, searches, running int, totalMs int64, activeTitles []string) {
	if start < 0 || start >= len(items) || !exploration(items[start]) {
		return start, 0, 0, 0, 0, 0, nil
	}
	j := start
	lastExplore := start
	for j < len(items) {
		cur := items[j]
		if exploration(cur) {
			explores++
			if isReadExplorationTool(cur.ToolName) {
				reads++
			} else if isSearchExplorationTool(cur.ToolName) {
				searches++
			}
			if cur.ToolStatus == "running" {
				running++
				if !cur.CreatedAt.IsZero() {
					if ms := time.Since(cur.CreatedAt).Milliseconds(); ms > 0 {
						totalMs += ms
					}
				}
				if len(activeTitles) < 2 {
					t := cur.Title
					if t == "" {
						t = cur.ToolName
					}
					activeTitles = append(activeTitles, t)
				}
			} else {
				totalMs += cur.DurationMs
			}
			lastExplore = j
			j++
			continue
		}
		if cur.Kind == core.ItemThinking && cur.Finished && (cur.Collapsed || thinkMode == config.ThinkingDisplayHidden) {
			j++
			continue
		}
		break
	}
	return lastExplore + 1, explores, reads, searches, running, totalMs, activeTitles
}

func formatExplorationCounts(reads, searches, checks int) string {
	var parts []string
	if reads > 0 {
		if reads == 1 {
			parts = append(parts, "1 file")
		} else {
			parts = append(parts, fmt.Sprintf("%d files", reads))
		}
	}
	if searches > 0 {
		if searches == 1 {
			parts = append(parts, "1 search")
		} else {
			parts = append(parts, fmt.Sprintf("%d searches", searches))
		}
	}
	if checks > 0 {
		if checks == 1 {
			parts = append(parts, "1 check")
		} else {
			parts = append(parts, fmt.Sprintf("%d checks", checks))
		}
	}
	return strings.Join(parts, ", ")
}

type transcriptBlockKind uint8

const (
	blockNone transcriptBlockKind = iota
	blockUser
	blockAssistant
	blockAction
	blockSystem
	blockError
)

func blockKindForItem(it core.TranscriptItem) transcriptBlockKind {
	switch it.Kind {
	case core.ItemUser:
		return blockUser
	case core.ItemAssistant:
		return blockAssistant
	case core.ItemToolCall, core.ItemThinking:
		return blockAction
	case core.ItemError:
		return blockError
	default:
		return blockSystem
	}
}

func needsSpacerBetween(prevKind, nextKind transcriptBlockKind, prevMultiLine bool) bool {
	_ = prevMultiLine
	if prevKind == blockNone {
		return false
	}
	switch nextKind {
	case blockUser, blockAssistant, blockAction:
		return true
	case blockSystem, blockError:
		return prevKind != blockSystem
	default:
		return false
	}
}

const groupChildIndentW = 4

func stripLeadingTwoSpaces(runs []styledRun) []styledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]styledRun, 0, len(runs))
	rem := 2
	for _, rn := range runs {
		if rem > 0 {
			txt := rn.text
			for rem > 0 && strings.HasPrefix(txt, " ") {
				txt = txt[1:]
				rem--
			}
			if txt == "" {
				continue
			}
			rn.text = txt
		}
		out = append(out, rn)
	}
	return out
}

func (a *App) indentGroupChildRows(rows []renderedLine, isLast bool) ([]renderedLine, []string) {
	if len(rows) == 0 {
		return nil, nil
	}
	// Child tool/thinking rows already carry a 2-col process-channel indent.
	// Strip those 2 leading spaces and prepend a 6-col nested tree rail so the
	// net added width stays exactly groupChildIndentW (4 cols):
	//   top-level group: col 2 ("  ● Explored")
	//   nested children: col 4 ("    │ ● Read a.go", "    ╰ ● Grep foo")
	headPrefix := "    │ "
	contPrefix := "    │ "
	if isLast {
		headPrefix = "    ╰ "
		contPrefix = "      "
	}
	if a.ascii {
		headPrefix = "    | "
		contPrefix = "    | "
		if isLast {
			headPrefix = "    `-"
			contPrefix = "      "
		}
	}
	out := make([]renderedLine, len(rows))
	plain := make([]string, len(rows))
	for i, row := range rows {
		pfx := contPrefix
		if i == 0 {
			pfx = headPrefix
		}
		var runs []styledRun
		runs = append(runs, styledRun{text: pfx, style: a.styles.Border.Dim(true)})
		if len(row.runs) > 0 {
			runs = append(runs, stripLeadingTwoSpaces(row.runs)...)
		} else if row.text != "" {
			txt := row.text
			for k := 0; k < 2 && strings.HasPrefix(txt, " "); k++ {
				txt = txt[1:]
			}
			runs = append(runs, styledRun{text: txt, style: row.style})
		}
		indented := newRunsLine(row.style, row.fill, runs...)
		indented.codeBlockNum = row.codeBlockNum
		out[i] = indented
		plain[i] = renderedLinePlainText(indented)
	}
	return out, plain
}

func (a *App) effectiveThinkingDisplay(snap core.AgentSnapshot) string {
	if snap.ThinkingDisplay != "" {
		return snap.ThinkingDisplay
	}
	return a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
}

func thinkingSummary(text string) string {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(raw)
		s = strings.TrimLeft(s, "#>-*• ")
		s = strings.TrimSpace(s)
		if s != "" {
			return s
		}
	}
	return ""
}

func (a *App) drawAgentTranscript(r core.Rect, snap core.AgentSnapshot, v *agentPaneView, ag *core.AgentController) {
	if len(snap.Items) == 0 {
		v.cache = nil
		v.groupCache = nil
		v.expanded = nil
		v.lastTotal = 0
		v.lastStart = 0
		v.transcriptRect = core.Rect{}
		v.transcriptLines = v.transcriptLines[:0]
		v.selected = ""
		v.blocks = nil
		v.scrollLines = 0
		a.drawAgentWelcome(r, snap, v, v.paneID)
		return
	}
	w := max(3, r.W-3)
	showTS := a.cfg.NativeAgent.UI.EffectiveShowTimestamps()
	thinkMode := a.effectiveThinkingDisplay(snap)
	dirtyStart := -1
	markDirty := func(lineIdx int) {
		if lineIdx < 0 {
			lineIdx = 0
		}
		if dirtyStart < 0 || lineIdx < dirtyStart {
			dirtyStart = lineIdx
		}
	}
	if v.cache == nil || v.cacheWidth != w || v.cacheASCII != a.ascii || v.cacheTimestamps != showTS || v.cacheThinking != thinkMode {
		v.cache = map[string]cachedBlock{}
		v.groupCache = map[string]cachedExplorationGroup{}
		v.cacheWidth = w
		v.cachePalette = a.palette
		v.cacheASCII = a.ascii
		v.cacheTimestamps = showTS
		v.cacheThinking = thinkMode
		markDirty(0)
	} else if v.cachePalette != a.palette {
		// Palette-only change (e.g. live theme preview): keep cached blocks so
		// off-screen history does not synchronously re-parse/re-highlight on
		// every arrow key; only visible blocks re-render on demand below.
		v.cachePalette = a.palette
		markDirty(0)
	}
	if v.groupCache == nil {
		v.groupCache = map[string]cachedExplorationGroup{}
	}
	if v.expanded == nil {
		v.expanded = map[string]bool{}
	}
	v.blocks = v.blocks[:0]
	v.copyTargets = v.copyTargets[:0]
	blocks := make([]transcriptBlock, 0, len(snap.Items)+8)
	total := 0
	estStart := max(0, v.lastTotal-r.H-v.scrollLines)
	estEnd := estStart + r.H

	lastAssistantID := ""
	if snap.TurnActive {
		for i := len(snap.Items) - 1; i >= 0; i-- {
			if snap.Items[i].Kind == core.ItemAssistant {
				lastAssistantID = snap.Items[i].ID
				break
			}
		}
	}

	prevKind := blockNone
	prevMultiLine := false
	spacerRow := []renderedLine{{text: "", style: a.styles.Base}}
	spacerPlain := []string{" "}
	addSpacer := func() {
		blocks = append(blocks, transcriptBlock{start: total, rows: spacerRow, plainLines: spacerPlain})
		total++
	}
	addTurnDivider := func() {
		addSpacer()
		ch := "─"
		if a.ascii {
			ch = "-"
		}
		divRow := renderedLine{text: strings.Repeat(ch, max(4, w)), style: a.styles.Border.Dim(true)}
		blocks = append(blocks, transcriptBlock{
			start:      total,
			rows:       []renderedLine{divRow},
			plainLines: []string{renderedLinePlainText(divRow)},
		})
		total++
		addSpacer()
	}
	add := func(id, itemID string, kind transcriptBlockKind, renderW int, groupChild, groupLast bool, rows []renderedLine, plainLines []string, skipSpacer bool) {
		if len(rows) == 0 {
			return
		}
		if !skipSpacer && needsSpacerBetween(prevKind, kind, prevMultiLine) {
			if kind == blockUser {
				addTurnDivider()
			} else {
				addSpacer()
			}
		}
		if id != "" {
			v.blocks = append(v.blocks, id)
		}
		blocks = append(blocks, transcriptBlock{
			id:         id,
			itemID:     itemID,
			renderW:    renderW,
			groupChild: groupChild,
			groupLast:  groupLast,
			start:      total,
			rows:       rows,
			plainLines: plainLines,
		})
		total += len(rows)
		prevKind = kind
		prevMultiLine = len(rows) > 1
	}
	renderItem := func(it core.TranscriptItem, streaming bool, itemW int, prev cachedBlock, hasPrev bool) cachedBlock {
		if it.Kind == core.ItemAssistant {
			var mdState *streamingMarkdownState
			if streaming {
				mdState = prev.mdState
				if !hasPrev || mdState == nil || prev.palette != a.palette || prev.width != itemW {
					mdState = &streamingMarkdownState{}
				}
			} else if hasPrev && prev.mdState != nil && prev.palette == a.palette && prev.width == itemW {
				mdState = prev.mdState
			}
			mdRows := a.renderMarkdownIncremental(it.Text, itemW, mdRenderOpts{
				AgentOutput:      true,
				Streaming:        streaming,
				ShowCodeLineNums: true,
			}, mdState)
			// Skip full-text fenced code block scanning during streaming (Copy pills
			// are hidden until the assistant finishes) and drop mdState once finalized
			// so long sessions don't retain multiple copies of rendered buffers.
			var codeBlocks []fencedCodeBlock
			var keptMDState *streamingMarkdownState
			if streaming {
				keptMDState = mdState
			} else {
				codeBlocks = extractAllCodeBlocks(it.Text)
			}
			return cachedBlock{
				item:       it,
				streaming:  streaming,
				width:      itemW,
				palette:    a.palette,
				rows:       mdRows,
				plainLines: buildPlainLines(mdRows),
				codeBlocks: codeBlocks,
				mdState:    keptMDState,
			}
		}
		dur := formatItemDuration(it, a.ascii)
		if it.Kind == core.ItemThinking {
			var thinkState *streamingThinkingState
			if !it.Finished {
				thinkState = prev.thinkState
				if !hasPrev || thinkState == nil || prev.palette != a.palette || prev.width != itemW {
					thinkState = &streamingThinkingState{}
				}
			} else if hasPrev && prev.thinkState != nil && prev.palette == a.palette && prev.width == itemW {
				thinkState = prev.thinkState
			}
			rows := a.renderThinkingRows(it, itemW, thinkMode, dur, thinkState)
			var keptThinkState *streamingThinkingState
			if !it.Finished {
				keptThinkState = thinkState
			}
			return cachedBlock{
				item:          it,
				streaming:     streaming,
				width:         itemW,
				palette:       a.palette,
				rows:          rows,
				plainLines:    buildPlainLines(rows),
				thinkState:    keptThinkState,
				lastAnimFrame: a.animFrame,
				lastDur:       dur,
			}
		}
		rows := a.transcriptRows(it, itemW, thinkMode, streaming)
		return cachedBlock{
			item:          it,
			streaming:     streaming,
			width:         itemW,
			palette:       a.palette,
			rows:          rows,
			plainLines:    buildPlainLines(rows),
			lastAnimFrame: a.animFrame,
			lastDur:       dur,
		}
	}
	seenIDs := make(map[string]struct{}, len(snap.Items))
	seenGroups := make(map[string]struct{})
	lastVisibleAnimating := false
	item := func(it core.TranscriptItem, inGroup bool, groupLast bool) {
		seenIDs[it.ID] = struct{}{}
		if it.Kind == core.ItemThinking && thinkMode == config.ThinkingDisplayHidden {
			return
		}
		id := ""
		if it.Kind == core.ItemToolCall || it.Kind == core.ItemThinking {
			id = it.ID
		}
		renderW := w
		if inGroup {
			renderW = max(4, w-groupChildIndentW)
		}
		streaming := it.Kind == core.ItemAssistant && lastAssistantID != "" && it.ID == lastAssistantID
		live := it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished)
		b, ok := v.cache[it.ID]
		deferRecolor := ok && b.item == it && b.streaming == streaming && b.width == renderW && b.palette != a.palette &&
			(total+len(b.rows) < estStart-12 || total > estEnd+12)
		switch {
		case ok && b.item == it && b.streaming == streaming && b.width == renderW && b.palette == a.palette:
			// Exact match: if this is a live running tool or unfinished thinking block,
			// only refresh header row 0 when spinner frame or elapsed duration changed,
			// keeping bodyRows 100% frozen without reflowing JSON/diffs/text.
			if live && len(b.rows) > 0 {
				dur := formatItemDuration(it, a.ascii)
				if b.lastAnimFrame != a.animFrame || b.lastDur != dur {
					b.rows[0] = a.renderLiveItemHeader(it, renderW, dur)
					if len(b.plainLines) == len(b.rows) {
						b.plainLines[0] = renderedLinePlainText(b.rows[0])
					} else {
						b.plainLines = buildPlainLines(b.rows)
					}
					b.lastAnimFrame = a.animFrame
					b.lastDur = dur
					v.cache[it.ID] = b
					markDirty(total)
				}
			}
		case deferRecolor:
			// Keep cached off-screen row count intact during theme switches;
			// visible blocks are recolored immediately below if scrolled in.
		default:
			b = renderItem(it, streaming, renderW, b, ok)
			v.cache[it.ID] = b
			markDirty(total)
		}
		if len(b.rows) > 0 {
			lastVisibleAnimating = live || (it.Kind == core.ItemAssistant && streaming && strings.TrimSpace(it.Text) != "")
		}
		if it.Kind == core.ItemAssistant {
			if needsSpacerBetween(prevKind, blockAssistant, prevMultiLine) {
				addSpacer()
			}
			// Anchor the Assistant conclusion flush-left at col 0 with a crisp role badge
			// whenever separating from user input/process or when an agent name is known.
			if prevKind != blockAssistant && (prevKind != blockNone || snap.AgentName != "") {
				badge := "◆ "
				if a.ascii {
					badge = "* "
				}
				agentLbl := snap.AgentName
				if agentLbl == "" {
					agentLbl = "dodo"
				}
				hdrRow := newRunsLine(a.styles.Base, false,
					styledRun{text: badge, style: a.styles.Accent.Bold(true)},
					styledRun{text: agentLbl, style: a.styles.Base.Bold(true)},
				)
				blocks = append(blocks, transcriptBlock{
					start:      total,
					rows:       []renderedLine{hdrRow},
					plainLines: []string{renderedLinePlainText(hdrRow)},
				})
				total++
				addSpacer()
			}
			blockStart := total
			msgID := "msg:" + it.ID
			v.copyTargets = append(v.copyTargets, msgID)
			blocks = append(blocks, transcriptBlock{id: msgID, itemID: it.ID, renderW: renderW, start: blockStart, rows: b.rows, plainLines: b.plainLines})
			total += len(b.rows)
			prevKind = blockAssistant
			prevMultiLine = len(b.rows) > 1
			for rowIdx, row := range b.rows {
				if row.codeBlockNum > 0 {
					codeID := "code:" + it.ID + ":" + strconv.Itoa(row.codeBlockNum-1)
					v.copyTargets = append(v.copyTargets, codeID)
					blocks = append(blocks, transcriptBlock{id: codeID, start: blockStart + rowIdx})
				}
			}
			return
		}
		rows, plainLines := b.rows, b.plainLines
		if inGroup {
			rows, plainLines = a.indentGroupChildRows(rows, groupLast)
		}
		add(id, it.ID, blockKindForItem(it), renderW, inGroup, groupLast, rows, plainLines, inGroup)
	}
	for i := 0; i < len(snap.Items); {
		it := snap.Items[i]
		if exploration(it) {
			j, explores, reads, searches, running, ms, activeTitles := explorationGroupRange(snap.Items, i, thinkMode)
			if explores >= 2 {
				id := "group:" + it.ID
				seenGroups[id] = struct{}{}
				expanded := v.expanded[id]
				durLabel := formatDurationShort(ms)
				activeKey := strings.Join(activeTitles, "\n")
				cg, ok := v.groupCache[id]
				animCheck := cg.animFrame == a.animFrame
				if running == 0 {
					animCheck = true
				}
				if !ok || cg.explores != explores || cg.reads != reads || cg.searches != searches || cg.running != running || !animCheck || cg.durLabel != durLabel || cg.activeKey != activeKey || cg.expanded != expanded || cg.palette != a.palette || cg.ascii != a.ascii {
					checks := explores - reads - searches
					counts := formatExplorationCounts(reads, searches, checks)
					quietSt := a.processDimStyle()
					var headRuns []styledRun
					if running > 0 {
						headRuns = append(headRuns,
							styledRun{text: "  " + spinnerGlyph(a.animFrame, a.ascii) + " ", style: a.styles.Accent},
							styledRun{text: "Exploring", style: a.styles.Muted},
						)
					} else {
						dot := "  ● "
						if a.ascii {
							dot = "  * "
						}
						headRuns = append(headRuns,
							styledRun{text: dot, style: a.styles.Success},
							styledRun{text: "Explored", style: a.styles.Muted},
						)
					}
					if counts != "" {
						headRuns = append(headRuns,
							styledRun{text: "  " + counts, style: quietSt},
						)
					}
					if durLabel != "" {
						headRuns = append(headRuns,
							styledRun{text: a.dotSep() + durLabel, style: quietSt},
						)
					}
					headRow := newRunsLine(a.styles.Base, false, headRuns...)
					rows := []renderedLine{headRow}
					plain := []string{renderedLinePlainText(headRow)}
					if running > 0 && !expanded {
						for idx, at := range activeTitles {
							conn := "    ⎿ "
							if idx > 0 {
								conn = "      "
							}
							if a.ascii {
								conn = "    `- "
								if idx > 0 {
									conn = "       "
								}
							}
							subAvail := max(4, w-displayWidth(conn))
							subText := fitMiddlePath(at, subAvail, a.ascii)
							subRow := newRunsLine(a.styles.Base, false,
								styledRun{text: conn, style: a.styles.Border.Dim(true)},
								styledRun{text: subText, style: quietSt},
							)
							rows = append(rows, subRow)
							plain = append(plain, renderedLinePlainText(subRow))
						}
					}
					cg = cachedExplorationGroup{
						explores:  explores,
						reads:     reads,
						searches:  searches,
						running:   running,
						animFrame: a.animFrame,
						durLabel:  durLabel,
						activeKey: activeKey,
						expanded:  expanded,
						palette:   a.palette,
						ascii:     a.ascii,
						rows:      rows,
						plainLine: plain,
					}
					v.groupCache[id] = cg
					markDirty(total)
				}
				lastVisibleAnimating = running > 0
				add(id, "", blockAction, w, false, false, cg.rows, cg.plainLine, false)
				if expanded {
					// Collect visible child items first so we know which one is last for tree connector.
					var visibleChildren []core.TranscriptItem
					for _, child := range snap.Items[i:j] {
						if child.Kind == core.ItemThinking && thinkMode == config.ThinkingDisplayHidden {
							continue
						}
						visibleChildren = append(visibleChildren, child)
					}
					for cIdx, child := range visibleChildren {
						item(child, true, cIdx == len(visibleChildren)-1)
					}
					if running > 0 {
						lastVisibleAnimating = true
					}
				}
				i = j
				continue
			}
		}
		item(it, false, false)
		i++
	}

	// Ephemeral inline working status pulse at bottom of transcript when a turn
	// is active and the last visible item is not already animating.
	if snap.TurnActive && len(snap.Permissions) == 0 && !lastVisibleAnimating {
		label := "Working…"
		if a.ascii {
			label = "Working..."
		}
		switch snap.State {
		case "verifying":
			label = "Verifying…"
			if a.ascii {
				label = "Verifying..."
			}
		case "thinking":
			label = "Thinking…"
			if a.ascii {
				label = "Thinking..."
			}
		}
		quietSt := a.processDimStyle()
		runs := []styledRun{
			{text: "  " + spinnerGlyph(a.animFrame, a.ascii) + " ", style: a.styles.Accent},
			{text: label, style: quietSt},
		}
		if !snap.TurnStartedAt.IsZero() {
			if sec := int(time.Since(snap.TurnStartedAt).Seconds()); sec >= 1 {
				elapsed := fmt.Sprintf("%ds", sec)
				if sec >= 60 {
					elapsed = fmt.Sprintf("%dm%02ds", sec/60, sec%60)
				}
				runs = append(runs, styledRun{text: " " + elapsed, style: quietSt})
			}
		}
		if w >= 32 {
			runs = append(runs,
				styledRun{text: a.dotSep() + "Esc to stop", style: quietSt},
			)
		}
		workRow := newRunsLine(a.styles.Base, false, runs...)
		if total > 0 {
			addSpacer()
		}
		workPlain := renderedLinePlainText(workRow)
		blocks = append(blocks, transcriptBlock{start: total, rows: []renderedLine{workRow}, plainLines: []string{workPlain}})
		total++
		markDirty(total - 1)
	}
	if len(v.cache) > len(seenIDs) {
		for k := range v.cache {
			if _, ok := seenIDs[k]; !ok {
				delete(v.cache, k)
				markDirty(0)
			}
		}
	}
	if len(v.groupCache) > len(seenGroups) {
		for k := range v.groupCache {
			if _, ok := seenGroups[k]; !ok {
				delete(v.groupCache, k)
				markDirty(0)
			}
		}
	}
	v.lastViewportH = r.H
	if v.anchorBlockID != "" {
		for _, b := range blocks {
			if b.id == v.anchorBlockID {
				desiredStart := b.start - v.anchorScreenY
				v.scrollLines = total - r.H - desiredStart
				break
			}
		}
		v.anchorBlockID = ""
	} else if v.scrollLines > 0 && v.lastTotal > 0 {
		v.scrollLines += total - v.lastTotal
	}
	v.lastTotal = total
	if v.jump {
		for _, b := range blocks {
			if b.id == v.selected {
				v.scrollLines = total - r.H - b.start + 1
				break
			}
		}
		v.jump = false
	}
	v.scrollLines = max(0, min(v.scrollLines, total-r.H))
	start := max(0, total-r.H-v.scrollLines)
	v.transcriptRect = core.Rect{X: r.X, Y: r.Y, W: max(1, r.W-1), H: r.H}
	v.lastStart = start
	v.lastViewportH = r.H
	// On-demand recolor any visible block whose cached palette lags behind a.palette.
	for bi := 0; bi < len(blocks); bi++ {
		b := &blocks[bi]
		if len(b.rows) == 0 || b.itemID == "" || b.start >= start+r.H || b.start+len(b.rows) <= start {
			continue
		}
		if cb, ok := v.cache[b.itemID]; ok && cb.palette != a.palette {
			rw := b.renderW
			if rw <= 0 {
				rw = w
			}
			updated := renderItem(cb.item, cb.streaming, rw, cb, true)
			v.cache[b.itemID] = updated
			newRows, newPlain := updated.rows, updated.plainLines
			if b.groupChild {
				newRows, newPlain = a.indentGroupChildRows(newRows, b.groupLast)
			}
			delta := len(newRows) - len(b.rows)
			b.rows = newRows
			b.plainLines = newPlain
			if delta != 0 {
				total += delta
				v.lastTotal = total
				for bj := bi + 1; bj < len(blocks); bj++ {
					blocks[bj].start += delta
				}
				v.scrollLines = max(0, min(v.scrollLines, total-r.H))
				start = max(0, total-r.H-v.scrollLines)
				v.lastStart = start
			}
			markDirty(b.start)
		}
	}
	if len(v.transcriptLines) != total && dirtyStart < 0 {
		dirtyStart = 0
	}
	if dirtyStart >= 0 {
		if cap(v.transcriptLines) < total {
			next := make([]string, total)
			copy(next, v.transcriptLines[:min(len(v.transcriptLines), dirtyStart)])
			v.transcriptLines = next
		} else {
			v.transcriptLines = v.transcriptLines[:total]
		}
		for _, b := range blocks {
			if len(b.rows) == 0 || b.start+len(b.rows) <= dirtyStart {
				continue
			}
			if len(b.plainLines) == len(b.rows) {
				copy(v.transcriptLines[b.start:min(total, b.start+len(b.rows))], b.plainLines)
				continue
			}
			for i, line := range b.rows {
				idx := b.start + i
				if idx < 0 || idx >= total {
					continue
				}
				v.transcriptLines[idx] = renderedLinePlainText(line)
			}
		}
	}
	if v.blockRows == nil {
		v.blockRows = map[string]int{}
	} else {
		clear(v.blockRows)
	}
	v.visibleAssistantID = ""
	v.visibleCodeID = ""
	for _, b := range blocks {
		if len(b.rows) == 0 {
			// Virtual code-block anchor (for { / } navigation & visible-code tracking)
			if b.start >= start && b.start < start+r.H {
				v.blockRows[b.id] = b.start - start
				if strings.HasPrefix(b.id, "code:") {
					v.visibleCodeID = b.id
				}
			}
			continue
		}
		if b.start >= start+r.H {
			break
		}
		if b.start+len(b.rows) <= start {
			continue
		}
		if b.id != "" && b.start >= start && b.start < start+r.H {
			v.blockRows[b.id] = b.start - start
		}
		isAssistantBlock := strings.HasPrefix(b.id, "msg:")
		assistantItemID := strings.TrimPrefix(b.id, "msg:")
		var assistantCodeBlocks []fencedCodeBlock
		if isAssistantBlock {
			v.visibleAssistantID = assistantItemID
			if cb, ok := v.cache[assistantItemID]; ok {
				assistantCodeBlocks = cb.codeBlocks
			}
		}
		for i := max(0, start-b.start); i < len(b.rows) && b.start+i < start+r.H; i++ {
			line := b.rows[i]
			y := r.Y + b.start + i - start
			selectedHeader := false
			if i == 0 && b.id != "" {
				if a.focus == FocusAgentLog && v.selected == b.id {
					selectedHeader = true
					line.style = a.styles.Selection
					line.runs = nil
					line.spans = nil
					line.fill = true
				}
				if !isAssistantBlock {
					blockID := b.id
					a.registerClick(core.Rect{X: r.X + 1, Y: y, W: w, H: 1}, func() {
						// Clicking a collapsible block header toggles in place without jumping the viewport.
						v.toggleWithJump(ag, blockID, false)
					})
				}
			}
			codeIdx := line.codeBlockNum - 1
			var codeID string
			if isAssistantBlock && codeIdx >= 0 {
				codeID = "code:" + assistantItemID + ":" + strconv.Itoa(codeIdx)
				if a.focus == FocusAgentLog && v.selected == codeID {
					selectedHeader = true
					line.style = a.styles.Selection
					line.runs = nil
					line.spans = nil
					line.fill = true
				}
			}
			bg := line.style.GetBackground()
			if selectedHeader || line.fill || bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface || bg == a.palette.CodeBG || bg == a.palette.DiffAddBG || bg == a.palette.DiffDelBG {
				if bg != a.palette.BG || selectedHeader {
					a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
				}
			}
			a.drawRenderedLine(r.X+1, y, w, line)
			if isAssistantBlock && codeIdx >= 0 && codeIdx < len(assistantCodeBlocks) && w >= 24 && assistantItemID != lastAssistantID {
				cb := assistantCodeBlocks[codeIdx]
				if cb.code != "" {
					copyLbl := " Copy "
					cw := displayWidth(copyLbl)
					cx := r.X + 1 + w - cw
					a.drawPill(cx, y, copyLbl, a.styles.Raised.Foreground(a.palette.Muted))
					codeText := cb.code
					codeLang := cb.lang
					a.registerClick(core.Rect{X: cx, Y: y, W: cw, H: 1}, func() {
						lbl := "code block"
						if codeLang != "" {
							lbl = codeLang + " code block"
						}
						a.copyToClipboard(codeText, lbl)
					})
				}
			}
		}
	}

	// Floating jump-to-bottom indicator when user has scrolled up into history.
	if v.scrollLines > 0 && r.H >= 4 && r.W >= 18 {
		arrow := "↓"
		if a.ascii {
			arrow = "v"
		}
		pillLbl := fmt.Sprintf(" %s %d below%sG ", arrow, v.scrollLines, a.dotSep())
		pillSt := a.styles.Raised.Foreground(a.palette.Muted).Bold(true)
		if snap.TurnActive {
			pillLbl = fmt.Sprintf(" %s Streaming%sG ", arrow, a.dotSep())
			pillSt = a.styles.Raised.Bold(true)
		}
		pw := displayWidth(pillLbl)
		if pw < r.W-2 {
			px := r.X + r.W - 2 - pw
			py := r.Y + r.H - 1
			a.drawPill(px, py, pillLbl, pillSt)
			a.registerClick(core.Rect{X: px, Y: py, W: pw, H: 1}, func() {
				v.scrollLines = 0
				v.selected = ""
			})
		}
	}

	maxOff := max(0, total-r.H)
	a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H, func(topOffset int) {
		v.scrollLines = max(0, min(maxOff, maxOff-topOffset))
	})
}

func (a *App) arrow(collapsed bool) string {
	if a.ascii {
		if collapsed {
			return ">"
		}
		return "v"
	}
	if collapsed {
		return "▸"
	}
	return "▾"
}

var (
	toolDiffStatRe = regexp.MustCompile(`^(.*?)\s+\(?(\+\d+)\s+([−-]\d+)\)?\s*$`)
	diffHunkHdrRe  = regexp.MustCompile(`^@@\s+-(\d+)(?:,(\d+))?\s+\+(\d+)(?:,(\d+))?\s+@@`)
)

func formatDurationShort(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func formatItemDuration(it core.TranscriptItem, ascii bool) string {
	ms := it.DurationMs
	if it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished && !it.CreatedAt.IsZero()) {
		ms = time.Since(it.CreatedAt).Milliseconds()
	}
	short := formatDurationShort(ms)
	if short == "" {
		return ""
	}
	sep := " · "
	if ascii {
		sep = " | "
	}
	return sep + short
}

func fitMiddlePath(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if displayWidth(s) <= maxW {
		return s
	}
	ell := "…"
	if ascii {
		ell = "..."
	}
	// Preserve first directory segment and filename when s is a slash path without spaces.
	if strings.Contains(s, "/") && !strings.ContainsRune(s, ' ') {
		parts := strings.Split(s, "/")
		if len(parts) >= 2 {
			base := parts[len(parts)-1]
			first := parts[0]
			if first == "" && len(parts) >= 3 {
				first = "/" + parts[1]
			}
			mid := ell + "/"
			cand := first + "/" + mid + base
			if displayWidth(cand) <= maxW {
				return cand
			}
			// Try without leading segment if needed: …/basename
			cand2 := mid + base
			if displayWidth(cand2) <= maxW {
				return cand2
			}
			// Keep only the tail of base so the file extension stays visible with one leading ellipsis.
			ellW := displayWidth(ell)
			if maxW > ellW+2 {
				return ell + tailByDisplayWidth(base, maxW-ellW)
			}
		}
	}
	return fitLabelASCII(s, maxW, ascii)
}

func tailByDisplayWidth(s string, maxW int) string {
	if maxW <= 0 || displayWidth(s) <= maxW {
		return s
	}
	runes := []rune(s)
	w := 0
	start := len(runes)
	for start > 0 {
		rw := displayWidth(string(runes[start-1]))
		if w+rw > maxW {
			break
		}
		w += rw
		start--
	}
	return string(runes[start:])
}

func (a *App) renderLiveItemHeader(it core.TranscriptItem, w int, dur string) renderedLine {
	switch it.Kind {
	case core.ItemThinking:
		return a.renderThinkingHeaderLine(it, w, dur)
	case core.ItemToolCall:
		return a.renderToolItemHeaderLine(it, w, dur)
	default:
		return renderedLine{}
	}
}

func (a *App) processDimStyle() tcell.Style {
	if a.palette.NoColor {
		return a.styles.Base.Dim(true)
	}
	return a.styles.Base.Foreground(a.palette.Disabled).Dim(true)
}

func (a *App) renderThinkingHeaderLine(it core.TranscriptItem, w int, dur string) renderedLine {
	dimSt := a.processDimStyle()
	if !it.Finished {
		spin := spinnerGlyph(a.animFrame, a.ascii)
		text := fitLabelASCII("  "+spin+" Thinking"+dur, w, a.ascii)
		return newRunsLine(dimSt, false,
			styledRun{text: "  " + spin + " ", style: a.styles.Muted},
			styledRun{text: fitLabelASCII("Thinking"+dur, max(1, w-4), a.ascii), style: dimSt},
		).withText(text)
	}
	ms := it.DurationMs
	durShort := formatDurationShort(ms)
	baseLabel := "Thought"
	if durShort != "" {
		baseLabel = "Thought for " + durShort
	}
	var header string
	if it.Collapsed {
		dot := "  ◌ "
		if a.ascii {
			dot = "  ~ "
		}
		header = dot + baseLabel
		if sum := thinkingSummary(it.Text); sum != "" {
			sep := a.dotSep()
			rem := w - displayWidth(header) - displayWidth(sep)
			if rem >= 8 {
				header += sep + fitLabelASCII(sum, rem, a.ascii)
			}
		}
	} else {
		header = "  " + a.arrow(false) + " " + baseLabel
	}
	return renderedLine{text: fitLabelASCII(header, w, a.ascii), style: dimSt}
}

func (a *App) renderToolItemHeaderLine(it core.TranscriptItem, w int, dur string) renderedLine {
	icon, st := "  ● ", a.styles.Success
	if a.ascii {
		icon = "  * "
	}
	switch it.ToolStatus {
	case "running":
		icon, st = "  "+spinnerGlyph(a.animFrame, a.ascii)+" ", a.styles.Accent
	case "failed":
		icon, st = "  ✗ ", a.styles.Danger
		if a.ascii {
			icon = "  ! "
		}
	case "stopped":
		icon, st = "  ○ ", a.styles.Muted
		if a.ascii {
			icon = "  o "
		}
	}
	title := it.Title
	if title == "" {
		title = it.ToolName
	}
	if displayWidth(dur) > w/2 {
		dur = ""
	}
	inlineSummary := ""
	if it.Collapsed && it.ToolStatus == "done" && exploration(it) && strings.TrimSpace(it.Summary) != "" && displayWidth(it.Summary) <= 36 {
		// Avoid duplicating counts already in Grep's title, e.g. "Grep foo (3 files)".
		if !(it.ToolName == "Grep" && strings.Contains(title, " file")) {
			inlineSummary = strings.TrimSpace(it.Summary)
		}
	}
	return a.renderToolHeaderLine(icon, title, inlineSummary, dur, w, st)
}

func (a *App) transcriptRows(it core.TranscriptItem, w int, thinkMode string, streaming bool) []renderedLine {
	var rows []renderedLine
	add := func(text string, st tcell.Style) { rows = append(rows, renderedLine{text: text, style: st}) }
	wrap := func(text, prefix string, st tcell.Style) {
		for _, line := range wrapWordText(text, max(1, w-displayWidth(prefix))) {
			add(prefix+line, st)
		}
	}
	dur := formatItemDuration(it, a.ascii)
	switch it.Kind {
	case core.ItemUser:
		firstRail := "┃ ❯ "
		contRail := "┃   "
		if a.ascii {
			firstRail = "| > "
			contRail = "|   "
		}
		railW := displayWidth(firstRail)
		tsStr := ""
		if a.cfg.NativeAgent.UI.EffectiveShowTimestamps() && !it.CreatedAt.IsZero() && w >= 48 {
			tsStr = it.CreatedAt.Format("15:04")
		}
		tsW := displayWidth(tsStr)
		rowBG := a.styles.Raised
		railSt := rowBG.Foreground(a.palette.Accent).Bold(true)
		tsSt := rowBG.Foreground(a.palette.Disabled)
		bodySt := rowBG.Foreground(a.palette.FG).Bold(true)
		// Wrap only row 0 to leave room for the right-aligned timestamp;
		// continuation lines use the full transcript width.
		fullW := max(1, w-railW)
		firstW := fullW
		if tsStr != "" && fullW-tsW-2 >= 16 {
			firstW = fullW - tsW - 2
		} else {
			tsStr = ""
			tsW = 0
		}
		wrapped := wrapWordText(it.Text, fullW)
		if tsStr != "" && len(wrapped) > 0 && displayWidth(wrapped[0]) > firstW {
			var rewrapped []string
			for pIdx, para := range strings.Split(strings.ReplaceAll(it.Text, "\r\n", "\n"), "\n") {
				if pIdx == 0 {
					if para == "" {
						rewrapped = append(rewrapped, "")
						continue
					}
					for _, lineRuns := range wrapStyledRuns([]styledRun{{text: expandTabs(para, 2)}}, firstW, fullW) {
						var sb strings.Builder
						for _, rn := range lineRuns {
							sb.WriteString(rn.text)
						}
						rewrapped = append(rewrapped, sb.String())
					}
				} else {
					rewrapped = append(rewrapped, wrapWordText(para, fullW)...)
				}
			}
			wrapped = rewrapped
		}
		for idx, line := range wrapped {
			if idx == 0 {
				if tsStr != "" {
					gap := max(2, w-railW-displayWidth(line)-tsW)
					rows = append(rows, newRunsLine(rowBG, true,
						styledRun{text: firstRail, style: railSt},
						styledRun{text: line, style: bodySt},
						styledRun{text: strings.Repeat(" ", gap), style: rowBG},
						styledRun{text: tsStr, style: tsSt},
					))
				} else {
					rows = append(rows, newRunsLine(rowBG, true,
						styledRun{text: firstRail, style: railSt},
						styledRun{text: line, style: bodySt},
					))
				}
			} else {
				rows = append(rows, newRunsLine(rowBG, true,
					styledRun{text: contRail, style: railSt},
					styledRun{text: line, style: bodySt},
				))
			}
		}
	case core.ItemAssistant:
		rows = append(rows, a.renderMarkdown(it.Text, w, mdRenderOpts{
			AgentOutput:      true,
			Streaming:        streaming,
			ShowCodeLineNums: true,
		})...)
	case core.ItemThinking:
		rows = append(rows, a.renderThinkingRows(it, w, thinkMode, dur, nil)...)
	case core.ItemToolCall:
		rows = append(rows, a.renderToolItemHeaderLine(it, w, dur))
		if it.Collapsed {
			if it.ToolStatus != "done" || !exploration(it) || displayWidth(strings.TrimSpace(it.Summary)) > 36 {
				if sum := strings.TrimSpace(it.Summary); sum != "" {
					conn := "    ⎿ "
					if a.ascii {
						conn = "    `- "
					}
					sumSt := a.processDimStyle()
					if it.ToolStatus == "failed" {
						sumSt = a.styles.Danger
					}
					rows = append(rows, newRunsLine(a.styles.Base, false,
						styledRun{text: conn, style: a.styles.Border.Dim(true)},
						styledRun{text: fitLabelASCII(sum, max(4, w-displayWidth(conn)), a.ascii), style: sumSt},
					))
				}
			}
		} else {
			rows = append(rows, a.renderToolBodyRows(it, w)...)
		}
	case core.ItemSystem:
		pfx := "· "
		if a.ascii {
			pfx = "* "
		}
		wrap(it.Text, pfx, a.styles.Muted)
	case core.ItemError:
		pfx := "✗ "
		if a.ascii {
			pfx = "! "
		}
		for _, line := range wrapWordText(it.Text, max(1, w-displayWidth(pfx))) {
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: pfx, style: a.styles.Danger.Bold(true)},
				styledRun{text: line, style: a.styles.Base}))
		}
	}
	return rows
}

func (a *App) renderThinkingRows(it core.TranscriptItem, w int, thinkMode, dur string, state *streamingThinkingState) []renderedLine {
	bar := "    ┆ "
	if a.ascii {
		bar = "    | "
	}
	dimSt := a.processDimStyle()
	rows := []renderedLine{a.renderThinkingHeaderLine(it, w, dur)}
	if !it.Collapsed && strings.TrimSpace(it.Text) != "" {
		bodyLines := wrapThinkingIncremental(it.Text, max(1, w-displayWidth(bar)), state)
		// During live streaming in stream_collapse mode (unless manually expanded),
		// keep a compact 6-line tail window so long chains don't flood the viewport.
		if !it.Finished && !it.Manual && thinkMode == config.ThinkingDisplayStreamCollapse && len(bodyLines) > thinkingStreamPreviewLines {
			hiddenCount := len(bodyLines) - thinkingStreamPreviewLines
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			rows = append(rows, newRunsLine(dimSt, false,
				styledRun{text: bar, style: a.styles.Border.Dim(true)},
				styledRun{text: fmt.Sprintf("%s +%d earlier lines", ellipsis, hiddenCount), style: dimSt},
			))
			bodyLines = bodyLines[hiddenCount:]
		}
		bodySt := dimSt.Italic(true)
		for _, bl := range bodyLines {
			rows = append(rows, newRunsLine(bodySt, false,
				styledRun{text: bar, style: a.styles.Border.Dim(true)},
				styledRun{text: bl, style: bodySt},
			))
		}
	}
	return rows
}

func (a *App) renderToolHeaderLine(prefix, title, inlineSummary, dur string, w int, st tcell.Style) renderedLine {
	baseTitle := title
	addedStat, removedStat := "", ""
	if m := toolDiffStatRe.FindStringSubmatch(title); len(m) == 4 {
		baseTitle = m[1]
		addedStat = m[2]
		removedStat = m[3]
	}
	statText := ""
	if addedStat != "" {
		statText = "  " + addedStat + " " + removedStat
	}
	sumText := ""
	if inlineSummary != "" {
		cand := a.dotSep() + inlineSummary
		if displayWidth(prefix)+displayWidth(statText)+displayWidth(dur)+displayWidth(cand)+12 <= w {
			sumText = cand
		}
	}
	avail := max(1, w-displayWidth(prefix)-displayWidth(statText)-displayWidth(sumText)-displayWidth(dur))

	runs := []styledRun{{text: prefix, style: st}}
	isFailed := st.GetForeground() == a.palette.Danger && !a.palette.NoColor
	verbSt := a.styles.Muted
	if isFailed || (a.palette.NoColor && strings.Contains(prefix, "!")) {
		verbSt = a.styles.Base.Bold(true)
	}
	// Quiet muted verb for normal process rows; bold neutral verb on failures so errors stand out.
	if verb, target, ok := strings.Cut(baseTitle, " "); ok && target != "" && displayWidth(verb)+1 < avail {
		verbAvail := displayWidth(verb) + 1
		targetAvail := max(1, avail-verbAvail)
		fittedTarget := fitMiddlePath(target, targetAvail, a.ascii)
		targetSt := a.styles.Muted
		if !a.palette.NoColor {
			targetSt = a.styles.Base.Foreground(a.palette.InlineCodeFG)
		} else if isFailed {
			targetSt = a.styles.Base
		}
		runs = append(runs,
			styledRun{text: verb + " ", style: verbSt},
			styledRun{text: fittedTarget, style: targetSt},
		)
	} else {
		runs = append(runs, styledRun{text: fitLabelASCII(baseTitle, avail, a.ascii), style: verbSt})
	}
	if addedStat != "" {
		runs = append(runs,
			styledRun{text: "  " + addedStat, style: a.styles.Success.Bold(true)},
			styledRun{text: " " + removedStat, style: a.styles.Danger.Bold(true)},
		)
	}
	quietSt := a.processDimStyle()
	if sumText != "" {
		runs = append(runs, styledRun{text: sumText, style: quietSt})
	}
	if dur != "" {
		runs = append(runs, styledRun{text: dur, style: quietSt})
	}
	return newRunsLine(a.styles.Base, false, runs...)
}

// Only the change marker needs color, even when the line wraps.
func (a *App) agentDiffRuns(line string, base tcell.Style) []styledRun {
	if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
		return []styledRun{{text: line, style: base}}
	}
	marker := a.styles.Success
	if line[0] == '-' {
		marker = a.styles.Danger
	}
	return []styledRun{
		{text: line[:1], style: marker.Background(base.GetBackground()).Bold(true)},
		{text: line[1:], style: base},
	}
}

type toolBodyEntry struct {
	runs []styledRun
	base tcell.Style
}

func redundantArgKeys(toolName string, isDiff bool) map[string]bool {
	switch toolName {
	case "Edit", "MultiEdit", "Write":
		keys := map[string]bool{"file_path": true, "path": true, "content": true}
		if isDiff || toolName == "Edit" || toolName == "MultiEdit" {
			keys["old_string"] = true
			keys["new_string"] = true
			keys["edits"] = true
		}
		return keys
	case "Bash", "Exec", "PowerShell":
		return map[string]bool{"command": true, "program": true, "args": true, "script": true}
	case "Read", "FileInfo", "ListDir", "Outline":
		return map[string]bool{"file_path": true, "path": true}
	case "ReadMany":
		return map[string]bool{"files": true, "paths": true}
	case "Grep", "Glob":
		return map[string]bool{"pattern": true}
	}
	return nil
}

func (a *App) renderInlineDiffRows(rawLines []string, w int) []renderedLine {
	firstConn, contConn := "    ⎿ ", "      "
	if a.ascii {
		firstConn, contConn = "    `- ", "       "
	}
	connW := displayWidth(firstConn)
	contentW := max(6, w-connW)

	type parsedDiffRow struct {
		kind    byte // 'f' file header, 's' hunk separator, 'c' context, '+' add, '-' del, 'n' notice
		oldLine int
		newLine int
		text    string
	}

	var parsed []parsedDiffRow
	oldCur, newCur := 0, 0
	maxNum := 0
	seenHunk := false

	for _, raw := range rawLines {
		if m := diffHunkHdrRe.FindStringSubmatch(raw); len(m) == 5 {
			oStart, _ := strconv.Atoi(m[1])
			nStart, _ := strconv.Atoi(m[3])
			oldCur, newCur = oStart, nStart
			if oldCur > maxNum {
				maxNum = oldCur
			}
			if newCur > maxNum {
				maxNum = newCur
			}
			if seenHunk {
				sep := "···"
				if a.ascii {
					sep = "..."
				}
				parsed = append(parsed, parsedDiffRow{kind: 's', text: sep})
			}
			seenHunk = true
			continue
		}
		if strings.HasPrefix(raw, "--- ") {
			continue
		}
		if strings.HasPrefix(raw, "+++ ") {
			lbl := strings.TrimSpace(strings.TrimPrefix(raw, "+++ "))
			lbl = strings.TrimPrefix(lbl, "b/")
			if lbl != "" && lbl != "/dev/null" {
				parsed = append(parsed, parsedDiffRow{kind: 'f', text: lbl})
			}
			continue
		}
		if strings.HasPrefix(raw, "... (+") || strings.HasPrefix(raw, "… +") {
			parsed = append(parsed, parsedDiffRow{kind: 'n', text: raw})
			continue
		}
		if strings.HasPrefix(raw, "-") {
			ln := 0
			if seenHunk {
				ln = oldCur
				oldCur++
			}
			if ln > maxNum {
				maxNum = ln
			}
			parsed = append(parsed, parsedDiffRow{kind: '-', oldLine: ln, text: expandTabs(raw[1:], 2)})
			continue
		}
		if strings.HasPrefix(raw, "+") {
			ln := 0
			if seenHunk {
				ln = newCur
				newCur++
			}
			if ln > maxNum {
				maxNum = ln
			}
			parsed = append(parsed, parsedDiffRow{kind: '+', newLine: ln, text: expandTabs(raw[1:], 2)})
			continue
		}
		txt := raw
		if strings.HasPrefix(raw, " ") {
			txt = raw[1:]
		}
		ln := 0
		if seenHunk {
			ln = newCur
			if ln <= 0 {
				ln = oldCur
			}
			if oldCur > 0 {
				oldCur++
			}
			if newCur > 0 {
				newCur++
			}
		}
		if ln > maxNum {
			maxNum = ln
		}
		parsed = append(parsed, parsedDiffRow{kind: 'c', oldLine: ln, newLine: ln, text: expandTabs(txt, 2)})
	}

	omitted := 0
	if len(parsed) > toolDetailMaxPreviewLines {
		omitted = len(parsed) - toolDetailHeadLines - toolDetailTailLines
		trimmed := make([]parsedDiffRow, 0, toolDetailHeadLines+1+toolDetailTailLines)
		trimmed = append(trimmed, parsed[:toolDetailHeadLines]...)
		ellipsis := "…"
		if a.ascii {
			ellipsis = "..."
		}
		trimmed = append(trimmed, parsedDiffRow{
			kind: 'n',
			text: fmt.Sprintf("%s +%d more lines (press y in Scroll mode to copy full output)", ellipsis, omitted),
		})
		trimmed = append(trimmed, parsed[len(parsed)-toolDetailTailLines:]...)
		parsed = trimmed
	}

	numW := max(2, len(strconv.Itoa(max(1, maxNum))))
	gutterW := numW + 1 // "<num> "
	codeAvail := max(4, contentW-gutterW-2)

	addLineSt := a.styles.Base
	delLineSt := a.styles.Base
	addSignSt := a.styles.Success.Bold(true)
	delSignSt := a.styles.Danger.Bold(true)
	addNumSt := a.styles.Muted
	delNumSt := a.styles.Muted
	if !a.palette.NoColor {
		addLineSt = tcell.StyleDefault.Background(a.palette.DiffAddBG).Foreground(a.palette.DiffAddFG)
		delLineSt = tcell.StyleDefault.Background(a.palette.DiffDelBG).Foreground(a.palette.DiffDelFG)
		addSignSt = addLineSt.Foreground(a.palette.Success).Bold(true)
		delSignSt = delLineSt.Foreground(a.palette.Danger).Bold(true)
		addNumSt = addLineSt.Foreground(a.palette.Disabled)
		delNumSt = delLineSt.Foreground(a.palette.Disabled)
	}

	rows := make([]renderedLine, 0, len(parsed))
	for i, pr := range parsed {
		conn := contConn
		if i == 0 {
			conn = firstConn
		}
		switch pr.kind {
		case 'f':
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: conn, style: a.styles.Border},
				styledRun{text: fitMiddlePath(pr.text, contentW, a.ascii), style: a.styles.Muted.Bold(true)},
			))
		case 's', 'n':
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: conn, style: a.styles.Border},
				styledRun{text: fitLabelASCII(pr.text, contentW, a.ascii), style: a.styles.Muted},
			))
		case '+', '-':
			isAdd := pr.kind == '+'
			lineSt, signSt, numSt := delLineSt, delSignSt, delNumSt
			sign := "- "
			ln := pr.oldLine
			if isAdd {
				lineSt, signSt, numSt = addLineSt, addSignSt, addNumSt
				sign = "+ "
				ln = pr.newLine
			}
			wrapped := wrapText(pr.text, codeAvail)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for wIdx, seg := range wrapped {
				rowConn := contConn
				if i == 0 && wIdx == 0 {
					rowConn = firstConn
				}
				gutter := strings.Repeat(" ", gutterW)
				rowSign := "  "
				if wIdx == 0 {
					if ln > 0 {
						gutter = fmt.Sprintf("%*d ", numW, ln)
					}
					rowSign = sign
				}
				pad := max(0, codeAvail-displayWidth(seg))
				if a.palette.NoColor || lineSt.GetBackground() == a.palette.BG {
					pad = 0
				}
				rows = append(rows, newRunsLine(a.styles.Base, false,
					styledRun{text: rowConn, style: a.styles.Border},
					styledRun{text: gutter, style: numSt},
					styledRun{text: rowSign, style: signSt},
					styledRun{text: seg + strings.Repeat(" ", pad), style: lineSt},
				))
			}
		default:
			wrapped := wrapText(pr.text, codeAvail)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for wIdx, seg := range wrapped {
				rowConn := contConn
				if i == 0 && wIdx == 0 {
					rowConn = firstConn
				}
				gutter := strings.Repeat(" ", gutterW)
				if wIdx == 0 && pr.newLine > 0 {
					gutter = fmt.Sprintf("%*d ", numW, pr.newLine)
				}
				rows = append(rows, newRunsLine(a.styles.Base, false,
					styledRun{text: rowConn, style: a.styles.Border},
					styledRun{text: gutter, style: a.styles.Muted},
					styledRun{text: "  ", style: a.styles.Muted},
					styledRun{text: seg, style: a.styles.Muted},
				))
			}
		}
	}
	return rows
}

func (a *App) renderToolBodyRows(it core.TranscriptItem, w int) []renderedLine {
	firstConn, contConn := "    ⎿ ", "      "
	railMid, railEnd := "    │ ", "    ╰ "
	if a.ascii {
		firstConn, contConn = "    `- ", "       "
		railMid, railEnd = "    | ", "    `- "
	}
	bodyW := max(4, w-displayWidth(firstConn))

	var entries []toolBodyEntry

	if it.Args != "" && (it.ToolStatus != "running" || it.Manual) {
		for _, argLine := range a.formatToolArgsFiltered(it.ToolName, it.Args, it.IsDiff, bodyW) {
			entries = append(entries, argLine)
		}
	}

	if detail := strings.TrimSpace(it.Detail); detail != "" {
		rawLines := strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n")
		isDiff := it.IsDiff || hasUnifiedDiffHunk(rawLines)
		if len(entries) == 0 && isDiff {
			return a.renderInlineDiffRows(rawLines, w)
		}
		if isDiff {
			rows := make([]renderedLine, 0, len(entries)+len(rawLines))
			for i, ent := range entries {
				pfx := contConn
				if i == 0 {
					pfx = firstConn
				}
				full := make([]styledRun, 0, 1+len(ent.runs))
				full = append(full, styledRun{text: pfx, style: a.styles.Border})
				full = append(full, ent.runs...)
				rows = append(rows, newRunsLine(a.styles.Base, false, full...))
			}
			diffRows := a.renderInlineDiffRows(rawLines, w)
			// Switch row 0 of diff to continuation indent since args already used ⎿.
			if len(diffRows) > 0 && len(diffRows[0].runs) > 0 && diffRows[0].runs[0].text == firstConn {
				diffRows[0].runs[0].text = contConn
				diffRows[0] = newRunsLine(diffRows[0].style, diffRows[0].fill, diffRows[0].runs...)
			}
			return append(rows, diffRows...)
		}

		// Live running Bash/Exec keeps a compact 6-line tail window.
		if it.ToolStatus == "running" && !it.Manual && len(rawLines) > thinkingStreamPreviewLines {
			hidden := len(rawLines) - thinkingStreamPreviewLines
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			entries = append(entries, toolBodyEntry{
				runs: []styledRun{{text: fmt.Sprintf("%s +%d earlier lines", ellipsis, hidden), style: a.styles.Muted}},
				base: a.styles.Muted,
			})
			rawLines = rawLines[hidden:]
		}

		omitted := 0
		if len(rawLines) > toolDetailMaxPreviewLines {
			omitted = len(rawLines) - toolDetailHeadLines - toolDetailTailLines
			trimmed := make([]string, 0, toolDetailHeadLines+1+toolDetailTailLines)
			trimmed = append(trimmed, rawLines[:toolDetailHeadLines]...)
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			trimmed = append(trimmed, fmt.Sprintf("%s +%d more lines (press y in Scroll mode to copy full output)", ellipsis, omitted))
			trimmed = append(trimmed, rawLines[len(rawLines)-toolDetailTailLines:]...)
			rawLines = trimmed
		}
		for idx, raw := range rawLines {
			if omitted > 0 && idx == toolDetailHeadLines {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: fitLabel(raw, bodyW), style: a.styles.Muted}},
					base: a.styles.Muted,
				})
				continue
			}
			lineSt := a.styles.Muted
			if it.ToolStatus == "failed" {
				lineSt = a.styles.Base
			}
			for _, wl := range wrapWordText(raw, bodyW) {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: wl, style: lineSt}},
					base: lineSt,
				})
			}
		}
	}

	if len(entries) == 0 {
		return nil
	}
	useRail := len(entries) > 8
	rows := make([]renderedLine, 0, len(entries))
	for i, ent := range entries {
		rail := contConn
		if useRail {
			rail = railMid
			if i == len(entries)-1 {
				rail = railEnd
			}
		} else if i == 0 {
			rail = firstConn
		}
		full := make([]styledRun, 0, 1+len(ent.runs))
		full = append(full, styledRun{text: rail, style: a.styles.Border})
		full = append(full, ent.runs...)
		rows = append(rows, newRunsLine(a.styles.Base, false, full...))
	}
	return rows
}

func hasUnifiedDiffHunk(lines []string) bool {
	for _, l := range lines {
		if diffHunkHdrRe.MatchString(l) {
			return true
		}
	}
	return false
}

func (a *App) formatToolArgsFiltered(toolName, raw string, isDiff bool, bodyW int) []toolBodyEntry {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	skip := redundantArgKeys(toolName, isDiff)
	var obj map[string]any
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &obj) == nil && len(obj) > 0 {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			if skip[k] {
				continue
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			return nil
		}
		sort.Strings(keys)
		var out []toolBodyEntry
		for _, k := range keys {
			val := formatCompactJSONValue(obj[k], 160, a.ascii)
			keyPart := k + ": "
			keyW := displayWidth(keyPart)
			valLines := wrapWordText(val, max(4, bodyW-keyW))
			for idx, vl := range valLines {
				if idx == 0 {
					out = append(out, toolBodyEntry{
						runs: []styledRun{
							{text: keyPart, style: a.styles.Base},
							{text: vl, style: a.styles.Muted},
						},
						base: a.styles.Muted,
					})
				} else {
					out = append(out, toolBodyEntry{
						runs: []styledRun{
							{text: strings.Repeat(" ", keyW) + vl, style: a.styles.Muted},
						},
						base: a.styles.Muted,
					})
				}
			}
		}
		return out
	}
	var out []toolBodyEntry
	for _, wl := range wrapWordText(trimmed, bodyW) {
		out = append(out, toolBodyEntry{
			runs: []styledRun{{text: wl, style: a.styles.Muted}},
			base: a.styles.Muted,
		})
	}
	return out
}

func formatCompactJSONValue(v any, maxChars int, ascii bool) string {
	nlMark, ell := "↵", "…"
	if ascii {
		nlMark, ell = "\\n", "..."
	}
	switch tv := v.(type) {
	case string:
		s := strings.ReplaceAll(strings.ReplaceAll(tv, "\r\n", "\n"), "\n", nlMark)
		if len([]rune(s)) > maxChars {
			return string([]rune(s)[:maxChars]) + ell
		}
		return s
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		s := string(b)
		if len([]rune(s)) > maxChars {
			return string([]rune(s)[:maxChars]) + ell
		}
		return s
	}
}
