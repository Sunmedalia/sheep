import React, { useCallback, useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Columns2,
  Copy,
  ExternalLink,
  GitBranch,
  GitCommitHorizontal,
  MessageSquarePlus,
  RefreshCw,
  Rows2,
  Undo2,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import type {
  GUIDiffFileDTO,
  GUIDiffSnapshotResponse,
  GUIGitBranchDTO,
  GUIGitCommitDTO,
  GUIGitResponse,
  GUIPaneInfo,
} from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { EmptyState } from '../shared/EmptyState'
import { FileTypeIcon } from '../shared/FileTypeIcon'
import { ResizableSplit } from '../shared/ResizableSplit'
import { WordDiffLine } from '../shared/SyntaxLine'

function DiffBars({ added, removed }: { added: number; removed: number }) {
  const total = added + removed
  const boxes = 5
  const addCount = total === 0 ? 0 : Math.min(boxes, Math.max(added > 0 ? 1 : 0, Math.round((added / total) * boxes)))
  const delCount = total === 0 ? 0 : Math.min(boxes - addCount, Math.max(removed > 0 ? 1 : 0, Math.round((removed / total) * boxes)))
  return (
    <span className="inline-flex items-center gap-[2px] shrink-0" aria-hidden="true">
      {Array.from({ length: boxes }).map((_, i) => (
        <span
          key={i}
          className="w-[4.5px] h-[4.5px] rounded-[1px]"
          style={{
            background:
              i < addCount
                ? 'var(--success)'
                : i < addCount + delCount
                  ? 'var(--danger)'
                  : 'color-mix(in srgb, var(--muted) 26%, transparent)',
          }}
        />
      ))}
    </span>
  )
}

type SubTab = 'diff' | 'branches' | 'history'
type ViewMode = 'unified' | 'split'

function normalizeDiffSnapshot(res: GUIDiffSnapshotResponse): GUIDiffSnapshotResponse {
  const files = res.files || []
  return {
    ...res,
    issues: res.issues || [],
    files: files.map((f) => ({
      ...f,
      hunks: (f.hunks || []).map((h) => ({
        ...h,
        rows: (h.rows || []).map((r) => ({
          ...r,
          oldSpans: r.oldSpans || [],
          newSpans: r.newSpans || [],
        })),
      })),
    })),
  }
}

export const DiffPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    diffRevision,
    diffTargetPath,
    clearDiffTargetPath,
    insertCitation,
    openFileInPane,
    openContextMenu,
    requestConfirm,
    toast,
    refreshSnapshot,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    diffRevision: s.diffRevision,
    diffTargetPath: s.diffTargetPath,
    clearDiffTargetPath: s.clearDiffTargetPath,
    insertCitation: s.insertCitation,
    openFileInPane: s.openFileInPane,
    openContextMenu: s.openContextMenu,
    requestConfirm: s.requestConfirm,
    toast: s.toast,
    refreshSnapshot: s.refreshSnapshot,
  })))

  const [subTab, setSubTab] = useState<SubTab>('diff')
  const [viewMode, setViewMode] = useState<ViewMode>('unified')
  const [diff, setDiff] = useState<GUIDiffSnapshotResponse | null>(null)
  const [selectedPath, setSelectedPath] = useState<string>('')
  const [loading, setLoading] = useState(false)
  const [branches, setBranches] = useState<GUIGitBranchDTO[]>([])
  const [branchFilter, setBranchFilter] = useState('')
  const [commits, setCommits] = useState<GUIGitCommitDTO[]>([])

  const loadDiff = useCallback(
    async (refresh = false) => {
      if (!activeProjectId) return
      setLoading(true)
      try {
        const res = await callRPC<GUIDiffSnapshotResponse>(activeProjectId, 'gui.diff.snapshot', {
          workspaceId: pane.workspaceId,
          refresh,
        })
        const normalized = normalizeDiffSnapshot(res)
        setDiff(normalized)
        setSelectedPath((prev) =>
          normalized.files.some((f) => f.absPath === prev) ? prev : normalized.files[0]?.absPath || '',
        )
      } catch (err) {
        toast(err instanceof Error ? err.message : 'Failed to load diff', 'danger')
      } finally {
        setLoading(false)
      }
    },
    [activeProjectId, pane.workspaceId, toast],
  )

  const loadBranches = useCallback(async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIGitResponse>(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'branches',
      })
      setBranches(res.branches || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load branches', 'danger')
    }
  }, [activeProjectId, pane.workspaceId, toast])

  const loadHistory = useCallback(async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIGitResponse>(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'log',
        limit: 50,
      })
      setCommits(res.commits || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load history', 'danger')
    }
  }, [activeProjectId, pane.workspaceId, toast])

  useEffect(() => {
    void loadDiff(false)
  }, [loadDiff, diffRevision])

  useEffect(() => {
    if (diffTargetPath && diff?.files.some((f) => f.absPath === diffTargetPath)) {
      setSubTab('diff')
      setSelectedPath(diffTargetPath)
      clearDiffTargetPath()
    }
  }, [diffTargetPath, diff, clearDiffTargetPath])

  useEffect(() => {
    if (subTab === 'branches') void loadBranches()
    else if (subTab === 'history') void loadHistory()
  }, [subTab, loadBranches, loadHistory])

  const runDiffOp = async (
    op: string,
    opts?: { absPath?: string; expectedRev?: number; hunkIdx?: number },
  ) => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIDiffSnapshotResponse>(activeProjectId, 'gui.diff.action', {
        workspaceId: pane.workspaceId,
        op,
        absPath: opts?.absPath,
        expectedRev: opts?.expectedRev,
        hunkIdx: opts?.hunkIdx,
      })
      const normalized = normalizeDiffSnapshot(res)
      setDiff(normalized)
      setSelectedPath((prev) => (normalized.files.some((f) => f.absPath === prev) ? prev : normalized.files[0]?.absPath || ''))
      void refreshSnapshot()
    } catch (err) {
      toast(err instanceof Error ? err.message : `Diff ${op} failed`, 'danger')
    }
  }

  const switchBranch = async (branch: string) => {
    if (!activeProjectId) return
    if ((diff?.files.length || 0) > 0) {
      const ok = await requestConfirm({
        title: `Switch to "${branch}"?`,
        description: `There are ${diff?.files.length} pending changed file(s) in this workspace.`,
        confirmLabel: 'Switch Branch',
        tone: 'warning',
      })
      if (!ok) return
    }
    try {
      await callRPC(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'switch_branch',
        branch,
      })
      toast(`Switched to ${branch}`, 'success')
      await Promise.all([loadDiff(true), loadBranches(), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Branch switch failed', 'danger')
    }
  }

  const files = diff?.files || []
  const selectedFile: GUIDiffFileDTO | undefined =
    files.find((f) => f.absPath === selectedPath) || files[0]

  const filteredBranches = useMemo(() => {
    const q = branchFilter.trim().toLowerCase()
    if (!q) return branches
    return branches.filter((b) => b.name.toLowerCase().includes(q) || (b.subject || '').toLowerCase().includes(q))
  }, [branches, branchFilter])

  return (
    <div className="flex flex-col w-full h-full min-w-0 min-h-0" style={{ background: 'transparent' }}>
      {/* Sub-toolbar */}
      <div
        className="h-9 px-2.5 flex items-center justify-between gap-2 shrink-0 select-none overflow-x-auto"
        style={{ background: 'var(--raised)', borderBottom: '1px solid var(--border)' }}
      >
        <div className="flex items-center gap-1.5">
          <div className="dodo-segmented">
            {(
              [
                { id: 'diff', label: `Diff (${diff?.summary.pendingFiles ?? files.length})` },
                { id: 'branches', label: 'Branches' },
                { id: 'history', label: 'History' },
              ] as Array<{ id: SubTab; label: string }>
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setSubTab(t.id)}
                className={`dodo-segmented-item cursor-pointer ${subTab === t.id ? 'dodo-segmented-active' : ''}`}
              >
                {t.label}
              </button>
            ))}
          </div>
          {diff?.branch && (
            <span
              className="ml-1.5 inline-flex items-center gap-1 text-[10.5px] font-mono-code px-1.5 py-0.5 rounded"
              style={{ background: 'var(--bg)', color: 'var(--muted)' }}
            >
              <GitBranch size={10} style={{ color: 'var(--accent)' }} />
              {diff.branch}
              {diff.ahead ? <span style={{ color: 'var(--success)' }}>↑{diff.ahead}</span> : null}
              {diff.behind ? <span style={{ color: 'var(--warning)' }}>↓{diff.behind}</span> : null}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {subTab === 'diff' && (
            <>
              <div className="dodo-segmented">
                <button
                  type="button"
                  onClick={() => setViewMode('unified')}
                  title="Unified Diff"
                  className={`dodo-segmented-item cursor-pointer ${viewMode === 'unified' ? 'dodo-segmented-active' : ''}`}
                >
                  <Rows2 size={11} />
                  <span>Unified</span>
                </button>
                <button
                  type="button"
                  onClick={() => setViewMode('split')}
                  title="Side-by-Side Diff"
                  className={`dodo-segmented-item cursor-pointer ${viewMode === 'split' ? 'dodo-segmented-active' : ''}`}
                >
                  <Columns2 size={11} />
                  <span>Split</span>
                </button>
              </div>
              {files.length > 0 && (
                <>
                  <button
                    type="button"
                    onClick={() => void runDiffOp('accept_all')}
                    className="h-6 px-2 rounded text-[11px] font-medium"
                    style={{ background: 'color-mix(in srgb, var(--success) 18%, transparent)', color: 'var(--success)' }}
                  >
                    Accept All
                  </button>
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await requestConfirm({
                        title: `Reject all changes in ${files.length} file(s)?`,
                        description: 'Pending edits across all listed files will be reverted to their baseline.',
                        confirmLabel: 'Reject All',
                        tone: 'danger',
                      })
                      if (ok) void runDiffOp('reject_all')
                    }}
                    className="h-6 px-2 rounded text-[11px] font-medium"
                    style={{ background: 'color-mix(in srgb, var(--danger) 16%, transparent)', color: 'var(--danger)' }}
                  >
                    Reject All
                  </button>
                </>
              )}
            </>
          )}
          <button
            type="button"
            onClick={() => {
              if (subTab === 'diff') void loadDiff(true)
              else if (subTab === 'branches') void loadBranches()
              else void loadHistory()
            }}
            title="Refresh"
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <RefreshCw size={12} className={loading ? 'animate-spin' : ''} />
          </button>
        </div>
      </div>

      {/* Main Content */}
      {subTab === 'diff' && (
        <div className="flex-1 min-h-0 overflow-hidden">
          <ResizableSplit
            storageKey="dodo-diff-list-w"
            defaultWidth={240}
            minWidth={165}
            maxWidth={420}
            primary={
              <div
                className="h-full flex flex-col overflow-y-auto p-1.5 gap-0.5"
                style={{ background: 'color-mix(in srgb, var(--raised) 55%, var(--surface))' }}
              >
                {(diff?.issues || []).length > 0 && (
                  <div
                    className="mb-1 p-2 rounded text-[10.5px] flex flex-col gap-0.5"
                    style={{ background: 'color-mix(in srgb, var(--warning) 14%, var(--bg))', color: 'var(--warning)' }}
                  >
                    <div className="flex items-center gap-1 font-semibold">
                      <AlertTriangle size={11} />
                      <span>Review issues ({diff?.issues.length})</span>
                    </div>
                    {diff?.issues.map((iss, i) => (
                      <div key={i} className="truncate opacity-90">{iss.path || iss.reason}</div>
                    ))}
                  </div>
                )}

                {files.length === 0 ? (
                  <div className="p-3 text-[12px]" style={{ color: 'var(--muted)' }}>
                    Working tree clean — no pending diffs.
                  </div>
                ) : (
                  files.map((f) => {
                    const active = selectedFile?.absPath === f.absPath
                    const badge = !f.baseExists ? 'A' : !f.currExists ? 'D' : 'M'
                    const badgeColor =
                      badge === 'A' ? 'var(--success)' : badge === 'D' ? 'var(--danger)' : 'var(--warning)'
                    return (
                      <button
                        key={f.absPath}
                        type="button"
                        onClick={() => setSelectedPath(f.absPath)}
                        onContextMenu={(e) => {
                          e.preventDefault()
                          e.stopPropagation()
                          openContextMenu(e.clientX, e.clientY, [
                            { type: 'header', label: f.relPath },
                            { id: 'df-open', label: 'Open File Preview', icon: <ExternalLink size={13} />, onSelect: () => void openFileInPane(f.relPath) },
                            { id: 'df-ask', label: 'Ask Agent About File', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(`@${f.relPath}`, 'agent') },
                            { type: 'separator' },
                            { id: 'df-acc', label: 'Accept File', icon: <Check size={13} />, onSelect: () => void runDiffOp('accept_file', { absPath: f.absPath, expectedRev: f.rev }) },
                            ...(f.canUndo
                              ? [{ id: 'df-undo', label: 'Undo Accept', icon: <Undo2 size={13} />, onSelect: () => void runDiffOp('undo_accept', { absPath: f.absPath, expectedRev: f.rev }) }]
                              : []),
                            {
                              id: 'df-rej',
                              label: 'Reject / Revert File',
                              icon: <X size={13} />,
                              danger: true,
                              onSelect: async () => {
                                const ok = await requestConfirm({
                                  title: `Revert "${f.relPath}"?`,
                                  description: 'Pending edits will be restored to baseline.',
                                  confirmLabel: 'Revert File',
                                  tone: 'danger',
                                })
                                if (ok) void runDiffOp('reject_file', { absPath: f.absPath, expectedRev: f.rev })
                              },
                            },
                            { type: 'separator' },
                            {
                              id: 'df-copy',
                              label: 'Copy Relative Path',
                              icon: <Copy size={13} />,
                              onSelect: () => {
                                void navigator.clipboard?.writeText(f.relPath)
                                toast(`Copied ${f.relPath}`, 'success')
                              },
                            },
                          ])
                        }}
                        className="w-full px-2 py-1.5 rounded-[var(--radius-sm)] text-left flex flex-col gap-0.5 hover:bg-[var(--raised)]"
                        style={{ background: active ? 'var(--selection)' : undefined }}
                      >
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="font-mono-code text-[10px] font-bold shrink-0 w-3 text-center" style={{ color: badgeColor }}>
                            {badge}
                          </span>
                          <FileTypeIcon name={f.relPath} size={12} />
                          <span className="text-[11.5px] font-mono-code truncate flex-1">{f.relPath}</span>
                        </div>
                        <div className="flex items-center justify-between text-[10px] font-mono-code pl-4 tabular-nums gap-2">
                          <span style={{ color: 'var(--muted)' }}>
                            {f.source === 'native-agent' ? 'agent' : 'git'}
                          </span>
                          <span className="inline-flex items-center gap-1.5">
                            <DiffBars added={f.added} removed={f.removed} />
                            <span>
                              <span style={{ color: 'var(--diff-add-fg)' }}>+{f.added}</span>{' '}
                              <span style={{ color: 'var(--diff-del-fg)' }}>-{f.removed}</span>
                            </span>
                          </span>
                        </div>
                      </button>
                    )
                  })
                )}
              </div>
            }
            secondary={
              <div className="flex-1 min-w-0 min-h-0 overflow-auto" style={{ background: 'var(--surface)' }}>
            {!selectedFile ? (
              <div className="w-full h-full flex items-center justify-center">
                <EmptyState
                  icon={<CheckCircle2 size={22} style={{ color: 'var(--success)' }} />}
                  title={files.length === 0 ? 'All changes reviewed' : 'Select a file to review'}
                  description={
                    files.length === 0
                      ? 'Your working tree is clean with no pending diffs.'
                      : 'Choose a changed file from the list on the left to inspect hunks.'
                  }
                />
              </div>
            ) : (
              <div className="flex flex-col">
                {/* File header */}
                <div
                  className="sticky top-0 z-10 px-3 py-2 flex items-center justify-between gap-2 flex-wrap"
                  style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="font-mono-code text-[12px] font-semibold truncate">{selectedFile.relPath}</span>
                    <span className="text-[11px] font-mono-code tabular-nums">
                      <span style={{ color: 'var(--diff-add-fg)' }}>+{selectedFile.added}</span>{' '}
                      <span style={{ color: 'var(--diff-del-fg)' }}>-{selectedFile.removed}</span>
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => void openFileInPane(selectedFile.relPath)}
                      className="h-6 px-2 rounded text-[11px] inline-flex items-center gap-1 hover:bg-[var(--raised)]"
                      style={{ color: 'var(--muted)', border: '1px solid var(--border)' }}
                    >
                      <ExternalLink size={11} />
                      <span>Open</span>
                    </button>
                    {selectedFile.canUndo && (
                      <button
                        type="button"
                        onClick={() =>
                          void runDiffOp('undo_accept', {
                            absPath: selectedFile.absPath,
                            expectedRev: selectedFile.rev,
                          })
                        }
                        className="h-6 px-2 rounded text-[11px] inline-flex items-center gap-1 hover:bg-[var(--raised)]"
                        style={{ color: 'var(--info)', border: '1px solid var(--border)' }}
                      >
                        <Undo2 size={11} />
                        <span>Undo</span>
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() =>
                        void runDiffOp('accept_file', {
                          absPath: selectedFile.absPath,
                          expectedRev: selectedFile.rev,
                        })
                      }
                      className="h-6 px-2 rounded text-[11px] font-semibold inline-flex items-center gap-1"
                      style={{ background: 'var(--success)', color: 'var(--on-success)' }}
                    >
                      <Check size={11} />
                      <span>Accept File</span>
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        const ok = await requestConfirm({
                          title: `Revert "${selectedFile.relPath}"?`,
                          description: 'Pending edits in this file will be restored back to baseline.',
                          confirmLabel: 'Revert File',
                          tone: 'danger',
                        })
                        if (ok) {
                          void runDiffOp('reject_file', {
                            absPath: selectedFile.absPath,
                            expectedRev: selectedFile.rev,
                          })
                        }
                      }}
                      className="h-6 px-2 rounded text-[11px] font-semibold inline-flex items-center gap-1"
                      style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
                    >
                      <X size={11} />
                      <span>Reject File</span>
                    </button>
                  </div>
                </div>

                {selectedFile.binary ? (
                  <div className="p-6 text-[12.5px]" style={{ color: 'var(--muted)' }}>
                    Binary file — diff preview unavailable.
                  </div>
                ) : selectedFile.tooLarge ? (
                  <div className="p-6 text-[12.5px]" style={{ color: 'var(--muted)' }}>
                    File too large for inline diff preview.
                  </div>
                ) : (
                  <div className="p-2.5 flex flex-col gap-3">
                    {selectedFile.hunks.map((h) => {
                      const lStart = Math.max(1, h.currStartLine + 1)
                      const lEnd = Math.max(lStart, h.currStartLine + h.currLineCount)
                      const cite = lEnd > lStart ? `@${selectedFile.relPath}:L${lStart}-L${lEnd}` : `@${selectedFile.relPath}:L${lStart}`
                      return (
                        <div
                          key={h.id || h.index}
                          className="rounded-[var(--radius-sm)] overflow-hidden"
                          style={{ border: '1px solid var(--border)', background: 'var(--bg)' }}
                        >
                          <div
                            onContextMenu={(e) => {
                              e.preventDefault()
                              e.stopPropagation()
                              openContextMenu(e.clientX, e.clientY, [
                                { type: 'header', label: cite },
                                { id: 'dh-ask', label: 'Ask Agent About Hunk', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(cite, 'agent') },
                                { id: 'dh-acc', label: 'Accept Hunk', icon: <Check size={13} />, onSelect: () => void runDiffOp('accept_hunk', { absPath: selectedFile.absPath, expectedRev: selectedFile.rev, hunkIdx: h.index }) },
                                { id: 'dh-rej', label: 'Reject Hunk', icon: <X size={13} />, danger: true, onSelect: () => void runDiffOp('reject_hunk', { absPath: selectedFile.absPath, expectedRev: selectedFile.rev, hunkIdx: h.index }) },
                              ])
                            }}
                            className="px-2.5 py-1 flex items-center justify-between gap-2 text-[11px] font-mono-code"
                            style={{ background: 'var(--raised)', borderBottom: '1px solid var(--border)' }}
                          >
                            <span style={{ color: 'var(--info)' }}>
                              @@ -{h.baseStartLine + 1},{h.baseLineCount} +{h.currStartLine + 1},{h.currLineCount} @@
                              <span className="ml-2" style={{ color: 'var(--diff-add-fg)' }}>+{h.added}</span>{' '}
                              <span style={{ color: 'var(--diff-del-fg)' }}>-{h.removed}</span>
                            </span>
                            <div className="flex items-center gap-1 font-sans">
                              <button
                                type="button"
                                onClick={() => insertCitation(cite, 'agent')}
                                title="Ask Agent about this hunk"
                                className="h-5 px-1.5 rounded text-[10.5px] inline-flex items-center gap-1 hover:bg-[var(--selection)]"
                                style={{ color: 'var(--accent)' }}
                              >
                                <MessageSquarePlus size={10} />
                                <span>Ask Agent</span>
                              </button>
                              <button
                                type="button"
                                onClick={() =>
                                  void runDiffOp('accept_hunk', {
                                    absPath: selectedFile.absPath,
                                    expectedRev: selectedFile.rev,
                                    hunkIdx: h.index,
                                  })
                                }
                                className="h-5 px-2 rounded text-[10.5px] font-semibold"
                                style={{ background: 'color-mix(in srgb, var(--success) 22%, transparent)', color: 'var(--success)' }}
                              >
                                Accept
                              </button>
                              <button
                                type="button"
                                onClick={() =>
                                  void runDiffOp('reject_hunk', {
                                    absPath: selectedFile.absPath,
                                    expectedRev: selectedFile.rev,
                                    hunkIdx: h.index,
                                  })
                                }
                                className="h-5 px-2 rounded text-[10.5px] font-semibold"
                                style={{ background: 'color-mix(in srgb, var(--danger) 18%, transparent)', color: 'var(--danger)' }}
                              >
                                Reject
                              </button>
                            </div>
                          </div>

                          <div className="font-mono-code text-[12px] leading-[1.48] overflow-x-auto">
                            {viewMode === 'unified' ? (
                              h.rows.map((r, ri) => (
                                <React.Fragment key={ri}>
                                  {r.removed && (
                                    <div className="flex" style={{ background: 'var(--diff-del-bg)', color: 'var(--diff-del-fg)' }}>
                                      <span className="w-10 px-1.5 text-right select-none opacity-60 shrink-0 tabular-nums">
                                        {r.oldNum || ''}
                                      </span>
                                      <span className="w-10 px-1.5 text-right select-none opacity-30 shrink-0" />
                                      <span className="w-4 text-center select-none shrink-0">-</span>
                                      <span className="whitespace-pre pr-3 flex-1">
                                        <WordDiffLine text={r.oldLine} spans={r.oldSpans} kind="del" />
                                      </span>
                                    </div>
                                  )}
                                  {r.added && (
                                    <div className="flex" style={{ background: 'var(--diff-add-bg)', color: 'var(--diff-add-fg)' }}>
                                      <span className="w-10 px-1.5 text-right select-none opacity-30 shrink-0" />
                                      <span className="w-10 px-1.5 text-right select-none opacity-60 shrink-0 tabular-nums">
                                        {r.newNum || ''}
                                      </span>
                                      <span className="w-4 text-center select-none shrink-0">+</span>
                                      <span className="whitespace-pre pr-3 flex-1">
                                        <WordDiffLine text={r.newLine} spans={r.newSpans} kind="add" />
                                      </span>
                                    </div>
                                  )}
                                  {!r.added && !r.removed && (
                                    <div className="flex" style={{ color: 'var(--muted)' }}>
                                      <span className="w-10 px-1.5 text-right select-none opacity-50 shrink-0 tabular-nums">
                                        {r.oldNum || ''}
                                      </span>
                                      <span className="w-10 px-1.5 text-right select-none opacity-50 shrink-0 tabular-nums">
                                        {r.newNum || ''}
                                      </span>
                                      <span className="w-4 text-center select-none shrink-0"> </span>
                                      <span className="whitespace-pre pr-3 flex-1">{r.oldLine || r.newLine || ' '}</span>
                                    </div>
                                  )}
                                </React.Fragment>
                              ))
                            ) : (
                              <div className="grid grid-cols-2 min-w-[640px]">
                                {h.rows.map((r, ri) => (
                                  <React.Fragment key={ri}>
                                    <div
                                      className="flex border-r"
                                      style={{
                                        borderColor: 'var(--border)',
                                        background: r.removed ? 'var(--diff-del-bg)' : 'transparent',
                                        color: r.removed ? 'var(--diff-del-fg)' : 'var(--muted)',
                                      }}
                                    >
                                      <span className="w-10 px-1.5 text-right select-none opacity-60 shrink-0 tabular-nums">
                                        {r.oldNum || ''}
                                      </span>
                                      <span className="whitespace-pre pr-2 flex-1 overflow-hidden">
                                        {r.oldNum ? (
                                          <WordDiffLine text={r.oldLine} spans={r.oldSpans} kind={r.removed ? 'del' : 'ctx'} />
                                        ) : (
                                          ' '
                                        )}
                                      </span>
                                    </div>
                                    <div
                                      className="flex"
                                      style={{
                                        background: r.added ? 'var(--diff-add-bg)' : 'transparent',
                                        color: r.added ? 'var(--diff-add-fg)' : 'var(--muted)',
                                      }}
                                    >
                                      <span className="w-10 px-1.5 text-right select-none opacity-60 shrink-0 tabular-nums">
                                        {r.newNum || ''}
                                      </span>
                                      <span className="whitespace-pre pr-2 flex-1 overflow-hidden">
                                        {r.newNum ? (
                                          <WordDiffLine text={r.newLine} spans={r.newSpans} kind={r.added ? 'add' : 'ctx'} />
                                        ) : (
                                          ' '
                                        )}
                                      </span>
                                    </div>
                                  </React.Fragment>
                                ))}
                              </div>
                            )}
                          </div>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>
            )}
              </div>
            }
          />
        </div>
      )}

      {subTab === 'branches' && (
        <div className="flex-1 min-h-0 flex flex-col p-3 gap-2 overflow-hidden">
          <input
            value={branchFilter}
            onChange={(e) => setBranchFilter(e.target.value)}
            placeholder="Filter branches..."
            className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[12px] outline-none font-mono-code shrink-0"
            style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
          <div className="flex-1 overflow-y-auto flex flex-col gap-1">
            {filteredBranches.map((b) => (
              <div
                key={b.ref || b.name}
                className="px-3 py-2 rounded-[var(--radius-sm)] flex items-center justify-between gap-2"
                style={{
                  background: b.current ? 'var(--selection)' : 'var(--surface)',
                  border: `1px solid ${b.current ? 'var(--accent)' : 'var(--border)'}`,
                }}
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <GitBranch size={12} style={{ color: b.current ? 'var(--accent)' : 'var(--muted)' }} />
                    <span className="font-mono-code font-semibold text-[12.5px] truncate">{b.name}</span>
                    {b.current && (
                      <span className="px-1.5 py-0.5 rounded text-[9.5px] uppercase font-semibold" style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}>
                        current
                      </span>
                    )}
                    {b.remote && (
                      <span className="px-1.5 py-0.5 rounded text-[9.5px] uppercase" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                        remote
                      </span>
                    )}
                  </div>
                  <div className="text-[11px] truncate mt-0.5" style={{ color: 'var(--muted)' }}>
                    <span className="font-mono-code mr-1.5 opacity-80">{b.hash}</span>
                    {b.subject}
                  </div>
                </div>
                {!b.current && !b.remote && (
                  <button
                    type="button"
                    onClick={() => void switchBranch(b.name)}
                    className="h-6 px-2.5 rounded text-[11px] font-medium hover:bg-[var(--selection)] shrink-0"
                    style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    Switch
                  </button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      {subTab === 'history' && (
        <div className="flex-1 min-h-0 overflow-y-auto p-3 flex flex-col gap-1.5">
          {commits.length === 0 ? (
            <div className="text-[12.5px] p-4" style={{ color: 'var(--muted)' }}>No commits found.</div>
          ) : (
            commits.map((c) => (
              <div
                key={c.hash}
                className="px-3 py-2 rounded-[var(--radius-sm)] flex flex-col gap-0.5"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5 min-w-0">
                    <GitCommitHorizontal size={13} style={{ color: 'var(--accent)' }} className="shrink-0" />
                    <span className="font-mono-code text-[11px]" style={{ color: 'var(--info)' }}>{c.short}</span>
                    <span className="font-medium text-[12.5px] truncate">{c.subject}</span>
                  </div>
                  <span className="text-[10.5px] shrink-0" style={{ color: 'var(--muted)' }}>{c.age || c.date}</span>
                </div>
                <div className="text-[11px] pl-5" style={{ color: 'var(--muted)' }}>
                  {c.author}{c.refs ? ` · ${c.refs}` : ''}
                </div>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  )
}
