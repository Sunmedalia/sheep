import React, { useEffect, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { getDesktopConfig } from '../../api/desktop'
import {
  ChevronDown,
  Columns2,
  Command,
  Copy,
  FileDiff,
  FolderOpen,
  GitBranch,
  LayoutGrid,
  Maximize2,
  Minimize2,
  Palette,
  PanelLeft,
  Pencil,
  Plus,
  Rows2,
  Search,
  ShieldAlert,
  Sparkles,
  Terminal,
  Users,
  X,
} from 'lucide-react'
import type { DensityMode, GUIThemeDTO } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { buildNewTabMenuItems } from '../../utils/paneMenus'

const LAYOUT_PRESETS = [
  { id: 'single', label: 'Single Pane' },
  { id: 'main-left', label: 'Main Left' },
  { id: 'even-h', label: 'Even Columns' },
  { id: 'even-v', label: 'Even Rows' },
  { id: 'grid', label: 'Grid' },
]

function ThemeSwatchChip({
  theme,
  active,
  onHover,
  onSelect,
}: {
  theme: GUIThemeDTO
  active: boolean
  onHover: () => void
  onSelect: () => void
}) {
  const sw = theme.swatches && theme.swatches.length === 4
    ? theme.swatches
    : [theme.sidebarBg || theme.chromeBg, theme.canvasBg || theme.background, theme.accent, theme.accentSecondary || theme.info]
  return (
    <button
      type="button"
      onMouseEnter={onHover}
      onClick={onSelect}
      className="w-full px-2 py-1.5 rounded-[8px] flex items-center justify-between gap-2 text-left text-[12px] transition-colors hover:bg-[var(--raised)]"
      style={{
        background: active ? 'var(--selection)' : undefined,
        border: `1px solid ${active ? 'var(--accent)' : 'transparent'}`,
      }}
    >
      <span className="flex items-center gap-2 min-w-0">
        <span
          className="w-7 h-4 rounded-[4px] shrink-0 overflow-hidden flex border"
          style={{ borderColor: 'color-mix(in srgb, var(--fg) 18%, transparent)' }}
        >
          <span className="w-[36%] h-full" style={{ background: sw[0] }} />
          <span className="flex-1 h-full relative" style={{ background: sw[1] }}>
            <span className="absolute right-0.5 bottom-0.5 w-1.5 h-1.5 rounded-full" style={{ background: sw[2] }} />
            <span className="absolute right-0.5 top-0.5 w-1 h-1 rounded-full" style={{ background: sw[3] }} />
          </span>
        </span>
        <span className="min-w-0 flex flex-col">
          <span className="truncate font-medium leading-tight">{theme.label}</span>
          {theme.tagline && (
            <span className="truncate text-[9.5px] leading-tight" style={{ color: 'var(--muted)' }}>
              {theme.tagline}
            </span>
          )}
        </span>
      </span>
      {active && (
        <span className="w-1.5 h-1.5 rounded-full shrink-0" style={{ background: 'var(--accent)' }} />
      )}
    </button>
  )
}

export const TopBar: React.FC = () => {
  const {
    projects,
    activeProjectId,
    snapshot,
    themes,
    activeTheme,
    density,
    sidebarPanelOpen,
    zenMode,
    toggleSidebar,
    selectProject,
    openProjectPath,
    switchWorkspace,
    newTab,
    closeTab,
    moveTab,
    splitPane,
    applyLayoutPreset,
    setTheme,
    setPreviewTheme,
    setDensity,
    toggleZenMode,
    setPermissionDrawerOpen,
    setCommandPaletteOpen,
    togglePaneKind,
    toggleSyncInput,
    balanceLayout,
    saveSession,
    restoreSession,
    renameTab,
    openProjectFolderDialog,
    openContextMenu,
    glassMaterial,
    setGlassMaterial,
    isDesktop,
    desktopPlatform,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      projects: s.projects,
      activeProjectId: s.activeProjectId,
      snapshot: s.snapshot,
      themes: s.themes,
      activeTheme: s.activeTheme,
      density: s.density,
      sidebarPanelOpen: s.sidebarPanelOpen,
      zenMode: s.zenMode,
      toggleSidebar: s.toggleSidebar,
      selectProject: s.selectProject,
      openProjectPath: s.openProjectPath,
      switchWorkspace: s.switchWorkspace,
      newTab: s.newTab,
      closeTab: s.closeTab,
      moveTab: s.moveTab,
      splitPane: s.splitPane,
      applyLayoutPreset: s.applyLayoutPreset,
      setTheme: s.setTheme,
      setPreviewTheme: s.setPreviewTheme,
      setDensity: s.setDensity,
      toggleZenMode: s.toggleZenMode,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      setCommandPaletteOpen: s.setCommandPaletteOpen,
      togglePaneKind: s.togglePaneKind,
      toggleSyncInput: s.toggleSyncInput,
      balanceLayout: s.balanceLayout,
      saveSession: s.saveSession,
      restoreSession: s.restoreSession,
      renameTab: s.renameTab,
      openProjectFolderDialog: s.openProjectFolderDialog,
      openContextMenu: s.openContextMenu,
      glassMaterial: s.glassMaterial,
      setGlassMaterial: s.setGlassMaterial,
      isDesktop: s.isDesktop,
      desktopPlatform: s.desktopPlatform,
      toast: s.toast,
    })),
  )

  const closeOtherTabs = useWorkbenchStore((s) => s.closeOtherTabs)
  const paneDrag = useWorkbenchStore((s) => s.paneDrag)
  const [openMenu, setOpenMenu] = useState<null | 'projects' | 'layout' | 'theme'>(null)
  const [newProjPath, setNewProjPath] = useState('')
  const [editingTabId, setEditingTabId] = useState<number | null>(null)
  const [tabDraft, setTabDraft] = useState('')
  const [tabDrag, setTabDrag] = useState<{ tabId: number; title: string; x: number; y: number; dropIndex: number } | null>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  const tabStripRef = useRef<HTMLDivElement>(null)
  const tabDragCleanupRef = useRef<(() => void) | null>(null)
  const suppressTabClickRef = useRef(false)

  useEffect(() => {
    return () => {
      tabDragCleanupRef.current?.()
    }
  }, [])

  useEffect(() => {
    if (!openMenu) return
    const onDocClick = (e: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        setOpenMenu(null)
        setPreviewTheme(null)
      }
    }
    document.addEventListener('mousedown', onDocClick)
    return () => document.removeEventListener('mousedown', onDocClick)
  }, [openMenu, setPreviewTheme])

  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const activeTab = activeWS?.tabs.find((t) => t.active) || activeWS?.tabs[0]
  const canBreakToNewTab = (activeTab?.panes.filter((p) => !p.hidden).length || 0) > 1
  const activeProj = projects.find((p) => p.id === activeProjectId)
  const localPerms = snapshot?.permissions.length || 0
  const otherProjPerms = projects
    .filter((p) => p.id !== activeProjectId)
    .reduce((acc, p) => acc + (p.pendingPermissions || 0), 0)
  const totalPerms = localPerms + otherProjPerms

  const contrastThemes = themes.filter((t) => t.category === 'contrast')
  const monoThemes = themes.filter((t) => t.category !== 'contrast')

  const openNewTabDropdown = (x: number, y: number) => {
    openContextMenu(
      x,
      y,
      buildNewTabMenuItems({
        launchTools: snapshot?.launchTools || [],
        newTab,
        togglePaneKind,
      }),
    )
  }

  const handleOpenProject = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newProjPath.trim()) return
    const ok = await openProjectPath(newProjPath.trim())
    if (ok) {
      setNewProjPath('')
      setOpenMenu(null)
    }
  }

  return (
    <header
      ref={menuRef}
      style={{
        height: 'var(--topbar-h)',
        paddingLeft: isDesktop && desktopPlatform === 'darwin' ? '92px' : '10px',
      }}
      className={`dodo-topbar ${paneDrag !== null || tabDrag !== null ? 'dodo-no-drag' : 'dodo-drag-region'} flex items-center justify-between gap-2 pr-2.5 shrink-0 select-none relative z-30`}
    >
      {/* Left: Sidebar toggle + Project switcher + Workspace tabs */}
      <div className="dodo-no-drag flex items-center gap-1.5 min-w-0 flex-1 h-full">
        {!zenMode && (
          <button
            type="button"
            onClick={toggleSidebar}
            title="Toggle Sidebar Panel (Ctrl+B)"
            className="h-7 w-7 flex items-center justify-center rounded-[7px] transition-colors hover:bg-[var(--topbar-active)]"
            style={{ color: sidebarPanelOpen ? 'var(--sidebar-accent)' : 'var(--topbar-muted)' }}
          >
            <PanelLeft size={15} />
          </button>
        )}

        {/* Project switcher */}
        <div className="relative flex items-center">
          <button
            type="button"
            onClick={() => setOpenMenu(openMenu === 'projects' ? null : 'projects')}
            className="h-7 px-2.5 flex items-center gap-1.5 rounded-[7px] text-[var(--ui-fs-sm)] font-semibold transition-colors hover:bg-[var(--topbar-active)]"
            style={{
              background: 'color-mix(in srgb, var(--topbar-active) 55%, transparent)',
              color: 'var(--topbar-fg)',
              border: '1px solid var(--topbar-border)',
            }}
          >
            <span
              className="w-2 h-2 rounded-full shrink-0"
              style={{ background: otherProjPerms > 0 ? 'var(--warning)' : 'var(--sidebar-accent)' }}
            />
            <span className="max-w-[140px] truncate">{activeProj?.name || 'Sheep'}</span>
            {projects.length > 1 && (
              <span className="text-[10px] tabular-nums" style={{ color: 'var(--topbar-muted)' }}>
                ({projects.filter((p) => p.running).length})
              </span>
            )}
            <ChevronDown size={12} style={{ color: 'var(--topbar-muted)' }} />
          </button>

          {openMenu === 'projects' && (
            <div className="dodo-glass-sheet absolute left-0 top-full mt-2 w-80 p-2.5 z-50">
              <div className="flex items-center justify-between px-2 pb-1.5">
                <span className="text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                  Projects
                </span>
                {isDesktop && (
                  <button
                    type="button"
                    onClick={() => {
                      setOpenMenu(null)
                      void openProjectFolderDialog()
                    }}
                    className="h-6 px-2 rounded-full text-[10.5px] font-medium flex items-center gap-1"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    <FolderOpen size={11} />
                    <span>Browse…</span>
                  </button>
                )}
              </div>
              <div className="max-h-56 overflow-y-auto flex flex-col gap-0.5">
                {projects.map((p) => {
                  const isActive = p.id === activeProjectId
                  return (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => {
                        void selectProject(p.id)
                        setOpenMenu(null)
                      }}
                      className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-2 transition-colors hover:bg-[var(--raised)]"
                      style={{ background: isActive ? 'var(--selection)' : undefined }}
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <span
                            className="w-1.5 h-1.5 rounded-full shrink-0"
                            style={{ background: p.running ? 'var(--success)' : 'var(--disabled)' }}
                          />
                          <span className="font-medium truncate text-[12px]">{p.name}</span>
                        </div>
                        <div className="text-[10.5px] truncate pl-3" style={{ color: 'var(--muted)' }}>
                          {p.root}
                        </div>
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        {p.pendingPermissions > 0 && (
                          <span
                            className="px-1.5 py-0.5 rounded text-[10px] font-semibold tabular-nums"
                            style={{ background: 'color-mix(in srgb, var(--warning) 20%, transparent)', color: 'var(--warning)' }}
                          >
                            ⚠ {p.pendingPermissions}
                          </span>
                        )}
                        {p.activeAgents > 0 && (
                          <span
                            className="px-1.5 py-0.5 rounded text-[10px] tabular-nums"
                            style={{ background: 'color-mix(in srgb, var(--accent) 18%, transparent)', color: 'var(--accent)' }}
                          >
                            {p.activeAgents}
                          </span>
                        )}
                      </div>
                    </button>
                  )
                })}
              </div>
              <form onSubmit={handleOpenProject} className="mt-2 pt-2 flex gap-1.5" style={{ borderTop: '1px solid var(--border)' }}>
                <div className="relative flex-1">
                  <FolderOpen size={12} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
                  <input
                    value={newProjPath}
                    onChange={(e) => setNewProjPath(e.target.value)}
                    placeholder="/path/to/repo"
                    className="w-full h-7 pl-6 pr-2 rounded-[var(--radius-sm)] text-[11.5px] outline-none font-mono-code"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </div>
                <button
                  type="submit"
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium shrink-0"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  Open
                </button>
              </form>
            </div>
          )}
        </div>

        {/* Workspace Tab strip (supports Pointer Events drag reorder & pane cross-tab drop) */}
        {activeWS && (
          <div
            ref={tabStripRef}
            data-tab-bar-drop="true"
            className="flex items-center gap-1 min-w-0 flex-1 h-full overflow-x-auto pl-1 relative"
          >
            {activeWS.tabs.map((tab, tabIdx) => {
              const isPaneDropHover = paneDrag !== null && paneDrag.targetTabId === tab.id
              const showInsertBefore = tabDrag !== null && tabDrag.dropIndex === tabIdx && tabDrag.tabId !== tab.id
              const showInsertAfter =
                tabDrag !== null &&
                tabIdx === activeWS.tabs.length - 1 &&
                tabDrag.dropIndex === activeWS.tabs.length &&
                tabDrag.tabId !== tab.id
              return (
              <div
                key={tab.id}
                data-tab-drop-id={tab.id}
                data-tab-drop-label={tab.title}
                onPointerDown={(e) => {
                  if (e.button !== 0 || editingTabId === tab.id) return
                  if ((e.target as HTMLElement).closest('button, input')) return
                  tabDragCleanupRef.current?.()
                  const sx = e.clientX
                  const sy = e.clientY
                  let active = false
                  let dropIndex = tabIdx
                  const prevSelect = document.body.style.userSelect

                  const calcDropIdx = (cx: number): number => {
                    const strip = tabStripRef.current
                    if (!strip) return tabIdx
                    const nodes = Array.from(strip.querySelectorAll('[data-tab-drop-id]')) as HTMLElement[]
                    for (let i = 0; i < nodes.length; i++) {
                      const r = nodes[i].getBoundingClientRect()
                      if (cx < r.left + r.width / 2) return i
                    }
                    return nodes.length
                  }

                  const onMove = (mv: PointerEvent) => {
                    if (!active && Math.hypot(mv.clientX - sx, mv.clientY - sy) < 5) return
                    if (!active) {
                      active = true
                      suppressTabClickRef.current = true
                      document.body.style.userSelect = 'none'
                    }
                    dropIndex = calcDropIdx(mv.clientX)
                    setTabDrag({ tabId: tab.id, title: tab.title, x: mv.clientX, y: mv.clientY, dropIndex })
                  }
                  const cleanup = () => {
                    document.body.style.userSelect = prevSelect
                    window.removeEventListener('pointermove', onMove)
                    window.removeEventListener('pointerup', onUp)
                    window.removeEventListener('pointercancel', onCancel)
                    if (tabDragCleanupRef.current === cleanup) tabDragCleanupRef.current = null
                  }
                  const onCancel = () => {
                    cleanup()
                    if (active) setTabDrag(null)
                    window.setTimeout(() => { suppressTabClickRef.current = false }, 0)
                  }
                  const onUp = () => {
                    cleanup()
                    if (active) {
                      setTabDrag(null)
                      const target = dropIndex > tabIdx ? dropIndex - 1 : dropIndex
                      if (target !== tabIdx) {
                        void moveTab(activeWS.id, tab.id, Math.max(0, Math.min(activeWS.tabs.length - 1, target)))
                      }
                    }
                    window.setTimeout(() => { suppressTabClickRef.current = false }, 0)
                  }
                  tabDragCleanupRef.current = cleanup
                  window.addEventListener('pointermove', onMove)
                  window.addEventListener('pointerup', onUp)
                  window.addEventListener('pointercancel', onCancel)
                }}
                onClick={() => {
                  if (suppressTabClickRef.current) return
                  void switchWorkspace(activeWS.id, tab.id)
                }}
                onAuxClick={(e) => {
                  if (e.button === 1 && activeWS.tabs.length > 1) {
                    e.preventDefault()
                    void closeTab(activeWS.id, tab.id)
                  }
                }}
                onContextMenu={(e) => {
                  e.preventDefault()
                  e.stopPropagation()
                  openContextMenu(e.clientX, e.clientY, [
                    { type: 'header', label: `Tab ${tab.index}: ${tab.title}` },
                    {
                      id: 't-rename',
                      label: 'Rename Tab',
                      icon: <Pencil size={13} />,
                      onSelect: () => {
                        setTabDraft(tab.title)
                        setEditingTabId(tab.id)
                      },
                    },
                    { type: 'separator' },
                    { id: 't-split-h', label: 'Split Terminal Right', icon: <Columns2 size={13} />, shortcut: 'Alt+V', onSelect: () => void splitPane('horizontal', 'terminal') },
                    { id: 't-split-v', label: 'Split Agent Down', icon: <Rows2 size={13} />, shortcut: 'Alt+S', onSelect: () => void splitPane('vertical', 'agent') },
                    { id: 't-sync', label: tab.syncInput ? 'Disable Sync Input' : 'Enable Sync Input', checked: !!tab.syncInput, onSelect: () => void toggleSyncInput() },
                    { id: 't-bal', label: 'Balance Split Ratios', icon: <LayoutGrid size={13} />, onSelect: () => void balanceLayout() },
                    { type: 'separator' },
                    {
                      id: 't-close-other',
                      label: 'Close Other Tabs',
                      disabled: activeWS.tabs.length <= 1,
                      onSelect: () => void closeOtherTabs(activeWS.id, tab.id),
                    },
                    {
                      id: 't-close',
                      label: 'Close Tab',
                      icon: <X size={13} />,
                      danger: true,
                      disabled: activeWS.tabs.length <= 1,
                      onSelect: () => void closeTab(activeWS.id, tab.id),
                    },
                  ])
                }}
                className="group relative h-7 px-2.5 flex items-center gap-1.5 rounded-[7px] text-[var(--ui-fs-sm)] cursor-pointer shrink-0 transition-colors"
                style={{
                  background: isPaneDropHover
                    ? 'color-mix(in srgb, var(--sidebar-accent) 28%, var(--topbar-active))'
                    : tab.active
                      ? 'var(--topbar-active)'
                      : 'transparent',
                  color: tab.active || isPaneDropHover ? 'var(--topbar-fg)' : 'var(--topbar-muted)',
                  border: isPaneDropHover
                    ? '1px solid var(--sidebar-accent)'
                    : tab.active
                      ? '1px solid var(--topbar-border)'
                      : '1px solid transparent',
                  opacity: tabDrag?.tabId === tab.id ? 0.45 : 1,
                }}
                title="Drag to reorder · Middle-click to close · Right-click for tab menu"
              >
                {showInsertBefore && (
                  <span
                    className="pointer-events-none absolute -left-[3px] top-1 bottom-1 w-[2px] rounded-full"
                    style={{ background: 'var(--sidebar-accent)', boxShadow: '0 0 6px var(--sidebar-accent)' }}
                  />
                )}
                {showInsertAfter && (
                  <span
                    className="pointer-events-none absolute -right-[3px] top-1 bottom-1 w-[2px] rounded-full"
                    style={{ background: 'var(--sidebar-accent)', boxShadow: '0 0 6px var(--sidebar-accent)' }}
                  />
                )}
                {tab.permCount ? (
                  <span className="w-1.5 h-1.5 rounded-full dodo-pulse shrink-0" style={{ background: 'var(--warning)' }} />
                ) : tab.runningCount ? (
                  <span className="w-1.5 h-1.5 rounded-full dodo-pulse shrink-0" style={{ background: 'var(--success)' }} />
                ) : tab.panes?.[0]?.kind === 'terminal' ? (
                  <Terminal size={11} className="shrink-0 opacity-75" style={{ color: tab.active ? 'var(--success)' : 'var(--topbar-muted)' }} />
                ) : tab.panes?.[0]?.kind === 'diff' ? (
                  <FileDiff size={11} className="shrink-0 opacity-75" style={{ color: 'var(--accent-2)' }} />
                ) : tab.panes?.[0]?.kind === 'group' ? (
                  <Users size={11} className="shrink-0 opacity-75" style={{ color: 'var(--sidebar-accent)' }} />
                ) : (
                  <Sparkles size={11} className="shrink-0 opacity-75" style={{ color: tab.active ? 'var(--sidebar-accent)' : 'var(--topbar-muted)' }} />
                )}
                {editingTabId === tab.id ? (
                  <input
                    autoFocus
                    value={tabDraft}
                    onClick={(e) => e.stopPropagation()}
                    onChange={(e) => setTabDraft(e.target.value)}
                    onKeyDown={(e) => {
                      if (isIMEComposing(e)) return
                      if (e.key === 'Enter') {
                        void renameTab(activeWS.ref, tab.ref, tabDraft)
                        setEditingTabId(null)
                      } else if (e.key === 'Escape') {
                        e.stopPropagation()
                        setEditingTabId(null)
                      }
                    }}
                    onBlur={() => {
                      if (tabDraft.trim() && tabDraft !== tab.title) void renameTab(activeWS.ref, tab.ref, tabDraft)
                      setEditingTabId(null)
                    }}
                    className="h-5 w-24 px-1 rounded text-[11px] outline-none"
                    style={{ background: 'var(--rail-bg)', color: 'var(--topbar-fg)', border: '1px solid var(--sidebar-accent)' }}
                  />
                ) : (
                  <span
                    onDoubleClick={(e) => {
                      e.stopPropagation()
                      setTabDraft(tab.title)
                      setEditingTabId(tab.id)
                    }}
                    className="max-w-[140px] truncate font-medium"
                  >
                    {tab.title}
                  </span>
                )}
                {activeWS.tabs.length > 1 && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation()
                      void closeTab(activeWS.id, tab.id)
                    }}
                    className="opacity-0 group-hover:opacity-100 rounded p-0.5 hover:bg-white/10"
                    title="Close Tab"
                  >
                    <X size={11} />
                  </button>
                )}
              </div>
              )
            })}
            <button
              type="button"
              data-tab-new-drop="true"
              aria-label="New Tab"
              onClick={(e) => {
                e.stopPropagation()
                const rect = e.currentTarget.getBoundingClientRect()
                openNewTabDropdown(rect.left, rect.bottom + 6)
              }}
              onContextMenu={(e) => {
                e.preventDefault()
                e.stopPropagation()
                openNewTabDropdown(e.clientX, e.clientY)
              }}
              title="New Tab (click for menu · drop a pane here to break into new tab)"
              className="h-7 px-1.5 flex items-center justify-center gap-0.5 rounded-[7px] hover:bg-[var(--topbar-active)] shrink-0 transition-colors cursor-pointer"
              style={{
                color: paneDrag?.targetNewTab ? 'var(--topbar-fg)' : 'var(--topbar-muted)',
                background: paneDrag?.targetNewTab ? 'color-mix(in srgb, var(--sidebar-accent) 32%, var(--topbar-active))' : undefined,
                border: paneDrag?.targetNewTab ? '1px solid var(--sidebar-accent)' : '1px solid transparent',
              }}
            >
              <Plus size={14} />
              <ChevronDown size={10} className="opacity-70" />
            </button>
            {paneDrag && canBreakToNewTab && (
              <div
                data-tab-new-drop="true"
                className="h-7 px-2.5 flex items-center gap-1 rounded-[7px] text-[10.5px] font-medium shrink-0 transition-colors border border-dashed"
                style={{
                  color: paneDrag.targetNewTab ? 'var(--topbar-fg)' : 'var(--topbar-muted)',
                  background: paneDrag.targetNewTab
                    ? 'color-mix(in srgb, var(--sidebar-accent) 28%, var(--topbar-active))'
                    : 'color-mix(in srgb, var(--topbar-active) 35%, transparent)',
                  borderColor: paneDrag.targetNewTab ? 'var(--sidebar-accent)' : 'var(--topbar-border)',
                }}
              >
                <span>Drop here → New Tab</span>
              </div>
            )}
            {tabDrag && (
              <div
                className="dodo-glass-sheet pointer-events-none fixed z-[95] px-2.5 h-7 flex items-center text-[11.5px] font-medium"
                style={{ left: tabDrag.x + 10, top: tabDrag.y + 10, borderRadius: 7 }}
              >
                {tabDrag.title}
              </div>
            )}
          </div>
        )}
      </div>

      {/* Right: Branch badge + Attention Pill + Layout + Theme + Command Palette + Zen */}
      <div className="dodo-no-drag flex items-center gap-1.5 shrink-0 h-full">
        {activeWS?.branch && (
          <button
            type="button"
            onClick={() => void togglePaneKind('diff')}
            onContextMenu={(e) => {
              e.preventDefault()
              e.stopPropagation()
              openContextMenu(e.clientX, e.clientY, [
                { id: 'br-diff', label: 'Toggle Diff Review', icon: <FileDiff size={13} />, onSelect: () => void togglePaneKind('diff') },
                {
                  id: 'br-copy',
                  label: 'Copy Branch Name',
                  icon: <Copy size={13} />,
                  onSelect: () => {
                    void navigator.clipboard?.writeText(activeWS.branch!)
                    toast(`Copied ${activeWS.branch}`, 'success')
                  },
                },
              ])
            }}
            title="Click to open Diff Review · Right-click to copy branch"
            className="hidden md:flex items-center gap-1.5 h-7 px-2.5 rounded-[7px] text-[11px] font-mono-code hover:bg-[var(--topbar-active)] transition-colors"
            style={{
              background: 'color-mix(in srgb, var(--topbar-active) 50%, transparent)',
              color: 'var(--topbar-muted)',
              border: '1px solid var(--topbar-border)',
            }}
          >
            <GitBranch size={11} style={{ color: 'var(--sidebar-accent)' }} />
            <span className="max-w-[120px] truncate" style={{ color: 'var(--topbar-fg)' }}>
              {activeWS.branch}
            </span>
            {activeWS.ahead ? <span style={{ color: 'var(--success)' }}>↑{activeWS.ahead}</span> : null}
            {activeWS.behind ? <span style={{ color: 'var(--warning)' }}>↓{activeWS.behind}</span> : null}
            {activeWS.dirtyFiles ? <span style={{ color: 'var(--accent-2)' }}>Δ{activeWS.dirtyFiles}</span> : null}
          </button>
        )}

        {/* Global Attention Pill */}
        {totalPerms > 0 && (
          <button
            type="button"
            onClick={() => setPermissionDrawerOpen(true)}
            className="h-7 px-2.5 flex items-center gap-1.5 rounded-full text-[11px] font-semibold tabular-nums transition-transform hover:scale-[1.02] cursor-pointer"
            style={{
              background: 'var(--warning)',
              color: 'var(--on-warning)',
              boxShadow: '0 0 0 1px color-mix(in srgb, var(--warning) 40%, transparent), 0 4px 12px color-mix(in srgb, var(--warning) 28%, transparent)',
            }}
          >
            <ShieldAlert size={13} className="dodo-pulse" />
            <span>{totalPerms} Approval{totalPerms > 1 ? 's' : ''}</span>
          </button>
        )}

        {/* Layout preset picker */}
        <div className="relative flex items-center">
          <button
            type="button"
            onClick={() => setOpenMenu(openMenu === 'layout' ? null : 'layout')}
            title="Layout Presets"
            className="h-7 w-7 flex items-center justify-center rounded-[7px] hover:bg-[var(--topbar-active)]"
            style={{ color: openMenu === 'layout' ? 'var(--sidebar-accent)' : 'var(--topbar-muted)' }}
          >
            <LayoutGrid size={14} />
          </button>
          {openMenu === 'layout' && (
            <div className="dodo-glass-sheet absolute right-0 top-full mt-2 w-52 p-1.5 z-50">
              <div className="text-[10px] uppercase tracking-wider px-2 pb-1 font-semibold" style={{ color: 'var(--muted)' }}>
                Layout Presets
              </div>
              {LAYOUT_PRESETS.map((pr) => (
                <button
                  key={pr.id}
                  type="button"
                  onClick={() => {
                    void applyLayoutPreset(pr.id)
                    setOpenMenu(null)
                  }}
                  className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
                >
                  {pr.label}
                </button>
              ))}
              <div className="my-1" style={{ borderTop: '1px solid var(--border)' }} />
              <button
                type="button"
                onClick={() => { void balanceLayout(); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
              >
                Balance Ratios
              </button>
              <button
                type="button"
                onClick={() => { void toggleSyncInput(); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
                style={{ color: activeWS?.tabs.find((t) => t.active)?.syncInput ? 'var(--warning)' : undefined }}
              >
                {activeWS?.tabs.find((t) => t.active)?.syncInput ? 'Disable Sync Input' : 'Enable Sync Input'}
              </button>
              <div className="my-1" style={{ borderTop: '1px solid var(--border)' }} />
              <button
                type="button"
                onClick={() => { void saveSession(); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
              >
                Save Session Snapshot
              </button>
              <button
                type="button"
                onClick={() => { void restoreSession(false); setOpenMenu(null) }}
                className="w-full text-left px-2 py-1.5 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
              >
                Restore Session
              </button>
            </div>
          )}
        </div>

        {/* Upgraded Theme & Density popover */}
        <div className="relative flex items-center">
          <button
            type="button"
            onClick={() => {
              if (openMenu === 'theme') {
                setPreviewTheme(null)
                setOpenMenu(null)
              } else {
                setOpenMenu('theme')
              }
            }}
            title="Theme, Material & Density"
            className="h-7 px-2 flex items-center gap-1.5 rounded-[7px] hover:bg-[var(--topbar-active)] text-[11px]"
            style={{ color: openMenu === 'theme' ? 'var(--sidebar-accent)' : 'var(--topbar-muted)' }}
          >
            <Palette size={14} />
            <span className="hidden xl:inline max-w-[90px] truncate">{activeTheme.label}</span>
          </button>
          {openMenu === 'theme' && (
            <div
              onMouseLeave={() => setPreviewTheme(null)}
              className="dodo-glass-sheet absolute right-0 top-full mt-2 w-80 p-3 z-50"
            >
              <div className="grid grid-cols-2 gap-2.5 mb-3">
                <div>
                  <div className="text-[9.5px] uppercase tracking-wider px-0.5 pb-1 font-semibold" style={{ color: 'var(--muted)' }}>
                    Material
                  </div>
                  <div className="grid grid-cols-3 gap-0.5 p-0.5 rounded-[7px]" style={{ background: 'var(--raised)' }}>
                    {(
                      [
                        ...(isDesktop && !getDesktopConfig().supportsLiquidGlass
                          ? []
                          : [{ id: 'liquid-glass' as const, label: 'Glass' }]),
                        { id: 'frosted' as const, label: 'Frost' },
                        { id: 'solid' as const, label: 'Solid' },
                      ]
                    ).map((m) => (
                      <button
                        key={m.id}
                        type="button"
                        onClick={() => setGlassMaterial(m.id)}
                        className="h-6 rounded-[5px] text-[10px] font-medium transition-colors"
                        style={{
                          background: glassMaterial === m.id ? 'var(--accent)' : 'transparent',
                          color: glassMaterial === m.id ? 'var(--on-accent)' : 'var(--fg)',
                        }}
                      >
                        {m.label}
                      </button>
                    ))}
                  </div>
                </div>
                <div>
                  <div className="text-[9.5px] uppercase tracking-wider px-0.5 pb-1 font-semibold" style={{ color: 'var(--muted)' }}>
                    Density
                  </div>
                  <div className="grid grid-cols-3 gap-0.5 p-0.5 rounded-[7px]" style={{ background: 'var(--raised)' }}>
                    {(['compact', 'balanced', 'comfortable'] as DensityMode[]).map((d) => (
                      <button
                        key={d}
                        type="button"
                        onClick={() => setDensity(d)}
                        className="h-6 rounded-[5px] text-[10px] font-medium transition-colors"
                        style={{
                          background: density === d ? 'var(--accent)' : 'transparent',
                          color: density === d ? 'var(--on-accent)' : 'var(--fg)',
                        }}
                      >
                        {d === 'comfortable' ? 'Comfy' : d === 'balanced' ? 'Std' : 'Tight'}
                      </button>
                    ))}
                  </div>
                </div>
              </div>

              <div className="max-h-72 overflow-y-auto flex flex-col gap-2 pr-0.5">
                {contrastThemes.length > 0 && (
                  <div className="flex flex-col gap-0.5">
                    <div className="text-[9.5px] uppercase tracking-wider px-1 pb-0.5 font-semibold" style={{ color: 'var(--muted)' }}>
                      Contrast Studios ({contrastThemes.length})
                    </div>
                    {contrastThemes.map((t) => (
                      <ThemeSwatchChip
                        key={t.name}
                        theme={t}
                        active={t.name === activeTheme.name}
                        onHover={() => setPreviewTheme(t)}
                        onSelect={() => {
                          void setTheme(t.name)
                          setOpenMenu(null)
                        }}
                      />
                    ))}
                  </div>
                )}

                {monoThemes.length > 0 && (
                  <div className="flex flex-col gap-0.5 pt-1" style={{ borderTop: '1px solid var(--border)' }}>
                    <div className="text-[9.5px] uppercase tracking-wider px-1 pb-0.5 font-semibold" style={{ color: 'var(--muted)' }}>
                      Classic Mono ({monoThemes.length})
                    </div>
                    {monoThemes.map((t) => (
                      <ThemeSwatchChip
                        key={t.name}
                        theme={t}
                        active={t.name === activeTheme.name}
                        onHover={() => setPreviewTheme(t)}
                        onSelect={() => {
                          void setTheme(t.name)
                          setOpenMenu(null)
                        }}
                      />
                    ))}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>

        {/* Raycast-style Command Search Pill */}
        <button
          type="button"
          onClick={() => setCommandPaletteOpen(true)}
          title="Command Palette (Ctrl/Cmd+K)"
          className="h-7 pl-2.5 pr-1.5 flex items-center gap-2 rounded-[7px] text-[11px] hover:bg-[var(--topbar-active)] transition-colors cursor-pointer"
          style={{
            background: 'color-mix(in srgb, var(--topbar-active) 55%, transparent)',
            color: 'var(--topbar-muted)',
            border: '1px solid var(--topbar-border)',
          }}
        >
          <Search size={11.5} />
          <span className="hidden lg:inline pr-1">Commands...</span>
          <span
            className="inline-flex items-center gap-0.5 px-1.5 h-[18px] rounded-[4px] font-mono-code text-[9.5px]"
            style={{
              background: 'color-mix(in srgb, var(--rail-bg) 75%, transparent)',
              color: 'var(--topbar-fg)',
              border: '1px solid var(--topbar-border)',
            }}
          >
            <Command size={9} />
            <span>K</span>
          </span>
        </button>

        {/* Zen Mode */}
        <button
          type="button"
          onClick={toggleZenMode}
          title={zenMode ? 'Exit Zen Mode' : 'Zen Mode'}
          className="h-7 w-7 flex items-center justify-center rounded-[7px] hover:bg-[var(--topbar-active)]"
          style={{ color: zenMode ? 'var(--sidebar-accent)' : 'var(--topbar-muted)' }}
        >
          {zenMode ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
        </button>
      </div>
    </header>
  )
}
