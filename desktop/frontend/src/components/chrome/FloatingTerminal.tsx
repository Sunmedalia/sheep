import React, { useEffect, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { Minus, Terminal as TerminalIcon, X } from 'lucide-react'
import type { GUIPaneInfo } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { TerminalPane } from '../panes/TerminalPane'

const STORAGE_KEY = 'dodo-gui-floating-geometry'

interface FloatGeometry {
  x: number
  y: number
  w: number
  h: number
}

function loadGeometry(widthPct: number, heightPct: number): FloatGeometry {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (raw) {
      const parsed = JSON.parse(raw) as Partial<FloatGeometry>
      if (
        typeof parsed.x === 'number' &&
        typeof parsed.y === 'number' &&
        typeof parsed.w === 'number' &&
        typeof parsed.h === 'number'
      ) {
        return {
          x: Math.max(8, Math.min(window.innerWidth - 200, parsed.x)),
          y: Math.max(8, Math.min(window.innerHeight - 120, parsed.y)),
          w: Math.max(360, Math.min(window.innerWidth - 16, parsed.w)),
          h: Math.max(220, Math.min(window.innerHeight - 16, parsed.h)),
        }
      }
    }
  } catch {
    // ignore
  }
  const w = Math.max(420, Math.min(window.innerWidth - 32, Math.round((window.innerWidth * (widthPct || 80)) / 100)))
  const h = Math.max(280, Math.min(window.innerHeight - 64, Math.round((window.innerHeight * (heightPct || 70)) / 100)))
  return {
    x: Math.max(16, Math.round((window.innerWidth - w) / 2)),
    y: Math.max(44, Math.round((window.innerHeight - h) / 2)),
    w,
    h,
  }
}

export const FloatingTerminal: React.FC = () => {
  const { snapshot, toggleFloatingTerminal, closeFloatingTerminal } = useWorkbenchStore(
    useShallow((s) => ({
      snapshot: s.snapshot,
      toggleFloatingTerminal: s.toggleFloatingTerminal,
      closeFloatingTerminal: s.closeFloatingTerminal,
    })),
  )
  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const floating = activeWS?.floating

  const [geom, setGeom] = useState<FloatGeometry>(() => loadGeometry(floating?.widthPct || 80, floating?.heightPct || 70))
  const dragCleanupRef = useRef<(() => void) | null>(null)

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.()
    }
  }, [])

  useEffect(() => {
    const clampToViewport = () => {
      setGeom((prev) => ({
        x: Math.max(8, Math.min(Math.max(8, window.innerWidth - 160), prev.x)),
        y: Math.max(8, Math.min(Math.max(8, window.innerHeight - 100), prev.y)),
        w: Math.max(360, Math.min(Math.max(360, window.innerWidth - 16), prev.w)),
        h: Math.max(220, Math.min(Math.max(220, window.innerHeight - 16), prev.h)),
      }))
    }
    if (floating?.visible) clampToViewport()
    window.addEventListener('resize', clampToViewport)
    return () => window.removeEventListener('resize', clampToViewport)
  }, [floating?.visible])

  const persistGeom = (g: FloatGeometry) => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(g))
    } catch {
      // ignore
    }
  }

  if (!floating?.visible || !floating.paneUid || !activeWS) return null

  const syntheticPane: GUIPaneInfo = {
    id: floating.paneId,
    ref: `${activeWS.ref}:popup`,
    uid: floating.paneUid,
    workspaceId: activeWS.id,
    tabId: 0,
    kind: 'terminal',
    title: floating.title || 'Popup Terminal',
    active: true,
    cwd: floating.cwd,
    activeTermTabId: floating.activeTermTabId || 0,
    terminalTabs: [],
  }

  const startDrag = (e: React.PointerEvent) => {
    if ((e.target as HTMLElement).closest('button')) return
    e.preventDefault()
    dragCleanupRef.current?.()
    const sx = e.clientX
    const sy = e.clientY
    const origin = { ...geom }
    let latest = origin
    const onMove = (mv: PointerEvent) => {
      latest = {
        ...origin,
        x: Math.max(8, Math.min(window.innerWidth - 160, origin.x + (mv.clientX - sx))),
        y: Math.max(8, Math.min(window.innerHeight - 80, origin.y + (mv.clientY - sy))),
      }
      setGeom(latest)
    }
    const cleanup = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }
    const onUp = () => {
      cleanup()
      persistGeom(latest)
    }
    dragCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }

  const startResize = (e: React.PointerEvent) => {
    e.preventDefault()
    e.stopPropagation()
    dragCleanupRef.current?.()
    const sx = e.clientX
    const sy = e.clientY
    const origin = { ...geom }
    let latest = origin
    const onMove = (mv: PointerEvent) => {
      latest = {
        ...origin,
        w: Math.max(360, Math.min(window.innerWidth - origin.x - 8, origin.w + (mv.clientX - sx))),
        h: Math.max(220, Math.min(window.innerHeight - origin.y - 8, origin.h + (mv.clientY - sy))),
      }
      setGeom(latest)
    }
    const cleanup = () => {
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }
    const onUp = () => {
      cleanup()
      persistGeom(latest)
    }
    dragCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }

  return (
    <div
      data-testid="floating-terminal"
      className="dodo-glass-sheet fixed z-[45] flex flex-col overflow-hidden"
      style={{
        left: geom.x,
        top: geom.y,
        width: geom.w,
        height: geom.h,
        borderColor: 'color-mix(in srgb, var(--accent) 42%, var(--glass-border-strong))',
      }}
    >
      {/* Draggable frosted HUD header (double-click resets centered geometry) */}
      <div
        onPointerDown={startDrag}
        onDoubleClick={(e) => {
          if ((e.target as HTMLElement).closest('button')) return
          const w = Math.max(420, Math.min(window.innerWidth - 32, Math.round((window.innerWidth * (floating.widthPct || 80)) / 100)))
          const h = Math.max(280, Math.min(window.innerHeight - 64, Math.round((window.innerHeight * (floating.heightPct || 70)) / 100)))
          const next = {
            x: Math.max(16, Math.round((window.innerWidth - w) / 2)),
            y: Math.max(44, Math.round((window.innerHeight - h) / 2)),
            w,
            h,
          }
          setGeom(next)
          persistGeom(next)
        }}
        title="Drag to move · Double-click to reset position"
        className="h-9 px-3 flex items-center justify-between gap-2 shrink-0 cursor-move select-none"
        style={{ background: 'var(--glass-pane-header)', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <TerminalIcon size={13} style={{ color: 'var(--accent)' }} />
          <span className="text-[12px] font-semibold truncate">{floating.title || 'Popup Terminal'}</span>
          {floating.cwd && (
            <span className="text-[10.5px] font-mono-code truncate hidden sm:inline" style={{ color: 'var(--muted)' }}>
              {floating.cwd}
            </span>
          )}
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <kbd className="text-[9.5px] px-1.5 py-0.5 rounded font-mono-code mr-1" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
            Alt+Space
          </kbd>
          <button
            type="button"
            onClick={() => void toggleFloatingTerminal()}
            className="h-6 px-1.5 rounded flex items-center gap-1 text-[10.5px] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
            title="Hide (keep shell alive)"
            aria-label="Hide floating terminal"
          >
            <Minus size={12} />
            <span>Hide</span>
          </button>
          <button
            type="button"
            onClick={() => void closeFloatingTerminal()}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--danger)' }}
            title="Close (terminate shell)"
            aria-label="Close floating terminal"
          >
            <X size={13} />
          </button>
        </div>
      </div>

      {/* Embedded xterm.js terminal */}
      <div className="flex-1 min-h-0 overflow-hidden relative">
        <TerminalPane pane={syntheticPane} embedded />
      </div>

      {/* Bottom-right resize grip */}
      <div
        onPointerDown={startResize}
        className="absolute bottom-0 right-0 w-4 h-4 cursor-nwse-resize flex items-end justify-end p-0.5 opacity-55 hover:opacity-100 transition-opacity"
        title="Resize"
      >
        <svg width="9" height="9" viewBox="0 0 9 9" fill="none" aria-hidden="true">
          <circle cx="7.5" cy="7.5" r="1" fill="var(--muted)" />
          <circle cx="7.5" cy="4" r="1" fill="var(--muted)" />
          <circle cx="4" cy="7.5" r="1" fill="var(--muted)" />
        </svg>
      </div>
    </div>
  )
}
