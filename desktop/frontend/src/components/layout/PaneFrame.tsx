import React, { useEffect, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import {
  ArrowUpRight,
  Columns2,
  Copy,
  ExternalLink,
  EyeOff,
  FileDiff,
  FolderTree,
  Inbox,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  Pencil,
  RotateCw,
  Rows2,
  Settings,
  Sparkles,
  Terminal,
  Trash2,
  Users,
  X,
} from 'lucide-react'
import { revealInFinder } from '../../api/desktop'
import type { GUIPaneInfo } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { buildSplitMenuItems } from '../../utils/paneMenus'
import type { ContextMenuItem } from '../shared/ContextMenu'

export type DockZone = 'left' | 'right' | 'top' | 'bottom' | 'swap'

export interface PaneFrameProps {
  pane: GUIPaneInfo
  focused: boolean
  zoomed: boolean
  isSinglePane?: boolean
  onFocus: () => void
  children: React.ReactNode
}

function PaneIcon({ kind }: { kind: string }) {
  switch (kind) {
    case 'agent': return <Sparkles size={13} style={{ color: 'var(--accent)' }} />
    case 'terminal': return <Terminal size={13} style={{ color: 'var(--success)' }} />
    case 'diff': return <FileDiff size={13} style={{ color: 'var(--accent-2)' }} />
    case 'files': return <FolderTree size={13} style={{ color: 'var(--info)' }} />
    case 'group': return <Users size={13} style={{ color: 'var(--accent)' }} />
    case 'inbox': return <Inbox size={13} style={{ color: 'var(--warning)' }} />
    case 'config': return <Settings size={13} style={{ color: 'var(--muted)' }} />
    default: return <Terminal size={13} />
  }
}

export const PaneFrame: React.FC<PaneFrameProps> = ({
  pane,
  focused,
  zoomed,
  isSinglePane = false,
  onFocus,
  children,
}) => {
  const {
    splitPane,
    zoomPane,
    hidePane,
    killPane,
    breakPane,
    respawnPane,
    renamePane,
    dockPane,
    movePaneToTab,
    setPaneDrag,
    clearPaneDrag,
    openContextMenu,
    requestConfirm,
    isDesktop,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      splitPane: s.splitPane,
      zoomPane: s.zoomPane,
      hidePane: s.hidePane,
      killPane: s.killPane,
      breakPane: s.breakPane,
      respawnPane: s.respawnPane,
      renamePane: s.renamePane,
      dockPane: s.dockPane,
      movePaneToTab: s.movePaneToTab,
      setPaneDrag: s.setPaneDrag,
      clearPaneDrag: s.clearPaneDrag,
      openContextMenu: s.openContextMenu,
      requestConfirm: s.requestConfirm,
      isDesktop: s.isDesktop,
      toast: s.toast,
    })),
  )
  const paneDrag = useWorkbenchStore((s) => s.paneDrag)
  const launchTools = useWorkbenchStore((s) => s.snapshot?.launchTools)
  const { activeTabId, canBreakToNewTab } = useWorkbenchStore(
    useShallow((s) => {
      const ws = s.snapshot?.workspaces.find((w) => w.id === pane.workspaceId) || s.snapshot?.workspaces.find((w) => w.active)
      const tab = ws?.tabs.find((t) => t.id === pane.tabId) || ws?.tabs.find((t) => t.active) || ws?.tabs[0]
      const visibleCount = tab ? tab.panes.filter((p) => !p.hidden).length : 0
      return {
        activeTabId: tab?.id || 0,
        canBreakToNewTab: visibleCount > 1,
      }
    }),
  )
  const effectiveTabId = pane.tabId || activeTabId
  const [editingTitle, setEditingTitle] = useState(false)
  const [titleDraft, setTitleDraft] = useState(pane.title)
  const dragCleanupRef = useRef<(() => void) | null>(null)
  const suppressClickRef = useRef(false)

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.()
    }
  }, [])

  const isSourceDragging = paneDrag?.uid === pane.uid
  const hoverZone = paneDrag && paneDrag.targetPaneUid === pane.uid ? paneDrag.targetZone : null

  const computeDropTarget = (x: number, y: number) => {
    // 1. Check TopBar existing Tab targets (cross-tab move)
    const tabEls = Array.from(document.querySelectorAll('[data-tab-drop-id]')) as HTMLElement[]
    for (const el of tabEls) {
      const r = el.getBoundingClientRect()
      if (x >= r.left && x <= r.right && y >= r.top - 6 && y <= r.bottom + 6) {
        const tid = Number(el.dataset.tabDropId)
        if (Number.isFinite(tid) && tid > 0 && tid !== effectiveTabId) {
          return {
            targetPaneUid: null,
            targetZone: null as DockZone | null,
            targetTabId: tid,
            targetTabLabel: el.dataset.tabDropLabel || `Tab ${tid}`,
            targetNewTab: false,
          }
        }
      }
    }
    // 2. Check TopBar "+" / new-tab pill or entire empty tab bar strip (break pane to new tab)
    if (canBreakToNewTab) {
      const newTabEls = Array.from(document.querySelectorAll('[data-tab-new-drop="true"]')) as HTMLElement[]
      for (const el of newTabEls) {
        const r = el.getBoundingClientRect()
        if (x >= r.left - 6 && x <= r.right + 16 && y >= r.top - 6 && y <= r.bottom + 6) {
          return { targetPaneUid: null, targetZone: null as DockZone | null, targetTabId: null, targetTabLabel: null, targetNewTab: true }
        }
      }
      const tabBarEl = document.querySelector('[data-tab-bar-drop="true"]') as HTMLElement | null
      if (tabBarEl) {
        const r = tabBarEl.getBoundingClientRect()
        if (x >= r.left && x <= r.right && y >= r.top - 4 && y <= r.bottom + 6) {
          return { targetPaneUid: null, targetZone: null as DockZone | null, targetTabId: null, targetTabLabel: null, targetNewTab: true }
        }
      }
    }
    // 3. Check sibling Pane targets (dock / swap)
    const paneEls = Array.from(document.querySelectorAll('[data-pane-uid]')) as HTMLElement[]
    for (const el of paneEls) {
      const uid = el.dataset.paneUid
      if (!uid || uid === pane.uid) continue
      const r = el.getBoundingClientRect()
      if (x >= r.left && x <= r.right && y >= r.top && y <= r.bottom) {
        const rx = (x - r.left) / Math.max(1, r.width)
        const ry = (y - r.top) / Math.max(1, r.height)
        let zone: DockZone = 'swap'
        if (rx < 0.22) zone = 'left'
        else if (rx > 0.78) zone = 'right'
        else if (ry < 0.22) zone = 'top'
        else if (ry > 0.78) zone = 'bottom'
        return { targetPaneUid: uid, targetZone: zone, targetTabId: null, targetTabLabel: null, targetNewTab: false }
      }
    }
    return { targetPaneUid: null, targetZone: null as DockZone | null, targetTabId: null, targetTabLabel: null, targetNewTab: false }
  }

  const handleHeaderPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (editingTitle || e.button !== 0) return
    if ((e.target as HTMLElement).closest('button, input, [data-no-drag="true"]')) return
    dragCleanupRef.current?.()
    const startX = e.clientX
    const startY = e.clientY
    let active = false
    const prevSelect = document.body.style.userSelect
    let lastTarget = { targetPaneUid: null as string | null, targetZone: null as DockZone | null, targetTabId: null as number | null, targetTabLabel: null as string | null, targetNewTab: false }

    const onMove = (mv: PointerEvent) => {
      const dist = Math.hypot(mv.clientX - startX, mv.clientY - startY)
      if (!active && dist < 6) return
      if (!active) {
        active = true
        suppressClickRef.current = true
        document.body.style.userSelect = 'none'
      }
      lastTarget = computeDropTarget(mv.clientX, mv.clientY)
      setPaneDrag({
        uid: pane.uid,
        title: pane.title,
        kind: pane.kind,
        workspaceId: pane.workspaceId,
        tabId: effectiveTabId,
        x: mv.clientX,
        y: mv.clientY,
        ...lastTarget,
      })
    }

    const cleanup = () => {
      document.body.style.userSelect = prevSelect
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onCancel)
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }

    const onCancel = () => {
      cleanup()
      if (active) clearPaneDrag()
      window.setTimeout(() => { suppressClickRef.current = false }, 0)
    }

    const onUp = () => {
      cleanup()
      if (active) {
        clearPaneDrag()
        if (lastTarget.targetNewTab && canBreakToNewTab) {
          void breakPane(pane.uid)
        } else if (lastTarget.targetTabId !== null) {
          void movePaneToTab(pane.workspaceId, pane.uid, lastTarget.targetTabId)
        } else if (lastTarget.targetPaneUid && lastTarget.targetZone) {
          void dockPane(pane.workspaceId, effectiveTabId, pane.uid, lastTarget.targetPaneUid, lastTarget.targetZone)
        }
      }
      window.setTimeout(() => { suppressClickRef.current = false }, 0)
    }

    dragCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onCancel)
  }

  const stateColor =
    pane.blocked || pane.state === 'permission' || pane.state === 'blocked'
      ? 'var(--warning)'
      : pane.running || pane.state === 'running'
        ? 'var(--success)'
        : pane.state === 'error'
          ? 'var(--danger)'
          : null

  const confirmAndClose = async () => {
    if (pane.running) {
      const ok = await requestConfirm({
        title: `Close running pane "${pane.title}"?`,
        description: 'The active command or agent session in this pane will be terminated.',
        confirmLabel: 'Close Pane',
        tone: 'danger',
      })
      if (!ok) return
    }
    void killPane(pane.uid)
  }

  const buildPaneMenu = (): ContextMenuItem[] => {
    const tools = launchTools || []
    const items: ContextMenuItem[] = [
      { type: 'header', label: `${pane.title} · ${pane.kind}` },
      { id: 'pm-sr-agent', label: 'Split Right (Agent)', icon: <Sparkles size={13} />, onSelect: () => void splitPane('horizontal', 'agent', { target: pane.uid }) },
      { id: 'pm-sr-term', label: 'Split Right (Terminal)', icon: <Columns2 size={13} />, onSelect: () => void splitPane('horizontal', 'terminal', { target: pane.uid }) },
      { id: 'pm-sd-agent', label: 'Split Down (Agent)', icon: <Sparkles size={13} />, onSelect: () => void splitPane('vertical', 'agent', { target: pane.uid }) },
      { id: 'pm-sd-term', label: 'Split Down (Terminal)', icon: <Rows2 size={13} />, onSelect: () => void splitPane('vertical', 'terminal', { target: pane.uid }) },
      ...tools.slice(0, 3).map((tool) => ({
        id: `pm-sr-tool-${tool.id}`,
        label: `Split Right (${tool.label})`,
        icon: <Terminal size={13} />,
        onSelect: () => void splitPane('horizontal', 'terminal', { target: pane.uid, agent: tool.id }),
      })),
      { type: 'separator' },
      {
        id: 'pm-rename',
        label: 'Rename Pane',
        icon: <Pencil size={13} />,
        onSelect: () => {
          setTitleDraft(pane.title)
          setEditingTitle(true)
        },
      },
      { id: 'pm-break', label: 'Break to New Tab', icon: <ArrowUpRight size={13} />, onSelect: () => void breakPane(pane.uid) },
      { id: 'pm-zoom', label: zoomed ? 'Unzoom Pane' : 'Zoom Pane', icon: zoomed ? <Minimize2 size={13} /> : <Maximize2 size={13} />, shortcut: 'Alt+Z', onSelect: () => void zoomPane(pane.uid) },
      { id: 'pm-hide', label: 'Hide Pane (Keep Alive)', icon: <EyeOff size={13} />, onSelect: () => void hidePane(pane.uid) },
    ]
    if (pane.kind === 'terminal') {
      items.push({
        id: 'pm-respawn',
        label: 'Respawn Shell',
        icon: <RotateCw size={13} />,
        onSelect: async () => {
          const ok = await requestConfirm({
            title: `Respawn shell in "${pane.title}"?`,
            description: 'The current shell process will be restarted cleanly.',
            confirmLabel: 'Respawn',
            tone: 'warning',
          })
          if (ok) void respawnPane(pane.uid)
        },
      })
    }
    if (pane.cwd) {
      items.push({ type: 'separator' })
      items.push({
        id: 'pm-copy-cwd',
        label: 'Copy Working Directory',
        icon: <Copy size={13} />,
        onSelect: () => {
          void navigator.clipboard?.writeText(pane.cwd!)
          toast('Copied working directory', 'success')
        },
      })
      if (isDesktop) {
        items.push({
          id: 'pm-finder',
          label: 'Reveal in Finder',
          icon: <ExternalLink size={13} />,
          onSelect: () => void revealInFinder(pane.cwd!),
        })
      }
    }
    items.push({ type: 'separator' })
    items.push({
      id: 'pm-close',
      label: 'Close Pane',
      icon: <Trash2 size={13} />,
      danger: true,
      onSelect: () => void confirmAndClose(),
    })
    return items
  }

  return (
    <section
      data-testid={`pane-${pane.kind}`}
      data-pane-uid={pane.uid}
      onMouseDown={onFocus}
      className={`group/pane relative flex flex-col w-full h-full min-w-0 min-h-0 overflow-hidden dodo-glass-pane ${focused ? 'dodo-glass-pane-focused' : ''}`}
      style={isSourceDragging ? { opacity: 0.55 } : undefined}
    >
      {/* Pane Header (Pointer Events drag to dock/swap/tab · dblclick zooms · middle-click closes · right-click menu) */}
      <div
        data-testid={`pane-header-${pane.uid}`}
        onPointerDown={handleHeaderPointerDown}
        onClick={(e) => {
          if (suppressClickRef.current) {
            e.preventDefault()
            e.stopPropagation()
          }
        }}
        onDoubleClick={(e) => {
          if ((e.target as HTMLElement).closest('button, input, [data-no-zoom="true"]')) return
          void zoomPane(pane.uid)
        }}
        onAuxClick={(e) => {
          if (e.button === 1 && !(e.target as HTMLElement).closest('button, input')) {
            e.preventDefault()
            void confirmAndClose()
          }
        }}
        onContextMenu={(e) => {
          e.preventDefault()
          e.stopPropagation()
          openContextMenu(e.clientX, e.clientY, buildPaneMenu())
        }}
        style={{ height: 'var(--pane-header-h)' }}
        className="dodo-glass-pane-header flex items-center justify-between gap-2 px-2.5 shrink-0 select-none cursor-grab active:cursor-grabbing"
        title="Drag to dock · Double-click to zoom · Middle-click to close · Right-click for menu"
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <PaneIcon kind={pane.kind} />
          {editingTitle ? (
            <input
              autoFocus
              value={titleDraft}
              onChange={(e) => setTitleDraft(e.target.value)}
              onClick={(e) => e.stopPropagation()}
              onKeyDown={(e) => {
                if (isIMEComposing(e)) return
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void renamePane(pane.uid, titleDraft)
                  setEditingTitle(false)
                } else if (e.key === 'Escape') {
                  e.stopPropagation()
                  setEditingTitle(false)
                }
              }}
              onBlur={() => {
                if (titleDraft.trim() && titleDraft !== pane.title) void renamePane(pane.uid, titleDraft)
                setEditingTitle(false)
              }}
              className="h-5 px-1 rounded text-[11px] outline-none w-32"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
            />
          ) : (
            <span
              data-no-zoom="true"
              onDoubleClick={(e) => {
                e.stopPropagation()
                setTitleDraft(pane.title)
                setEditingTitle(true)
              }}
              title="Double-click to rename pane"
              className="font-semibold text-[var(--ui-fs-sm)] truncate cursor-text"
              style={{ color: focused ? 'var(--fg)' : 'var(--muted)' }}
            >
              {pane.title}
            </span>
          )}
          {pane.externalAgent && (
            <span
              className="px-1.5 py-0.2 rounded-full text-[9.5px] font-mono-code font-medium"
              style={{ background: 'color-mix(in srgb, var(--info) 16%, transparent)', color: 'var(--info)' }}
            >
              {pane.externalAgent}
            </span>
          )}
          {stateColor && (
            <span
              className="inline-flex items-center gap-1 px-1.5 rounded-full text-[9.5px] uppercase font-semibold"
              style={{ background: `color-mix(in srgb, ${stateColor} 16%, transparent)`, color: stateColor }}
            >
              <span className="w-1.5 h-1.5 rounded-full dodo-pulse" style={{ background: stateColor }} />
              {pane.blocked ? 'approval' : pane.state}
            </span>
          )}
          {pane.cwd && (
            <span className="hidden lg:inline text-[10.5px] font-mono-code truncate max-w-[160px]" style={{ color: 'var(--disabled)' }}>
              {pane.cwd.split('/').slice(-2).join('/')}
            </span>
          )}
        </div>

        {/* Quiet ghost header action bar */}
        <div
          className={`flex items-center gap-0.5 shrink-0 transition-opacity duration-150 ${
            focused ? 'opacity-35 group-hover/pane:opacity-100' : 'opacity-0 group-hover/pane:opacity-85'
          }`}
        >
          <button
            type="button"
            title="Split Right"
            onClick={(e) => {
              e.stopPropagation()
              const rect = e.currentTarget.getBoundingClientRect()
              openContextMenu(
                rect.left,
                rect.bottom + 4,
                buildSplitMenuItems({
                  axis: 'horizontal',
                  targetUid: pane.uid,
                  launchTools: launchTools || [],
                  splitPane,
                }),
              )
            }}
            className="h-5 w-5 flex items-center justify-center rounded-[5px] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <Columns2 size={12} />
          </button>
          <button
            type="button"
            title="Split Down"
            onClick={(e) => {
              e.stopPropagation()
              const rect = e.currentTarget.getBoundingClientRect()
              openContextMenu(
                rect.left,
                rect.bottom + 4,
                buildSplitMenuItems({
                  axis: 'vertical',
                  targetUid: pane.uid,
                  launchTools: launchTools || [],
                  splitPane,
                }),
              )
            }}
            className="h-5 w-5 flex items-center justify-center rounded-[5px] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <Rows2 size={12} />
          </button>
          {!isSinglePane && (
            <button
              type="button"
              title={zoomed ? 'Unzoom (Alt+Z)' : 'Zoom (Alt+Z)'}
              onClick={(e) => { e.stopPropagation(); void zoomPane(pane.uid) }}
              className="h-5 w-5 flex items-center justify-center rounded-[5px] hover:bg-[var(--selection)]"
              style={{ color: zoomed ? 'var(--accent)' : 'var(--muted)' }}
            >
              {zoomed ? <Minimize2 size={12} /> : <Maximize2 size={12} />}
            </button>
          )}
          <button
            type="button"
            title="More Pane Actions"
            onClick={(e) => {
              e.stopPropagation()
              const rect = e.currentTarget.getBoundingClientRect()
              openContextMenu(rect.left, rect.bottom + 4, buildPaneMenu())
            }}
            className="h-5 w-5 flex items-center justify-center rounded-[5px] hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)' }}
          >
            <MoreHorizontal size={12} />
          </button>
          <button
            type="button"
            title="Close Pane"
            onClick={(e) => {
              e.stopPropagation()
              void confirmAndClose()
            }}
            className="h-5 w-5 flex items-center justify-center rounded-[5px] hover:bg-[color-mix(in_srgb,var(--danger)_14%,transparent)] hover:text-[var(--danger)]"
            style={{ color: 'var(--muted)' }}
          >
            <X size={12} />
          </button>
        </div>
      </div>

      {/* Pane body */}
      <div className="flex-1 min-w-0 min-h-0 overflow-hidden relative">
        {children}
      </div>

      {/* 5-zone frosted glass drag dock preview overlay */}
      {hoverZone && (
        <div
          className="pointer-events-none absolute z-30 rounded-[10px] border-2 transition-all duration-150"
          style={{
            background: 'color-mix(in srgb, var(--accent) 18%, transparent)',
            backdropFilter: 'blur(10px)',
            WebkitBackdropFilter: 'blur(10px)',
            borderColor: 'color-mix(in srgb, var(--accent) 82%, transparent)',
            boxShadow: 'inset 0 1px 0 rgba(255,255,255,0.22)',
            ...(hoverZone === 'left'
              ? { top: 6, bottom: 6, left: 6, width: '48%' }
              : hoverZone === 'right'
                ? { top: 6, bottom: 6, right: 6, width: '48%' }
                : hoverZone === 'top'
                  ? { top: 6, left: 6, right: 6, height: '48%' }
                  : hoverZone === 'bottom'
                    ? { bottom: 6, left: 6, right: 6, height: '48%' }
                    : { inset: 10 }),
          }}
        >
          <div className="w-full h-full flex items-center justify-center text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--fg)' }}>
            {hoverZone === 'swap' ? 'Swap' : `Dock ${hoverZone}`}
          </div>
        </div>
      )}
    </section>
  )
}
