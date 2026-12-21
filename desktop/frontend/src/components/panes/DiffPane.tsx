import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Columns2,
  Copy,
  ExternalLink,
  FolderTree,
  GitBranch,
  List,
  MessageSquarePlus,
  Minus,
  Plus,
  RefreshCw,
  Rows2,
  Search,
  Undo2,
  WrapText,
  X,
} from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type {
  GUIDiffFileDTO,
  GUIDiffSnapshotResponse,
  GUIGitBranchDTO,
  GUIGitCommitDiffDTO,
  GUIGitCommitDTO,
  GUIGitResponse,
  GUIGitStatusFileDTO,
  GUIPaneInfo,
} from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { EmptyState } from '../shared/EmptyState'
import { FileTypeIcon } from '../shared/FileTypeIcon'
import { ResizableSplit } from '../shared/ResizableSplit'
import { DiffHunkView } from './diff/DiffHunkView'
import {
  computeGitSections,
  groupPathsByDirectory,
  normalizeDiffSnapshot,
  normalizeHunks,
  splitFilePath,
  statusBadge,
} from './diff/diffUtils'
import { GitBranchesView } from './diff/GitBranchesView'
import { GitCommitBox } from './diff/GitCommitBox'
import { GitHistoryView } from './diff/GitHistoryView'

type SubTab = 'review' | 'history' | 'branches'
type ViewMode = 'unified' | 'split'
type SourceFilter = 'all' | 'agent' | 'git'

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

function isEditableTarget(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable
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
  } = useWorkbenchStore(
    useShallow((s) => ({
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
    })),
  )

  const [subTab, setSubTab] = useState<SubTab>('review')
  const [viewMode, setViewMode] = useState<ViewMode>('unified')
  const [wrapLines, setWrapLines] = useState(false)
  const [treeView, setTreeView] = useState(true)
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('all')
  const [fileFilter, setFileFilter] = useState('')

  const [diff, setDiff] = useState<GUIDiffSnapshotResponse | null>(null)
  const [selectedReviewPath, setSelectedReviewPath] = useState<string>('')
  const [selectedGitFile, setSelectedGitFile] = useState<GUIGitStatusFileDTO | null>(null)
  const [gitFileDiff, setGitFileDiff] = useState<GUIGitCommitDiffDTO | null>(null)
  const [focusedHunkIdx, setFocusedHunkIdx] = useState<number>(0)

  const [loading, setLoading] = useState(false)
  const [committing, setCommitting] = useState(false)
  const [syncingOp, setSyncingOp] = useState<string | null>(null)

  const [branches, setBranches] = useState<GUIGitBranchDTO[]>([])
  const [commits, setCommits] = useState<GUIGitCommitDTO[]>([])
  const diffLoadSeqRef = useRef(0)
  const gitDiffSeqRef = useRef(0)

  const loadDiff = useCallback(
    async (refresh = false) => {
      if (!activeProjectId) return
      const seq = ++diffLoadSeqRef.current
      setLoading(true)
      try {
        const res = await callRPC<GUIDiffSnapshotResponse>(activeProjectId, 'gui.diff.snapshot', {
          workspaceId: pane.workspaceId,
          refresh,
        })
        if (seq !== diffLoadSeqRef.current) return
        const normalized = normalizeDiffSnapshot(res)
        setDiff(normalized)
        setSelectedReviewPath((prev) =>
          normalized.files.some((f) => f.absPath === prev) ? prev : normalized.files[0]?.absPath || '',
        )
      } catch (err) {
        if (seq === diffLoadSeqRef.current) {
          toast(err instanceof Error ? err.message : 'Failed to load diff', 'danger')
        }
      } finally {
        if (seq === diffLoadSeqRef.current) setLoading(false)
      }
    },
    [activeProjectId, pane.workspaceId, toast],
  )

  const loadGitFileDiff = useCallback(
    async (gf: GUIGitStatusFileDTO) => {
      if (!activeProjectId) return
      const seq = ++gitDiffSeqRef.current
      setGitFileDiff(null)
      try {
        const res = await callRPC<GUIGitResponse>(activeProjectId, 'gui.git', {
          workspaceId: pane.workspaceId,
          op: 'file_diff',
          path: gf.path,
          oldPath: gf.oldPath || undefined,
          staged: Boolean(gf.staged && !gf.unstaged),
        })
        if (seq !== gitDiffSeqRef.current) return
        if (res.commitDiff) {
          setGitFileDiff({
            ...res.commitDiff,
            hunks: normalizeHunks(res.commitDiff.hunks),
          })
        } else {
          setGitFileDiff(null)
        }
      } catch (err) {
        if (seq === gitDiffSeqRef.current) {
          setGitFileDiff(null)
          toast(err instanceof Error ? err.message : 'Failed to load file diff', 'danger')
        }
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
        limit: 60,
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
      setSubTab('review')
      setSelectedGitFile(null)
      setSelectedReviewPath(diffTargetPath)
      setFocusedHunkIdx(0)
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
      setSelectedReviewPath((prev) =>
        normalized.files.some((f) => f.absPath === prev) ? prev : normalized.files[0]?.absPath || '',
      )
      setFocusedHunkIdx(0)
      void refreshSnapshot()
    } catch (err) {
      toast(err instanceof Error ? err.message : `Diff ${op} failed`, 'danger')
    }
  }

  const runGitStageOp = async (op: 'stage_file' | 'unstage_file' | 'stage_all' | 'unstage_all', path?: string, oldPath?: string) => {
    if (!activeProjectId) return
    try {
      await callRPC<GUIGitResponse>(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op,
        path,
        oldPath,
      })
      await Promise.all([loadDiff(false), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : `Git ${op} failed`, 'danger')
    }
  }

  const handleCommit = async (message: string, opts: { amend: boolean; stageAll: boolean }): Promise<boolean> => {
    if (!activeProjectId) return false
    setCommitting(true)
    try {
      await callRPC<GUIGitResponse>(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'commit',
        message,
        amend: opts.amend,
        stageAll: opts.stageAll,
      })
      setSelectedGitFile(null)
      setGitFileDiff(null)
      toast(opts.amend ? 'Amended commit' : 'Committed changes', 'success')
      await Promise.all([loadDiff(true), loadHistory(), refreshSnapshot()])
      return true
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Commit failed', 'danger')
      return false
    } finally {
      setCommitting(false)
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

  const createBranch = async (opts: { name: string; from?: string; switchTo: boolean }): Promise<boolean> => {
    if (!activeProjectId) return false
    try {
      await callRPC(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'create_branch',
        branch: opts.name,
        from: opts.from,
        switchTo: opts.switchTo,
      })
      toast(`Created branch ${opts.name}`, 'success')
      await Promise.all([loadDiff(true), loadBranches(), refreshSnapshot()])
      return true
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to create branch', 'danger')
      return false
    }
  }

  const deleteBranch = async (branch: string) => {
    if (!activeProjectId) return
    const ok = await requestConfirm({
      title: `Delete branch "${branch}"?`,
      description: 'Only safely merged branches can be deleted.',
      confirmLabel: 'Delete Branch',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await callRPC(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'delete_branch',
        branch,
      })
      toast(`Deleted ${branch}`, 'info')
      await loadBranches()
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to delete branch', 'danger')
    }
  }

  const mergeBranch = async (ref: string) => {
    if (!activeProjectId) return
    const ok = await requestConfirm({
      title: `Merge "${ref}" into current branch?`,
      confirmLabel: 'Merge',
      tone: 'warning',
    })
    if (!ok) return
    try {
      await callRPC(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'merge_branch',
        ref,
      })
      toast(`Merged ${ref}`, 'success')
      await Promise.all([loadDiff(true), loadBranches(), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Merge failed', 'danger')
      await loadDiff(true)
    }
  }

  const abortMerge = async () => {
    if (!activeProjectId) return
    const ok = await requestConfirm({
      title: 'Abort merge in progress?',
      confirmLabel: 'Abort Merge',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await callRPC(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op: 'abort_merge',
      })
      toast('Aborted merge', 'info')
      await Promise.all([loadDiff(true), loadBranches(), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Abort merge failed', 'danger')
    }
  }

  const runRemoteOp = async (op: 'fetch' | 'pull' | 'push') => {
    if (!activeProjectId) return
    setSyncingOp(op)
    try {
      const currentBr = branches.find((b) => b.current)
      const hasUpstream = Boolean(diff?.upstream || currentBr?.upstream)
      const shouldSetUpstream = op === 'push' && !hasUpstream && !diff?.detached
      const res = await callRPC<GUIGitResponse>(activeProjectId, 'gui.git', {
        workspaceId: pane.workspaceId,
        op,
        setUpstream: shouldSetUpstream,
      })
      toast(res.output || `${op} completed`, 'success')
      await Promise.all([loadDiff(true), loadBranches(), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : `${op} failed`, 'danger')
    } finally {
      setSyncingOp(null)
    }
  }

  const reviewFiles = useMemo(() => {
    const raw = diff?.files || []
    const q = fileFilter.trim().toLowerCase()
    return raw.filter((f) => {
      if (sourceFilter === 'agent' && f.source !== 'native-agent') return false
      if (sourceFilter === 'git' && f.source === 'native-agent') return false
      if (q && !f.relPath.toLowerCase().includes(q)) return false
      return true
    })
  }, [diff?.files, sourceFilter, fileFilter])

  const gitFiles = useMemo(() => {
    const raw = diff?.gitFiles || []
    const q = fileFilter.trim().toLowerCase()
    if (!q) return raw
    return raw.filter((f) => f.path.toLowerCase().includes(q))
  }, [diff?.gitFiles, fileFilter])

  const sections = useMemo(
    () => computeGitSections(reviewFiles, gitFiles),
    [reviewFiles, gitFiles],
  )

  const selectedReviewFile: GUIDiffFileDTO | undefined = !selectedGitFile
    ? reviewFiles.find((f) => f.absPath === selectedReviewPath) || reviewFiles[0]
    : undefined

  // If no review files exist and no git file selected yet, automatically preview first git file
  useEffect(() => {
    if (selectedReviewFile || selectedGitFile) return
    const firstGit = sections.stagedFiles[0] || sections.unstagedOnlyFiles[0]
    if (firstGit) {
      setSelectedGitFile(firstGit)
      void loadGitFileDiff(firstGit)
    }
  }, [selectedReviewFile, selectedGitFile, sections.stagedFiles, sections.unstagedOnlyFiles, loadGitFileDiff])

  // Keep selectedGitFile status up to date when diff refreshes
  const activeGitFile = useMemo(() => {
    if (!selectedGitFile) return null
    return (diff?.gitFiles || []).find((f) => f.path === selectedGitFile.path) || selectedGitFile
  }, [selectedGitFile, diff?.gitFiles])

  const totalGitCount = diff?.gitFiles?.length || 0
  const stagedCount = (diff?.gitFiles || []).filter((f) => f.staged).length
  const totalBadgeCount = Math.max(diff?.summary.pendingFiles ?? 0, totalGitCount)

  const handleComment = (cite: string, note: string, target: 'agent' | 'group') => {
    const text = note ? `${cite} ${note}` : cite
    insertCitation(text, target)
  }

  const copyText = (text: string, label?: string) => {
    void navigator.clipboard?.writeText(text)
    toast(label ? `Copied ${label}` : 'Copied', 'success')
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (isIMEComposing(e) || e.metaKey || e.ctrlKey || e.altKey || isEditableTarget(e.target)) {
      return
    }
    if (e.key === 'v') {
      e.preventDefault()
      setViewMode((m) => (m === 'unified' ? 'split' : 'unified'))
      return
    }
    if (subTab !== 'review') return

    const curHunks = selectedReviewFile?.hunks || gitFileDiff?.hunks || []
    if (e.key === 'j' || e.key === 'ArrowDown') {
      e.preventDefault()
      if (focusedHunkIdx + 1 < curHunks.length) {
        setFocusedHunkIdx((i) => i + 1)
      } else if (reviewFiles.length > 0 && selectedReviewFile) {
        const fi = reviewFiles.findIndex((f) => f.absPath === selectedReviewFile.absPath)
        const nextFile = reviewFiles[(fi + 1) % reviewFiles.length]
        setSelectedGitFile(null)
        setSelectedReviewPath(nextFile.absPath)
        setFocusedHunkIdx(0)
      }
    } else if (e.key === 'k' || e.key === 'ArrowUp') {
      e.preventDefault()
      if (focusedHunkIdx > 0) {
        setFocusedHunkIdx((i) => i - 1)
      } else if (reviewFiles.length > 0 && selectedReviewFile) {
        const fi = reviewFiles.findIndex((f) => f.absPath === selectedReviewFile.absPath)
        const prevFile = reviewFiles[(fi - 1 + reviewFiles.length) % reviewFiles.length]
        setSelectedGitFile(null)
        setSelectedReviewPath(prevFile.absPath)
        setFocusedHunkIdx(Math.max(0, prevFile.hunks.length - 1))
      }
    } else if (e.key === ']' && reviewFiles.length > 0) {
      e.preventDefault()
      const fi = selectedReviewFile ? reviewFiles.findIndex((f) => f.absPath === selectedReviewFile.absPath) : -1
      setSelectedGitFile(null)
      setSelectedReviewPath(reviewFiles[(fi + 1) % reviewFiles.length].absPath)
      setFocusedHunkIdx(0)
    } else if (e.key === '[' && reviewFiles.length > 0) {
      e.preventDefault()
      const fi = selectedReviewFile ? reviewFiles.findIndex((f) => f.absPath === selectedReviewFile.absPath) : 0
      setSelectedGitFile(null)
      setSelectedReviewPath(reviewFiles[(fi - 1 + reviewFiles.length) % reviewFiles.length].absPath)
      setFocusedHunkIdx(0)
    } else if (e.key === 'a' && selectedReviewFile && selectedReviewFile.hunks[focusedHunkIdx]) {
      e.preventDefault()
      void runDiffOp('accept_hunk', {
        absPath: selectedReviewFile.absPath,
        expectedRev: selectedReviewFile.rev,
        hunkIdx: selectedReviewFile.hunks[focusedHunkIdx].index,
      })
    } else if (e.key === 'r' && selectedReviewFile && selectedReviewFile.hunks[focusedHunkIdx]) {
      e.preventDefault()
      void runDiffOp('reject_hunk', {
        absPath: selectedReviewFile.absPath,
        expectedRev: selectedReviewFile.rev,
        hunkIdx: selectedReviewFile.hunks[focusedHunkIdx].index,
      })
    } else if (e.key === 's') {
      if (selectedReviewFile) {
        e.preventDefault()
        const isStagedOnly = Boolean(selectedReviewFile.gitStaged && !selectedReviewFile.gitUnstaged)
        void runGitStageOp(isStagedOnly ? 'unstage_file' : 'stage_file', selectedReviewFile.relPath)
      } else if (activeGitFile) {
        e.preventDefault()
        const isStagedOnly = Boolean(activeGitFile.staged && !activeGitFile.unstaged)
        void runGitStageOp(isStagedOnly ? 'unstage_file' : 'stage_file', activeGitFile.path, activeGitFile.oldPath)
      }
    }
  }

  const renderReviewRow = (f: GUIDiffFileDTO, displayName: string) => {
    const active = selectedReviewFile?.absPath === f.absPath
    const badge = statusBadge({ baseExists: f.baseExists, currExists: f.currExists })
    const isStagedOnly = Boolean(f.gitStaged && !f.gitUnstaged)
    return (
      <div
        key={f.absPath}
        onClick={() => {
          setSelectedGitFile(null)
          setSelectedReviewPath(f.absPath)
          setFocusedHunkIdx(0)
        }}
        onContextMenu={(e) => {
          e.preventDefault()
          e.stopPropagation()
          openContextMenu(e.clientX, e.clientY, [
            { type: 'header', label: f.relPath },
            { id: 'df-open', label: 'Open File Preview', icon: <ExternalLink size={13} />, onSelect: () => void openFileInPane(f.relPath) },
            { id: 'df-ask', label: 'Ask Agent About File', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(`@${f.relPath}`, 'agent') },
            { type: 'separator' },
            { id: 'df-stage', label: isStagedOnly ? 'Unstage File' : 'Stage File', icon: isStagedOnly ? <Minus size={13} /> : <Plus size={13} />, onSelect: () => void runGitStageOp(isStagedOnly ? 'unstage_file' : 'stage_file', f.relPath) },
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
            { id: 'df-copy', label: 'Copy Relative Path', icon: <Copy size={13} />, onSelect: () => copyText(f.relPath, f.relPath) },
          ])
        }}
        className="group/row w-full px-2 py-1.5 rounded-[7px] text-left flex flex-col gap-0.5 hover:bg-[var(--raised)] cursor-pointer transition-colors"
        style={{ background: active ? 'var(--selection)' : undefined }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <span className="font-mono-code text-[10px] font-bold shrink-0 w-3 text-center" style={{ color: badge.color }}>
            {badge.letter}
          </span>
          <FileTypeIcon name={displayName} size={12} />
          <span className="text-[11.5px] font-mono-code truncate flex-1">{displayName}</span>
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation()
              void runGitStageOp(isStagedOnly ? 'unstage_file' : 'stage_file', f.relPath)
            }}
            title={isStagedOnly ? 'Unstage file' : 'Stage file'}
            className="opacity-0 group-hover/row:opacity-100 h-4 w-4 rounded flex items-center justify-center hover:bg-[var(--bg)] shrink-0 cursor-pointer"
            style={{ color: isStagedOnly ? 'var(--warning)' : 'var(--info)' }}
          >
            {isStagedOnly ? <Minus size={10} /> : <Plus size={10} />}
          </button>
        </div>
        <div className="flex items-center justify-between text-[10px] font-mono-code pl-4 tabular-nums gap-2">
          <span style={{ color: f.source === 'native-agent' ? 'var(--accent)' : 'var(--muted)' }}>
            {f.source === 'native-agent' ? 'agent' : 'git'}
            {f.gitStaged ? ' · staged' : ''}
          </span>
          <span className="inline-flex items-center gap-1.5">
            <DiffBars added={f.added} removed={f.removed} />
            <span>
              <span style={{ color: 'var(--diff-add-fg)' }}>+{f.added}</span>{' '}
              <span style={{ color: 'var(--diff-del-fg)' }}>-{f.removed}</span>
            </span>
          </span>
        </div>
      </div>
    )
  }

  const renderGitRow = (gf: GUIGitStatusFileDTO, section: 'staged' | 'unstaged') => {
    const active = activeGitFile?.path === gf.path && !selectedReviewFile
    const badge = statusBadge(gf)
    const { name } = splitFilePath(gf.path)
    return (
      <div
        key={`${section}:${gf.path}`}
        onClick={() => {
          setSelectedGitFile(gf)
          void loadGitFileDiff(gf)
        }}
        className="group/row w-full px-2 py-1.5 rounded-[7px] text-left flex items-center gap-1.5 hover:bg-[var(--raised)] cursor-pointer transition-colors"
        style={{ background: active ? 'var(--selection)' : undefined }}
      >
        <span className="font-mono-code text-[10px] font-bold shrink-0 w-3 text-center" style={{ color: badge.color }}>
          {badge.letter}
        </span>
        <FileTypeIcon name={name} size={12} />
        <span className="text-[11.5px] font-mono-code truncate flex-1" title={gf.path}>{gf.path}</span>
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            void runGitStageOp(section === 'staged' ? 'unstage_file' : 'stage_file', gf.path, gf.oldPath)
          }}
          title={section === 'staged' ? 'Unstage' : 'Stage'}
          className="opacity-0 group-hover/row:opacity-100 h-4 w-4 rounded flex items-center justify-center hover:bg-[var(--bg)] shrink-0 cursor-pointer"
          style={{ color: section === 'staged' ? 'var(--warning)' : 'var(--info)' }}
        >
          {section === 'staged' ? <Minus size={10} /> : <Plus size={10} />}
        </button>
      </div>
    )
  }

  return (
    <div
      tabIndex={0}
      onKeyDown={handleKeyDown}
      className="flex flex-col w-full h-full min-w-0 min-h-0 outline-none"
      style={{ background: 'transparent' }}
    >
      {/* Sub-toolbar */}
      <div
        className="h-9 px-2.5 flex items-center justify-between gap-2 shrink-0 select-none overflow-x-auto"
        style={{ background: 'transparent', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="flex items-center gap-1.5">
          <div className="dodo-segmented" role="tablist" aria-label="Diff workbench tab">
            {(
              [
                { id: 'review', label: `Review (${totalBadgeCount})` },
                { id: 'history', label: 'History' },
                { id: 'branches', label: 'Branches' },
              ] as Array<{ id: SubTab; label: string }>
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                role="tab"
                aria-selected={subTab === t.id}
                onClick={() => setSubTab(t.id)}
                className={`dodo-segmented-item cursor-pointer ${subTab === t.id ? 'dodo-segmented-active' : ''}`}
              >
                {t.label}
              </button>
            ))}
          </div>
          {diff?.branch && (
            <button
              type="button"
              onClick={() => setSubTab('branches')}
              title="Manage branches & remote sync"
              className="ml-1 inline-flex items-center gap-1 text-[10.5px] font-mono-code px-2 py-0.5 rounded-full hover:bg-[var(--selection)] cursor-pointer"
              style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
            >
              <GitBranch size={10} style={{ color: 'var(--accent)' }} />
              <span style={{ color: 'var(--fg)' }}>{diff.branch}</span>
              {diff.ahead ? <span style={{ color: 'var(--success)' }}>↑{diff.ahead}</span> : null}
              {diff.behind ? <span style={{ color: 'var(--warning)' }}>↓{diff.behind}</span> : null}
            </button>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {(subTab === 'review' || subTab === 'history') && (
            <>
              <div className="dodo-segmented">
                <button
                  type="button"
                  onClick={() => setViewMode('unified')}
                  title="Unified Diff (v)"
                  className={`dodo-segmented-item cursor-pointer ${viewMode === 'unified' ? 'dodo-segmented-active' : ''}`}
                >
                  <Rows2 size={11} />
                  <span>Unified</span>
                </button>
                <button
                  type="button"
                  onClick={() => setViewMode('split')}
                  title="Side-by-Side Diff (v)"
                  className={`dodo-segmented-item cursor-pointer ${viewMode === 'split' ? 'dodo-segmented-active' : ''}`}
                >
                  <Columns2 size={11} />
                  <span>Split</span>
                </button>
              </div>
              <button
                type="button"
                onClick={() => setWrapLines((w) => !w)}
                title="Toggle line wrap"
                className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--selection)] cursor-pointer"
                style={{
                  background: wrapLines ? 'var(--selection)' : 'transparent',
                  color: wrapLines ? 'var(--accent)' : 'var(--muted)',
                }}
              >
                <WrapText size={12} />
              </button>
            </>
          )}

          {subTab === 'review' && (diff?.files.length || 0) > 0 && (
            <>
              <button
                type="button"
                onClick={() => void runDiffOp('accept_all')}
                className="h-6 px-2 rounded-[6px] text-[11px] font-semibold cursor-pointer"
                style={{ background: 'color-mix(in srgb, var(--success) 18%, transparent)', color: 'var(--success)' }}
              >
                Accept All
              </button>
              <button
                type="button"
                onClick={async () => {
                  const ok = await requestConfirm({
                    title: `Reject all changes in ${diff?.files.length} file(s)?`,
                    description: 'Pending edits across all listed files will be reverted to their baseline.',
                    confirmLabel: 'Reject All',
                    tone: 'danger',
                  })
                  if (ok) void runDiffOp('reject_all')
                }}
                className="h-6 px-2 rounded-[6px] text-[11px] font-semibold cursor-pointer"
                style={{ background: 'color-mix(in srgb, var(--danger) 16%, transparent)', color: 'var(--danger)' }}
              >
                Reject All
              </button>
            </>
          )}

          <button
            type="button"
            onClick={() => {
              if (subTab === 'review') void loadDiff(true)
              else if (subTab === 'branches') void loadBranches()
              else void loadHistory()
            }}
            title="Refresh"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <RefreshCw size={12} className={loading ? 'animate-spin' : ''} />
          </button>
        </div>
      </div>

      {/* Review & Staging Workbench */}
      {subTab === 'review' && (
        <div className="flex-1 min-h-0 overflow-hidden">
          <ResizableSplit
            storageKey="dodo-diff-list-w"
            defaultWidth={270}
            minWidth={195}
            maxWidth={440}
            primary={
              <div
                className="h-full flex flex-col min-h-0"
                style={{ background: 'color-mix(in srgb, var(--raised) 52%, var(--surface))' }}
              >
                {/* Filter & View Controls */}
                <div className="p-2 flex flex-col gap-1.5 shrink-0" style={{ borderBottom: '1px solid var(--border)' }}>
                  <div className="relative">
                    <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
                    <input
                      value={fileFilter}
                      onChange={(e) => setFileFilter(e.target.value)}
                      placeholder="Filter changed files..."
                      className="w-full h-7 pl-6 pr-2 rounded-[6px] text-[11px] outline-none font-mono-code"
                      style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    />
                  </div>
                  <div className="flex items-center justify-between gap-1">
                    <div className="dodo-segmented">
                      {(['all', 'agent', 'git'] as SourceFilter[]).map((sf) => (
                        <button
                          key={sf}
                          type="button"
                          onClick={() => setSourceFilter(sf)}
                          className={`dodo-segmented-item capitalize cursor-pointer text-[10px] ${sourceFilter === sf ? 'dodo-segmented-active' : ''}`}
                        >
                          {sf}
                        </button>
                      ))}
                    </div>
                    <button
                      type="button"
                      onClick={() => setTreeView((t) => !t)}
                      title={treeView ? 'Switch to flat list' : 'Group by directory'}
                      className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--selection)] cursor-pointer"
                      style={{ color: 'var(--muted)' }}
                    >
                      {treeView ? <FolderTree size={12} /> : <List size={12} />}
                    </button>
                  </div>
                </div>

                {/* File Sections */}
                <div className="flex-1 min-h-0 overflow-y-auto p-1.5 flex flex-col gap-2">
                  {(diff?.issues || []).length > 0 && (
                    <div
                      className="p-2 rounded-[7px] text-[10.5px] flex flex-col gap-0.5"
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

                  {sections.pendingReview.length === 0 &&
                  sections.stagedFiles.length === 0 &&
                  sections.unstagedOnlyFiles.length === 0 ? (
                    <div className="p-3 text-[12px]" style={{ color: 'var(--muted)' }}>
                      Working tree clean — no pending diffs.
                    </div>
                  ) : (
                    <>
                      {/* Pending Review Files */}
                      {sections.pendingReview.length > 0 && (
                        <div className="flex flex-col gap-0.5">
                          <div className="px-1.5 py-0.5 text-[9.5px] uppercase tracking-wider font-semibold flex items-center justify-between" style={{ color: 'var(--muted)' }}>
                            <span>Pending Review ({sections.pendingReview.length})</span>
                            <span className="font-mono-code tabular-nums">
                              <span style={{ color: 'var(--diff-add-fg)' }}>+{diff?.summary.added ?? 0}</span>{' '}
                              <span style={{ color: 'var(--diff-del-fg)' }}>-{diff?.summary.removed ?? 0}</span>
                            </span>
                          </div>
                          {treeView
                            ? groupPathsByDirectory(sections.pendingReview, (f) => f.relPath).map((grp) => (
                                <div key={grp.dir || '__root'} className="flex flex-col gap-0.5">
                                  {grp.dir && (
                                    <div className="px-2 pt-1 text-[10px] font-mono-code truncate" style={{ color: 'var(--disabled)' }}>
                                      {grp.dir}/
                                    </div>
                                  )}
                                  {grp.items.map(({ item, name }) => renderReviewRow(item, name))}
                                </div>
                              ))
                            : sections.pendingReview.map((f) => renderReviewRow(f, f.relPath))}
                        </div>
                      )}

                      {/* Staged Changes */}
                      {sections.stagedFiles.length > 0 && (
                        <div className="flex flex-col gap-0.5">
                          <div className="px-1.5 py-0.5 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--success)' }}>
                            Staged ({sections.stagedFiles.length})
                          </div>
                          {sections.stagedFiles.map((gf) => renderGitRow(gf, 'staged'))}
                        </div>
                      )}

                      {/* Unstaged / Accepted Changes */}
                      {sections.unstagedOnlyFiles.length > 0 && (
                        <div className="flex flex-col gap-0.5">
                          <div className="px-1.5 py-0.5 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--info)' }}>
                            Unstaged Changes ({sections.unstagedOnlyFiles.length})
                          </div>
                          {sections.unstagedOnlyFiles.map((gf) => renderGitRow(gf, 'unstaged'))}
                        </div>
                      )}
                    </>
                  )}
                </div>

                {/* Integrated Commit Composer */}
                <GitCommitBox
                  stagedCount={stagedCount}
                  totalChanges={totalGitCount}
                  committing={committing}
                  onStageAll={() => void runGitStageOp('stage_all')}
                  onUnstageAll={() => void runGitStageOp('unstage_all')}
                  onCommit={handleCommit}
                />
              </div>
            }
            secondary={
              <div className="flex-1 min-w-0 min-h-0 overflow-auto" style={{ background: 'var(--surface)' }}>
                {selectedReviewFile ? (
                  <DiffHunkView
                    relPath={selectedReviewFile.relPath}
                    absPath={selectedReviewFile.absPath}
                    rev={selectedReviewFile.rev}
                    source={selectedReviewFile.source}
                    agentName={selectedReviewFile.agentName}
                    added={selectedReviewFile.added}
                    removed={selectedReviewFile.removed}
                    binary={selectedReviewFile.binary}
                    tooLarge={selectedReviewFile.tooLarge}
                    externalConflict={selectedReviewFile.externalConflict}
                    canUndo={selectedReviewFile.canUndo}
                    gitStaged={selectedReviewFile.gitStaged}
                    gitUnstaged={selectedReviewFile.gitUnstaged}
                    hunks={selectedReviewFile.hunks}
                    viewMode={viewMode}
                    wrapLines={wrapLines}
                    focusedHunkIdx={focusedHunkIdx}
                    onFocusHunk={setFocusedHunkIdx}
                    onOpenFile={() => void openFileInPane(selectedReviewFile.relPath)}
                    onToggleStage={(unstage) =>
                      void runGitStageOp(unstage ? 'unstage_file' : 'stage_file', selectedReviewFile.relPath)
                    }
                    onUndoAccept={() =>
                      void runDiffOp('undo_accept', {
                        absPath: selectedReviewFile.absPath,
                        expectedRev: selectedReviewFile.rev,
                      })
                    }
                    onAcceptFile={() =>
                      void runDiffOp('accept_file', {
                        absPath: selectedReviewFile.absPath,
                        expectedRev: selectedReviewFile.rev,
                      })
                    }
                    onRejectFile={async () => {
                      const ok = await requestConfirm({
                        title: `Revert "${selectedReviewFile.relPath}"?`,
                        description: 'Pending edits in this file will be restored back to baseline.',
                        confirmLabel: 'Revert File',
                        tone: 'danger',
                      })
                      if (ok) {
                        void runDiffOp('reject_file', {
                          absPath: selectedReviewFile.absPath,
                          expectedRev: selectedReviewFile.rev,
                        })
                      }
                    }}
                    onAcceptHunk={(hunkIdx) =>
                      void runDiffOp('accept_hunk', {
                        absPath: selectedReviewFile.absPath,
                        expectedRev: selectedReviewFile.rev,
                        hunkIdx,
                      })
                    }
                    onRejectHunk={(hunkIdx) =>
                      void runDiffOp('reject_hunk', {
                        absPath: selectedReviewFile.absPath,
                        expectedRev: selectedReviewFile.rev,
                        hunkIdx,
                      })
                    }
                    onComment={handleComment}
                    onContextMenu={openContextMenu}
                  />
                ) : activeGitFile && gitFileDiff ? (
                  <DiffHunkView
                    relPath={gitFileDiff.path}
                    added={gitFileDiff.added}
                    removed={gitFileDiff.removed}
                    binary={gitFileDiff.binary}
                    tooLarge={gitFileDiff.tooLarge}
                    gitStaged={activeGitFile.staged}
                    gitUnstaged={activeGitFile.unstaged}
                    labels={{ oldLabel: gitFileDiff.oldLabel, newLabel: gitFileDiff.newLabel }}
                    hunks={gitFileDiff.hunks}
                    viewMode={viewMode}
                    wrapLines={wrapLines}
                    readOnly
                    focusedHunkIdx={focusedHunkIdx}
                    onFocusHunk={setFocusedHunkIdx}
                    onOpenFile={() => void openFileInPane(activeGitFile.path)}
                    onToggleStage={(unstage) =>
                      void runGitStageOp(unstage ? 'unstage_file' : 'stage_file', activeGitFile.path, activeGitFile.oldPath)
                    }
                    onComment={handleComment}
                  />
                ) : (
                  <div className="w-full h-full flex items-center justify-center">
                    <EmptyState
                      icon={<CheckCircle2 size={22} style={{ color: 'var(--success)' }} />}
                      title={totalGitCount === 0 && (diff?.files.length || 0) === 0 ? 'All changes reviewed' : 'Select a file to review'}
                      description={
                        totalGitCount === 0 && (diff?.files.length || 0) === 0
                          ? 'Your working tree is clean with no pending diffs.'
                          : 'Use j/k to step through hunks, a to accept, s to stage, and v to switch layout.'
                      }
                    />
                  </div>
                )}
              </div>
            }
          />
        </div>
      )}

      {subTab === 'history' && (
        <GitHistoryView
          projectId={activeProjectId}
          workspaceId={pane.workspaceId}
          commits={commits}
          viewMode={viewMode}
          wrapLines={wrapLines}
          onComment={handleComment}
          onToast={toast}
        />
      )}

      {subTab === 'branches' && (
        <GitBranchesView
          branches={branches}
          ahead={diff?.ahead}
          behind={diff?.behind}
          mergeInProgress={diff?.mergeInProgress}
          syncingOp={syncingOp}
          onSwitch={switchBranch}
          onCreate={createBranch}
          onDelete={deleteBranch}
          onMerge={mergeBranch}
          onAbortMerge={abortMerge}
          onRemoteOp={runRemoteOp}
          onCopy={copyText}
        />
      )}
    </div>
  )
}
