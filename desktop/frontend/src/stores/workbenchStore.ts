import { create } from 'zustand'
import { callRPC, fetchHealth, fetchProjects, openProject, RPCError } from '../api/client'
import { initDesktopBridge, openNativeFolderDialog, setDesktopDockBadge } from '../api/desktop'
import { connectEventsWS } from '../api/events'
import type {
  DensityMode,
  GlassMaterial,
  GroupDTO,
  GroupResponseDTO,
  GUIAgentSnapshotResponse,
  GUIImageAttachment,
  GUISnapshotResponse,
  GUIThemeDTO,
  GUIThemesResponse,
  HealthResponse,
  MuxSessionSnapshotResponseDTO,
  ProjectSummary,
  SidebarMode,
} from '../api/types'
import {
  applyDensity,
  applyMaterial,
  applyTheme,
  DEFAULT_MIST_NAVY_THEME,
  loadSavedDensity,
  loadSavedMaterial,
} from '../theme/applyTheme'
import type { ContextMenuItem } from '../components/shared/ContextMenu'

export interface ConfirmOptions {
  title: string
  description?: string
  confirmLabel?: string
  cancelLabel?: string
  tone?: 'danger' | 'warning' | 'accent'
}

export interface ToastItem {
  id: string
  message: string
  tone: 'info' | 'success' | 'warning' | 'danger'
}

export interface AgentDraftPaste {
  id: string
  text: string
  lines: number
}

export interface AgentDraft {
  prompt: string
  pastes: AgentDraftPaste[]
  images: GUIImageAttachment[]
  effort: string
}

export type GroupComposerMode = 'ask' | 'discuss' | 'council' | 'critique' | 'summarize'

export interface GroupDraft {
  draft: string
  replyToCode: string | null
  mode?: GroupComposerMode
  targets?: string[]
}

export interface PaneDragState {
  uid: string
  title: string
  kind: string
  workspaceId: number
  tabId: number
  x: number
  y: number
  targetPaneUid: string | null
  targetZone: 'left' | 'right' | 'top' | 'bottom' | 'swap' | null
  targetTabId: number | null
  targetTabLabel: string | null
  targetNewTab: boolean
}

export interface FileViewerState {
  open: boolean
  workspaceId: number
  path: string
  line?: number
  nonce: number
}

function normalizeViewerPath(p: string): string {
  return (p || '').replace(/\\/g, '/').replace(/^\.\//, '').replace(/^\/+/, '').trim()
}

export interface WorkbenchState {
  health: HealthResponse | null
  authRequired: boolean
  loading: boolean
  connectionStatus: 'connected' | 'reconnecting' | 'disconnected'
  projects: ProjectSummary[]
  activeProjectId: string
  snapshot: GUISnapshotResponse | null
  agentSnapshots: Record<string, GUIAgentSnapshotResponse>
  themes: GUIThemeDTO[]
  activeTheme: GUIThemeDTO
  previewTheme: GUIThemeDTO | null
  density: DensityMode
  glassMaterial: GlassMaterial
  isDesktop: boolean
  desktopPlatform: string

  // Chrome & layout state
  sidebarPanelOpen: boolean
  sidebarWidth: number
  sidebarMode: SidebarMode
  terminalScrollback: number
  permissionDrawerOpen: boolean
  commandPaletteOpen: boolean
  newWorkspaceModalOpen: boolean
  quickOpenModalOpen: boolean
  newGroupModalOpen: boolean
  tasksDrawerOpen: boolean
  scriptsModalOpen: boolean
  pendingCitation: { text: string; targetKind: 'agent' | 'group'; nonce: number } | null
  filesOpenRevision: number
  pendingFileJump: { path: string; line?: number } | null
  diffTargetPath: string | null
  contextMenu: { x: number; y: number; items: ContextMenuItem[] } | null
  confirmState: ConfirmOptions | null
  groupList: GroupDTO[]
  groupRevision: number
  diffRevision: number
  inboxRevision: number
  orchestrationRevision: number
  settingsRevision: number
  zenMode: boolean
  passthroughLock: boolean
  toasts: ToastItem[]
  agentDrafts: Record<string, AgentDraft>
  groupDrafts: Record<string, GroupDraft>
  recentCommandIds: string[]
  paneDrag: PaneDragState | null
  fileViewer: FileViewerState | null

  // Actions
  bootstrap: () => Promise<void>
  selectProject: (projectId: string) => Promise<void>
  openProjectPath: (path: string) => Promise<boolean>
  openProjectFolderDialog: () => Promise<boolean>
  refreshSnapshot: () => Promise<void>
  refreshAgent: (paneUid: string) => Promise<void>
  setGlassMaterial: (material: GlassMaterial) => void

  // Chrome setters
  toggleSidebar: () => void
  setSidebarWidth: (w: number) => void
  setSidebarMode: (mode: SidebarMode) => void
  toggleSidebarMode: (mode: SidebarMode) => void
  setTerminalScrollback: (lines: number) => void
  openContextMenu: (x: number, y: number, items: ContextMenuItem[]) => void
  closeContextMenu: () => void
  requestConfirm: (opts: ConfirmOptions) => Promise<boolean>
  resolveConfirm: (ok: boolean) => void
  openDiffFile: (absPath: string) => Promise<void>
  clearDiffTargetPath: () => void
  clearPendingFileJump: () => void
  runCommandInTerminal: (command: string) => Promise<void>
  closeOtherTabs: (workspaceId: number, keepTabId: number) => Promise<void>
  setPermissionDrawerOpen: (open: boolean) => void
  setCommandPaletteOpen: (open: boolean) => void
  setNewWorkspaceModalOpen: (open: boolean) => void
  setQuickOpenModalOpen: (open: boolean) => void
  setNewGroupModalOpen: (open: boolean) => void
  setTasksDrawerOpen: (open: boolean) => void
  setScriptsModalOpen: (open: boolean) => void
  closeTopmostOverlay: () => boolean
  setAgentDraft: (paneUid: string, patch: Partial<AgentDraft>) => void
  clearAgentDraft: (paneUid: string) => void
  setGroupDraft: (groupId: string, patch: Partial<GroupDraft>) => void
  clearGroupDraft: (groupId: string) => void
  recordRecentCommand: (id: string) => void
  setPaneDrag: (drag: PaneDragState | null) => void
  clearPaneDrag: () => void
  toggleFileViewer: (path: string, opts?: { workspaceId?: number; line?: number }) => void
  closeFileViewer: () => void
  toggleFloatingTerminal: (opts?: { cmd?: string; title?: string }) => Promise<void>
  closeFloatingTerminal: () => Promise<void>
  toggleSyncInput: () => Promise<void>
  balanceLayout: () => Promise<void>
  breakPane: (target: string) => Promise<void>
  respawnPane: (target: string) => Promise<void>
  renameWorkspace: (target: string, title: string) => Promise<void>
  renameTab: (workspace: string, tab: string, title: string) => Promise<void>
  renamePane: (target: string, title: string) => Promise<void>
  saveSession: () => Promise<void>
  restoreSession: (force?: boolean) => Promise<void>
  insertCitation: (text: string, targetKind: 'agent' | 'group') => void
  clearCitation: () => void
  refreshGroups: () => Promise<void>
  togglePaneKind: (kind: 'diff' | 'files' | 'group' | 'inbox' | 'config' | 'terminal' | 'agent') => Promise<void>
  focusOrOpenPaneKind: (kind: 'diff' | 'files' | 'group' | 'inbox' | 'config' | 'terminal' | 'agent') => Promise<void>
  openFileInPane: (path: string, line?: number) => Promise<void>
  openGroupInPane: (groupId: string) => Promise<void>
  jumpToPaneTarget: (opts: { paneRef?: string; paneId?: number; workspaceId?: number }) => Promise<boolean>
  toggleZenMode: () => void
  togglePassthroughLock: () => void
  setDensity: (d: DensityMode) => void
  setPreviewTheme: (theme: GUIThemeDTO | null) => void
  setTheme: (name: string) => Promise<void>
  toast: (message: string, tone?: ToastItem['tone']) => void
  dismissToast: (id: string) => void

  // Workbench RPC actions
  switchWorkspace: (workspaceId: number, tabId?: number, paneId?: number) => Promise<void>
  focusPane: (target: string) => Promise<void>
  newWorkspace: (opts: { title: string; worktree?: boolean; branch?: string; kind?: string }) => Promise<void>
  killWorkspace: (workspaceRef: string) => Promise<void>
  newTab: (kind?: string, agent?: string) => Promise<void>
  closeTab: (workspaceId: number, tabId: number) => Promise<void>
  moveTab: (workspaceId: number, tabId: number, newIndex: number) => Promise<void>
  movePaneToTab: (workspaceId: number, sourcePaneUid: string, targetTabId: number) => Promise<void>
  splitPane: (axis: 'horizontal' | 'vertical', kind: string, opts?: { target?: string; agent?: string; title?: string }) => Promise<void>
  zoomPane: (target?: string, mode?: 'toggle' | 'on' | 'off') => Promise<void>
  hidePane: (target: string) => Promise<void>
  showPane: (target: string) => Promise<void>
  killPane: (target: string) => Promise<void>
  applyLayoutPreset: (preset: string) => Promise<void>
  setLayoutRatio: (workspaceId: number, tabId: number, path: string[], ratio: number) => Promise<void>
  dockPane: (workspaceId: number, tabId: number, sourcePaneUid: string, targetPaneUid: string, position: 'left' | 'right' | 'top' | 'bottom' | 'swap') => Promise<void>

  // Agent & Permission actions
  sendAgentPrompt: (target: string, prompt: string, opts?: { images?: GUIImageAttachment[]; queue?: boolean; followUp?: boolean; effort?: string }) => Promise<void>
  agentOp: (target: string, op: string, opts?: { value?: string; providerId?: string; followUp?: boolean }) => Promise<void>
  approvePermission: (target: string, permissionId: string, decision: 'allow' | 'always' | 'deny' | 'cancel') => Promise<void>
  sendPTYInput: (target: string, text: string, termTabId?: number) => Promise<void>
  ptyTabOp: (op: 'new' | 'switch' | 'close' | 'rename' | 'move', target: string, opts?: { termTabId?: number; title?: string; cmd?: string; newIndex?: number }) => Promise<void>
}

let eventsCleanup: (() => void) | null = null
let snapTimer: number | null = null
let confirmResolver: ((ok: boolean) => void) | null = null
let projectGeneration = 0
let bootstrapPromise: Promise<void> | null = null
const agentTimers = new Map<string, number>()

function clearScheduledRefreshes(): void {
  if (snapTimer !== null) {
    window.clearTimeout(snapTimer)
    snapTimer = null
  }
  for (const id of agentTimers.values()) {
    window.clearTimeout(id)
  }
  agentTimers.clear()
}

function loadSavedSidebarWidth(): number {
  try {
    const raw = Number(localStorage.getItem('dodo-gui-sidebar-width'))
    if (Number.isFinite(raw) && raw >= 200 && raw <= 440) return raw
  } catch {
    // ignore
  }
  return 264
}

function loadRecentCommandIds(): string[] {
  try {
    const raw = localStorage.getItem('dodo-gui-recent-commands')
    if (!raw) return []
    const parsed = JSON.parse(raw)
    if (Array.isArray(parsed)) {
      return parsed.filter((x): x is string => typeof x === 'string').slice(0, 8)
    }
  } catch {
    // ignore
  }
  return []
}

const PRIMARY_MODALS_CLOSED = {
  commandPaletteOpen: false,
  quickOpenModalOpen: false,
  scriptsModalOpen: false,
  newWorkspaceModalOpen: false,
  newGroupModalOpen: false,
}

const EMPTY_AGENT_DRAFT: AgentDraft = { prompt: '', pastes: [], images: [], effort: '' }
const EMPTY_GROUP_DRAFT: GroupDraft = { draft: '', replyToCode: null, mode: 'ask', targets: [] }

function normalizeSnapshot(snap: GUISnapshotResponse): GUISnapshotResponse {
  return {
    ...snap,
    workspaces: (snap.workspaces || []).map((ws) => ({
      ...ws,
      tabs: (ws.tabs || []).map((tab) => ({
        ...tab,
        hiddenIds: tab.hiddenIds || [],
        panes: (tab.panes || []).map((p) => ({
          ...p,
          terminalTabs: p.terminalTabs || [],
        })),
      })),
    })),
    groups: snap.groups || [],
    permissions: snap.permissions || [],
    ports: snap.ports || [],
    launchTools: snap.launchTools || [],
  }
}

function normalizeAgentSnapshot(ag: GUIAgentSnapshotResponse): GUIAgentSnapshotResponse {
  return {
    ...ag,
    items: ag.items || [],
    plan: ag.plan || [],
    permissions: ag.permissions || [],
    queued: ag.queued || [],
    availableModels: ag.availableModels || [],
    availableAgents: ag.availableAgents || [],
    slashCommands: ag.slashCommands || [],
  }
}

function encodeBase64(text: string): string {
  const bytes = new TextEncoder().encode(text)
  let bin = ''
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i])
  return btoa(bin)
}

export const useWorkbenchStore = create<WorkbenchState>((set, get) => {
  const scheduleSnapshotRefresh = (delayMs = 80) => {
    if (snapTimer !== null) return
    snapTimer = window.setTimeout(() => {
      snapTimer = null
      void get().refreshSnapshot()
    }, delayMs)
  }

  const scheduleAgentRefresh = (paneUid: string, delayMs = 45) => {
    if (!paneUid || agentTimers.has(paneUid)) return
    const id = window.setTimeout(() => {
      agentTimers.delete(paneUid)
      void get().refreshAgent(paneUid)
    }, delayMs)
    agentTimers.set(paneUid, id)
  }

  const attachEvents = (projectId: string) => {
    if (eventsCleanup) {
      eventsCleanup()
      eventsCleanup = null
    }
    if (!projectId) return
    eventsCleanup = connectEventsWS({
      projectId,
      onStatus: (status, isReconnect) => {
        set({ connectionStatus: status })
        if (status === 'connected' && isReconnect && get().activeProjectId === projectId) {
          void get().refreshSnapshot()
          const snap = get().snapshot
          const ws = snap?.workspaces.find((w) => w.active) || snap?.workspaces[0]
          const tab = ws?.tabs.find((t) => t.active) || ws?.tabs[0]
          for (const p of tab?.panes || []) {
            if (p.kind === 'agent' && !p.hidden) void get().refreshAgent(p.uid)
          }
        }
      },
      onMessage: (msg) => {
        if (msg.type === 'projects') {
          if (JSON.stringify(get().projects) !== JSON.stringify(msg.projects)) {
            set({ projects: msg.projects })
          }
          return
        }
        if (msg.type === 'event') {
          const ev = msg.event
          if (ev.type === 'agent.updated' && ev.paneUid) {
            scheduleAgentRefresh(ev.paneUid, 45)
            return
          }
          if (ev.type === 'agent.permission' || ev.type === 'agent.turn_finished' || ev.type === 'agent.error') {
            if (ev.paneUid) void get().refreshAgent(ev.paneUid)
            if (ev.type === 'agent.turn_finished') {
              set((s) => ({ diffRevision: s.diffRevision + 1 }))
            }
            scheduleSnapshotRefresh(40)
            return
          }
          if (ev.type === 'diff.updated') {
            set((s) => ({ diffRevision: s.diffRevision + 1 }))
            scheduleSnapshotRefresh(80)
            return
          }
          if (ev.type.startsWith('group.')) {
            set((s) => ({ groupRevision: s.groupRevision + 1 }))
            void get().refreshGroups()
            scheduleSnapshotRefresh(80)
            return
          }
          if (ev.type.startsWith('inbox.')) {
            set((s) => ({ inboxRevision: s.inboxRevision + 1 }))
            scheduleSnapshotRefresh(60)
            return
          }
          if (ev.type.startsWith('orchestration.')) {
            set((s) => ({ orchestrationRevision: s.orchestrationRevision + 1 }))
            scheduleSnapshotRefresh(80)
            return
          }
          if (ev.type === 'settings.changed') {
            set((s) => ({ settingsRevision: s.settingsRevision + 1 }))
            scheduleSnapshotRefresh(80)
            return
          }
          if (ev.type === 'theme.changed') {
            const pId = get().activeProjectId
            if (pId) {
              void callRPC<GUIThemesResponse>(pId, 'gui.themes').then((res) => {
                const found = res.themes.find((t) => t.name === res.activeName) || get().activeTheme
                set({ themes: res.themes, activeTheme: found })
                if (!get().previewTheme) applyTheme(found)
              }).catch(() => {})
            }
            return
          }
          if (ev.type !== 'pane.output') {
            scheduleSnapshotRefresh(80)
          }
        }
      },
    })
  }

  const loadProjectData = async (projectId: string) => {
    const gen = ++projectGeneration
    clearScheduledRefreshes()
    const [rawSnap, themesRes] = await Promise.all([
      callRPC<GUISnapshotResponse>(projectId, 'gui.snapshot'),
      callRPC<GUIThemesResponse>(projectId, 'gui.themes'),
    ])
    if (gen !== projectGeneration) return
    const snap = normalizeSnapshot(rawSnap)
    const resolvedTheme =
      themesRes.themes.find((t) => t.name.toLowerCase() === themesRes.activeName.toLowerCase()) ||
      themesRes.themes[0] ||
      DEFAULT_MIST_NAVY_THEME
    applyTheme(resolvedTheme)
    setDesktopDockBadge((snap.permissions?.length || 0) + (snap.unreadInbox || 0))
    set({
      activeProjectId: projectId,
      snapshot: snap,
      themes: themesRes.themes,
      activeTheme: resolvedTheme,
      previewTheme: null,
      loading: false,
      agentSnapshots: {},
      ...(typeof snap.terminalScrollback === 'number' &&
      Number.isFinite(snap.terminalScrollback) &&
      snap.terminalScrollback >= 500 &&
      snap.terminalScrollback <= 100000
        ? { terminalScrollback: Math.round(snap.terminalScrollback) }
        : {}),
    })
    // Preload active agent panes so they render instantly.
    for (const ws of snap.workspaces) {
      if (!ws.active) continue
      for (const tab of ws.tabs) {
        if (!tab.active) continue
        for (const p of tab.panes) {
          if (p.kind === 'agent' && !p.hidden) {
            void get().refreshAgent(p.uid)
          }
        }
      }
    }
    attachEvents(projectId)
  }

  const runAction = async (action: string, payload?: unknown, refresh = true) => {
    const pId = get().activeProjectId
    if (!pId) return
    try {
      await callRPC(pId, action, payload)
      if (refresh) await get().refreshSnapshot()
    } catch (err) {
      get().toast(err instanceof Error ? err.message : String(err), 'danger')
    }
  }

  return {
    health: null,
    authRequired: false,
    loading: true,
    connectionStatus: 'disconnected',
    projects: [],
    activeProjectId: '',
    snapshot: null,
    agentSnapshots: {},
    themes: [DEFAULT_MIST_NAVY_THEME],
    activeTheme: DEFAULT_MIST_NAVY_THEME,
    previewTheme: null,
    density: loadSavedDensity(),
    glassMaterial: loadSavedMaterial(),
    isDesktop: false,
    desktopPlatform: 'web',

    sidebarPanelOpen: true,
    sidebarWidth: loadSavedSidebarWidth(),
    sidebarMode: 'spaces',
    terminalScrollback: 10000,
    permissionDrawerOpen: false,
    commandPaletteOpen: false,
    newWorkspaceModalOpen: false,
    quickOpenModalOpen: false,
    newGroupModalOpen: false,
    tasksDrawerOpen: false,
    scriptsModalOpen: false,
    pendingCitation: null,
    filesOpenRevision: 0,
    pendingFileJump: null,
    diffTargetPath: null,
    contextMenu: null,
    confirmState: null,
    groupList: [],
    groupRevision: 0,
    diffRevision: 0,
    inboxRevision: 0,
    orchestrationRevision: 0,
    settingsRevision: 0,
    zenMode: false,
    passthroughLock: false,
    toasts: [],
    agentDrafts: {},
    groupDrafts: {},
    recentCommandIds: loadRecentCommandIds(),
    paneDrag: null,
    fileViewer: null,

    bootstrap: async () => {
      if (bootstrapPromise) return bootstrapPromise
      bootstrapPromise = (async () => {
        const desktopCfg = await initDesktopBridge()
        const density = loadSavedDensity()
        const material = loadSavedMaterial()
        applyDensity(density)
        applyMaterial(material)
        applyTheme(DEFAULT_MIST_NAVY_THEME)
        set({
          density,
          glassMaterial: material,
          isDesktop: desktopCfg.isDesktop,
          desktopPlatform: desktopCfg.platform,
          loading: true,
          authRequired: false,
        })
        try {
          const [health, projects] = await Promise.all([fetchHealth(), fetchProjects()])
          set({ health, projects })
          const chosen =
            (health.defaultProjectId && projects.find((p) => p.id === health.defaultProjectId && p.running)?.id) ||
            projects.find((p) => p.running)?.id ||
            health.defaultProjectId ||
            ''
          if (chosen) {
            await loadProjectData(chosen)
          } else {
            set({ loading: false })
          }
        } catch (err) {
          if (err instanceof RPCError && err.status === 401) {
            set({ authRequired: true, loading: false })
            return
          }
          set({ loading: false })
          get().toast(err instanceof Error ? err.message : 'Failed to connect to Sheep', 'danger')
        }
      })().finally(() => {
        bootstrapPromise = null
      })
      return bootstrapPromise
    },

    selectProject: async (projectId) => {
      if (!projectId || projectId === get().activeProjectId) return
      set({ loading: true })
      try {
        await loadProjectData(projectId)
      } catch (err) {
        set({ loading: false })
        get().toast(err instanceof Error ? err.message : 'Failed to switch project', 'danger')
      }
    },

    openProjectPath: async (rawPath) => {
      try {
        const proj = await openProject(rawPath)
        const list = await fetchProjects()
        set({ projects: list })
        await loadProjectData(proj.id)
        get().toast(`Opened ${proj.name}`, 'success')
        return true
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to open project', 'danger')
        return false
      }
    },

    openProjectFolderDialog: async () => {
      const picked = await openNativeFolderDialog()
      if (!picked) return false
      return get().openProjectPath(picked)
    },

    setGlassMaterial: (material) => {
      applyMaterial(material)
      set({ glassMaterial: material })
    },

    refreshSnapshot: async () => {
      const pId = get().activeProjectId
      const gen = projectGeneration
      if (!pId) return
      try {
        const snap = await callRPC<GUISnapshotResponse>(pId, 'gui.snapshot')
        if (gen !== projectGeneration || get().activeProjectId !== pId) return
        const norm = normalizeSnapshot(snap)
        setDesktopDockBadge((norm.permissions?.length || 0) + (norm.unreadInbox || 0))
        const liveUIDs = new Set<string>()
        for (const ws of norm.workspaces) {
          for (const tab of ws.tabs) {
            for (const p of tab.panes) {
              liveUIDs.add(p.uid)
            }
          }
        }
        set((s) => {
          const prevAgents = s.agentSnapshots
          let pruned = prevAgents
          for (const uid of Object.keys(prevAgents)) {
            if (!liveUIDs.has(uid)) {
              if (pruned === prevAgents) pruned = { ...prevAgents }
              delete pruned[uid]
            }
          }
          const prevDrafts = s.agentDrafts
          let prunedDrafts = prevDrafts
          for (const uid of Object.keys(prevDrafts)) {
            if (!liveUIDs.has(uid)) {
              if (prunedDrafts === prevDrafts) prunedDrafts = { ...prevDrafts }
              delete prunedDrafts[uid]
            }
          }
          return {
            snapshot: norm,
            agentSnapshots: pruned,
            agentDrafts: prunedDrafts,
            ...(typeof norm.terminalScrollback === 'number' &&
            Number.isFinite(norm.terminalScrollback) &&
            norm.terminalScrollback >= 500 &&
            norm.terminalScrollback <= 100000
              ? { terminalScrollback: Math.round(norm.terminalScrollback) }
              : {}),
          }
        })
      } catch (err) {
        if (gen !== projectGeneration) return
        if (err instanceof RPCError && err.status === 401) {
          set({ authRequired: true })
        }
      }
    },

    refreshAgent: async (paneUid) => {
      const pId = get().activeProjectId
      const gen = projectGeneration
      if (!pId || !paneUid) return
      try {
        const ag = await callRPC<GUIAgentSnapshotResponse>(pId, 'gui.agent.snapshot', { target: paneUid })
        if (gen !== projectGeneration || get().activeProjectId !== pId) return
        set((s) => ({
          agentSnapshots: { ...s.agentSnapshots, [paneUid]: normalizeAgentSnapshot(ag) },
        }))
      } catch {
        // pane might have closed
      }
    },

    toggleSidebar: () =>
      set((s) => ({ sidebarPanelOpen: !s.sidebarPanelOpen })),
    setSidebarWidth: (w) => {
      const clamped = Math.max(200, Math.min(440, Math.round(w)))
      set({ sidebarWidth: clamped })
      try {
        localStorage.setItem('dodo-gui-sidebar-width', String(clamped))
      } catch {
        // ignore
      }
    },
    setSidebarMode: (mode) => set({ sidebarMode: mode, sidebarPanelOpen: true }),
    toggleSidebarMode: (mode) =>
      set((s) => {
        if (s.sidebarMode === mode && s.sidebarPanelOpen) {
          return { sidebarPanelOpen: false }
        }
        return { sidebarMode: mode, sidebarPanelOpen: true }
      }),
    setTerminalScrollback: (lines) => {
      if (Number.isFinite(lines) && lines >= 500 && lines <= 100000) {
        set({ terminalScrollback: Math.round(lines) })
      }
    },
    openContextMenu: (x, y, items) => set({ contextMenu: { x, y, items } }),
    closeContextMenu: () => set({ contextMenu: null }),
    requestConfirm: (opts) => {
      if (confirmResolver) {
        confirmResolver(false)
        confirmResolver = null
      }
      return new Promise<boolean>((resolve) => {
        confirmResolver = resolve
        set({ confirmState: opts })
      })
    },
    resolveConfirm: (ok) => {
      const fn = confirmResolver
      confirmResolver = null
      set({ confirmState: null })
      if (fn) fn(ok)
    },
    openDiffFile: async (absPath) => {
      set({ diffTargetPath: absPath })
      const snap = get().snapshot
      const ws = snap?.workspaces.find((w) => w.active) || snap?.workspaces[0]
      const tab = ws?.tabs.find((t) => t.active) || ws?.tabs[0]
      const existing = tab?.panes.find((p) => p.kind === 'diff' && !p.hidden)
      if (existing) {
        await get().focusPane(existing.uid)
      } else {
        await get().togglePaneKind('diff')
      }
    },
    clearDiffTargetPath: () => set({ diffTargetPath: null }),
    clearPendingFileJump: () => set({ pendingFileJump: null }),
    runCommandInTerminal: async (command) => {
      const trimmed = command.trim()
      if (!trimmed) return
      const snap = get().snapshot
      const ws = snap?.workspaces.find((w) => w.active) || snap?.workspaces[0]
      const tab = ws?.tabs.find((t) => t.active) || ws?.tabs[0]
      const termPane = tab?.panes.find((p) => p.kind === 'terminal' && !p.hidden)
      if (termPane) {
        await get().focusPane(termPane.uid)
        await get().sendPTYInput(termPane.uid, `${trimmed}\r`, termPane.activeTermTabId)
        get().toast('Sent command to terminal', 'success')
        return
      }
      const alreadyVisible = Boolean(ws?.floating?.visible && ws?.floating?.paneUid)
      if (!alreadyVisible) {
        await get().toggleFloatingTerminal()
      }
      const freshWS = get().snapshot?.workspaces.find((w) => w.active) || get().snapshot?.workspaces[0]
      if (freshWS?.floating?.paneUid) {
        const delay = alreadyVisible ? 0 : 250
        if (delay === 0) {
          await get().sendPTYInput(freshWS.floating.paneUid, `${trimmed}\r`, freshWS.floating.activeTermTabId)
        } else {
          window.setTimeout(() => {
            void get().sendPTYInput(freshWS.floating!.paneUid, `${trimmed}\r`, freshWS.floating!.activeTermTabId)
          }, delay)
        }
        get().toast('Sent command to floating terminal', 'success')
      }
    },
    closeOtherTabs: async (workspaceId, keepTabId) => {
      const ws = get().snapshot?.workspaces.find((w) => w.id === workspaceId)
      if (!ws) return
      const others = ws.tabs.filter((t) => t.id !== keepTabId)
      for (const tab of others) {
        await get().closeTab(workspaceId, tab.id)
      }
    },
    setPermissionDrawerOpen: (open) => set({ permissionDrawerOpen: open }),
    setCommandPaletteOpen: (open) =>
      set((s) =>
        open
          ? { ...PRIMARY_MODALS_CLOSED, contextMenu: null, commandPaletteOpen: true }
          : s.commandPaletteOpen
            ? { commandPaletteOpen: false }
            : s,
      ),
    setNewWorkspaceModalOpen: (open) =>
      set((s) =>
        open
          ? { ...PRIMARY_MODALS_CLOSED, contextMenu: null, newWorkspaceModalOpen: true }
          : s.newWorkspaceModalOpen
            ? { newWorkspaceModalOpen: false }
            : s,
      ),
    setQuickOpenModalOpen: (open) =>
      set((s) =>
        open
          ? { ...PRIMARY_MODALS_CLOSED, contextMenu: null, quickOpenModalOpen: true }
          : s.quickOpenModalOpen
            ? { quickOpenModalOpen: false }
            : s,
      ),
    setNewGroupModalOpen: (open) =>
      set((s) =>
        open
          ? { ...PRIMARY_MODALS_CLOSED, contextMenu: null, newGroupModalOpen: true }
          : s.newGroupModalOpen
            ? { newGroupModalOpen: false }
            : s,
      ),
    setTasksDrawerOpen: (open) => set({ tasksDrawerOpen: open }),
    setScriptsModalOpen: (open) =>
      set((s) =>
        open
          ? { ...PRIMARY_MODALS_CLOSED, contextMenu: null, scriptsModalOpen: true }
          : s.scriptsModalOpen
            ? { scriptsModalOpen: false }
            : s,
      ),
    closeTopmostOverlay: () => {
      const s = get()
      if (s.confirmState) {
        s.resolveConfirm(false)
        return true
      }
      if (s.contextMenu) {
        set({ contextMenu: null })
        return true
      }
      if (s.commandPaletteOpen) {
        if (s.previewTheme) s.setPreviewTheme(null)
        set({ commandPaletteOpen: false })
        return true
      }
      if (s.quickOpenModalOpen) {
        set({ quickOpenModalOpen: false })
        return true
      }
      if (s.scriptsModalOpen) {
        set({ scriptsModalOpen: false })
        return true
      }
      if (s.newWorkspaceModalOpen) {
        set({ newWorkspaceModalOpen: false })
        return true
      }
      if (s.newGroupModalOpen) {
        set({ newGroupModalOpen: false })
        return true
      }
      if (s.fileViewer?.open) {
        set({ fileViewer: null })
        return true
      }
      if (s.permissionDrawerOpen) {
        set({ permissionDrawerOpen: false })
        return true
      }
      if (s.tasksDrawerOpen) {
        set({ tasksDrawerOpen: false })
        return true
      }
      return false
    },
    setAgentDraft: (paneUid, patch) => {
      if (!paneUid) return
      set((s) => {
        const prev = s.agentDrafts[paneUid] || EMPTY_AGENT_DRAFT
        return { agentDrafts: { ...s.agentDrafts, [paneUid]: { ...prev, ...patch } } }
      })
    },
    clearAgentDraft: (paneUid) => {
      if (!paneUid) return
      set((s) => {
        if (!(paneUid in s.agentDrafts)) return s
        const next = { ...s.agentDrafts }
        delete next[paneUid]
        return { agentDrafts: next }
      })
    },
    setGroupDraft: (groupId, patch) => {
      if (!groupId) return
      set((s) => {
        const prev = s.groupDrafts[groupId] || EMPTY_GROUP_DRAFT
        return { groupDrafts: { ...s.groupDrafts, [groupId]: { ...prev, ...patch } } }
      })
    },
    clearGroupDraft: (groupId) => {
      if (!groupId) return
      set((s) => {
        if (!(groupId in s.groupDrafts)) return s
        const next = { ...s.groupDrafts }
        delete next[groupId]
        return { groupDrafts: next }
      })
    },
    recordRecentCommand: (id) => {
      if (!id) return
      set((s) => {
        const next = [id, ...s.recentCommandIds.filter((x) => x !== id)].slice(0, 8)
        try {
          localStorage.setItem('dodo-gui-recent-commands', JSON.stringify(next))
        } catch {
          // ignore
        }
        return { recentCommandIds: next }
      })
    },
    setPaneDrag: (drag) => set({ paneDrag: drag }),
    clearPaneDrag: () => set({ paneDrag: null }),
    toggleFileViewer: (path, opts) => {
      const trimmed = (path || '').trim()
      if (!trimmed) return
      const norm = normalizeViewerPath(trimmed)
      const snap = get().snapshot
      const activeWS = snap?.workspaces.find((w) => w.active) || snap?.workspaces[0]
      const wsId = opts?.workspaceId || activeWS?.id || 0
      const cur = get().fileViewer
      if (
        cur?.open &&
        normalizeViewerPath(cur.path) === norm &&
        (opts?.line === undefined || opts.line === cur.line)
      ) {
        set({ fileViewer: null })
        return
      }
      set({
        fileViewer: {
          open: true,
          workspaceId: wsId,
          path: trimmed,
          line: opts?.line && opts.line > 0 ? opts.line : undefined,
          nonce: Date.now() + Math.random(),
        },
      })
    },
    closeFileViewer: () => set({ fileViewer: null }),
    toggleFloatingTerminal: async (opts) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'mux.popup', {
          toggle: true,
          cmd: opts?.cmd || undefined,
          title: opts?.title || undefined,
        })
        await get().refreshSnapshot()
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to toggle floating terminal', 'danger')
      }
    },
    closeFloatingTerminal: async () => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'mux.popup', { close: true })
        await get().refreshSnapshot()
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to close floating terminal', 'danger')
      }
    },
    toggleSyncInput: async () => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        const res = await callRPC<{ syncInput: boolean }>(pId, 'mux.sync_input', { mode: 'toggle' })
        await get().refreshSnapshot()
        get().toast(res.syncInput ? 'Sync Input ENABLED (broadcasting to visible terminals)' : 'Sync Input disabled', res.syncInput ? 'warning' : 'info')
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to toggle Sync Input', 'danger')
      }
    },
    balanceLayout: async () => {
      await runAction('mux.balance_layout', {})
    },
    breakPane: async (target) => {
      await runAction('mux.break_pane', { target })
    },
    respawnPane: async (target) => {
      await runAction('mux.respawn_pane', { target, force: true })
    },
    renameWorkspace: async (target, title) => {
      if (!title.trim()) return
      await runAction('mux.rename_workspace', { target, workspace: target, title: title.trim() })
    },
    renameTab: async (workspace, tab, title) => {
      if (!title.trim()) return
      await runAction('mux.rename_tab', { workspace, tab, title: title.trim() })
    },
    renamePane: async (target, title) => {
      if (!title.trim()) return
      await runAction('mux.rename_pane', { target, title: title.trim() })
    },
    saveSession: async () => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        const res = await callRPC<{ workspaces: number; tabs: number; panes: number }>(pId, 'mux.save_session', {})
        get().toast(`Session saved (${res.workspaces} ws, ${res.tabs} tabs, ${res.panes} panes)`, 'success')
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to save session', 'danger')
      }
    },
    restoreSession: async (force = false) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        const res = await callRPC<MuxSessionSnapshotResponseDTO>(pId, 'mux.restore_session', { force })
        await get().refreshSnapshot()
        const warnSuffix = res.warnings?.length ? ` · ${res.warnings[0]}` : ''
        get().toast(`Session restored (${res.workspaces} ws, ${res.tabs} tabs, ${res.panes} panes)${warnSuffix}`, res.warnings?.length ? 'warning' : 'success')
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to restore session', 'danger')
      }
    },
    insertCitation: (text, targetKind) => {
      set({ pendingCitation: { text, targetKind, nonce: Date.now() } })
      void get().focusOrOpenPaneKind(targetKind === 'group' ? 'group' : 'agent').catch(() => {})
      get().toast(`Inserted ${text} into ${targetKind === 'group' ? 'Group' : 'Agent'}`, 'success')
    },
    clearCitation: () => set({ pendingCitation: null }),
    refreshGroups: async () => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        const res = await callRPC<GroupResponseDTO>(pId, 'mux.group', {
          op: 'group.list',
          includeArchived: true,
        })
        set({ groupList: res.groups || [] })
      } catch {
        // group engine may not be initialized yet
      }
    },
    togglePaneKind: async (kind) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'mux.toggle', { kind })
        await get().refreshSnapshot()
      } catch (err) {
        get().toast(err instanceof Error ? err.message : `Failed to toggle ${kind}`, 'danger')
      }
    },
    focusOrOpenPaneKind: async (kind) => {
      const snap = get().snapshot
      const ws = snap?.workspaces.find((w) => w.active) || snap?.workspaces[0]
      const tab = ws?.tabs.find((t) => t.active) || ws?.tabs[0]
      const existing = tab?.panes.find((p) => p.kind === kind && !p.hidden)
      if (existing) {
        if (existing.id !== tab?.activePaneId) {
          await get().focusPane(existing.uid)
        }
        return
      }
      await get().togglePaneKind(kind)
    },
    openFileInPane: async (path, line) => {
      if (!path) return
      const snap = get().snapshot
      const activeWS = snap?.workspaces.find((w) => w.active) || snap?.workspaces[0]
      const wsId = activeWS?.id || 0
      set({
        fileViewer: {
          open: true,
          workspaceId: wsId,
          path,
          line: line && line > 0 ? line : undefined,
          nonce: Date.now() + Math.random(),
        },
      })
    },
    openGroupInPane: async (groupId) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'gui.group.set_pane', { groupId, open: true })
        await get().refreshSnapshot()
        set((s) => ({ groupRevision: s.groupRevision + 1 }))
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to open group', 'danger')
      }
    },
    jumpToPaneTarget: async ({ paneRef, paneId, workspaceId }) => {
      const snap = get().snapshot
      if (snap) {
        for (const ws of snap.workspaces) {
          for (const tab of ws.tabs) {
            for (const p of tab.panes) {
              if (paneRef) {
                if (p.ref === paneRef) {
                  await get().switchWorkspace(ws.id, tab.id, p.id)
                  return true
                }
                continue
              }
              if (paneId && p.id === paneId && (!workspaceId || ws.id === workspaceId)) {
                await get().switchWorkspace(ws.id, tab.id, p.id)
                return true
              }
            }
          }
        }
      }
      if (paneRef) {
        try {
          await get().focusPane(paneRef)
          return true
        } catch {
          return false
        }
      }
      return false
    },
    toggleZenMode: () => set((s) => ({ zenMode: !s.zenMode })),
    togglePassthroughLock: () =>
      set((s) => {
        const next = !s.passthroughLock
        get().toast(next ? 'Terminal passthrough locked (keys go straight to PTY)' : 'Global shortcuts unlocked', 'info')
        return { passthroughLock: next }
      }),

    setDensity: (d) => {
      applyDensity(d)
      set({ density: d })
    },

    setPreviewTheme: (theme) => {
      if (get().previewTheme === theme) return
      set({ previewTheme: theme })
      applyTheme(theme || get().activeTheme)
    },

    setTheme: async (name) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        const res = await callRPC<GUIThemesResponse>(pId, 'gui.set_theme', { name })
        const found = res.themes.find((t) => t.name.toLowerCase() === res.activeName.toLowerCase()) || get().activeTheme
        applyTheme(found)
        set({ themes: res.themes, activeTheme: found, previewTheme: null })
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to switch theme', 'danger')
      }
    },

    toast: (message, tone = 'info') => {
      const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
      set((s) => ({ toasts: [...s.toasts.slice(-4), { id, message, tone }] }))
      window.setTimeout(() => get().dismissToast(id), 3800)
    },
    dismissToast: (id) => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),

    switchWorkspace: async (workspaceId, tabId, paneId) => {
      await runAction('gui.switch_workspace', { workspaceId, tabId: tabId || 0, paneId: paneId || 0 })
    },

    focusPane: async (target) => {
      await runAction('mux.focus', { target })
    },

    newWorkspace: async ({ title, worktree, branch, kind }) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'mux.new_workspace', {
          title: title.trim() || undefined,
          worktree: worktree ? branch?.trim() || title.trim() || 'task' : undefined,
          kind: kind || 'agent',
        })
        await get().refreshSnapshot()
        get().toast(worktree ? 'Created isolated worktree workspace' : 'Created workspace', 'success')
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to create workspace', 'danger')
      }
    },

    killWorkspace: async (workspaceRef) => {
      await runAction('mux.kill_workspace', { target: workspaceRef })
    },

    newTab: async (kind, agent) => {
      await runAction('mux.new_tab', { kind: kind || (agent ? 'terminal' : 'agent'), agent: agent || undefined })
    },

    closeTab: async (workspaceId, tabId) => {
      await runAction('mux.kill_tab', { workspace: `w${workspaceId}`, tabId })
    },

    moveTab: async (workspaceId, tabId, newIndex) => {
      await runAction('gui.tab.move', { workspaceId, tabId, newIndex }, true)
    },

    movePaneToTab: async (workspaceId, sourcePaneUid, targetTabId) => {
      await runAction('gui.layout.move_pane_to_tab', { workspaceId, sourcePaneUid, targetTabId }, true)
    },

    splitPane: async (axis, kind, opts) => {
      await runAction('mux.split', {
        axis,
        kind,
        target: opts?.target || undefined,
        agent: opts?.agent || undefined,
        title: opts?.title || undefined,
      })
    },

    zoomPane: async (target, mode = 'toggle') => {
      await runAction('mux.zoom', { target: target || undefined, mode })
    },

    hidePane: async (target) => {
      await runAction('mux.hide', { target })
    },

    showPane: async (target) => {
      await runAction('mux.show', { target })
    },

    killPane: async (target) => {
      await runAction('mux.kill_pane', { target })
    },

    applyLayoutPreset: async (preset) => {
      await runAction('mux.layout', { preset })
    },

    setLayoutRatio: async (workspaceId, tabId, path, ratio) => {
      await runAction('gui.layout.set_ratio', { workspaceId, tabId, path, ratio }, true)
    },

    dockPane: async (workspaceId, tabId, sourcePaneUid, targetPaneUid, position) => {
      await runAction('gui.layout.dock', { workspaceId, tabId, sourcePaneUid, targetPaneUid, position }, true)
    },

    sendAgentPrompt: async (target, prompt, opts) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'gui.agent.send', {
          target,
          prompt,
          images: opts?.images,
          queue: opts?.queue,
          followUp: opts?.followUp,
          effort: opts?.effort,
        })
        await get().refreshAgent(target)
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to send prompt', 'danger')
      }
    },

    agentOp: async (target, op, opts) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'mux.agent', {
          target,
          op,
          value: opts?.value,
          providerId: opts?.providerId,
          followUp: opts?.followUp,
        })
        await Promise.all([get().refreshAgent(target), get().refreshSnapshot()])
      } catch (err) {
        get().toast(err instanceof Error ? err.message : `Agent ${op} failed`, 'danger')
      }
    },

    approvePermission: async (target, permissionId, decision) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'mux.approve', { target, permissionId, decision })
        await Promise.all([get().refreshAgent(target), get().refreshSnapshot()])
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Approval failed', 'danger')
      }
    },

    sendPTYInput: async (target, text, termTabId) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'gui.pty_input', {
          target,
          termTabId: termTabId || 0,
          dataBase64: encodeBase64(text),
        })
      } catch (err) {
        get().toast(err instanceof Error ? err.message : 'Failed to send input', 'danger')
      }
    },

    ptyTabOp: async (op, target, opts) => {
      const pId = get().activeProjectId
      if (!pId) return
      try {
        await callRPC(pId, 'gui.pty_tab', {
          op,
          target,
          termTabId: opts?.termTabId || 0,
          title: opts?.title,
          cmd: opts?.cmd,
          newIndex: opts?.newIndex,
        })
        await get().refreshSnapshot()
      } catch (err) {
        get().toast(err instanceof Error ? err.message : `Terminal tab ${op} failed`, 'danger')
      }
    },
  }
})
