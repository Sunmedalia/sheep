import React, { useEffect, useState } from 'react'
import { ArrowUpRight, ChevronDown, ChevronRight, ShieldAlert, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export const PermissionDrawer: React.FC = () => {
  const {
    permissionDrawerOpen,
    setPermissionDrawerOpen,
    snapshot,
    approvePermission,
    switchWorkspace,
    sendPTYInput,
  } = useWorkbenchStore(
    useShallow((s) => ({
      permissionDrawerOpen: s.permissionDrawerOpen,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      snapshot: s.snapshot,
      approvePermission: s.approvePermission,
      switchWorkspace: s.switchWorkspace,
      sendPTYInput: s.sendPTYInput,
    })),
  )
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})

  useEffect(() => {
    if (!permissionDrawerOpen) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setPermissionDrawerOpen(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [permissionDrawerOpen, setPermissionDrawerOpen])

  if (!permissionDrawerOpen) return null
  const perms = snapshot?.permissions || []

  return (
    <div className="fixed inset-0 z-50 flex justify-end">
      <div
        className="absolute inset-0 bg-black/30 backdrop-blur-[3px]"
        onClick={() => setPermissionDrawerOpen(false)}
      />
      <aside
        className="dodo-glass-sheet dodo-slide-right relative m-2 w-full max-w-md h-[calc(100%-16px)] flex flex-col overflow-hidden"
      >
        <div
          className="h-12 px-4 flex items-center justify-between shrink-0"
          style={{ background: 'var(--glass-pane-header)', borderBottom: '1px solid var(--glass-border)' }}
        >
          <div className="flex items-center gap-2">
            <ShieldAlert size={16} style={{ color: 'var(--warning)' }} />
            <h2 className="font-semibold text-[14px]">Attention Queue</h2>
            <span
              className="px-1.5 py-0.5 rounded text-[11px] font-semibold tabular-nums"
              style={{ background: 'color-mix(in srgb, var(--warning) 20%, transparent)', color: 'var(--warning)' }}
            >
              {perms.length}
            </span>
          </div>
          <button
            type="button"
            onClick={() => setPermissionDrawerOpen(false)}
            className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <X size={15} />
          </button>
        </div>

        <div className="flex-1 overflow-y-auto p-3 flex flex-col gap-2.5">
          {perms.length === 0 ? (
            <div className="text-center py-12 text-[13px]" style={{ color: 'var(--muted)' }}>
              All clear — no agents waiting on approval.
            </div>
          ) : (
            perms.map((p) => {
              const isExp = !!expanded[p.id]
              const riskColor =
                p.risk === 'high' ? 'var(--danger)' : p.risk === 'medium' ? 'var(--warning)' : 'var(--info)'
              return (
                <div
                  key={`${p.paneUid}-${p.id}`}
                  className="rounded-[var(--radius)] p-3 flex flex-col gap-2"
                  style={{
                    background: 'var(--bg)',
                    border: `1px solid color-mix(in srgb, ${riskColor} 45%, var(--border))`,
                  }}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5 flex-wrap">
                        <span className="font-semibold text-[12.5px]">{p.agentName}</span>
                        <span
                          className="px-1.5 py-0.5 rounded text-[9.5px] uppercase font-semibold"
                          style={{ background: `color-mix(in srgb, ${riskColor} 20%, transparent)`, color: riskColor }}
                        >
                          {p.source}{p.risk ? ` · ${p.risk}` : ''}
                        </span>
                      </div>
                      <div className="text-[12px] mt-1 font-medium break-words">{p.title}</div>
                      {p.detail && p.detail !== p.title && (
                        <div className="text-[11px] font-mono-code mt-1 break-all" style={{ color: 'var(--muted)' }}>
                          {p.detail}
                        </div>
                      )}
                    </div>
                    <button
                      type="button"
                      onClick={() => {
                        void switchWorkspace(p.workspaceId, p.tabId, p.paneId)
                        setPermissionDrawerOpen(false)
                      }}
                      className="h-6 px-2 rounded text-[10.5px] shrink-0 flex items-center gap-0.5 hover:bg-[var(--raised)]"
                      style={{ color: 'var(--accent)', border: '1px solid var(--border)' }}
                    >
                      <span>Jump</span>
                      <ArrowUpRight size={11} />
                    </button>
                  </div>

                  {p.fullDetail && (
                    <div>
                      <button
                        type="button"
                        onClick={() => setExpanded((prev) => ({ ...prev, [p.id]: !isExp }))}
                        className="inline-flex items-center gap-1 text-[11px]"
                        style={{ color: 'var(--muted)' }}
                      >
                        {isExp ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
                        <span>{isExp ? 'Hide details' : 'Show full details'}</span>
                      </button>
                      {isExp && (
                        <pre
                          className="mt-1.5 p-2 rounded-[var(--radius-sm)] text-[11px] font-mono-code overflow-x-auto max-h-48 whitespace-pre-wrap break-all"
                          style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                        >
                          {p.fullDetail}
                        </pre>
                      )}
                    </div>
                  )}

                  <div className="flex items-center gap-1.5 pt-1">
                    {p.source === 'native' ? (
                      <>
                        <button
                          type="button"
                          onClick={() => void approvePermission(p.paneUid, p.id, 'allow')}
                          className="flex-1 h-7 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
                          style={{ background: 'var(--success)', color: '#0f1412' }}
                        >
                          Allow Once
                        </button>
                        {p.canAlways && (
                          <button
                            type="button"
                            onClick={() => void approvePermission(p.paneUid, p.id, 'always')}
                            className="flex-1 h-7 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
                            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                          >
                            Allow Always
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => void approvePermission(p.paneUid, p.id, 'deny')}
                          className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
                          style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
                        >
                          Deny
                        </button>
                      </>
                    ) : (
                      <>
                        <button
                          type="button"
                          onClick={() => void sendPTYInput(p.paneUid, 'y\r')}
                          className="flex-1 h-7 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
                          style={{ background: 'var(--success)', color: '#0f1412' }}
                        >
                          Send y + Enter
                        </button>
                        <button
                          type="button"
                          onClick={() => void sendPTYInput(p.paneUid, '\x1b')}
                          className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-semibold"
                          style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
                        >
                          Send Esc
                        </button>
                      </>
                    )}
                  </div>
                </div>
              )
            })
          )}
        </div>
      </aside>
    </div>
  )
}
