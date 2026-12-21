import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Clock,
  FolderGit2,
  LayoutGrid,
  Palette,
  Search,
  Settings,
  ShieldAlert,
  Sparkles,
  Terminal,
  Zap,
} from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import type { DensityMode } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { fuzzyMatch, highlightMatches } from '../../utils/fuzzyMatch'

interface CommandItem {
  id: string
  category: string
  label: string
  hint?: string
  onPreview?: () => void
  run: () => void
}

function categoryIcon(category: string) {
  switch (category) {
    case 'Workspace':
    case 'Switch Workspace':
    case 'Switch Project':
      return <FolderGit2 size={13} style={{ color: 'var(--accent)' }} />
    case 'Layout':
    case 'Pane':
    case 'Focus Pane':
      return <LayoutGrid size={13} style={{ color: 'var(--info)' }} />
    case 'Theme':
    case 'Density':
      return <Palette size={13} style={{ color: 'var(--accent-2)' }} />
    case 'Terminal':
    case 'Scripts':
      return <Terminal size={13} style={{ color: 'var(--success)' }} />
    case 'Settings':
      return <Settings size={13} style={{ color: 'var(--muted)' }} />
    case 'Attention':
      return <ShieldAlert size={13} style={{ color: 'var(--warning)' }} />
    case 'Group':
    case 'Tasks':
      return <Sparkles size={13} style={{ color: 'var(--accent)' }} />
    default:
      return <Zap size={13} style={{ color: 'var(--muted)' }} />
  }
}

export const CommandPalette: React.FC = () => {
  const {
    commandPaletteOpen,
    setCommandPaletteOpen,
    snapshot,
    projects,
    themes,
    selectProject,
    switchWorkspace,
    setNewWorkspaceModalOpen,
    setQuickOpenModalOpen,
    setNewGroupModalOpen,
    setTasksDrawerOpen,
    setScriptsModalOpen,
    toggleFloatingTerminal,
    toggleSyncInput,
    balanceLayout,
    saveSession,
    restoreSession,
    togglePaneKind,
    focusOrOpenPaneKind,
    splitPane,
    applyLayoutPreset,
    setTheme,
    setPreviewTheme,
    setDensity,
    toggleZenMode,
    toggleSidebar,
    toggleSidebarMode,
    setPermissionDrawerOpen,
    zoomPane,
    recentCommandIds,
    recordRecentCommand,
  } = useWorkbenchStore(
    useShallow((s) => ({
      commandPaletteOpen: s.commandPaletteOpen,
      setCommandPaletteOpen: s.setCommandPaletteOpen,
      snapshot: s.snapshot,
      projects: s.projects,
      themes: s.themes,
      selectProject: s.selectProject,
      switchWorkspace: s.switchWorkspace,
      setNewWorkspaceModalOpen: s.setNewWorkspaceModalOpen,
      setQuickOpenModalOpen: s.setQuickOpenModalOpen,
      setNewGroupModalOpen: s.setNewGroupModalOpen,
      setTasksDrawerOpen: s.setTasksDrawerOpen,
      setScriptsModalOpen: s.setScriptsModalOpen,
      toggleFloatingTerminal: s.toggleFloatingTerminal,
      toggleSyncInput: s.toggleSyncInput,
      balanceLayout: s.balanceLayout,
      saveSession: s.saveSession,
      restoreSession: s.restoreSession,
      togglePaneKind: s.togglePaneKind,
      focusOrOpenPaneKind: s.focusOrOpenPaneKind,
      splitPane: s.splitPane,
      applyLayoutPreset: s.applyLayoutPreset,
      setTheme: s.setTheme,
      setPreviewTheme: s.setPreviewTheme,
      setDensity: s.setDensity,
      toggleZenMode: s.toggleZenMode,
      toggleSidebar: s.toggleSidebar,
      toggleSidebarMode: s.toggleSidebarMode,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      zoomPane: s.zoomPane,
      recentCommandIds: s.recentCommandIds,
      recordRecentCommand: s.recordRecentCommand,
    })),
  )

  const [query, setQuery] = useState('')
  const [cursor, setCursor] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([])

  useEffect(() => {
    if (commandPaletteOpen) {
      setQuery('')
      setCursor(0)
      window.setTimeout(() => inputRef.current?.focus(), 20)
    } else {
      setPreviewTheme(null)
    }
  }, [commandPaletteOpen, setPreviewTheme])

  const allItems = useMemo<CommandItem[]>(() => {
    const list: CommandItem[] = [
      { id: 'ws-new', category: 'Workspace', label: 'New Workspace (Shared or Worktree)', hint: 'Alt+N', run: () => setNewWorkspaceModalOpen(true) },
      { id: 'quick-open', category: 'Files', label: 'Quick Open File', hint: 'Ctrl+P', run: () => setQuickOpenModalOpen(true) },
      { id: 'pane-diff', category: 'Pane', label: 'Toggle Diff Review', hint: 'Alt+D', run: () => void togglePaneKind('diff') },
      { id: 'pane-files', category: 'View', label: 'Toggle Files Sidebar', hint: 'Alt+F', run: () => toggleSidebarMode('files') },
      { id: 'pane-group', category: 'Pane', label: 'Toggle Agent Group / Council', hint: 'Alt+G', run: () => void togglePaneKind('group') },
      { id: 'pane-inbox', category: 'Pane', label: 'Toggle Inbox', hint: 'Alt+I', run: () => void togglePaneKind('inbox') },
      { id: 'tasks-drawer', category: 'Tasks', label: 'Open Tasks & Orchestration Drawer', hint: 'Alt+T', run: () => setTasksDrawerOpen(true) },
      { id: 'scripts-modal', category: 'Scripts', label: 'Run Project Script', hint: 'Alt+R', run: () => setScriptsModalOpen(true) },
      { id: 'pane-settings', category: 'Settings', label: 'Open Settings (Providers, MCP, Skills, Hooks, Themes)', hint: 'Alt+,', run: () => void focusOrOpenPaneKind('config') },
      { id: 'floating-term', category: 'Terminal', label: 'Toggle Floating Terminal', hint: 'Alt+Space', run: () => void toggleFloatingTerminal() },
      { id: 'sync-input', category: 'Terminal', label: 'Toggle Sync Input (broadcast typing)', run: () => void toggleSyncInput() },
      { id: 'layout-balance', category: 'Layout', label: 'Balance Split Ratios', run: () => void balanceLayout() },
      { id: 'session-save', category: 'Session', label: 'Save Session Snapshot', run: () => void saveSession() },
      { id: 'session-restore', category: 'Session', label: 'Restore Session Snapshot', run: () => void restoreSession(false) },
      { id: 'group-new', category: 'Group', label: 'New Agent Group', run: () => setNewGroupModalOpen(true) },
      { id: 'split-h', category: 'Pane', label: 'Split Terminal Right', hint: 'Alt+V', run: () => void splitPane('horizontal', 'terminal') },
      { id: 'split-v', category: 'Pane', label: 'Split Agent Down', hint: 'Alt+S', run: () => void splitPane('vertical', 'agent') },
      { id: 'zoom', category: 'Pane', label: 'Toggle Pane Zoom', hint: 'Alt+Z', run: () => void zoomPane() },
      { id: 'perm', category: 'Attention', label: 'Open Permission Queue', hint: 'Alt+P', run: () => setPermissionDrawerOpen(true) },
      { id: 'sidebar', category: 'View', label: 'Toggle Sidebar', hint: 'Ctrl+B', run: toggleSidebar },
      { id: 'zen', category: 'View', label: 'Toggle Zen Mode', run: toggleZenMode },
    ]

    for (const pr of ['single', 'main-left', 'even-h', 'even-v', 'grid']) {
      list.push({
        id: `layout-${pr}`,
        category: 'Layout',
        label: `Layout: ${pr}`,
        run: () => void applyLayoutPreset(pr),
      })
    }

    for (const d of ['compact', 'balanced', 'comfortable'] as DensityMode[]) {
      list.push({
        id: `density-${d}`,
        category: 'Density',
        label: `Density: ${d}`,
        run: () => setDensity(d),
      })
    }

    for (const t of themes) {
      list.push({
        id: `theme-${t.name}`,
        category: 'Theme',
        label: `Theme: ${t.label}`,
        hint: t.description || t.tone,
        onPreview: () => setPreviewTheme(t),
        run: () => void setTheme(t.name),
      })
    }

    for (const ws of snapshot?.workspaces || []) {
      list.push({
        id: `ws-${ws.id}`,
        category: 'Switch Workspace',
        label: ws.title,
        hint: ws.branch || ws.ref,
        run: () => void switchWorkspace(ws.id),
      })
      for (const tab of ws.tabs) {
        for (const p of tab.panes) {
          list.push({
            id: `pane-${p.uid}`,
            category: 'Focus Pane',
            label: `${p.title} (${p.kind})`,
            hint: `${ws.title} · ${tab.title}`,
            run: () => void switchWorkspace(ws.id, tab.id, p.id),
          })
        }
      }
    }

    for (const pr of projects) {
      list.push({
        id: `proj-${pr.id}`,
        category: 'Switch Project',
        label: pr.name,
        hint: pr.root,
        run: () => void selectProject(pr.id),
      })
    }

    return list
  }, [
    snapshot,
    projects,
    themes,
    selectProject,
    switchWorkspace,
    setNewWorkspaceModalOpen,
    setQuickOpenModalOpen,
    setNewGroupModalOpen,
    setTasksDrawerOpen,
    setScriptsModalOpen,
    toggleFloatingTerminal,
    toggleSyncInput,
    balanceLayout,
    saveSession,
    restoreSession,
    togglePaneKind,
    splitPane,
    applyLayoutPreset,
    setTheme,
    setPreviewTheme,
    setDensity,
    toggleZenMode,
    toggleSidebar,
    toggleSidebarMode,
    setPermissionDrawerOpen,
    zoomPane,
  ])

  const filtered = useMemo(() => {
    const q = query.trim()
    if (!q) {
      const byId = new Map(allItems.map((it) => [it.id, it]))
      const recents = recentCommandIds
        .map((id) => byId.get(id))
        .filter((x): x is CommandItem => Boolean(x))
        .slice(0, 5)
      const recentSet = new Set(recents.map((r) => r.id))
      const rest = allItems.filter((it) => !recentSet.has(it.id))
      return [
        ...recents.map((item) => ({ item, matches: [] as number[], recent: true })),
        ...rest.map((item) => ({ item, matches: [] as number[], recent: false })),
      ]
    }
    return allItems
      .map((item) => {
        const labelMatch = fuzzyMatch(q, item.label)
        const catMatch = fuzzyMatch(q, item.category)
        const hintMatch = item.hint ? fuzzyMatch(q, item.hint) : null
        const best = Math.max(
          labelMatch?.score ?? -1,
          (catMatch?.score ?? -1) * 0.75,
          (hintMatch?.score ?? -1) * 0.6,
        )
        if (best < 0) return null
        return { item, matches: labelMatch?.matches ?? [], recent: false, score: best }
      })
      .filter((x): x is { item: CommandItem; matches: number[]; recent: boolean; score: number } => x !== null)
      .sort((a, b) => b.score - a.score)
  }, [allItems, query, recentCommandIds])

  useEffect(() => {
    setCursor(0)
  }, [query])

  useEffect(() => {
    if (!commandPaletteOpen) return
    const cur = filtered[cursor]?.item
    if (cur?.onPreview) cur.onPreview()
    else setPreviewTheme(null)
    const el = itemRefs.current[cursor]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [commandPaletteOpen, cursor, filtered, setPreviewTheme])

  if (!commandPaletteOpen) return null

  const close = () => {
    setPreviewTheme(null)
    setCommandPaletteOpen(false)
  }

  const execute = (item?: CommandItem) => {
    if (!item) return
    recordRecentCommand(item.id)
    setCommandPaletteOpen(false)
    item.run()
  }

  const hasRecents = !query.trim() && filtered.some((f) => f.recent)
  const firstNonRecentIdx = hasRecents ? filtered.findIndex((f) => !f.recent) : -1

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center pt-[12vh] px-4">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[4px]" onClick={close} />
      <div className="dodo-glass-sheet relative w-full max-w-xl overflow-hidden flex flex-col">
        <div className="flex items-center gap-2.5 px-3.5 h-12" style={{ borderBottom: '1px solid var(--glass-border)' }}>
          <Search size={15} style={{ color: 'var(--accent)' }} />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault()
                e.stopPropagation()
                close()
              } else if (e.key === 'ArrowDown') {
                e.preventDefault()
                if (filtered.length > 0) setCursor((c) => (c + 1) % filtered.length)
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                if (filtered.length > 0) setCursor((c) => (c - 1 + filtered.length) % filtered.length)
              } else if (e.key === 'Enter') {
                e.preventDefault()
                execute(filtered[cursor]?.item)
              }
            }}
            placeholder="Search commands, workspaces, agents, themes..."
            className="flex-1 bg-transparent outline-none text-[13.5px]"
            style={{ color: 'var(--fg)' }}
          />
          <kbd className="dodo-kbd">ESC</kbd>
        </div>

        <div className="max-h-80 overflow-y-auto p-1.5 flex flex-col gap-0.5">
          {filtered.length === 0 ? (
            <div className="py-8 text-center text-[12.5px]" style={{ color: 'var(--muted)' }}>
              No matching commands
            </div>
          ) : (
            filtered.map((entry, idx) => {
              const { item, matches, recent } = entry
              return (
                <React.Fragment key={item.id}>
                  {hasRecents && idx === 0 && (
                    <div
                      className="px-2.5 pt-1 pb-0.5 flex items-center gap-1 text-[9.5px] uppercase tracking-wider font-semibold"
                      style={{ color: 'var(--muted)' }}
                    >
                      <Clock size={10} />
                      <span>Recent</span>
                    </div>
                  )}
                  {hasRecents && idx === firstNonRecentIdx && (
                    <div
                      className="px-2.5 pt-2 pb-0.5 mt-0.5 text-[9.5px] uppercase tracking-wider font-semibold"
                      style={{ color: 'var(--muted)', borderTop: '1px solid var(--glass-border)' }}
                    >
                      All Commands
                    </div>
                  )}
                  <button
                    ref={(el) => {
                      itemRefs.current[idx] = el
                    }}
                    type="button"
                    onMouseEnter={() => setCursor(idx)}
                    onClick={() => execute(item)}
                    className="w-full px-2.5 py-2 rounded-[var(--radius-sm)] flex items-center justify-between gap-2 text-left text-[12.5px] transition-colors cursor-pointer"
                    style={{
                      background: idx === cursor ? 'var(--selection)' : 'transparent',
                    }}
                  >
                    <div className="flex items-center gap-2.5 min-w-0">
                      <span
                        className="w-6 h-6 rounded-[6px] flex items-center justify-center shrink-0"
                        style={{
                          background: recent
                            ? 'color-mix(in srgb, var(--accent) 14%, var(--raised))'
                            : 'var(--raised)',
                          border: '1px solid var(--glass-border)',
                        }}
                      >
                        {recent ? <Clock size={12} style={{ color: 'var(--accent)' }} /> : categoryIcon(item.category)}
                      </span>
                      <div className="flex flex-col min-w-0">
                        <span className="font-medium truncate leading-tight">
                          {highlightMatches(item.label, matches).map((p, i) =>
                            p.hit ? (
                              <span key={i} style={{ color: 'var(--accent)', fontWeight: 700 }}>
                                {p.text}
                              </span>
                            ) : (
                              <span key={i}>{p.text}</span>
                            ),
                          )}
                        </span>
                        <span className="text-[10px] leading-tight mt-0.5" style={{ color: 'var(--muted)' }}>
                          {item.category}
                        </span>
                      </div>
                    </div>
                    {item.hint && (
                      <kbd className="dodo-kbd shrink-0 max-w-[160px] truncate">{item.hint}</kbd>
                    )}
                  </button>
                </React.Fragment>
              )
            })
          )}
        </div>

        <div
          className="px-3.5 py-2 flex items-center justify-between text-[10.5px]"
          style={{
            background: 'var(--glass-pane-header)',
            borderTop: '1px solid var(--glass-border)',
            color: 'var(--muted)',
          }}
        >
          <div className="flex items-center gap-3">
            <span className="inline-flex items-center gap-1">
              <kbd className="dodo-kbd">↑↓</kbd> Navigate
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="dodo-kbd">↵</kbd> Run
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="dodo-kbd">Esc</kbd> Close
            </span>
          </div>
          <span className="tabular-nums opacity-75">{filtered.length} commands</span>
        </div>
      </div>
    </div>
  )
}
