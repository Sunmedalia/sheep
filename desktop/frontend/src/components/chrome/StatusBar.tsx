import React, { useEffect, useRef, useState } from 'react'
import { Copy, ExternalLink, Eye, Lock, Unlock } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { openExternalURL } from '../../api/desktop'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export const StatusBar: React.FC = () => {
  const {
    connectionStatus,
    health,
    snapshot,
    activeTheme,
    density,
    glassMaterial,
    passthroughLock,
    togglePassthroughLock,
    toggleSyncInput,
    setSidebarMode,
    setPermissionDrawerOpen,
    focusOrOpenPaneKind,
    showPane,
    openContextMenu,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      connectionStatus: s.connectionStatus,
      health: s.health,
      snapshot: s.snapshot,
      activeTheme: s.activeTheme,
      density: s.density,
      glassMaterial: s.glassMaterial,
      passthroughLock: s.passthroughLock,
      togglePassthroughLock: s.togglePassthroughLock,
      toggleSyncInput: s.toggleSyncInput,
      setSidebarMode: s.setSidebarMode,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      focusOrOpenPaneKind: s.focusOrOpenPaneKind,
      showPane: s.showPane,
      openContextMenu: s.openContextMenu,
      toast: s.toast,
    })),
  )

  const [hiddenOpen, setHiddenOpen] = useState(false)
  const hiddenRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!hiddenOpen) return
    const onDocDown = (e: MouseEvent) => {
      if (hiddenRef.current && !hiddenRef.current.contains(e.target as Node)) {
        setHiddenOpen(false)
      }
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        setHiddenOpen(false)
      }
    }
    document.addEventListener('mousedown', onDocDown)
    window.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDocDown)
      window.removeEventListener('keydown', onKey)
    }
  }, [hiddenOpen])

  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const activeTab = activeWS?.tabs.find((t) => t.active) || activeWS?.tabs[0]
  const hiddenPanes = activeTab?.panes.filter((p) => p.hidden) || []

  let runningAgents = 0
  const waitingAgents = snapshot?.permissions.length || 0
  for (const ws of snapshot?.workspaces || []) {
    runningAgents += ws.runningCount || 0
  }

  const connColor =
    connectionStatus === 'connected'
      ? 'var(--success)'
      : connectionStatus === 'reconnecting'
        ? 'var(--warning)'
        : 'var(--danger)'

  return (
    <footer
      style={{ height: 'var(--statusbar-h)' }}
      className="dodo-statusbar flex items-center justify-between gap-3 px-3 text-[11px] shrink-0 select-none relative z-20"
    >
      <div className="flex items-center gap-2.5 min-w-0">
        <span className="inline-flex items-center gap-1.5 shrink-0">
          <span className="w-2 h-2 rounded-full" style={{ background: connColor }} />
          <span className="capitalize font-medium" style={{ color: 'var(--topbar-fg)' }}>
            {connectionStatus === 'connected' ? 'Live' : connectionStatus}
          </span>
          {health?.version && <span className="font-mono-code opacity-75">v{health.version}</span>}
        </span>

        {snapshot?.root && (
          <>
            <span className="h-3 w-px shrink-0 opacity-25" style={{ background: 'var(--topbar-muted)' }} />
            <button
              type="button"
              onClick={() => {
                void navigator.clipboard?.writeText(snapshot.root)
                toast('Copied project root path', 'success')
              }}
              title="Click to copy project path"
              className="font-mono-code truncate max-w-[260px] hidden sm:inline opacity-80 hover:opacity-100 hover:underline cursor-pointer"
            >
              {snapshot.root}
            </button>
          </>
        )}

        <span className="h-3 w-px shrink-0 opacity-25" style={{ background: 'var(--topbar-muted)' }} />
        <button
          type="button"
          onClick={() => (waitingAgents > 0 ? setPermissionDrawerOpen(true) : setSidebarMode('agents'))}
          className="tabular-nums shrink-0 hover:underline cursor-pointer"
          style={{ color: waitingAgents > 0 ? 'var(--warning)' : 'var(--topbar-muted)' }}
        >
          {runningAgents} running{waitingAgents > 0 ? ` · ${waitingAgents} waiting` : ''}
        </button>
      </div>

      <div className="flex items-center gap-2 shrink-0">
        {/* Listening ports quick links */}
        {(snapshot?.ports || []).slice(0, 3).map((pt) => {
          const url = pt.url || `http://127.0.0.1:${pt.port}`
          return (
            <button
              key={`${pt.paneId}-${pt.port}`}
              type="button"
              onClick={() => openExternalURL(url)}
              onContextMenu={(e) => {
                e.preventDefault()
                e.stopPropagation()
                openContextMenu(e.clientX, e.clientY, [
                  { id: 'sp-open', label: `Open :${pt.port} in Browser`, icon: <ExternalLink size={13} />, onSelect: () => openExternalURL(url) },
                  {
                    id: 'sp-copy',
                    label: 'Copy URL',
                    icon: <Copy size={13} />,
                    onSelect: () => {
                      void navigator.clipboard?.writeText(url)
                      toast(`Copied ${url}`, 'success')
                    },
                  },
                ])
              }}
              className="font-mono-code px-2 py-0.2 rounded-full hover:brightness-110 transition"
              style={{
                background: 'color-mix(in srgb, var(--success) 20%, transparent)',
                color: 'var(--success)',
                border: '1px solid color-mix(in srgb, var(--success) 35%, transparent)',
              }}
            >
              :{pt.port}
            </button>
          )
        })}

        {/* Restore Hidden panes */}
        {hiddenPanes.length > 0 && (
          <div ref={hiddenRef} className="relative">
            <button
              type="button"
              onClick={() => setHiddenOpen((v) => !v)}
              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--topbar-active)]"
              style={{ color: 'var(--sidebar-accent)' }}
            >
              <Eye size={11} />
              <span>Restore ({hiddenPanes.length})</span>
            </button>
            {hiddenOpen && (
              <div className="dodo-glass-sheet absolute right-0 bottom-full mb-1.5 w-52 p-1.5 z-50">
                {hiddenPanes.map((p) => (
                  <button
                    key={p.uid}
                    type="button"
                    onClick={() => {
                      void showPane(p.uid)
                      setHiddenOpen(false)
                    }}
                    className="w-full text-left px-2 py-1.5 rounded-[6px] text-[11.5px] hover:bg-[var(--raised)]"
                    style={{ color: 'var(--fg)' }}
                  >
                    {p.title} <span style={{ color: 'var(--muted)' }}>({p.kind})</span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        <button
          type="button"
          onClick={() => void toggleSyncInput()}
          title="Toggle Sync Input across visible terminals in this tab"
          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--topbar-active)]"
          style={{
            background: activeTab?.syncInput ? 'color-mix(in srgb, var(--warning) 22%, transparent)' : undefined,
            color: activeTab?.syncInput ? 'var(--warning)' : 'var(--topbar-muted)',
            fontWeight: activeTab?.syncInput ? 700 : 400,
          }}
        >
          <span>{activeTab?.syncInput ? 'SYNC INPUT' : 'Sync'}</span>
        </button>

        <button
          type="button"
          onClick={togglePassthroughLock}
          title="Toggle Terminal Passthrough Lock"
          className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-[var(--topbar-active)]"
          style={{ color: passthroughLock ? 'var(--warning)' : 'var(--topbar-muted)' }}
        >
          {passthroughLock ? <Lock size={11} /> : <Unlock size={11} />}
          <span className="hidden md:inline">{passthroughLock ? 'PTY Locked' : 'Shortcuts'}</span>
        </button>

        <button
          type="button"
          onClick={() => void focusOrOpenPaneKind('config')}
          title={`Theme: ${activeTheme.label} · Density: ${density} · Material: ${glassMaterial === 'liquid-glass' ? 'Glass' : glassMaterial === 'frosted' ? 'Frosted' : 'Solid'} (click to customize)`}
          className="hidden sm:inline opacity-75 hover:opacity-100 hover:underline"
        >
          {activeTheme.label}
        </button>
      </div>
    </footer>
  )
}
