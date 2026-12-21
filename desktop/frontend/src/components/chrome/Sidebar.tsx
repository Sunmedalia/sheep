import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import {
  ArrowUpRight,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  FileCode2,
  FileDiff,
  Folder,
  FolderGit2,
  FolderOpen,
  FolderTree,
  GitBranch,
  Inbox,
  ListChecks,
  Maximize2,
  MessageSquarePlus,
  Minus,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Search,
  Settings,
  ShieldAlert,
  Sparkles,
  Square,
  Terminal,
  Trash2,
  Users,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import { openExternalURL, revealInFinder } from '../../api/desktop'
import type {
  GroupResponseDTO,
  GUIDiffFileDTO,
  GUIDiffSnapshotResponse,
  GUIFilesTreeResponse,
  GUIPaneInfo,
  SidebarMode,
} from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { splitFilePath, statusBadge } from '../panes/diff/diffUtils'
import type { ContextMenuItem } from '../shared/ContextMenu'
import { FileTypeIcon } from '../shared/FileTypeIcon'

function groupMonogramColor(name: string): string {
  const palette = ['#3b82f6', '#8b5cf6', '#ec4899', '#14b8a6', '#f59e0b', '#10b981', '#6366f1', '#f97316']
  let hash = 0
  for (let i = 0; i < name.length; i++) hash = (hash * 31 + name.charCodeAt(i)) | 0
  return palette[Math.abs(hash) % palette.length]
}

function renderDiffBars(added: number, removed: number) {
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
                  : 'color-mix(in srgb, var(--sidebar-muted) 30%, transparent)',
          }}
        />
      ))}
    </span>
  )
}

function statePriority(p: GUIPaneInfo): number {
  if (p.blocked || p.state === 'permission' || p.state === 'blocked' || (p.pendingPermissions || 0) > 0) return 0
  if (p.running || p.state === 'running') return 1
  if (p.state === 'error') return 2
  if (p.state === 'done' || p.state === 'completed') return 3
  return 4
}

function stateDotColor(p: GUIPaneInfo): string {
  if (p.blocked || p.state === 'permission' || p.state === 'blocked' || (p.pendingPermissions || 0) > 0) return 'var(--warning)'
  if (p.running || p.state === 'running') return 'var(--success)'
  if (p.state === 'error') return 'var(--danger)'
  if (p.state === 'done' || p.state === 'completed') return 'var(--info)'
  return 'var(--sidebar-muted)'
}

function paneKindIcon(kind: string) {
  switch (kind) {
    case 'agent': return <Sparkles size={11} style={{ color: 'var(--sidebar-accent)' }} />
    case 'terminal': return <Terminal size={11} style={{ color: 'var(--success)' }} />
    case 'diff': return <FileDiff size={11} style={{ color: 'var(--accent-2)' }} />
    case 'files': return <FolderTree size={11} style={{ color: 'var(--sidebar-muted)' }} />
    case 'group': return <Users size={11} style={{ color: 'var(--sidebar-accent)' }} />
    case 'inbox': return <Inbox size={11} style={{ color: 'var(--warning)' }} />
    case 'config': return <Settings size={11} style={{ color: 'var(--sidebar-muted)' }} />
    default: return <Terminal size={11} />
  }
}

export const Sidebar: React.FC = () => {
  const {
    activeProjectId,
    snapshot,
    sidebarPanelOpen,
    sidebarWidth,
    sidebarMode,
    zenMode,
    groupList,
    diffRevision,
    isDesktop,
    toggleSidebarMode,
    setSidebarWidth,
    setNewWorkspaceModalOpen,
    setNewGroupModalOpen,
    refreshGroups,
    refreshSnapshot,
    togglePaneKind,
    focusOrOpenPaneKind,
    openFileInPane,
    toggleFileViewer,
    openDiffFile,
    openGroupInPane,
    setTasksDrawerOpen,
    setScriptsModalOpen,
    toggleFloatingTerminal,
    switchWorkspace,
    killWorkspace,
    renameWorkspace,
    renamePane,
    newTab,
    zoomPane,
    breakPane,
    hidePane,
    showPane,
    killPane,
    agentOp,
    approvePermission,
    insertCitation,
    openContextMenu,
    requestConfirm,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      activeProjectId: s.activeProjectId,
      snapshot: s.snapshot,
      sidebarPanelOpen: s.sidebarPanelOpen,
      sidebarWidth: s.sidebarWidth,
      sidebarMode: s.sidebarMode,
      zenMode: s.zenMode,
      groupList: s.groupList,
      diffRevision: s.diffRevision,
      isDesktop: s.isDesktop,
      toggleSidebarMode: s.toggleSidebarMode,
      setSidebarWidth: s.setSidebarWidth,
      setNewWorkspaceModalOpen: s.setNewWorkspaceModalOpen,
      setNewGroupModalOpen: s.setNewGroupModalOpen,
      refreshGroups: s.refreshGroups,
      refreshSnapshot: s.refreshSnapshot,
      togglePaneKind: s.togglePaneKind,
      focusOrOpenPaneKind: s.focusOrOpenPaneKind,
      openFileInPane: s.openFileInPane,
      toggleFileViewer: s.toggleFileViewer,
      openDiffFile: s.openDiffFile,
      openGroupInPane: s.openGroupInPane,
      setTasksDrawerOpen: s.setTasksDrawerOpen,
      setScriptsModalOpen: s.setScriptsModalOpen,
      toggleFloatingTerminal: s.toggleFloatingTerminal,
      switchWorkspace: s.switchWorkspace,
      killWorkspace: s.killWorkspace,
      renameWorkspace: s.renameWorkspace,
      renamePane: s.renamePane,
      newTab: s.newTab,
      zoomPane: s.zoomPane,
      breakPane: s.breakPane,
      hidePane: s.hidePane,
      showPane: s.showPane,
      killPane: s.killPane,
      agentOp: s.agentOp,
      approvePermission: s.approvePermission,
      insertCitation: s.insertCitation,
      openContextMenu: s.openContextMenu,
      requestConfirm: s.requestConfirm,
      toast: s.toast,
    })),
  )

  const fileViewer = useWorkbenchStore((s) => s.fileViewer)
  const [expandedWS, setExpandedWS] = useState<Record<number, boolean>>({})
  const [showArchivedGroups, setShowArchivedGroups] = useState(false)
  const [editingWSId, setEditingWSId] = useState<number | null>(null)
  const [wsDraft, setWsDraft] = useState('')
  const [editingPaneUid, setEditingPaneUid] = useState<string | null>(null)
  const [paneDraft, setPaneDraft] = useState('')
  const [panelFilter, setPanelFilter] = useState('')
  const draggingRef = useRef(false)
  const dragCleanupRef = useRef<(() => void) | null>(null)

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.()
    }
  }, [])

  // Sidebar Files Explorer state
  const [fileTree, setFileTree] = useState<GUIFilesTreeResponse | null>(null)
  const [loadingFiles, setLoadingFiles] = useState(false)
  const filesReqSeqRef = useRef(0)

  // Sidebar Changes (Diff) state
  const [diffSnap, setDiffSnap] = useState<GUIDiffSnapshotResponse | null>(null)
  const [loadingDiff, setLoadingDiff] = useState(false)
  const changesReqSeqRef = useRef(0)

  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const activeWSID = activeWS?.id
  const activeWSRoot = activeWS?.root

  useEffect(() => {
    filesReqSeqRef.current++
    changesReqSeqRef.current++
    setFileTree(null)
    setDiffSnap(null)
  }, [activeWSID])

  const loadFiles = useCallback(
    async (opts?: { togglePath?: string; refresh?: boolean; filterText?: string }) => {
      if (!activeProjectId || !activeWSID) return
      const seq = ++filesReqSeqRef.current
      setLoadingFiles(true)
      try {
        const res = await callRPC<GUIFilesTreeResponse>(activeProjectId, 'gui.files.tree', {
          workspaceId: activeWSID,
          filter: opts?.filterText ?? (sidebarMode === 'files' ? panelFilter : ''),
          togglePath: opts?.togglePath,
          refresh: opts?.refresh,
        })
        if (seq !== filesReqSeqRef.current) return
        setFileTree({ ...res, rows: res.rows || [] })
      } catch {
        // workspace may be closing
      } finally {
        if (seq === filesReqSeqRef.current) setLoadingFiles(false)
      }
    },
    [activeProjectId, activeWSID, panelFilter, sidebarMode],
  )

  const loadChanges = useCallback(
    async (refresh = false) => {
      if (!activeProjectId || !activeWSID) return
      const seq = ++changesReqSeqRef.current
      setLoadingDiff(true)
      try {
        const res = await callRPC<GUIDiffSnapshotResponse>(activeProjectId, 'gui.diff.snapshot', {
          workspaceId: activeWSID,
          refresh,
        })
        if (seq !== changesReqSeqRef.current) return
        setDiffSnap({ ...res, files: res.files || [], issues: res.issues || [], gitFiles: res.gitFiles || [] })
      } catch {
        // ignore transient errors
      } finally {
        if (seq === changesReqSeqRef.current) setLoadingDiff(false)
      }
    },
    [activeProjectId, activeWSID],
  )

  useEffect(() => {
    setPanelFilter('')
  }, [sidebarMode])

  useEffect(() => {
    if (!sidebarPanelOpen || !activeProjectId || !activeWSID) return
    if (sidebarMode === 'files') {
      const id = window.setTimeout(() => void loadFiles({ filterText: panelFilter }), 120)
      return () => window.clearTimeout(id)
    }
    if (sidebarMode === 'groups') {
      void refreshGroups()
    }
  }, [sidebarMode, sidebarPanelOpen, activeProjectId, activeWSID, activeWSRoot, panelFilter, loadFiles, refreshGroups])

  useEffect(() => {
    if (!sidebarPanelOpen || !activeProjectId || !activeWSID || sidebarMode !== 'changes') return
    void loadChanges(false)
  }, [sidebarMode, sidebarPanelOpen, activeProjectId, activeWSID, diffRevision, loadChanges])

  const allAgents = useMemo(() => {
    if (!snapshot) return []
    const items: Array<{ pane: GUIPaneInfo; wsTitle: string; tabTitle: string; branch?: string }> = []
    for (const ws of snapshot.workspaces) {
      for (const tab of ws.tabs) {
        for (const p of tab.panes) {
          if (p.kind === 'agent' || p.agentName || p.externalAgent) {
            items.push({ pane: p, wsTitle: ws.title, tabTitle: tab.title, branch: ws.branch })
          }
        }
      }
    }
    items.sort((a, b) => statePriority(a.pane) - statePriority(b.pane))
    const q = sidebarMode === 'agents' ? panelFilter.trim().toLowerCase() : ''
    if (!q) return items
    return items.filter(
      (x) =>
        (x.pane.agentName || x.pane.title).toLowerCase().includes(q) ||
        x.wsTitle.toLowerCase().includes(q) ||
        (x.branch || '').toLowerCase().includes(q),
    )
  }, [snapshot, sidebarMode, panelFilter])

  const attentionCount = snapshot?.permissions.length || 0
  const changesCount =
    diffSnap?.workspaceId === activeWS?.id
      ? diffSnap?.summary?.pendingFiles ?? (diffSnap?.files?.length || 0)
      : (activeWS?.reviewFiles || activeWS?.dirtyFiles || 0)

  const groups = useMemo(() => {
    const raw =
      groupList.length > 0
        ? groupList.map((g) => ({
            id: g.id,
            name: g.name,
            topic: g.topic,
            mode: g.policy?.dispatchMode || 'parallel',
            memberCount: g.memberCount || 0,
            archived: g.archived,
          }))
        : snapshot?.groups || []
    const vis = showArchivedGroups ? raw : raw.filter((g) => !g.archived)
    const q = sidebarMode === 'groups' ? panelFilter.trim().toLowerCase() : ''
    if (!q) return vis
    return vis.filter((g) => g.name.toLowerCase().includes(q) || (g.topic || '').toLowerCase().includes(q))
  }, [groupList, snapshot?.groups, showArchivedGroups, sidebarMode, panelFilter])

  const filteredWorkspaces = useMemo(() => {
    const list = snapshot?.workspaces || []
    const q = sidebarMode === 'spaces' ? panelFilter.trim().toLowerCase() : ''
    if (!q) return list
    return list.filter(
      (w) =>
        w.title.toLowerCase().includes(q) ||
        (w.branch || '').toLowerCase().includes(q) ||
        w.tabs.some((t) => t.panes.some((p) => p.title.toLowerCase().includes(q))),
    )
  }, [snapshot?.workspaces, sidebarMode, panelFilter])

  if (zenMode) return null

  const startResize = (e: React.PointerEvent) => {
    e.preventDefault()
    dragCleanupRef.current?.()
    draggingRef.current = true
    const startX = e.clientX
    const startW = sidebarWidth
    const prevSelect = document.body.style.userSelect
    document.body.style.userSelect = 'none'
    const onMove = (mv: PointerEvent) => {
      if (!draggingRef.current) return
      setSidebarWidth(startW + (mv.clientX - startX))
    }
    const cleanup = () => {
      draggingRef.current = false
      document.body.style.userSelect = prevSelect
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', cleanup)
      window.removeEventListener('pointercancel', cleanup)
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }
    dragCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', cleanup)
    window.addEventListener('pointercancel', cleanup)
  }

  const copyText = (text: string, label: string) => {
    void navigator.clipboard?.writeText(text)
    toast(`Copied ${label}`, 'success')
  }

  const runSidebarDiffOp = async (
    op: string,
    opts?: { absPath?: string; expectedRev?: number },
  ) => {
    if (!activeProjectId || !activeWS) return
    try {
      const res = await callRPC<GUIDiffSnapshotResponse>(activeProjectId, 'gui.diff.action', {
        workspaceId: activeWS.id,
        op,
        absPath: opts?.absPath,
        expectedRev: opts?.expectedRev,
      })
      setDiffSnap({ ...res, files: res.files || [], issues: res.issues || [], gitFiles: res.gitFiles || [] })
      await refreshSnapshot()
      toast(op === 'accept_all' ? 'Accepted all changes' : `${op.replace('_', ' ')} complete`, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : `Diff ${op} failed`, 'danger')
    }
  }

  const runSidebarGitStageOp = async (op: 'stage_file' | 'unstage_file', path: string, oldPath?: string) => {
    if (!activeProjectId || !activeWS) return
    try {
      await callRPC(activeProjectId, 'gui.git', {
        workspaceId: activeWS.id,
        op,
        path,
        oldPath,
      })
      await Promise.all([loadChanges(false), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : `Git ${op} failed`, 'danger')
    }
  }

  const openWorkspaceMenu = (e: React.MouseEvent, ws: NonNullable<typeof activeWS>) => {
    e.preventDefault()
    e.stopPropagation()
    const items: ContextMenuItem[] = [
      { type: 'header', label: ws.title },
      { id: 'ws-switch', label: 'Switch Workspace', icon: <FolderGit2 size={13} />, onSelect: () => void switchWorkspace(ws.id) },
      { type: 'separator' },
      {
        id: 'ws-new-agent',
        label: 'New Agent Tab',
        icon: <Sparkles size={13} />,
        onSelect: () => void switchWorkspace(ws.id).then(() => newTab('agent')),
      },
      {
        id: 'ws-new-term',
        label: 'New Terminal Tab',
        icon: <Terminal size={13} />,
        onSelect: () => void switchWorkspace(ws.id).then(() => newTab('terminal')),
      },
      { type: 'separator' },
      {
        id: 'ws-rename',
        label: 'Rename Workspace',
        icon: <Pencil size={13} />,
        onSelect: () => {
          setWsDraft(ws.title)
          setEditingWSId(ws.id)
        },
      },
      {
        id: 'ws-copy-path',
        label: 'Copy Root Path',
        icon: <Copy size={13} />,
        onSelect: () => copyText(ws.root, 'workspace path'),
      },
    ]
    if (isDesktop) {
      items.push({
        id: 'ws-finder',
        label: 'Reveal in Finder',
        icon: <ExternalLink size={13} />,
        onSelect: () => void revealInFinder(ws.root),
      })
    }
    if ((snapshot?.workspaces.length || 0) > 1) {
      items.push({ type: 'separator' })
      items.push({
        id: 'ws-close',
        label: 'Close Workspace',
        icon: <Trash2 size={13} />,
        danger: true,
        onSelect: async () => {
          const ok = await requestConfirm({
            title: `Close workspace "${ws.title}"?`,
            description: 'All tabs and running processes inside this workspace will be closed.',
            confirmLabel: 'Close Workspace',
            tone: 'danger',
          })
          if (ok) void killWorkspace(ws.ref)
        },
      })
    }
    openContextMenu(e.clientX, e.clientY, items)
  }

  const openPaneMenu = (e: React.MouseEvent, wsId: number, tabId: number, p: GUIPaneInfo) => {
    e.preventDefault()
    e.stopPropagation()
    const items: ContextMenuItem[] = [
      { type: 'header', label: `${p.title} (${p.kind})` },
      { id: 'p-focus', label: 'Focus Pane', icon: <Sparkles size={13} />, onSelect: () => void switchWorkspace(wsId, tabId, p.id) },
      { id: 'p-zoom', label: p.zoomed ? 'Unzoom Pane' : 'Zoom Pane', icon: <Maximize2 size={13} />, shortcut: 'Alt+Z', onSelect: () => void zoomPane(p.uid) },
      { id: 'p-break', label: 'Break to New Tab', icon: <ArrowUpRight size={13} />, onSelect: () => void breakPane(p.uid) },
      {
        id: 'p-vis',
        label: p.hidden ? 'Show Pane' : 'Hide Pane (Keep Alive)',
        icon: p.hidden ? <Eye size={13} /> : <EyeOff size={13} />,
        onSelect: () => void (p.hidden ? showPane(p.uid) : hidePane(p.uid)),
      },
      {
        id: 'p-rename',
        label: 'Rename Pane',
        icon: <Pencil size={13} />,
        onSelect: () => {
          setPaneDraft(p.title)
          setEditingPaneUid(p.uid)
        },
      },
      { type: 'separator' },
      {
        id: 'p-close',
        label: 'Close Pane',
        icon: <Trash2 size={13} />,
        danger: true,
        onSelect: async () => {
          if (p.running) {
            const ok = await requestConfirm({
              title: `Close running pane "${p.title}"?`,
              description: 'The active command or agent turn in this pane will be terminated.',
              confirmLabel: 'Close Pane',
              tone: 'danger',
            })
            if (!ok) return
          }
          void killPane(p.uid)
        },
      },
    ]
    openContextMenu(e.clientX, e.clientY, items)
  }

  const openAgentMenu = (e: React.MouseEvent, pane: GUIPaneInfo) => {
    e.preventDefault()
    e.stopPropagation()
    openContextMenu(e.clientX, e.clientY, [
      { type: 'header', label: pane.agentName || pane.title },
      { id: 'a-focus', label: 'Jump to Agent', icon: <ArrowUpRight size={13} />, onSelect: () => void switchWorkspace(pane.workspaceId, pane.tabId, pane.id) },
      { id: 'a-stop', label: 'Stop Current Turn', icon: <Square size={12} />, disabled: !pane.running, onSelect: () => void agentOp(pane.uid, 'cancel') },
      { id: 'a-compact', label: 'Compact Context', icon: <Sparkles size={13} />, onSelect: () => void agentOp(pane.uid, 'compact') },
      { id: 'a-clear', label: 'Clear Conversation', icon: <RefreshCw size={13} />, onSelect: () => void agentOp(pane.uid, 'clear') },
      { type: 'separator' },
      {
        id: 'a-close',
        label: 'Close Agent Pane',
        icon: <Trash2 size={13} />,
        danger: true,
        onSelect: async () => {
          const ok = await requestConfirm({
            title: `Close agent "${pane.agentName || pane.title}"?`,
            confirmLabel: 'Close',
            tone: 'danger',
          })
          if (ok) void killPane(pane.uid)
        },
      },
    ])
  }

  const openFileRowMenu = (e: React.MouseEvent, row: { path: string; relPath: string; dir: boolean }) => {
    e.preventDefault()
    e.stopPropagation()
    const items: ContextMenuItem[] = [
      { type: 'header', label: row.relPath },
    ]
    if (!row.dir) {
      items.push(
        { id: 'f-open', label: 'Open Preview', icon: <FileCode2 size={13} />, onSelect: () => void openFileInPane(row.relPath) },
        { id: 'f-cite-ag', label: 'Send @Citation to Agent', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(`@${row.relPath}`, 'agent') },
        { id: 'f-cite-gr', label: 'Send @Citation to Group', icon: <Users size={13} />, onSelect: () => insertCitation(`@${row.relPath}`, 'group') },
        { type: 'separator' },
      )
    }
    items.push(
      { id: 'f-copy-rel', label: 'Copy Relative Path', icon: <Copy size={13} />, onSelect: () => copyText(row.relPath, row.relPath) },
      { id: 'f-copy-abs', label: 'Copy Absolute Path', icon: <Copy size={13} />, onSelect: () => copyText(row.path, 'absolute path') },
    )
    if (!row.dir) {
      items.push({ id: 'f-copy-at', label: 'Copy @path', icon: <Copy size={13} />, onSelect: () => copyText(`@${row.relPath}`, `@${row.relPath}`) })
    }
    if (isDesktop) {
      items.push({ type: 'separator' })
      items.push({ id: 'f-finder', label: 'Reveal in Finder', icon: <ExternalLink size={13} />, onSelect: () => void revealInFinder(row.path) })
    }
    openContextMenu(e.clientX, e.clientY, items)
  }

  const openDiffRowMenu = (e: React.MouseEvent, f: GUIDiffFileDTO) => {
    e.preventDefault()
    e.stopPropagation()
    openContextMenu(e.clientX, e.clientY, [
      { type: 'header', label: f.relPath },
      { id: 'd-open', label: 'Open in Diff View', icon: <FileDiff size={13} />, onSelect: () => void openDiffFile(f.absPath) },
      { id: 'd-file', label: 'Open File Preview', icon: <FileCode2 size={13} />, onSelect: () => void openFileInPane(f.relPath) },
      { id: 'd-ask', label: 'Ask Agent About File', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(`@${f.relPath}`, 'agent') },
      { type: 'separator' },
      {
        id: 'd-accept',
        label: 'Accept File',
        icon: <Check size={13} />,
        onSelect: () => void runSidebarDiffOp('accept_file', { absPath: f.absPath, expectedRev: f.rev }),
      },
      {
        id: 'd-reject',
        label: 'Reject / Revert File',
        icon: <X size={13} />,
        danger: true,
        onSelect: async () => {
          const ok = await requestConfirm({
            title: `Revert "${f.relPath}"?`,
            description: 'Pending edits in this file will be restored back to the baseline snapshot.',
            confirmLabel: 'Revert File',
            tone: 'danger',
          })
          if (ok) void runSidebarDiffOp('reject_file', { absPath: f.absPath, expectedRev: f.rev })
        },
      },
      { type: 'separator' },
      { id: 'd-copy', label: 'Copy Relative Path', icon: <Copy size={13} />, onSelect: () => copyText(f.relPath, f.relPath) },
    ])
  }

  const railViews: Array<{
    id: SidebarMode
    label: string
    icon: React.ComponentType<{ size?: number }>
    badge?: number
    alert?: boolean
  }> = [
    { id: 'spaces', label: 'Spaces (Workspaces & Panes)', icon: FolderGit2 },
    {
      id: 'agents',
      label: 'Agents & Approvals',
      icon: Bot,
      badge: attentionCount > 0 ? attentionCount : allAgents.length || undefined,
      alert: attentionCount > 0,
    },
    { id: 'files', label: 'Files Explorer', icon: FolderTree },
    { id: 'changes', label: 'Changes & Git Diff', icon: FileDiff, badge: changesCount || undefined },
    {
      id: 'groups',
      label: 'Agent Groups & Council',
      icon: Users,
      badge: (snapshot?.groups.filter((g) => !g.archived).length || 0) || undefined,
    },
  ]

  const panelHeaderTitle: Record<SidebarMode, string> = {
    spaces: 'Spaces',
    agents: 'Agents',
    files: 'Files',
    changes: 'Changes',
    groups: 'Groups',
  }

  const renderPanelAction = () => {
    switch (sidebarMode) {
      case 'spaces':
        return (
          <button
            type="button"
            onClick={() => setNewWorkspaceModalOpen(true)}
            title="New Workspace (Alt+N)"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--sidebar-surface)]"
            style={{ color: 'var(--sidebar-accent)' }}
          >
            <Plus size={14} />
          </button>
        )
      case 'agents':
        return (
          <button
            type="button"
            onClick={() => void newTab('agent')}
            title="New Agent Tab"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--sidebar-surface)]"
            style={{ color: 'var(--sidebar-accent)' }}
          >
            <Plus size={14} />
          </button>
        )
      case 'files':
        return (
          <button
            type="button"
            onClick={() => void loadFiles({ refresh: true })}
            title="Refresh Files"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--sidebar-surface)]"
            style={{ color: 'var(--sidebar-muted)' }}
          >
            <RefreshCw size={12} className={loadingFiles ? 'animate-spin' : ''} />
          </button>
        )
      case 'changes':
        return (
          <div className="flex items-center gap-0.5">
            <button
              type="button"
              onClick={() => void togglePaneKind('diff')}
              title="Open Full Diff Pane (Alt+D)"
              className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--sidebar-surface)]"
              style={{ color: 'var(--sidebar-accent)' }}
            >
              <ExternalLink size={12} />
            </button>
            <button
              type="button"
              onClick={() => void loadChanges(true)}
              title="Refresh Changes"
              className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--sidebar-surface)]"
              style={{ color: 'var(--sidebar-muted)' }}
            >
              <RefreshCw size={12} className={loadingDiff ? 'animate-spin' : ''} />
            </button>
          </div>
        )
      case 'groups':
        return (
          <button
            type="button"
            onClick={() => setNewGroupModalOpen(true)}
            title="New Agent Group"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--sidebar-surface)]"
            style={{ color: 'var(--sidebar-accent)' }}
          >
            <Plus size={14} />
          </button>
        )
    }
  }

  return (
    <div className="flex h-full shrink-0 select-none z-20" data-testid="studio-sidebar">
      {/* Tier 1: 48px Slim Activity Rail */}
      <nav
        aria-label="Activity Rail"
        style={{ width: 'var(--rail-w)' }}
        className="dodo-rail h-full flex flex-col items-center justify-between py-2 shrink-0"
      >
        <div className="flex flex-col items-center gap-1.5 w-full">
          {railViews.map((rv) => {
            const Icon = rv.icon
            const isActive = sidebarMode === rv.id && sidebarPanelOpen
            const isSelected = sidebarMode === rv.id && !sidebarPanelOpen
            return (
              <button
                key={rv.id}
                type="button"
                aria-label={rv.label}
                aria-pressed={isActive}
                title={rv.label}
                data-testid={`rail-${rv.id}`}
                onClick={() => toggleSidebarMode(rv.id)}
                className="relative w-9 h-9 rounded-[9px] flex items-center justify-center transition-all hover:bg-[var(--rail-active)]"
                style={{
                  background: isActive ? 'var(--rail-active)' : 'transparent',
                  color: isActive || isSelected ? 'var(--sidebar-fg)' : 'var(--rail-fg)',
                }}
              >
                {isActive && (
                  <span
                    className="absolute -left-1.5 top-1.5 bottom-1.5 w-[3px] rounded-r-full"
                    style={{ background: rv.alert ? 'var(--warning)' : 'var(--sidebar-accent)' }}
                  />
                )}
                <Icon size={17} />
                {rv.badge ? (
                  <span
                    className={`absolute -top-0.5 -right-0.5 min-w-[15px] h-[15px] px-1 rounded-full text-[9px] font-bold flex items-center justify-center tabular-nums ${
                      rv.alert ? 'dodo-pulse' : ''
                    }`}
                    style={{
                      background: rv.alert ? 'var(--warning)' : 'var(--sidebar-accent)',
                      color: rv.alert ? 'var(--on-warning)' : 'var(--rail-bg)',
                    }}
                  >
                    {rv.badge > 99 ? '99' : rv.badge}
                  </span>
                ) : null}
              </button>
            )
          })}
        </div>

        {/* Bottom Utility Rail */}
        <div className="flex flex-col items-center gap-1 w-full pt-2" style={{ borderTop: '1px solid var(--sidebar-border)' }}>
          <button
            type="button"
            title="Inbox (Alt+I)"
            aria-label="Inbox"
            onClick={() => void togglePaneKind('inbox')}
            className="relative w-9 h-8 rounded-[8px] flex items-center justify-center transition-colors hover:bg-[var(--rail-active)]"
            style={{ color: 'var(--rail-fg)' }}
          >
            <Inbox size={16} />
            {(snapshot?.unreadInbox || 0) > 0 && (
              <span
                className="absolute top-0 right-0 min-w-[14px] h-[14px] px-0.5 rounded-full text-[8.5px] font-bold flex items-center justify-center tabular-nums"
                style={{ background: 'var(--accent-2)', color: '#ffffff' }}
              >
                {snapshot!.unreadInbox}
              </span>
            )}
          </button>
          <button
            type="button"
            title="Tasks & Orchestration (Alt+T)"
            aria-label="Tasks"
            onClick={() => setTasksDrawerOpen(true)}
            className="w-9 h-8 rounded-[8px] flex items-center justify-center transition-colors hover:bg-[var(--rail-active)]"
            style={{ color: 'var(--rail-fg)' }}
          >
            <ListChecks size={16} />
          </button>
          <button
            type="button"
            title="Project Scripts (Alt+R)"
            aria-label="Scripts"
            onClick={() => setScriptsModalOpen(true)}
            className="w-9 h-8 rounded-[8px] flex items-center justify-center transition-colors hover:bg-[var(--rail-active)]"
            style={{ color: 'var(--rail-fg)' }}
          >
            <Play size={15} />
          </button>
          <button
            type="button"
            title="Floating Terminal (Alt+Space)"
            aria-label="Floating Terminal"
            onClick={() => void toggleFloatingTerminal()}
            className="relative w-9 h-8 rounded-[8px] flex items-center justify-center transition-colors hover:bg-[var(--rail-active)]"
            style={{ color: activeWS?.floating?.visible ? 'var(--sidebar-accent)' : 'var(--rail-fg)' }}
          >
            <Terminal size={16} />
            {activeWS?.floating && !activeWS.floating.visible && (
              <span className="absolute top-1.5 right-1.5 w-1.5 h-1.5 rounded-full" style={{ background: 'var(--success)' }} />
            )}
          </button>
          <button
            type="button"
            title="Settings (Alt+,)"
            aria-label="Settings"
            onClick={() => void focusOrOpenPaneKind('config')}
            className="w-9 h-8 rounded-[8px] flex items-center justify-center transition-colors hover:bg-[var(--rail-active)]"
            style={{ color: 'var(--rail-fg)' }}
          >
            <Settings size={16} />
          </button>
        </div>
      </nav>

      {/* Tier 2: Collapsible Resizable Context Panel */}
      {sidebarPanelOpen && (
        <aside
          data-testid={`sidebar-panel-${sidebarMode}`}
          style={{ width: sidebarWidth }}
          className="dodo-sidebar relative flex flex-col shrink-0 h-full"
        >
          {/* Panel Header */}
          <div className="px-3 pt-2.5 pb-2 shrink-0 flex flex-col gap-2" style={{ borderBottom: '1px solid var(--sidebar-border)' }}>
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <span className="text-[11.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--sidebar-fg)' }}>
                  {panelHeaderTitle[sidebarMode]}
                </span>
                {sidebarMode === 'changes' && diffSnap?.summary && (
                  <span className="text-[10.5px] font-mono-code tabular-nums">
                    <span style={{ color: 'var(--success)' }}>+{diffSnap.summary.added}</span>{' '}
                    <span style={{ color: 'var(--danger)' }}>-{diffSnap.summary.removed}</span>
                  </span>
                )}
              </div>
              {renderPanelAction()}
            </div>

            <div className="relative">
              <Search size={11} className="absolute left-2.5 top-1/2 -translate-y-1/2" style={{ color: 'var(--sidebar-muted)' }} />
              <input
                value={panelFilter}
                onChange={(e) => setPanelFilter(e.target.value)}
                placeholder={`Filter ${sidebarMode}...`}
                className="w-full h-7 pl-7 pr-6 rounded-[7px] text-[11.5px] outline-none"
                style={{
                  background: 'var(--sidebar-surface)',
                  color: 'var(--sidebar-fg)',
                  border: '1px solid var(--sidebar-border)',
                }}
              />
              {panelFilter && (
                <button
                  type="button"
                  onClick={() => setPanelFilter('')}
                  className="absolute right-1.5 top-1/2 -translate-y-1/2 p-0.5 rounded opacity-70 hover:opacity-100"
                  style={{ color: 'var(--sidebar-muted)' }}
                >
                  <X size={11} />
                </button>
              )}
            </div>
          </div>

          {/* Panel Body */}
          <div className="flex-1 overflow-y-auto p-2 flex flex-col gap-1">
            {sidebarMode === 'spaces' && (
              <>
                {filteredWorkspaces.map((ws) => {
                  const isExp = expandedWS[ws.id] ?? ws.active
                  const wsPorts = (snapshot?.ports || []).filter((pt) => pt.workspaceId === ws.id)
                  return (
                    <div
                      key={ws.id}
                      onContextMenu={(e) => openWorkspaceMenu(e, ws)}
                      className="relative rounded-[9px] overflow-hidden transition-colors"
                      style={{
                        background: ws.active ? 'var(--sidebar-surface)' : 'transparent',
                        border: ws.active ? '1px solid var(--sidebar-border)' : '1px solid transparent',
                      }}
                    >
                      {ws.active && (
                        <span
                          className="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-r-full"
                          style={{ background: 'var(--sidebar-accent)' }}
                        />
                      )}
                      <div
                        onClick={() => void switchWorkspace(ws.id)}
                        className="group flex items-center gap-1.5 px-2 cursor-pointer hover:bg-[var(--sidebar-active)]"
                        style={{ height: 'var(--row-h)' }}
                      >
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation()
                            setExpandedWS((prev) => ({ ...prev, [ws.id]: !isExp }))
                          }}
                          className="p-0.5 rounded opacity-75 hover:opacity-100"
                          style={{ color: 'var(--sidebar-muted)' }}
                        >
                          {isExp ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
                        </button>
                        {editingWSId === ws.id ? (
                          <input
                            autoFocus
                            value={wsDraft}
                            onClick={(e) => e.stopPropagation()}
                            onChange={(e) => setWsDraft(e.target.value)}
                            onKeyDown={(e) => {
                              if (isIMEComposing(e)) return
                              if (e.key === 'Enter') {
                                void renameWorkspace(ws.ref, wsDraft)
                                setEditingWSId(null)
                              } else if (e.key === 'Escape') {
                                e.stopPropagation()
                                setEditingWSId(null)
                              }
                            }}
                            onBlur={() => {
                              if (wsDraft.trim() && wsDraft !== ws.title) void renameWorkspace(ws.ref, wsDraft)
                              setEditingWSId(null)
                            }}
                            className="h-5 flex-1 min-w-0 px-1 rounded text-[11.5px] outline-none"
                            style={{ background: 'var(--rail-bg)', color: 'var(--sidebar-fg)', border: '1px solid var(--sidebar-accent)' }}
                          />
                        ) : (
                          <span
                            onDoubleClick={(e) => {
                              e.stopPropagation()
                              setWsDraft(ws.title)
                              setEditingWSId(ws.id)
                            }}
                            title="Double-click to rename · Right-click for menu"
                            className="font-semibold truncate flex-1 text-[12.5px]"
                            style={{ color: ws.active ? 'var(--sidebar-fg)' : 'color-mix(in srgb, var(--sidebar-fg) 84%, transparent)' }}
                          >
                            {ws.title}
                          </span>
                        )}
                        {ws.permCount ? (
                          <span className="text-[10px] font-bold tabular-nums dodo-pulse" style={{ color: 'var(--warning)' }}>
                            ⚠{ws.permCount}
                          </span>
                        ) : ws.dirtyFiles ? (
                          <span className="text-[10px] tabular-nums font-mono-code" style={{ color: 'var(--sidebar-accent)' }}>
                            Δ{ws.dirtyFiles}
                          </span>
                        ) : ws.runningCount ? (
                          <span className="w-2 h-2 rounded-full dodo-pulse" style={{ background: 'var(--success)' }} />
                        ) : null}
                      </div>

                      {/* Branch & ports strip */}
                      {(ws.branch || wsPorts.length > 0 || ws.isWorktree) && (
                        <div className="flex flex-wrap items-center gap-1 px-6 pb-1.5 text-[10px] font-mono-code" style={{ color: 'var(--sidebar-muted)' }}>
                          {ws.branch && (
                            <span className="inline-flex items-center gap-1 truncate max-w-[140px]">
                              <GitBranch size={9.5} style={{ color: 'var(--sidebar-accent)' }} />
                              {ws.branch}
                            </span>
                          )}
                          {ws.isWorktree && (
                            <span
                              className="px-1.5 rounded text-[9px] font-semibold"
                              style={{ background: 'color-mix(in srgb, var(--sidebar-accent) 20%, transparent)', color: 'var(--sidebar-accent)' }}
                            >
                              wt
                            </span>
                          )}
                          {wsPorts.map((pt) => {
                            const url = pt.url || `http://127.0.0.1:${pt.port}`
                            return (
                              <button
                                key={`${pt.paneId}-${pt.port}`}
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation()
                                  openExternalURL(url)
                                }}
                                onContextMenu={(e) => {
                                  e.preventDefault()
                                  e.stopPropagation()
                                  openContextMenu(e.clientX, e.clientY, [
                                    { id: 'pt-open', label: `Open :${pt.port} in Browser`, icon: <ExternalLink size={13} />, onSelect: () => openExternalURL(url) },
                                    { id: 'pt-copy', label: 'Copy URL', icon: <Copy size={13} />, onSelect: () => copyText(url, url) },
                                  ])
                                }}
                                className="px-1.5 rounded hover:brightness-110 transition"
                                style={{ background: 'color-mix(in srgb, var(--success) 20%, transparent)', color: 'var(--success)' }}
                              >
                                :{pt.port}
                              </button>
                            )
                          })}
                        </div>
                      )}

                      {/* Nested Tabs -> Panes */}
                      {isExp && (
                        <div
                          className="ml-3.5 pl-1.5 mr-2 mb-1.5 flex flex-col gap-0.5"
                          style={{ borderLeft: '1px solid color-mix(in srgb, var(--sidebar-border) 85%, transparent)' }}
                        >
                          {ws.tabs.map((tab) => (
                            <div key={tab.id} className="flex flex-col gap-0.5">
                              {ws.tabs.length > 1 && (
                                <button
                                  type="button"
                                  onClick={() => void switchWorkspace(ws.id, tab.id)}
                                  className="px-2 pt-1 pb-0.5 text-left text-[9.5px] uppercase tracking-wider font-semibold truncate opacity-75 hover:opacity-100"
                                  style={{ color: tab.active && ws.active ? 'var(--sidebar-accent)' : 'var(--sidebar-muted)' }}
                                >
                                  {tab.index}. {tab.title}
                                </button>
                              )}
                              {tab.panes.map((p) => {
                                const isSel = p.active && tab.active && ws.active
                                return (
                                  <div
                                    key={p.uid}
                                    onClick={() => void switchWorkspace(ws.id, tab.id, p.id)}
                                    onContextMenu={(e) => openPaneMenu(e, ws.id, tab.id, p)}
                                    className="w-full pl-4 pr-2 py-1 rounded-[6px] flex items-center gap-1.5 cursor-pointer text-[11.5px] transition-colors hover:bg-[var(--sidebar-active)]"
                                    style={{
                                      color: isSel ? 'var(--sidebar-fg)' : 'var(--sidebar-muted)',
                                      background: isSel ? 'var(--sidebar-active)' : undefined,
                                      opacity: p.hidden ? 0.55 : 1,
                                    }}
                                  >
                                    <span
                                      className={`w-1.5 h-1.5 rounded-full shrink-0 ${p.running ? 'dodo-pulse' : ''}`}
                                      style={{ background: stateDotColor(p) }}
                                    />
                                    {paneKindIcon(p.kind)}
                                    {editingPaneUid === p.uid ? (
                                      <input
                                        autoFocus
                                        value={paneDraft}
                                        onClick={(e) => e.stopPropagation()}
                                        onChange={(e) => setPaneDraft(e.target.value)}
                                        onKeyDown={(e) => {
                                          if (isIMEComposing(e)) return
                                          if (e.key === 'Enter') {
                                            void renamePane(p.uid, paneDraft)
                                            setEditingPaneUid(null)
                                          } else if (e.key === 'Escape') {
                                            e.stopPropagation()
                                            setEditingPaneUid(null)
                                          }
                                        }}
                                        onBlur={() => {
                                          if (paneDraft.trim() && paneDraft !== p.title) void renamePane(p.uid, paneDraft)
                                          setEditingPaneUid(null)
                                        }}
                                        className="h-4 flex-1 min-w-0 px-1 rounded text-[11px] outline-none"
                                        style={{ background: 'var(--rail-bg)', color: 'var(--sidebar-fg)', border: '1px solid var(--sidebar-accent)' }}
                                      />
                                    ) : (
                                      <span className="truncate flex-1">{p.title}</span>
                                    )}
                                    {p.hidden && <span className="text-[9px] uppercase opacity-70">hid</span>}
                                  </div>
                                )
                              })}
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  )
                })}

                <button
                  type="button"
                  onClick={() => setNewWorkspaceModalOpen(true)}
                  className="mt-1.5 h-8 px-2.5 rounded-[8px] flex items-center justify-center gap-1.5 text-[12px] font-medium transition-colors hover:bg-[var(--sidebar-active)]"
                  style={{
                    color: 'var(--sidebar-accent)',
                    border: '1px dashed color-mix(in srgb, var(--sidebar-accent) 45%, transparent)',
                  }}
                >
                  <Plus size={13} />
                  <span>New Workspace</span>
                </button>
              </>
            )}

            {sidebarMode === 'agents' && (
              <div className="flex flex-col gap-2">
                {allAgents.length === 0 ? (
                  <div className="p-3 text-[12px]" style={{ color: 'var(--sidebar-muted)' }}>
                    No active agents yet. Launch one below.
                  </div>
                ) : (
                  allAgents.map(({ pane, wsTitle, branch }) => {
                    const isBlocked = pane.blocked || (pane.pendingPermissions || 0) > 0 || pane.state === 'permission'
                    const pendingPerm = snapshot?.permissions.find((pr) => pr.paneUid === pane.uid)
                    return (
                      <div
                        key={pane.uid}
                        onClick={() => void switchWorkspace(pane.workspaceId, pane.tabId, pane.id)}
                        onContextMenu={(e) => openAgentMenu(e, pane)}
                        className="p-2.5 rounded-[9px] cursor-pointer transition-colors hover:bg-[var(--sidebar-active)]"
                        style={{
                          background: isBlocked
                            ? 'color-mix(in srgb, var(--warning) 16%, var(--sidebar-surface))'
                            : 'var(--sidebar-surface)',
                          border: `1px solid ${isBlocked ? 'color-mix(in srgb, var(--warning) 55%, transparent)' : 'var(--sidebar-border)'}`,
                        }}
                      >
                        <div className="flex items-center justify-between gap-1.5">
                          <div className="flex items-center gap-1.5 min-w-0">
                            <span
                              className={`w-2 h-2 rounded-full shrink-0 ${pane.running || isBlocked ? 'dodo-pulse' : ''}`}
                              style={{ background: stateDotColor(pane) }}
                            />
                            <span className="font-semibold text-[12px] truncate" style={{ color: 'var(--sidebar-fg)' }}>
                              {pane.agentName || pane.title}
                            </span>
                          </div>
                          <span
                            className="text-[9.5px] uppercase tracking-wide font-semibold shrink-0"
                            style={{ color: isBlocked ? 'var(--warning)' : 'var(--sidebar-muted)' }}
                          >
                            {isBlocked ? 'Approval' : pane.state}
                          </span>
                        </div>
                        <div className="mt-1 text-[10.5px] truncate" style={{ color: 'var(--sidebar-muted)' }}>
                          {wsTitle}{branch ? ` · ${branch}` : ''}{pane.model ? ` · ${pane.model}` : ''}
                        </div>
                        {isBlocked && pendingPerm && (
                          <div className="mt-2 pt-2 flex flex-col gap-1.5" style={{ borderTop: '1px solid var(--sidebar-border)' }}>
                            <div className="flex items-center gap-1 text-[10.5px] truncate" style={{ color: 'var(--warning)' }}>
                              <ShieldAlert size={11} className="shrink-0" />
                              <span className="truncate">{pendingPerm.title}</span>
                            </div>
                            {pendingPerm.source === 'native' && (
                              <div className="flex gap-1">
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    void approvePermission(pane.uid, pendingPerm.id, 'allow')
                                  }}
                                  className="flex-1 h-6 rounded-[6px] text-[10.5px] font-semibold"
                                  style={{ background: 'var(--success)', color: 'var(--on-success)' }}
                                >
                                  Allow
                                </button>
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    void approvePermission(pane.uid, pendingPerm.id, 'deny')
                                  }}
                                  className="flex-1 h-6 rounded-[6px] text-[10.5px] font-semibold"
                                  style={{ background: 'var(--rail-bg)', color: 'var(--danger)', border: '1px solid var(--sidebar-border)' }}
                                >
                                  Deny
                                </button>
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    )
                  })
                )}

                {/* Quick CLI launchers */}
                {(snapshot?.launchTools?.length || 0) > 0 && (
                  <div className="mt-1 pt-2" style={{ borderTop: '1px solid var(--sidebar-border)' }}>
                    <div className="px-1 pb-1.5 text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--sidebar-muted)' }}>
                      Quick Launch
                    </div>
                    <div className="flex flex-wrap gap-1">
                      {snapshot!.launchTools.map((tool) => (
                        <button
                          key={tool.id}
                          type="button"
                          onClick={() => void newTab('terminal', tool.id)}
                          className="h-6 px-2 rounded-full text-[10.5px] font-medium inline-flex items-center gap-1 hover:bg-[var(--sidebar-active)]"
                          style={{ background: 'var(--sidebar-surface)', color: 'var(--sidebar-fg)', border: '1px solid var(--sidebar-border)' }}
                        >
                          <Bot size={10} style={{ color: 'var(--sidebar-accent)' }} />
                          <span>{tool.label}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            )}

            {sidebarMode === 'files' && (
              <div className="flex flex-col gap-0.5">
                {(fileTree?.rows || []).map((row) => {
                  const normRow = row.relPath.replace(/\\/g, '/').replace(/^\.\//, '')
                  const normOpen = fileViewer?.open
                    ? fileViewer.path.replace(/\\/g, '/').replace(/^\.\//, '')
                    : ''
                  const isOpenFile = !row.dir && Boolean(normOpen) && normOpen === normRow
                  return (
                    <button
                      key={row.path}
                      type="button"
                      draggable={!row.dir}
                      onDragStart={(e) => {
                        if (row.dir) return
                        e.dataTransfer.setData('application/x-dodo-file', row.relPath)
                        e.dataTransfer.setData('text/plain', `@${row.relPath}`)
                        e.dataTransfer.effectAllowed = 'copy'
                      }}
                      onClick={() => {
                        if (row.dir) void loadFiles({ togglePath: row.path })
                        else toggleFileViewer(row.relPath, { workspaceId: activeWSID })
                      }}
                      onContextMenu={(e) => openFileRowMenu(e, row)}
                      style={{
                        paddingLeft: `${6 + row.depth * 12}px`,
                        background: isOpenFile ? 'var(--sidebar-active)' : undefined,
                        color: isOpenFile
                          ? 'var(--sidebar-fg)'
                          : row.dir
                            ? 'var(--sidebar-fg)'
                            : 'color-mix(in srgb, var(--sidebar-fg) 80%, transparent)',
                      }}
                      className="w-full pr-2 py-1 rounded-[6px] flex items-center gap-1.5 text-left text-[11.5px] hover:bg-[var(--sidebar-active)] cursor-pointer"
                      title={
                        row.dir
                          ? row.relPath
                          : isOpenFile
                            ? `${row.relPath} (click again to hide)`
                            : `${row.relPath} (click to preview · drag into Agent to cite)`
                      }
                    >
                      {row.dir ? (
                        <>
                          {row.expanded ? <ChevronDown size={11} style={{ color: 'var(--sidebar-muted)' }} /> : <ChevronRight size={11} style={{ color: 'var(--sidebar-muted)' }} />}
                          {row.expanded ? (
                            <FolderOpen size={12} style={{ color: 'var(--sidebar-accent)' }} className="shrink-0" />
                          ) : (
                            <Folder size={12} style={{ color: 'var(--sidebar-accent)' }} className="shrink-0" />
                          )}
                        </>
                      ) : (
                        <FileTypeIcon name={row.name} size={12} className="ml-3" />
                      )}
                      <span className="truncate font-mono-code flex-1">{row.name}</span>
                      {isOpenFile && (
                        <span
                          className="w-1.5 h-1.5 rounded-full shrink-0"
                          style={{ background: 'var(--sidebar-accent)' }}
                        />
                      )}
                    </button>
                  )
                })}
                {(fileTree?.rows || []).length === 0 && (
                  <div className="p-3 text-[11.5px]" style={{ color: 'var(--sidebar-muted)' }}>
                    {loadingFiles ? 'Loading files...' : 'No matching files.'}
                  </div>
                )}
              </div>
            )}

            {sidebarMode === 'changes' && (() => {
              const currentSnap = diffSnap && diffSnap.workspaceId === activeWSID ? diffSnap : null
              const q = panelFilter.trim().toLowerCase()
              const wsReviewFiles = currentSnap?.files || []
              const filteredWsReview = q ? wsReviewFiles.filter((f) => f.relPath.toLowerCase().includes(q)) : wsReviewFiles
              const gitFiles = (currentSnap?.gitFiles || []).filter((f) => !q || f.path.toLowerCase().includes(q))
              const reviewSet = new Set(wsReviewFiles.map((f) => f.relPath))
              const stagedGitFiles = gitFiles.filter((f) => f.staged)
              const unstagedOnlyGitFiles = gitFiles.filter((f) => (f.unstaged || f.untracked || f.conflicted) && !reviewSet.has(f.path))
              const hasAny = filteredWsReview.length > 0 || stagedGitFiles.length > 0 || unstagedOnlyGitFiles.length > 0
              return (
                <div className="flex flex-col gap-1.5">
                  {currentSnap?.branch && (
                    <div className="px-2 py-1 rounded-[7px] flex items-center justify-between text-[11px] font-mono-code" style={{ background: 'var(--sidebar-surface)', color: 'var(--sidebar-muted)' }}>
                      <span className="inline-flex items-center gap-1 truncate">
                        <GitBranch size={11} style={{ color: 'var(--sidebar-accent)' }} />
                        <span className="truncate">{currentSnap.branch}</span>
                      </span>
                      <span className="shrink-0">
                        {currentSnap.ahead ? <span style={{ color: 'var(--success)' }}>↑{currentSnap.ahead} </span> : null}
                        {currentSnap.behind ? <span style={{ color: 'var(--warning)' }}>↓{currentSnap.behind}</span> : null}
                      </span>
                    </div>
                  )}

                  {!hasAny ? (
                    <div className="p-3 text-[12px]" style={{ color: 'var(--sidebar-muted)' }}>
                      {loadingDiff || !currentSnap ? 'Checking diff...' : 'Working tree clean.'}
                    </div>
                  ) : (
                    <>
                      <div className="flex items-center gap-1 px-0.5">
                        {!q && wsReviewFiles.length > 0 && (
                          <button
                            type="button"
                            onClick={() => void runSidebarDiffOp('accept_all')}
                            className="flex-1 h-6 rounded-[6px] text-[10.5px] font-semibold cursor-pointer"
                            style={{ background: 'color-mix(in srgb, var(--success) 20%, transparent)', color: 'var(--success)' }}
                          >
                            Accept All ({wsReviewFiles.length})
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => void focusOrOpenPaneKind('diff')}
                          className={`${!q && wsReviewFiles.length > 0 ? '' : 'flex-1 '}h-6 px-2.5 rounded-[6px] text-[10.5px] font-medium hover:bg-[var(--sidebar-active)] cursor-pointer`}
                          style={{ background: 'var(--sidebar-surface)', color: 'var(--sidebar-fg)' }}
                        >
                          Open Workbench
                        </button>
                      </div>

                      {filteredWsReview.length > 0 && (
                        <div className="flex flex-col gap-0.5">
                          <div className="px-2 pt-0.5 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--sidebar-muted)' }}>
                            Pending Review ({filteredWsReview.length})
                          </div>
                          {filteredWsReview.map((f) => {
                            const badge = statusBadge({ baseExists: f.baseExists, currExists: f.currExists })
                            const { dir, name } = splitFilePath(f.relPath)
                            const isStagedOnly = Boolean(f.gitStaged && !f.gitUnstaged)
                            return (
                              <div
                                key={f.absPath}
                                onClick={() => void openDiffFile(f.absPath)}
                                onContextMenu={(e) => openDiffRowMenu(e, f)}
                                className="group/srow w-full px-2 py-1.5 rounded-[7px] text-left flex items-center justify-between gap-1.5 hover:bg-[var(--sidebar-active)] transition-colors cursor-pointer"
                                title={f.relPath}
                              >
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <span className="font-mono-code text-[10px] font-bold shrink-0 w-3 text-center" style={{ color: badge.color }}>
                                    {badge.letter}
                                  </span>
                                  <FileTypeIcon name={name} size={12} />
                                  <span className="font-mono-code text-[11.5px] truncate" style={{ color: 'var(--sidebar-fg)' }}>
                                    {dir ? <span style={{ color: 'var(--sidebar-muted)' }}>{dir}/</span> : null}
                                    {name}
                                  </span>
                                </div>
                                <span className="inline-flex items-center gap-1 shrink-0">
                                  <button
                                    type="button"
                                    onClick={(e) => {
                                      e.stopPropagation()
                                      void runSidebarGitStageOp(isStagedOnly ? 'unstage_file' : 'stage_file', f.relPath)
                                    }}
                                    title={isStagedOnly ? 'Unstage' : 'Stage'}
                                    className="opacity-0 group-hover/srow:opacity-100 h-4 w-4 rounded flex items-center justify-center hover:bg-[var(--rail-bg)] cursor-pointer"
                                    style={{ color: isStagedOnly ? 'var(--warning)' : 'var(--sidebar-accent)' }}
                                  >
                                    {isStagedOnly ? <Minus size={10} /> : <Plus size={10} />}
                                  </button>
                                  <span className="group-hover/srow:hidden inline-flex items-center gap-1.5">
                                    {renderDiffBars(f.added, f.removed)}
                                    <span className="text-[10px] font-mono-code tabular-nums">
                                      <span style={{ color: 'var(--success)' }}>+{f.added}</span>{' '}
                                      <span style={{ color: 'var(--danger)' }}>-{f.removed}</span>
                                    </span>
                                  </span>
                                </span>
                              </div>
                            )
                          })}
                        </div>
                      )}

                      {stagedGitFiles.length > 0 && (
                        <div className="flex flex-col gap-0.5 pt-1">
                          <div className="px-2 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--success)' }}>
                            Staged ({stagedGitFiles.length})
                          </div>
                          {stagedGitFiles.map((gf) => {
                            const badge = statusBadge(gf)
                            const { dir, name } = splitFilePath(gf.path)
                            return (
                              <div
                                key={`st:${gf.path}`}
                                onClick={() => void focusOrOpenPaneKind('diff')}
                                className="group/srow w-full px-2 py-1 rounded-[7px] flex items-center justify-between gap-1.5 hover:bg-[var(--sidebar-active)] cursor-pointer"
                                title={gf.path}
                              >
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <span className="font-mono-code text-[10px] font-bold shrink-0 w-3 text-center" style={{ color: badge.color }}>
                                    {badge.letter}
                                  </span>
                                  <FileTypeIcon name={name} size={12} />
                                  <span className="font-mono-code text-[11px] truncate" style={{ color: 'var(--sidebar-fg)' }}>
                                    {dir ? <span style={{ color: 'var(--sidebar-muted)' }}>{dir}/</span> : null}
                                    {name}
                                  </span>
                                </div>
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    void runSidebarGitStageOp('unstage_file', gf.path, gf.oldPath)
                                  }}
                                  title="Unstage"
                                  className="opacity-0 group-hover/srow:opacity-100 h-4 w-4 rounded flex items-center justify-center hover:bg-[var(--rail-bg)] cursor-pointer shrink-0"
                                  style={{ color: 'var(--warning)' }}
                                >
                                  <Minus size={10} />
                                </button>
                              </div>
                            )
                          })}
                        </div>
                      )}

                      {unstagedOnlyGitFiles.length > 0 && (
                        <div className="flex flex-col gap-0.5 pt-1">
                          <div className="px-2 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--sidebar-accent)' }}>
                            Unstaged Changes ({unstagedOnlyGitFiles.length})
                          </div>
                          {unstagedOnlyGitFiles.map((gf) => {
                            const badge = statusBadge(gf)
                            const { dir, name } = splitFilePath(gf.path)
                            return (
                              <div
                                key={`un:${gf.path}`}
                                onClick={() => void focusOrOpenPaneKind('diff')}
                                className="group/srow w-full px-2 py-1 rounded-[7px] flex items-center justify-between gap-1.5 hover:bg-[var(--sidebar-active)] cursor-pointer"
                                title={gf.path}
                              >
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <span className="font-mono-code text-[10px] font-bold shrink-0 w-3 text-center" style={{ color: badge.color }}>
                                    {badge.letter}
                                  </span>
                                  <FileTypeIcon name={name} size={12} />
                                  <span className="font-mono-code text-[11px] truncate" style={{ color: 'var(--sidebar-fg)' }}>
                                    {dir ? <span style={{ color: 'var(--sidebar-muted)' }}>{dir}/</span> : null}
                                    {name}
                                  </span>
                                </div>
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    void runSidebarGitStageOp('stage_file', gf.path, gf.oldPath)
                                  }}
                                  title="Stage"
                                  className="opacity-0 group-hover/srow:opacity-100 h-4 w-4 rounded flex items-center justify-center hover:bg-[var(--rail-bg)] cursor-pointer shrink-0"
                                  style={{ color: 'var(--sidebar-accent)' }}
                                >
                                  <Plus size={10} />
                                </button>
                              </div>
                            )
                          })}
                        </div>
                      )}
                    </>
                  )}
                </div>
              )
            })()}

            {sidebarMode === 'groups' && (
              <div className="flex flex-col gap-1.5">
                <div className="flex items-center justify-between px-1 text-[10.5px]" style={{ color: 'var(--sidebar-muted)' }}>
                  <span>Agent Rooms</span>
                  <button
                    type="button"
                    onClick={() => setShowArchivedGroups((v) => !v)}
                    className="hover:underline"
                  >
                    {showArchivedGroups ? 'Hide archived' : 'Show archived'}
                  </button>
                </div>
                {groups.length === 0 ? (
                  <div
                    className="p-3 rounded-[9px] text-[11.5px] flex flex-col gap-2"
                    style={{ background: 'var(--sidebar-surface)', color: 'var(--sidebar-muted)', border: '1px solid var(--sidebar-border)' }}
                  >
                    <span>Create a room for parallel or /council multi-agent reviews.</span>
                    <button
                      type="button"
                      onClick={() => setNewGroupModalOpen(true)}
                      className="h-7 rounded-[6px] text-[11px] font-semibold"
                      style={{ background: 'var(--sidebar-accent)', color: 'var(--rail-bg)' }}
                    >
                      + New Group
                    </button>
                  </div>
                ) : (
                  groups.map((g) => (
                    <div
                      key={g.id}
                      onClick={() => void openGroupInPane(g.id)}
                      onContextMenu={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        openContextMenu(e.clientX, e.clientY, [
                          { type: 'header', label: `#${g.name}` },
                          { id: 'g-open', label: 'Open Group Room', icon: <Users size={13} />, onSelect: () => void openGroupInPane(g.id) },
                          {
                            id: 'g-export',
                            label: 'Export Markdown',
                            icon: <Download size={13} />,
                            onSelect: () => {
                              void callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
                                op: 'group.export',
                                group: g.id,
                              })
                                .then(async (res) => {
                                  if (!res.markdown) {
                                    toast('Nothing to export', 'info')
                                    return
                                  }
                                  if (!navigator.clipboard?.writeText) {
                                    toast('Clipboard API unavailable', 'warning')
                                    return
                                  }
                                  await navigator.clipboard.writeText(res.markdown)
                                  toast(`Exported #${g.name} to clipboard`, 'success')
                                })
                                .catch((err) => toast(err instanceof Error ? err.message : 'Export failed', 'danger'))
                            },
                          },
                          {
                            id: 'g-arch',
                            label: g.archived ? 'Unarchive Group' : 'Archive Group',
                            icon: <Users size={13} />,
                            onSelect: () => {
                              void callRPC(activeProjectId, 'mux.group', {
                                op: g.archived ? 'group.unarchive' : 'group.archive',
                                group: g.id,
                              }).then(() => refreshGroups())
                            },
                          },
                          { type: 'separator' },
                          {
                            id: 'g-del',
                            label: 'Delete Group',
                            icon: <Trash2 size={13} />,
                            danger: true,
                            onSelect: async () => {
                              const ok = await requestConfirm({
                                title: `Delete group #${g.name}?`,
                                description: 'This permanently deletes the room history and stops active dispatches.',
                                confirmLabel: 'Delete Group',
                                tone: 'danger',
                              })
                              if (!ok) return
                              void callRPC(activeProjectId, 'mux.group', {
                                op: 'group.delete',
                                group: g.id,
                              })
                                .then(() => {
                                  void refreshGroups()
                                  toast(`Deleted #${g.name}`, 'info')
                                })
                                .catch((err) => toast(err instanceof Error ? err.message : 'Delete failed', 'danger'))
                            },
                          },
                        ])
                      }}
                      className="p-2.5 rounded-[9px] cursor-pointer hover:bg-[var(--sidebar-active)] transition-colors"
                      style={{
                        background: 'var(--sidebar-surface)',
                        border: '1px solid var(--sidebar-border)',
                        opacity: g.archived ? 0.65 : 1,
                      }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex items-center gap-2 min-w-0">
                          <span
                            className="w-5 h-5 rounded-[6px] text-[10px] font-bold flex items-center justify-center shrink-0 uppercase text-white"
                            style={{ background: groupMonogramColor(g.name) }}
                          >
                            {g.name.slice(0, 1)}
                          </span>
                          <span className="font-semibold text-[12px] truncate" style={{ color: 'var(--sidebar-fg)' }}>
                            #{g.name}
                          </span>
                        </div>
                        <span
                          className="px-1.5 py-0.5 rounded text-[9px] uppercase font-semibold shrink-0"
                          style={{ background: 'var(--rail-bg)', color: 'var(--sidebar-accent)' }}
                        >
                          {g.mode || 'parallel'}
                        </span>
                      </div>
                      {g.topic && (
                        <div className="mt-0.5 text-[10.5px] truncate" style={{ color: 'var(--sidebar-muted)' }}>
                          {g.topic}
                        </div>
                      )}
                      <div className="mt-1 text-[10px]" style={{ color: 'var(--sidebar-muted)' }}>
                        {g.memberCount} member{g.memberCount === 1 ? '' : 's'}
                        {g.archived ? ' · archived' : ''}
                      </div>
                    </div>
                  ))
                )}
              </div>
            )}
          </div>

          {/* Drag resize handle (double-click resets to 264px) */}
          <div
            onPointerDown={startResize}
            onDoubleClick={() => setSidebarWidth(264)}
            title="Drag to resize · Double-click to reset"
            className="absolute top-0 right-0 w-1.5 h-full cursor-col-resize hover:bg-[var(--sidebar-accent)] opacity-0 hover:opacity-65 transition-opacity"
          />
        </aside>
      )}
    </div>
  )
}
