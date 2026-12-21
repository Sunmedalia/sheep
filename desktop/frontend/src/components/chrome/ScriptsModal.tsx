import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Play, RefreshCw, RotateCw, Search, ShieldAlert, Terminal, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type { MuxScriptInfoDTO, MuxScriptsResponseDTO } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export const ScriptsModal: React.FC = () => {
  const {
    activeProjectId,
    scriptsModalOpen,
    setScriptsModalOpen,
    refreshSnapshot,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      activeProjectId: s.activeProjectId,
      scriptsModalOpen: s.scriptsModalOpen,
      setScriptsModalOpen: s.setScriptsModalOpen,
      refreshSnapshot: s.refreshSnapshot,
      toast: s.toast,
    })),
  )

  const [data, setData] = useState<MuxScriptsResponseDTO | null>(null)
  const [loading, setLoading] = useState(false)
  const [query, setQuery] = useState('')
  const [cursor, setCursor] = useState(0)
  const [allowUntrusted, setAllowUntrusted] = useState(false)
  const itemRefs = useRef<Array<HTMLDivElement | null>>([])

  const loadScripts = useCallback(async () => {
    if (!activeProjectId) return
    setLoading(true)
    try {
      const res = await callRPC<MuxScriptsResponseDTO>(activeProjectId, 'mux.scripts', {
        includeDiscovered: true,
      })
      setData({ ...res, scripts: res.scripts || [] })
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load scripts', 'danger')
    } finally {
      setLoading(false)
    }
  }, [activeProjectId, toast])

  useEffect(() => {
    if (!scriptsModalOpen) return
    setQuery('')
    void loadScripts()
  }, [scriptsModalOpen, loadScripts])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = data?.scripts || []
    if (!q) return list
    return list.filter(
      (s) =>
        s.name.toLowerCase().includes(q) ||
        s.cmd.toLowerCase().includes(q) ||
        (s.description || '').toLowerCase().includes(q) ||
        s.source.toLowerCase().includes(q),
    )
  }, [data, query])

  useEffect(() => {
    setCursor(0)
  }, [query])

  useEffect(() => {
    if (!scriptsModalOpen) return
    const el = itemRefs.current[cursor]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [scriptsModalOpen, cursor])

  const runScript = async (script: MuxScriptInfoDTO, opts?: { popup?: boolean; restart?: boolean }) => {
    if (!activeProjectId) return
    try {
      await callRPC(activeProjectId, 'mux.run_script', {
        name: script.name,
        popup: opts?.popup || false,
        restart: opts?.restart || false,
        allowUntrustedRun: allowUntrusted,
      })
      await refreshSnapshot()
      toast(`Started script "${script.name}"${opts?.popup ? ' (popup)' : ''}`, 'success')
      setScriptsModalOpen(false)
    } catch (err) {
      toast(err instanceof Error ? err.message : `Failed to run ${script.name}`, 'danger')
    }
  }

  const trustFolder = async () => {
    if (!activeProjectId) return
    try {
      await callRPC(activeProjectId, 'gui.settings.save', { trustCurrentFolder: true })
      await loadScripts()
      toast('Workspace trusted for scripts', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to trust folder', 'danger')
    }
  }

  if (!scriptsModalOpen) return null

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center pt-[10vh] px-4" data-testid="scripts-modal">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[4px]" onClick={() => setScriptsModalOpen(false)} />
      <div
        className="dodo-glass-sheet relative w-full max-w-2xl overflow-hidden flex flex-col max-h-[78vh]"
        style={{ color: 'var(--fg)' }}
      >
        <div
          className="px-4 h-11 flex items-center justify-between gap-2 shrink-0"
          style={{ background: 'var(--glass-pane-header)', borderBottom: '1px solid var(--glass-border)' }}
        >
          <div className="flex items-center gap-2 font-semibold text-[13.5px]">
            <Terminal size={15} style={{ color: 'var(--accent)' }} />
            <span>Project Scripts</span>
            <kbd className="text-[10px] px-1.5 py-0.5 rounded font-mono-code" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
              Alt+R
            </kbd>
          </div>
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => void loadScripts()}
              className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)]"
              style={{ color: 'var(--muted)' }}
              title="Refresh"
            >
              <RefreshCw size={13} className={loading ? 'animate-spin' : ''} />
            </button>
            <button
              type="button"
              onClick={() => setScriptsModalOpen(false)}
              className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)]"
              style={{ color: 'var(--muted)' }}
            >
              <X size={14} />
            </button>
          </div>
        </div>

        <div className="p-3 flex flex-col gap-2 shrink-0" style={{ borderBottom: '1px solid var(--border)' }}>
          <div className="relative">
            <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
            <input
              autoFocus
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape') {
                  e.stopPropagation()
                  setScriptsModalOpen(false)
                } else if (e.key === 'ArrowDown') {
                  e.preventDefault()
                  if (filtered.length > 0) setCursor((c) => (c + 1) % filtered.length)
                } else if (e.key === 'ArrowUp') {
                  e.preventDefault()
                  if (filtered.length > 0) setCursor((c) => (c - 1 + filtered.length) % filtered.length)
                } else if (e.key === 'Enter' && filtered[cursor]) {
                  e.preventDefault()
                  void runScript(filtered[cursor])
                }
              }}
              placeholder="Filter scripts (config, package.json, Makefile)..."
              className="w-full h-8 pl-8 pr-3 rounded-[var(--radius-sm)] text-[12px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
          </div>

          {data && !data.workspaceTrusted && (
            <div
              className="px-2.5 py-2 rounded-[var(--radius-sm)] flex flex-wrap items-center justify-between gap-2 text-[11px]"
              style={{
                background: 'color-mix(in srgb, var(--warning) 12%, var(--bg))',
                border: '1px solid color-mix(in srgb, var(--warning) 45%, transparent)',
                color: 'var(--warning)',
              }}
            >
              <span className="inline-flex items-center gap-1.5">
                <ShieldAlert size={13} />
                Workspace not trusted for discovered scripts.
              </span>
              <div className="flex items-center gap-2">
                <label className="inline-flex items-center gap-1 text-[10.5px]" style={{ color: 'var(--fg)' }}>
                  <input
                    type="checkbox"
                    checked={allowUntrusted}
                    onChange={(e) => setAllowUntrusted(e.target.checked)}
                  />
                  Allow once
                </label>
                <button
                  type="button"
                  onClick={() => void trustFolder()}
                  className="h-6 px-2 rounded text-[10.5px] font-semibold"
                  style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
                >
                  Trust Folder
                </button>
              </div>
            </div>
          )}
        </div>

        <div className="flex-1 overflow-y-auto p-2 flex flex-col gap-1.5">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-[12.5px]" style={{ color: 'var(--muted)' }}>
              {loading ? 'Loading scripts...' : 'No project scripts found'}
            </div>
          ) : (
            filtered.map((s, idx) => (
              <div
                key={`${s.source}:${s.name}`}
                ref={(el) => {
                  itemRefs.current[idx] = el
                }}
                onMouseEnter={() => setCursor(idx)}
                className="p-2.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-3 transition-colors"
                style={{
                  background: idx === cursor ? 'var(--selection)' : 'var(--bg)',
                  border: `1px solid ${idx === cursor ? 'color-mix(in srgb, var(--accent) 55%, var(--border))' : 'var(--border)'}`,
                }}
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <span className="font-semibold text-[12.5px] font-mono-code">{s.name}</span>
                    <span
                      className="px-1.5 py-0.5 rounded text-[9.5px] uppercase font-semibold"
                      style={{ background: 'var(--raised)', color: 'var(--accent)' }}
                    >
                      {s.mode}
                    </span>
                    <span
                      className="px-1.5 py-0.5 rounded text-[9.5px]"
                      style={{ background: 'var(--surface)', color: 'var(--muted)' }}
                    >
                      {s.source}
                    </span>
                  </div>
                  <div className="mt-0.5 text-[11px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                    {s.cmd}
                  </div>
                  {s.description && (
                    <div className="mt-0.5 text-[10.5px]" style={{ color: 'var(--muted)' }}>
                      {s.description}
                    </div>
                  )}
                </div>
                <div className="flex items-center gap-1 shrink-0">
                  {s.mode === 'service' && (
                    <button
                      type="button"
                      onClick={() => void runScript(s, { restart: true })}
                      className="h-7 px-2 rounded text-[11px] flex items-center gap-1 hover:bg-[var(--selection)]"
                      style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      title="Restart service"
                    >
                      <RotateCw size={11} />
                      <span>Restart</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => void runScript(s, { popup: true })}
                    className="h-7 px-2 rounded text-[11px] hover:bg-[var(--selection)]"
                    style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    Popup
                  </button>
                  <button
                    type="button"
                    onClick={() => void runScript(s)}
                    className="h-7 px-2.5 rounded text-[11px] font-semibold flex items-center gap-1"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    <Play size={11} />
                    <span>Run</span>
                  </button>
                </div>
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  )
}
