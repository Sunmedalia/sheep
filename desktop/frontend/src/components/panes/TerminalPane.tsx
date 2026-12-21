import React, { useEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import { WebLinksAddon } from '@xterm/addon-web-links'
import { WebglAddon } from '@xterm/addon-webgl'
import {
  ChevronDown,
  ChevronUp,
  ClipboardPaste,
  Columns2,
  Copy,
  Eraser,
  Lock,
  Pencil,
  Plus,
  RotateCw,
  Rows2,
  Search,
  ShieldAlert,
  Trash2,
  Unlock,
  X,
} from 'lucide-react'
import { openExternalURL } from '../../api/desktop'
import type { GUIPaneInfo } from '../../api/types'
import { connectPTYStream, type PTYStreamHandle } from '../../api/pty'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { themeToXterm } from '../../theme/applyTheme'
import { isIMEComposing } from '../../utils/ime'

export const TerminalPane: React.FC<{ pane: GUIPaneInfo; embedded?: boolean }> = ({ pane, embedded }) => {
  const {
    activeProjectId,
    activeTheme,
    previewTheme,
    glassMaterial,
    terminalScrollback,
    passthroughLock,
    ptyTabOp,
    sendPTYInput,
    splitPane,
    respawnPane,
    togglePassthroughLock,
    openContextMenu,
    requestConfirm,
    toast,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    activeTheme: s.activeTheme,
    previewTheme: s.previewTheme,
    glassMaterial: s.glassMaterial,
    terminalScrollback: s.terminalScrollback,
    passthroughLock: s.passthroughLock,
    ptyTabOp: s.ptyTabOp,
    sendPTYInput: s.sendPTYInput,
    splitPane: s.splitPane,
    respawnPane: s.respawnPane,
    togglePassthroughLock: s.togglePassthroughLock,
    openContextMenu: s.openContextMenu,
    requestConfirm: s.requestConfirm,
    toast: s.toast,
  })))

  const hostRef = useRef<HTMLDivElement>(null)
  const termRef = useRef<XTerm | null>(null)
  const fitRef = useRef<FitAddon | null>(null)
  const searchRef = useRef<SearchAddon | null>(null)
  const streamRef = useRef<PTYStreamHandle | null>(null)

  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [exitedCode, setExitedCode] = useState<number | null>(null)
  const [wsStatus, setWsStatus] = useState<'connecting' | 'open' | 'closed'>('connecting')
  const [renamingTabId, setRenamingTabId] = useState<number | null>(null)
  const [tabTitleDraft, setTabTitleDraft] = useState('')

  const effectiveTheme = previewTheme || activeTheme
  const activeTabID = pane.activeTermTabId || pane.terminalTabs?.[0]?.id || 0

  const passthroughRef = useRef(passthroughLock)
  passthroughRef.current = passthroughLock
  const hasInitRef = useRef(false)

  useEffect(() => {
    if (!hostRef.current || !activeProjectId || !pane.uid) return
    setExitedCode(null)
    hasInitRef.current = false

    const term = new XTerm({
      cursorBlink: true,
      cursorStyle: 'block',
      fontFamily: '"JetBrains Mono", "SF Mono", "Maple Mono", ui-monospace, Menlo, monospace',
      fontSize: 13,
      lineHeight: 1.25,
      allowProposedApi: true,
      allowTransparency: true,
      scrollback: terminalScrollback || 10000,
      theme: themeToXterm(effectiveTheme, glassMaterial),
    })

    const fit = new FitAddon()
    const search = new SearchAddon()
    const unicode = new Unicode11Addon()
    const links = new WebLinksAddon((_ev, uri) => {
      openExternalURL(uri)
    })

    term.loadAddon(fit)
    term.loadAddon(search)
    term.loadAddon(unicode)
    term.loadAddon(links)
    term.unicode.activeVersion = '11'
    term.open(hostRef.current)

    // Attempt WebGL acceleration with graceful Canvas/DOM fallback.
    try {
      const webgl = new WebglAddon()
      webgl.onContextLoss(() => {
        try { webgl.dispose() } catch { /* ignore */ }
      })
      term.loadAddon(webgl)
    } catch {
      // fallback to default DOM renderer
    }

    // Intercept global Dodo chords unless passthrough lock is active.
    term.attachCustomKeyEventHandler((ev: KeyboardEvent) => {
      if (ev.type !== 'keydown') return true
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'f') {
        ev.preventDefault()
        setSearchOpen(true)
        return false
      }
      if (passthroughRef.current) return true
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'k') return false
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'b') return false
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === 'p') return false
      if (ev.altKey && !ev.ctrlKey && !ev.metaKey) {
        if (/^(Digit[1-9]|Key[VSDFGITRZPNW]|Comma|Space)$/.test(ev.code)) return false
      }
      return true
    })

    termRef.current = term
    fitRef.current = fit
    searchRef.current = search

    const doFit = () => {
      try {
        fit.fit()
        if (term.cols > 0 && term.rows > 0) {
          streamRef.current?.sendResize(term.cols, term.rows)
        }
      } catch {
        // container might be hidden momentarily
      }
    }

    const stream = connectPTYStream({
      projectId: activeProjectId,
      target: pane.uid,
      termTabId: activeTabID,
      onStatus: setWsStatus,
      onData: (chunk) => {
        // Direct write bypasses React state completely for 60fps throughput.
        term.write(chunk)
      },
      onControl: (ev) => {
        if (ev.type === 'pty.init') {
          if (hasInitRef.current) {
            term.reset()
          }
          hasInitRef.current = true
          if (ev.exited) setExitedCode(ev.exitCode ?? 0)
          else setExitedCode(null)
          window.requestAnimationFrame(doFit)
        } else if (ev.type === 'pty.exited') {
          setExitedCode(ev.exitCode ?? 0)
        } else if (ev.type === 'pty.error' && ev.error) {
          term.writeln(`\r\n\x1b[31m[sheep pty error] ${ev.error}\x1b[0m`)
        }
      },
    })
    streamRef.current = stream

    const dataDisp = term.onData((data) => {
      stream.sendInput(data)
    })
    const binDisp = term.onBinary((data) => {
      const bytes = new Uint8Array(data.length)
      for (let i = 0; i < data.length; i++) bytes[i] = data.charCodeAt(i) & 0xff
      stream.sendBytes(bytes)
    })

    const ro = new ResizeObserver(() => {
      window.requestAnimationFrame(doFit)
    })
    ro.observe(hostRef.current)
    window.setTimeout(doFit, 60)

    return () => {
      ro.disconnect()
      dataDisp.dispose()
      binDisp.dispose()
      stream.close()
      streamRef.current = null
      term.dispose()
      termRef.current = null
      fitRef.current = null
      searchRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeProjectId, pane.uid, activeTabID])

  // Live theme, scrollback & glass material sync without reconnecting PTY.
  useEffect(() => {
    if (termRef.current) {
      termRef.current.options.theme = themeToXterm(effectiveTheme, glassMaterial)
    }
  }, [effectiveTheme, glassMaterial])

  useEffect(() => {
    if (termRef.current) {
      termRef.current.options.scrollback = terminalScrollback || 10000
    }
  }, [terminalScrollback])

  const tabs = pane.terminalTabs || []

  return (
    <div className="flex flex-col w-full h-full min-w-0 min-h-0 relative" style={{ background: 'transparent' }}>
      {/* Sub-tab bar (shown when multiple terminal tabs or for quick + tab) */}
      {!embedded && tabs.length > 0 && (
        <div
          className="h-7 px-1.5 flex items-center gap-1 shrink-0 overflow-x-auto select-none"
          style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
        >
          {tabs.map((tt) => (
            <div
              key={tt.id}
              onClick={() => void ptyTabOp('switch', pane.uid, { termTabId: tt.id })}
              onAuxClick={(e) => {
                if (e.button === 1 && tabs.length > 1) {
                  e.preventDefault()
                  void ptyTabOp('close', pane.uid, { termTabId: tt.id })
                }
              }}
              onContextMenu={(e) => {
                e.preventDefault()
                e.stopPropagation()
                openContextMenu(e.clientX, e.clientY, [
                  { type: 'header', label: tt.title },
                  {
                    id: 'tt-rename',
                    label: 'Rename Shell Tab',
                    icon: <Pencil size={13} />,
                    onSelect: () => {
                      setTabTitleDraft(tt.title)
                      setRenamingTabId(tt.id)
                    },
                  },
                  { id: 'tt-new', label: 'New Shell Tab', icon: <Plus size={13} />, onSelect: () => void ptyTabOp('new', pane.uid) },
                  { type: 'separator' },
                  {
                    id: 'tt-close',
                    label: 'Close Tab',
                    icon: <Trash2 size={13} />,
                    danger: true,
                    disabled: tabs.length <= 1,
                    onSelect: () => void ptyTabOp('close', pane.uid, { termTabId: tt.id }),
                  },
                ])
              }}
              className="group h-5 px-2 rounded flex items-center gap-1.5 text-[11px] cursor-pointer shrink-0"
              style={{
                background: tt.id === activeTabID ? 'var(--raised)' : 'transparent',
                color: tt.id === activeTabID ? 'var(--fg)' : 'var(--muted)',
              }}
            >
              <span
                className="w-1.5 h-1.5 rounded-full"
                style={{ background: tt.exited ? 'var(--danger)' : tt.active ? 'var(--success)' : 'var(--disabled)' }}
              />
              {renamingTabId === tt.id ? (
                <input
                  autoFocus
                  value={tabTitleDraft}
                  onClick={(e) => e.stopPropagation()}
                  onChange={(e) => setTabTitleDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (isIMEComposing(e)) return
                    if (e.key === 'Enter') {
                      void ptyTabOp('rename', pane.uid, { termTabId: tt.id, title: tabTitleDraft })
                      setRenamingTabId(null)
                    } else if (e.key === 'Escape') {
                      e.stopPropagation()
                      setRenamingTabId(null)
                    }
                  }}
                  onBlur={() => {
                    if (tabTitleDraft.trim() && tabTitleDraft !== tt.title) {
                      void ptyTabOp('rename', pane.uid, { termTabId: tt.id, title: tabTitleDraft })
                    }
                    setRenamingTabId(null)
                  }}
                  className="h-4 w-20 px-1 rounded text-[10.5px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
                />
              ) : (
                <span
                  onDoubleClick={(e) => {
                    e.stopPropagation()
                    setTabTitleDraft(tt.title)
                    setRenamingTabId(tt.id)
                  }}
                  title="Double-click to rename shell tab"
                  className="truncate max-w-[120px] font-mono-code"
                >
                  {tt.title}
                </span>
              )}
              {tabs.length > 1 && (
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation()
                    void ptyTabOp('close', pane.uid, { termTabId: tt.id })
                  }}
                  className="opacity-0 group-hover:opacity-100 hover:text-[var(--danger)]"
                >
                  <X size={10} />
                </button>
              )}
            </div>
          ))}
          <button
            type="button"
            onClick={() => void ptyTabOp('new', pane.uid)}
            title="New Terminal Tab"
            className="h-5 w-5 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <Plus size={12} />
          </button>
          <div className="ml-auto flex items-center gap-1.5 pr-1 text-[10px]" style={{ color: 'var(--muted)' }}>
            <button
              type="button"
              onClick={() => setSearchOpen((v) => !v)}
              title="Find (Ctrl+F)"
              className="h-5 w-5 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            >
              <Search size={11} />
            </button>
            <span
              className="w-1.5 h-1.5 rounded-full"
              title={`Stream ${wsStatus}`}
              style={{ background: wsStatus === 'open' ? 'var(--success)' : wsStatus === 'connecting' ? 'var(--warning)' : 'var(--danger)' }}
            />
          </div>
        </div>
      )}

      {/* Floating frosted glass search pill (never shifts terminal rows) */}
      {searchOpen && (
        <div
          className="dodo-glass-sheet absolute top-2 right-3 z-20 h-9 w-72 px-3 flex items-center gap-1.5"
          style={{ borderRadius: 999 }}
        >
          <Search size={12} style={{ color: 'var(--muted)' }} />
          <input
            autoFocus
            value={searchQuery}
            onChange={(e) => {
              setSearchQuery(e.target.value)
              if (e.target.value) searchRef.current?.findNext(e.target.value)
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                if (e.shiftKey) searchRef.current?.findPrevious(searchQuery)
                else searchRef.current?.findNext(searchQuery)
              } else if (e.key === 'Escape') {
                e.stopPropagation()
                setSearchOpen(false)
                termRef.current?.focus()
              }
            }}
            placeholder="Find in terminal..."
            className="flex-1 min-w-0 bg-transparent outline-none text-[12px] font-mono-code"
            style={{ color: 'var(--fg)' }}
          />
          <button
            type="button"
            title="Previous match (Shift+Enter)"
            onClick={() => searchQuery && searchRef.current?.findPrevious(searchQuery)}
            className="h-5 w-5 rounded-full flex items-center justify-center hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <ChevronUp size={13} />
          </button>
          <button
            type="button"
            title="Next match (Enter)"
            onClick={() => searchQuery && searchRef.current?.findNext(searchQuery)}
            className="h-5 w-5 rounded-full flex items-center justify-center hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <ChevronDown size={13} />
          </button>
          <button
            type="button"
            aria-label="Close search"
            onClick={() => {
              setSearchOpen(false)
              termRef.current?.focus()
            }}
            className="h-5 w-5 rounded-full flex items-center justify-center hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <X size={13} />
          </button>
        </div>
      )}

      {/* Blocked confirmation banner (Hook / Screen detected CLI prompt) */}
      {pane.blocked && (
        <div
          className="px-3 py-1.5 flex items-center justify-between gap-2 text-[11.5px] shrink-0"
          style={{
            background: 'color-mix(in srgb, var(--warning) 16%, var(--surface))',
            borderBottom: '1px solid color-mix(in srgb, var(--warning) 45%, transparent)',
            color: 'var(--warning)',
          }}
        >
          <div className="flex items-center gap-1.5 min-w-0">
            <ShieldAlert size={13} className="dodo-pulse shrink-0" />
            <span className="truncate font-medium">
              {pane.blockSummary || `${pane.externalAgent || 'CLI'} waiting for confirmation`}
            </span>
          </div>
          <div className="flex items-center gap-1 shrink-0">
            <button
              type="button"
              onClick={() => void sendPTYInput(pane.uid, 'y\r', activeTabID)}
              className="h-6 px-2 rounded text-[10.5px] font-semibold"
              style={{ background: 'var(--success)', color: 'var(--on-success)' }}
            >
              Send y
            </button>
            <button
              type="button"
              onClick={() => void sendPTYInput(pane.uid, '\x1b', activeTabID)}
              className="h-6 px-2 rounded text-[10.5px] font-semibold"
              style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            >
              Esc
            </button>
          </div>
        </div>
      )}

      {/* Terminal viewport */}
      <div
        className="flex-1 min-w-0 min-h-0 relative"
        onContextMenu={(e) => {
          e.preventDefault()
          e.stopPropagation()
          const term = termRef.current
          const sel = term?.getSelection() || ''
          openContextMenu(e.clientX, e.clientY, [
            {
              id: 'trm-copy',
              label: 'Copy Selection',
              icon: <Copy size={13} />,
              shortcut: '⌘C',
              disabled: !sel,
              onSelect: () => {
                if (sel) {
                  void navigator.clipboard?.writeText(sel)
                  toast('Copied selection', 'success')
                }
              },
            },
            {
              id: 'trm-paste',
              label: 'Paste',
              icon: <ClipboardPaste size={13} />,
              shortcut: '⌘V',
              onSelect: async () => {
                try {
                  const text = await navigator.clipboard?.readText()
                  if (text) streamRef.current?.sendInput(text)
                } catch {
                  toast('Clipboard read blocked by browser', 'warning')
                }
              },
            },
            { id: 'trm-clear', label: 'Clear Terminal', icon: <Eraser size={13} />, onSelect: () => term?.clear() },
            { id: 'trm-find', label: 'Find in Terminal', icon: <Search size={13} />, shortcut: '⌘F', onSelect: () => setSearchOpen(true) },
            { type: 'separator' },
            { id: 'trm-newtab', label: 'New Shell Tab', icon: <Plus size={13} />, onSelect: () => void ptyTabOp('new', pane.uid) },
            { id: 'trm-sr', label: 'Split Right', icon: <Columns2 size={13} />, onSelect: () => void splitPane('horizontal', 'terminal', { target: pane.uid }) },
            { id: 'trm-sd', label: 'Split Down', icon: <Rows2 size={13} />, onSelect: () => void splitPane('vertical', 'terminal', { target: pane.uid }) },
            {
              id: 'trm-lock',
              label: passthroughLock ? 'Unlock Global Shortcuts' : 'Lock Passthrough to PTY',
              icon: passthroughLock ? <Unlock size={13} /> : <Lock size={13} />,
              onSelect: togglePassthroughLock,
            },
            { type: 'separator' },
            {
              id: 'trm-respawn',
              label: 'Respawn Shell',
              icon: <RotateCw size={13} />,
              danger: true,
              onSelect: async () => {
                const ok = await requestConfirm({
                  title: `Respawn shell in "${pane.title}"?`,
                  description: 'The current shell process will be restarted.',
                  confirmLabel: 'Respawn',
                  tone: 'warning',
                })
                if (ok) void respawnPane(pane.uid)
              },
            },
          ])
        }}
      >
        <div ref={hostRef} className="dodo-xterm-host" />
        {wsStatus === 'closed' && exitedCode === null && (
          <div
            className="absolute bottom-2 left-3 z-20 px-2.5 py-1 rounded text-[11px] flex items-center gap-2"
            style={{ background: 'var(--surface)', border: '1px solid var(--warning)', color: 'var(--warning)' }}
          >
            <span>Disconnected</span>
            <button
              type="button"
              onClick={() => streamRef.current?.reconnect()}
              className="px-2 py-0.5 rounded font-semibold hover:brightness-95"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              Reconnect
            </button>
          </div>
        )}
        {exitedCode !== null && (
          <div
            className="dodo-glass-sheet absolute bottom-2 right-3 z-20 px-2.5 py-1.5 rounded-[9px] text-[11px] font-mono-code flex items-center gap-2"
            style={{ borderColor: 'color-mix(in srgb, var(--danger) 55%, var(--border))', color: 'var(--danger)' }}
          >
            <span>Process exited (code {exitedCode})</span>
            <button
              type="button"
              onClick={() => void respawnPane(pane.uid)}
              className="h-5 px-2 rounded-[5px] font-sans text-[10.5px] font-semibold inline-flex items-center gap-1 hover:brightness-95 cursor-pointer"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              <RotateCw size={10} />
              <span>Respawn</span>
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
