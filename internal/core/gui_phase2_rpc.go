package core

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/review"
	"dodo/internal/syntax"
)

func (m *WorkspaceManager) resolveGUIWorkspace(wsID int) (*Workspace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if wsID > 0 {
		for _, ws := range m.workspaces {
			if ws.ID == wsID {
				return ws, nil
			}
		}
		return nil, notFoundControl(fmt.Sprintf("workspace w%d not found", wsID))
	}
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return nil, notFoundControl("no active workspace")
	}
	return ws, nil
}

func (m *WorkspaceManager) resolveGUIFilesController(wsID int, paneUID string) (*Workspace, *FilesController, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if strings.TrimSpace(paneUID) != "" {
		ws, p, err := m.resolveTargetLocked(paneUID)
		if err == nil && ws != nil {
			if p != nil && p.Files != nil {
				return ws, p.Files, nil
			}
			if ws.Files != nil {
				return ws, ws.Files, nil
			}
		}
	}
	var ws *Workspace
	if wsID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
		}
	} else {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		return nil, nil, notFoundControl("workspace not found")
	}
	if ws.Files == nil {
		return nil, nil, notFoundControl("files controller unavailable")
	}
	return ws, ws.Files, nil
}

// --- Diff Review & Git Workbench ---

func buildGUIDiffSnapshot(ws *Workspace) daemon.GUIDiffSnapshotResponse {
	resp := daemon.GUIDiffSnapshotResponse{
		WorkspaceID: ws.ID,
		Root:        ws.Root,
		Branch:      ws.Branch,
		Issues:      make([]daemon.GUIDiffIssueDTO, 0),
		Files:       make([]daemon.GUIDiffFileDTO, 0),
	}
	if ws.Review == nil {
		return resp
	}
	st := ws.Review.GitStatus()
	if st.Branch != "" {
		resp.Branch = st.Branch
	}
	resp.Ahead = st.Ahead
	resp.Behind = st.Behind
	resp.Detached = st.Detached
	resp.Reloading = ws.Review.Reloading()

	sum := ws.Review.Summary()
	resp.Summary = daemon.GUIDiffSummaryDTO{
		PendingFiles: sum.PendingFiles,
		PendingHunks: sum.PendingHunks,
		Added:        sum.Added,
		Removed:      sum.Removed,
	}

	issues := ws.Review.Issues()
	resp.Issues = make([]daemon.GUIDiffIssueDTO, 0, len(issues))
	for _, iss := range issues {
		resp.Issues = append(resp.Issues, daemon.GUIDiffIssueDTO{
			Path:   iss.Path,
			Reason: iss.Reason,
		})
	}

	files := ws.Review.Files()
	resp.Files = make([]daemon.GUIDiffFileDTO, 0, len(files))
	for _, f := range files {
		if f == nil {
			continue
		}
		resp.Files = append(resp.Files, reviewFileToDTO(f))
	}
	return resp
}

func reviewFileToDTO(f *review.File) daemon.GUIDiffFileDTO {
	hunks := make([]daemon.GUIDiffHunkDTO, 0, len(f.Hunks))
	for hi, h := range f.Hunks {
		rows := make([]daemon.GUIDiffRowDTO, 0, len(h.Rows))
		for _, r := range h.Rows {
			oldSpans := make([]daemon.GUIDiffSpanDTO, 0, len(r.OldSpans))
			for _, sp := range r.OldSpans {
				oldSpans = append(oldSpans, daemon.GUIDiffSpanDTO{Start: sp.Start, End: sp.End})
			}
			newSpans := make([]daemon.GUIDiffSpanDTO, 0, len(r.NewSpans))
			for _, sp := range r.NewSpans {
				newSpans = append(newSpans, daemon.GUIDiffSpanDTO{Start: sp.Start, End: sp.End})
			}
			rows = append(rows, daemon.GUIDiffRowDTO{
				OldLine:  r.OldLine,
				NewLine:  r.NewLine,
				OldNum:   r.OldNum,
				NewNum:   r.NewNum,
				Removed:  r.Removed,
				Added:    r.Added,
				OldSpans: oldSpans,
				NewSpans: newSpans,
			})
		}
		hunks = append(hunks, daemon.GUIDiffHunkDTO{
			ID:            h.ID,
			Index:         hi,
			BaseStartLine: h.BaseStartLine,
			BaseLineCount: h.BaseLineCount,
			CurrStartLine: h.CurrStartLine,
			CurrLineCount: h.CurrLineCount,
			Added:         h.Added,
			Removed:       h.Removed,
			Rows:          rows,
		})
	}
	return daemon.GUIDiffFileDTO{
		AbsPath:          f.AbsPath,
		RelPath:          f.RelPath,
		Rev:              f.Rev,
		Source:           string(f.Source),
		AgentName:        f.AgentName,
		BaseExists:       f.BaseExists,
		CurrExists:       f.CurrExists,
		Binary:           f.Binary,
		TooLarge:         f.TooLarge,
		ExternalConflict: f.ExternalConflict,
		Added:            f.Added,
		Removed:          f.Removed,
		CanUndo:          f.CanUndoAccept(),
		Hunks:            hunks,
	}
}

func (m *WorkspaceManager) guiDiffSnapshot(ctx context.Context, req daemon.GUIDiffSnapshotRequest) (daemon.GUIDiffSnapshotResponse, error) {
	ws, err := m.resolveGUIWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.GUIDiffSnapshotResponse{}, err
	}
	if ws.Review != nil && (req.Refresh || (len(ws.Review.Files()) == 0 && ws.Review.GitStatus().Branch == "")) {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = ws.Review.RefreshFromGit(rctx)
		cancel()
	}
	return buildGUIDiffSnapshot(ws), nil
}

func (m *WorkspaceManager) guiDiffAction(ctx context.Context, req daemon.GUIDiffActionRequest) (daemon.GUIDiffSnapshotResponse, error) {
	ws, err := m.resolveGUIWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.GUIDiffSnapshotResponse{}, err
	}
	if ws.Review == nil {
		return daemon.GUIDiffSnapshotResponse{}, invalidControl("review controller unavailable")
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "refresh":
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = ws.Review.RefreshFromGit(rctx)
		cancel()
	case "accept_hunk":
		if strings.TrimSpace(req.AbsPath) == "" {
			return daemon.GUIDiffSnapshotResponse{}, invalidControl("absPath is required")
		}
		_, err = ws.Review.AcceptHunkByPath(req.AbsPath, req.ExpectedRev, req.HunkIdx)
	case "reject_hunk":
		if strings.TrimSpace(req.AbsPath) == "" {
			return daemon.GUIDiffSnapshotResponse{}, invalidControl("absPath is required")
		}
		err = ws.Review.RejectHunkByPath(req.AbsPath, req.ExpectedRev, req.HunkIdx)
	case "accept_file":
		if strings.TrimSpace(req.AbsPath) == "" {
			return daemon.GUIDiffSnapshotResponse{}, invalidControl("absPath is required")
		}
		_, err = ws.Review.AcceptFileByPath(req.AbsPath, req.ExpectedRev)
	case "reject_file":
		if strings.TrimSpace(req.AbsPath) == "" {
			return daemon.GUIDiffSnapshotResponse{}, invalidControl("absPath is required")
		}
		err = ws.Review.RejectFileByPath(req.AbsPath, req.ExpectedRev)
	case "undo_accept":
		if strings.TrimSpace(req.AbsPath) == "" {
			return daemon.GUIDiffSnapshotResponse{}, invalidControl("absPath is required")
		}
		_, err = ws.Review.UndoAcceptByPath(req.AbsPath, req.ExpectedRev)
	case "accept_all":
		for _, f := range ws.Review.Files() {
			if f == nil || !f.Pending() {
				continue
			}
			if _, aerr := ws.Review.AcceptFileByPath(f.AbsPath, f.Rev); aerr != nil {
				err = aerr
				break
			}
		}
	case "reject_all":
		for _, f := range ws.Review.Files() {
			if f == nil || !f.Pending() {
				continue
			}
			if rerr := ws.Review.RejectFileByPath(f.AbsPath, f.Rev); rerr != nil {
				err = rerr
				break
			}
		}
	default:
		return daemon.GUIDiffSnapshotResponse{}, invalidControl("unknown diff op: " + req.Op)
	}
	if err != nil {
		return daemon.GUIDiffSnapshotResponse{}, invalidControl(err.Error())
	}
	m.publishEvent(daemon.MuxEvent{Type: "diff.updated", WorkspaceID: ws.ID})
	return buildGUIDiffSnapshot(ws), nil
}

func (m *WorkspaceManager) guiGit(ctx context.Context, req daemon.GUIGitRequest) (daemon.GUIGitResponse, error) {
	ws, err := m.resolveGUIWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.GUIGitResponse{}, err
	}
	resp := daemon.GUIGitResponse{
		OK:       true,
		Branch:   ws.Branch,
		Branches: make([]daemon.GUIGitBranchDTO, 0),
		Commits:  make([]daemon.GUIGitCommitDTO, 0),
	}
	if m.backend == nil {
		return resp, nil
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	gctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	switch op {
	case "branches", "":
		branches, err := m.backend.GitBranches(gctx, ws.Root)
		if err != nil {
			return daemon.GUIGitResponse{}, invalidControl(err.Error())
		}
		for _, b := range branches {
			if b.Current {
				resp.Branch = b.Name
			}
			resp.Branches = append(resp.Branches, daemon.GUIGitBranchDTO{
				Name:     b.Name,
				Ref:      b.Ref,
				Upstream: b.Upstream,
				Hash:     b.Hash,
				Subject:  b.Subject,
				Worktree: b.Worktree,
				Current:  b.Current,
				Remote:   b.Remote,
			})
		}
		return resp, nil

	case "switch_branch":
		target := strings.TrimSpace(req.Branch)
		if target == "" {
			return daemon.GUIGitResponse{}, invalidControl("branch name is required")
		}
		if ws.Review != nil {
			ws.Review.BeginRebase()
		}
		swErr := m.backend.GitSwitchBranch(gctx, ws.Root, target)
		if ws.Review != nil {
			_ = ws.Review.EndRebase(gctx, swErr == nil)
		}
		if swErr != nil {
			return daemon.GUIGitResponse{}, invalidControl(swErr.Error())
		}
		m.mu.Lock()
		ws.Branch = target
		m.mu.Unlock()
		resp.Branch = target
		m.publishEvent(daemon.MuxEvent{Type: "diff.updated", WorkspaceID: ws.ID})
		m.emitChange()
		return resp, nil

	case "log":
		limit := req.Limit
		if limit <= 0 {
			limit = 40
		}
		if limit > 200 {
			limit = 200
		}
		revs, err := m.backend.GitLog(gctx, ws.Root, "", limit)
		if err != nil {
			return daemon.GUIGitResponse{}, invalidControl(err.Error())
		}
		for _, rv := range revs {
			short := rv.Hash
			if len(short) > 7 {
				short = short[:7]
			}
			resp.Commits = append(resp.Commits, daemon.GUIGitCommitDTO{
				Hash:    rv.Hash,
				Short:   short,
				Author:  rv.Author,
				Age:     rv.Age,
				Date:    rv.Date,
				Refs:    rv.Refs,
				Subject: rv.Subject,
			})
		}
		return resp, nil

	default:
		return daemon.GUIGitResponse{}, invalidControl("unknown git op: " + req.Op)
	}
}

// --- Files Viewer & Quick Open ---

func (m *WorkspaceManager) guiFilesTree(ctx context.Context, req daemon.GUIFilesTreeRequest) (daemon.GUIFilesTreeResponse, error) {
	ws, fc, err := m.resolveGUIFilesController(req.WorkspaceID, req.PaneUID)
	if err != nil {
		return daemon.GUIFilesTreeResponse{}, err
	}
	fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if strings.TrimSpace(req.TogglePath) != "" {
		fc.ToggleDir(fctx, req.TogglePath)
	}
	if req.Refresh || fc.TreeRev() == 0 {
		if err := fc.RefreshTree(fctx); err != nil {
			return daemon.GUIFilesTreeResponse{}, invalidControl(err.Error())
		}
	}
	rows, truncated, rev := fc.TreeRowsWithRev(req.Filter)
	out := make([]daemon.GUIFilesTreeRowDTO, 0, len(rows))
	for _, r := range rows {
		rel := r.Path
		if relP, relErr := filepath.Rel(ws.Root, r.Path); relErr == nil && !strings.HasPrefix(relP, "..") {
			rel = filepath.ToSlash(relP)
		} else {
			rel = filepath.ToSlash(r.Path)
		}
		name := r.Name
		if strings.TrimSpace(req.Filter) != "" {
			name = rel
		}
		out = append(out, daemon.GUIFilesTreeRowDTO{
			Path:     r.Path,
			RelPath:  rel,
			Name:     name,
			Depth:    r.Depth,
			Dir:      r.Dir,
			Expanded: r.Expanded,
		})
	}
	return daemon.GUIFilesTreeResponse{
		Root:          ws.Root,
		Rev:           rev,
		Truncated:     truncated,
		Rows:          out,
		AllFilesCount: len(fc.AllFiles()),
	}, nil
}

func syntaxTokenString(tok syntax.TokenKind) string {
	switch tok {
	case syntax.TokenComment:
		return "comment"
	case syntax.TokenKeyword:
		return "keyword"
	case syntax.TokenString:
		return "string"
	case syntax.TokenNumber:
		return "number"
	case syntax.TokenFunction:
		return "function"
	case syntax.TokenType:
		return "type"
	case syntax.TokenDecorator:
		return "decorator"
	case syntax.TokenOperator:
		return "operator"
	default:
		return "plain"
	}
}

func (m *WorkspaceManager) guiFilesRead(ctx context.Context, req daemon.GUIFilesReadRequest) (daemon.GUIFilesReadResponse, error) {
	_, fc, err := m.resolveGUIFilesController(req.WorkspaceID, req.PaneUID)
	if err != nil {
		return daemon.GUIFilesReadResponse{}, err
	}
	if strings.TrimSpace(req.Path) != "" {
		fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = fc.OpenFile(fctx, req.Path)
		cancel()
	}
	snap := fc.Snapshot()
	lines := make([]string, len(snap.Lines))
	copy(lines, snap.Lines)
	lineSpans := make([][]daemon.GUISyntaxSpanDTO, len(snap.LineSpans))
	for i, spans := range snap.LineSpans {
		dst := make([]daemon.GUISyntaxSpanDTO, 0, len(spans))
		for _, sp := range spans {
			if sp.Token == syntax.TokenPlain || sp.End <= sp.Start {
				continue
			}
			dst = append(dst, daemon.GUISyntaxSpanDTO{
				Start: sp.Start,
				End:   sp.End,
				Token: syntaxTokenString(sp.Token),
			})
		}
		lineSpans[i] = dst
	}
	return daemon.GUIFilesReadResponse{
		AbsPath:   snap.AbsPath,
		RelPath:   snap.RelPath,
		Lines:     lines,
		LineSpans: lineSpans,
		Truncated: snap.Truncated,
		Binary:    snap.Binary,
		LoadErr:   snap.LoadErr,
	}, nil
}

func (m *WorkspaceManager) guiFilesSearch(ctx context.Context, req daemon.GUIFilesSearchRequest) (daemon.GUIFilesSearchResponse, error) {
	ws, fc, err := m.resolveGUIFilesController(req.WorkspaceID, "")
	if err != nil {
		return daemon.GUIFilesSearchResponse{}, err
	}
	all := fc.AllFiles()
	if len(all) == 0 {
		fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = fc.RefreshFileIndex(fctx)
		cancel()
		all = fc.AllFiles()
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 60
	}
	if limit > 300 {
		limit = 300
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(req.Query)))
	type scoredFile struct {
		path  string
		score int
	}
	var hits []scoredFile
	for _, rawPath := range all {
		rel := rawPath
		if filepath.IsAbs(rawPath) {
			if r, relErr := filepath.Rel(ws.Root, rawPath); relErr == nil && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			} else {
				rel = filepath.ToSlash(rawPath)
			}
		} else {
			rel = filepath.ToSlash(rawPath)
		}
		lower := strings.ToLower(rel)
		if len(terms) > 0 {
			ok := true
			for _, t := range terms {
				if !strings.Contains(lower, t) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		score := len(rel)
		if len(terms) > 0 {
			base := strings.ToLower(filepath.Base(rel))
			if strings.HasPrefix(base, terms[0]) {
				score -= 200
			} else if strings.Contains(base, terms[0]) {
				score -= 100
			}
		}
		hits = append(hits, scoredFile{path: rel, score: score})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		return hits[i].path < hits[j].path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.path)
	}
	return daemon.GUIFilesSearchResponse{
		Root:  ws.Root,
		Files: out,
	}, nil
}

// --- Group Pane Selection ---

func (m *WorkspaceManager) guiGroupSetPane(req daemon.GUIGroupSetPaneRequest) (daemon.MuxOKResponse, error) {
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	if strings.TrimSpace(req.Target) != "" {
		var err error
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxOKResponse{}, notFoundControl("no active workspace")
		}
	}
	if p == nil || p.Kind != PaneGroup || req.Open {
		p = m.openKindLocked(ws, PaneGroup)
	} else {
		m.focusPaneLocked(ws, p)
	}
	p.GroupID = strings.TrimSpace(req.GroupID)
	wsID, paneID, paneUID, paneRef := ws.ID, p.ID, p.UID, p.ScopeRef(ws.ID)
	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "group.updated", WorkspaceID: wsID, TabID: tabID, PaneID: paneID, PaneUID: paneUID, GroupID: req.GroupID})
	m.emitChange()
	return daemon.MuxOKResponse{
		OK:          true,
		WorkspaceID: wsID,
		TabID:       tabID,
		PaneID:      paneID,
		PaneUID:     paneUID,
		PaneRef:     paneRef,
	}, nil
}
