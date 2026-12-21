import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Search } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import type { DensityMode } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

interface CommandItem {
  id: string
  category: string
  label: string
  hint?: string
  onPreview?: () => void
  run: () => void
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
    setPermissionDrawerOpen,
    zoomPane,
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
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      zoomPane: s.zoomPane,
    })),
  )

  const [query, setQuery] = useState('')
  const [cursor, setCursor] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)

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
      { id: 'pane-files', category: 'Pane', label: 'Toggle Files Preview', hint: 'Alt+F', run: () => void togglePaneKind('files') },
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
    setPermissionDrawerOpen,
    zoomPane,
  ])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return allItems
    return allItems.filter(
      (it) =>
        it.label.toLowerCase().includes(q) ||
        it.category.toLowerCase().includes(q) ||
        (it.hint || '').toLowerCase().includes(q),
    )
  }, [allItems, query])

  useEffect(() => {
    setCursor(0)
  }, [query])

  useEffect(() => {
    if (!commandPaletteOpen) return
    const cur = filtered[cursor]
    if (cur?.onPreview) cur.onPreview()
    else setPreviewTheme(null)
  }, [commandPaletteOpen, cursor, filtered, setPreviewTheme])

  if (!commandPaletteOpen) return null

  const close = () => {
    setPreviewTheme(null)
    setCommandPaletteOpen(false)
  }

  const execute = (item?: CommandItem) => {
    if (!item) return
    setCommandPaletteOpen(false)
    item.run()
  }

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center pt-[12vh] px-4">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[4px]" onClick={close} />
      <div className="dodo-glass-sheet relative w-full max-w-xl overflow-hidden flex flex-col">
        <div className="flex items-center gap-2 px-3.5 h-12" style={{ borderBottom: '1px solid var(--glass-border)' }}>
          <Search size={15} style={{ color: 'var(--muted)' }} />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault()
                close()
              } else if (e.key === 'ArrowDown') {
                e.preventDefault()
                setCursor((c) => Math.min(filtered.length - 1, c + 1))
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                setCursor((c) => Math.max(0, c - 1))
              } else if (e.key === 'Enter') {
                e.preventDefault()
                execute(filtered[cursor])
              }
            }}
            placeholder="Search commands, workspaces, agents, themes..."
            className="flex-1 bg-transparent outline-none text-[13.5px]"
            style={{ color: 'var(--fg)' }}
          />
          <kbd className="text-[10px] px-1.5 py-0.5 rounded font-mono-code" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
            ESC
          </kbd>
        </div>

        <div className="max-h-80 overflow-y-auto p-1.5">
          {filtered.length === 0 ? (
            <div className="py-8 text-center text-[12.5px]" style={{ color: 'var(--muted)' }}>
              No matching commands
            </div>
          ) : (
            filtered.map((item, idx) => (
              <button
                key={item.id}
                type="button"
                onMouseEnter={() => setCursor(idx)}
                onClick={() => execute(item)}
                className="w-full px-2.5 py-2 rounded-[var(--radius-sm)] flex items-center justify-between gap-2 text-left text-[12.5px]"
                style={{
                  background: idx === cursor ? 'var(--selection)' : 'transparent',
                }}
              >
                <div className="flex items-center gap-2 min-w-0">
                  <span className="text-[10px] uppercase tracking-wider shrink-0 w-24 truncate" style={{ color: 'var(--muted)' }}>
                    {item.category}
                  </span>
                  <span className="font-medium truncate">{item.label}</span>
                </div>
                {item.hint && (
                  <span className="text-[11px] font-mono-code truncate max-w-[160px]" style={{ color: 'var(--muted)' }}>
                    {item.hint}
                  </span>
                )}
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  )
}
