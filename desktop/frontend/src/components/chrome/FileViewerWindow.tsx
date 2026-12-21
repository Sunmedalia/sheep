import React, { useCallback, useEffect, useRef, useState } from 'react'
import {
  ChevronRight,
  Copy,
  ExternalLink,
  MessageSquarePlus,
  Users,
  X,
} from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import { revealInFinder } from '../../api/desktop'
import type { GUIFilesReadResponse } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { FileTypeIcon } from '../shared/FileTypeIcon'
import { SyntaxLine } from '../shared/SyntaxLine'

const STORAGE_KEY = 'dodo-gui-file-viewer-geometry'

interface ViewerGeometry {
  x: number
  y: number
  w: number
  h: number
}

function defaultGeometry(): ViewerGeometry {
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1280
  const vh = typeof window !== 'undefined' ? window.innerHeight : 800
  const w = Math.max(460, Math.min(vw - 96, Math.round(vw * 0.56)))
  const h = Math.max(320, Math.min(vh - 110, Math.round(vh * 0.72)))
  return {
    x: Math.max(24, Math.min(vw - w - 24, Math.round((vw - w) / 2 + 80))),
    y: Math.max(56, Math.round((vh - h) / 2)),
    w,
    h,
  }
}

function loadGeometry(): ViewerGeometry {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (raw) {
      const p = JSON.parse(raw) as Partial<ViewerGeometry>
      if (
        typeof p.x === 'number' &&
        typeof p.y === 'number' &&
        typeof p.w === 'number' &&
        typeof p.h === 'number'
      ) {
        return {
          x: Math.max(12, Math.min(Math.max(12, window.innerWidth - 220), p.x)),
          y: Math.max(12, Math.min(Math.max(12, window.innerHeight - 120), p.y)),
          w: Math.max(380, Math.min(window.innerWidth - 24, p.w)),
          h: Math.max(240, Math.min(window.innerHeight - 24, p.h)),
        }
      }
    }
  } catch {
    // ignore
  }
  return defaultGeometry()
}

export const FileViewerWindow: React.FC = () => {
  const {
    activeProjectId,
    fileViewer,
    closeFileViewer,
    insertCitation,
    openContextMenu,
    isDesktop,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      activeProjectId: s.activeProjectId,
      fileViewer: s.fileViewer,
      closeFileViewer: s.closeFileViewer,
      insertCitation: s.insertCitation,
      openContextMenu: s.openContextMenu,
      isDesktop: s.isDesktop,
      toast: s.toast,
    })),
  )

  const [geom, setGeom] = useState<ViewerGeometry>(() => loadGeometry())
  const [file, setFile] = useState<GUIFilesReadResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [selAnchor, setSelAnchor] = useState<number | null>(null)
  const [selEnd, setSelEnd] = useState<number | null>(null)

  const scrollRef = useRef<HTMLDivElement>(null)
  const dragCleanupRef = useRef<(() => void) | null>(null)
  const reqSeqRef = useRef(0)

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.()
    }
  }, [])

  useEffect(() => {
    if (!fileViewer?.open) return
    const clamp = () => {
      setGeom((prev) => ({
        x: Math.max(12, Math.min(Math.max(12, window.innerWidth - 200), prev.x)),
        y: Math.max(12, Math.min(Math.max(12, window.innerHeight - 100), prev.y)),
        w: Math.max(380, Math.min(Math.max(380, window.innerWidth - 24), prev.w)),
        h: Math.max(240, Math.min(Math.max(240, window.innerHeight - 24), prev.h)),
      }))
    }
    clamp()
    window.addEventListener('resize', clamp)
    return () => window.removeEventListener('resize', clamp)
  }, [fileViewer?.open])

  const loadFile = useCallback(async () => {
    if (!activeProjectId || !fileViewer?.open || !fileViewer.path) return
    const seq = ++reqSeqRef.current
    setLoading(true)
    try {
      const res = await callRPC<GUIFilesReadResponse>(activeProjectId, 'gui.files.read', {
        workspaceId: fileViewer.workspaceId,
        path: fileViewer.path,
      })
      if (seq !== reqSeqRef.current) return
      setFile({
        ...res,
        lines: res.lines || [],
        lineSpans: (res.lineSpans || []).map((ls) => ls || []),
      })
      if (fileViewer.line && fileViewer.line > 0) {
        setSelAnchor(fileViewer.line)
        setSelEnd(fileViewer.line)
        const targetLine = fileViewer.line
        window.requestAnimationFrame(() => {
          const row = scrollRef.current?.querySelector(`[data-line-num="${targetLine}"]`)
          if (row && typeof row.scrollIntoView === 'function') {
            row.scrollIntoView({ block: 'center' })
          }
        })
      } else {
        setSelAnchor(null)
        setSelEnd(null)
        if (scrollRef.current) scrollRef.current.scrollTop = 0
      }
    } catch (err) {
      if (seq !== reqSeqRef.current) return
      toast(err instanceof Error ? err.message : 'Failed to read file', 'danger')
    } finally {
      if (seq === reqSeqRef.current) setLoading(false)
    }
  }, [activeProjectId, fileViewer?.open, fileViewer?.workspaceId, fileViewer?.path, fileViewer?.line, fileViewer?.nonce, toast])

  useEffect(() => {
    if (fileViewer?.open) {
      void loadFile()
    }
  }, [fileViewer?.open, fileViewer?.path, fileViewer?.line, fileViewer?.nonce, loadFile])

  if (!fileViewer?.open) return null

  const persistGeom = (g: ViewerGeometry) => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(g))
    } catch {
      // ignore
    }
  }

  const startDrag = (e: React.PointerEvent) => {
    if (e.button !== 0 || (e.target as HTMLElement).closest('button')) return
    e.preventDefault()
    dragCleanupRef.current?.()
    const sx = e.clientX
    const sy = e.clientY
    const origin = { ...geom }
    let latest = origin
    const prevSelect = document.body.style.userSelect
    document.body.style.userSelect = 'none'
    const onMove = (mv: PointerEvent) => {
      latest = {
        ...origin,
        x: Math.max(12, Math.min(window.innerWidth - 200, origin.x + (mv.clientX - sx))),
        y: Math.max(12, Math.min(window.innerHeight - 80, origin.y + (mv.clientY - sy))),
      }
      setGeom(latest)
    }
    const cleanup = () => {
      document.body.style.userSelect = prevSelect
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
    if (e.button !== 0) return
    e.preventDefault()
    e.stopPropagation()
    dragCleanupRef.current?.()
    const sx = e.clientX
    const sy = e.clientY
    const origin = { ...geom }
    let latest = origin
    const prevSelect = document.body.style.userSelect
    document.body.style.userSelect = 'none'
    const onMove = (mv: PointerEvent) => {
      latest = {
        ...origin,
        w: Math.max(380, Math.min(window.innerWidth - origin.x - 12, origin.w + (mv.clientX - sx))),
        h: Math.max(240, Math.min(window.innerHeight - origin.y - 12, origin.h + (mv.clientY - sy))),
      }
      setGeom(latest)
    }
    const cleanup = () => {
      document.body.style.userSelect = prevSelect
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

  const handleLineClick = (lineNum: number, shiftKey: boolean) => {
    if (shiftKey && selAnchor !== null) {
      setSelEnd(lineNum)
    } else {
      setSelAnchor(lineNum)
      setSelEnd(lineNum)
    }
  }

  const displayPath = (file?.relPath || fileViewer.path).replace(/\\/g, '/').replace(/^\.\//, '')
  const selLo = selAnchor !== null && selEnd !== null ? Math.min(selAnchor, selEnd) : null
  const selHi = selAnchor !== null && selEnd !== null ? Math.max(selAnchor, selEnd) : null
  const citation =
    displayPath && selLo !== null && selHi !== null
      ? selHi > selLo
        ? `@${displayPath}:L${selLo}-L${selHi}`
        : `@${displayPath}:L${selLo}`
      : null

  return (
    <div
      data-testid="file-viewer-window"
      role="dialog"
      aria-label={`File preview: ${displayPath}`}
      className="dodo-glass-sheet fixed z-[44] flex flex-col overflow-hidden"
      style={{
        left: geom.x,
        top: geom.y,
        width: geom.w,
        height: geom.h,
        borderColor: 'color-mix(in srgb, var(--accent) 32%, var(--glass-border-strong))',
      }}
    >
      {/* Draggable header (double-click resets default geometry) */}
      <div
        onPointerDown={startDrag}
        onDoubleClick={(e) => {
          if ((e.target as HTMLElement).closest('button')) return
          const next = defaultGeometry()
          setGeom(next)
          persistGeom(next)
        }}
        title="Drag to move · Double-click to reset position"
        className="h-9 px-3 flex items-center justify-between gap-2 shrink-0 cursor-move select-none"
        style={{ background: 'var(--glass-pane-header)', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <FileTypeIcon name={displayPath} size={13} />
          <div className="flex items-center gap-1 min-w-0 overflow-hidden font-mono-code text-[11.5px]">
            {displayPath.split('/').map((seg, i, arr) => {
              const isLast = i === arr.length - 1
              return (
                <React.Fragment key={`${seg}-${i}`}>
                  {i > 0 && <ChevronRight size={10} className="shrink-0 opacity-45" style={{ color: 'var(--muted)' }} />}
                  <span
                    className={isLast ? 'font-semibold truncate' : 'truncate hidden sm:inline'}
                    style={{ color: isLast ? 'var(--fg)' : 'var(--muted)' }}
                  >
                    {seg}
                  </span>
                </React.Fragment>
              )
            })}
          </div>
          {file?.lines.length ? (
            <span className="text-[10px] tabular-nums shrink-0 ml-1" style={{ color: 'var(--muted)' }}>
              {file.lines.length}L{file.truncated ? '+' : ''}
            </span>
          ) : null}
        </div>

        <div className="flex items-center gap-1 shrink-0">
          <button
            type="button"
            title="Copy reference"
            onClick={() => {
              void navigator.clipboard?.writeText(citation || `@${displayPath}`)
              toast(`Copied ${citation || `@${displayPath}`}`, 'success')
            }}
            className="h-6 px-2 rounded-full text-[10.5px] inline-flex items-center gap-1 hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)', border: '1px solid var(--glass-border)' }}
          >
            <Copy size={10.5} />
            <span>Copy</span>
          </button>
          {isDesktop && file?.absPath && (
            <button
              type="button"
              title="Reveal in Finder"
              onClick={() => void revealInFinder(file.absPath)}
              className="h-6 w-6 rounded-full flex items-center justify-center hover:bg-[var(--raised)] cursor-pointer"
              style={{ color: 'var(--muted)' }}
            >
              <ExternalLink size={11.5} />
            </button>
          )}
          <button
            type="button"
            aria-label="Close file viewer"
            onClick={closeFileViewer}
            className="h-6 w-6 rounded-full flex items-center justify-center hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <X size={13} />
          </button>
        </div>
      </div>

      {/* Content */}
      <div
        ref={scrollRef}
        className="flex-1 min-h-0 overflow-auto font-mono-code text-[12px] leading-[1.55] relative"
        style={{ background: 'var(--surface)' }}
        onContextMenu={(e) => {
          if (!file?.relPath) return
          e.preventDefault()
          e.stopPropagation()
          const refText = citation || `@${displayPath}`
          openContextMenu(e.clientX, e.clientY, [
            { type: 'header', label: refText },
            { id: 'fv-ag', label: 'Send Citation to Agent', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(refText, 'agent') },
            { id: 'fv-gr', label: 'Send Citation to Group', icon: <Users size={13} />, onSelect: () => insertCitation(refText, 'group') },
            { type: 'separator' },
            {
              id: 'fv-copy',
              label: `Copy ${refText}`,
              icon: <Copy size={13} />,
              onSelect: () => {
                void navigator.clipboard?.writeText(refText)
                toast(`Copied ${refText}`, 'success')
              },
            },
            ...(selLo !== null && selHi !== null
              ? [
                  {
                    id: 'fv-copy-lines',
                    label: 'Copy Selected Lines',
                    icon: <Copy size={13} />,
                    onSelect: () => {
                      const snippet = file.lines.slice(selLo - 1, selHi).join('\n')
                      void navigator.clipboard?.writeText(snippet)
                      toast(`Copied lines ${selLo}-${selHi}`, 'success')
                    },
                  },
                ]
              : []),
          ])
        }}
      >
        {loading && !file ? (
          <div className="p-6 text-[12.5px] font-sans" style={{ color: 'var(--muted)' }}>
            Loading file...
          </div>
        ) : file?.loadErr ? (
          <div className="p-4 text-[12.5px]" style={{ color: 'var(--danger)' }}>
            {file.loadErr}
          </div>
        ) : file?.binary ? (
          <div className="p-4 text-[12.5px] font-sans" style={{ color: 'var(--muted)' }}>
            Binary file preview unavailable.
          </div>
        ) : file ? (
          <div className="py-1.5 min-w-max">
            {file.lines.map((line, i) => {
              const ln = i + 1
              const selected = selLo !== null && selHi !== null && ln >= selLo && ln <= selHi
              return (
                <div
                  key={ln}
                  data-line-num={ln}
                  className="flex hover:bg-[color-mix(in_srgb,var(--raised)_55%,transparent)]"
                  style={{
                    background: selected ? 'color-mix(in srgb, var(--accent) 16%, transparent)' : undefined,
                  }}
                >
                  <button
                    type="button"
                    data-testid={`line-num-${ln}`}
                    onClick={(e) => handleLineClick(ln, e.shiftKey)}
                    title="Click or Shift+Click to select line range"
                    className="w-12 pr-2.5 text-right select-none shrink-0 tabular-nums cursor-pointer hover:text-[var(--accent)]"
                    style={{ color: selected ? 'var(--accent)' : 'var(--disabled)' }}
                  >
                    {ln}
                  </button>
                  <span className="whitespace-pre pr-4">
                    <SyntaxLine text={line} spans={file.lineSpans[i]} />
                  </span>
                </div>
              )
            })}
          </div>
        ) : null}
      </div>

      {/* Floating citation pill */}
      {citation && (
        <div
          className="dodo-context-menu absolute bottom-3 left-1/2 -translate-x-1/2 z-20 px-3 py-1.5 rounded-full flex items-center gap-2 text-[11.5px]"
          style={{ borderColor: 'var(--accent)' }}
        >
          <span className="font-mono-code font-semibold" style={{ color: 'var(--accent)' }}>
            {citation}
          </span>
          <button
            type="button"
            onClick={() => insertCitation(citation, 'agent')}
            className="h-6 px-2.5 rounded-full font-semibold inline-flex items-center gap-1 cursor-pointer"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <MessageSquarePlus size={11} />
            <span>Send to Agent</span>
          </button>
          <button
            type="button"
            onClick={() => insertCitation(citation, 'group')}
            className="h-6 px-2.5 rounded-full font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
            style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          >
            <Users size={11} />
            <span>Group</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setSelAnchor(null)
              setSelEnd(null)
            }}
            className="p-0.5 rounded hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
            title="Clear selection"
          >
            <X size={12} />
          </button>
        </div>
      )}

      {/* Resize grip */}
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
