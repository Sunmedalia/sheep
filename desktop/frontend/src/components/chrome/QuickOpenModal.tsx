import React, { useEffect, useMemo, useRef, useState } from 'react'
import { AtSign, Search } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type { GUIFilesSearchResponse } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { fuzzyMatch, highlightMatches } from '../../utils/fuzzyMatch'
import { FileTypeIcon } from '../shared/FileTypeIcon'

export const QuickOpenModal: React.FC = () => {
  const {
    quickOpenModalOpen,
    setQuickOpenModalOpen,
    activeProjectId,
    openFileInPane,
    insertCitation,
  } = useWorkbenchStore(
    useShallow((s) => ({
      quickOpenModalOpen: s.quickOpenModalOpen,
      setQuickOpenModalOpen: s.setQuickOpenModalOpen,
      activeProjectId: s.activeProjectId,
      openFileInPane: s.openFileInPane,
      insertCitation: s.insertCitation,
    })),
  )
  const [query, setQuery] = useState('')
  const [files, setFiles] = useState<string[]>([])
  const [cursor, setCursor] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
  const itemRefs = useRef<Array<HTMLDivElement | null>>([])
  const reqSeqRef = useRef(0)

  useEffect(() => {
    if (!quickOpenModalOpen) return
    setQuery('')
    setCursor(0)
    window.setTimeout(() => inputRef.current?.focus(), 20)
  }, [quickOpenModalOpen])

  useEffect(() => {
    if (!quickOpenModalOpen || !activeProjectId) return
    const seq = ++reqSeqRef.current
    const timer = window.setTimeout(() => {
      void callRPC<GUIFilesSearchResponse>(activeProjectId, 'gui.files.search', {
        query,
        limit: 50,
      })
        .then((res) => {
          if (seq !== reqSeqRef.current) return
          setFiles(res.files || [])
          setCursor(0)
        })
        .catch(() => {
          if (seq !== reqSeqRef.current) return
          setFiles([])
        })
    }, 80)
    return () => window.clearTimeout(timer)
  }, [quickOpenModalOpen, activeProjectId, query])

  const ranked = useMemo(() => {
    const q = query.trim()
    if (!q) return files.map((f) => ({ path: f, matches: [] as number[] }))
    return files
      .map((f) => {
        const res = fuzzyMatch(q, f)
        return { path: f, matches: res?.matches ?? [], score: res?.score ?? 0 }
      })
      .sort((a, b) => b.score - a.score)
  }, [files, query])

  useEffect(() => {
    if (!quickOpenModalOpen) return
    const el = itemRefs.current[cursor]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [quickOpenModalOpen, cursor])

  if (!quickOpenModalOpen) return null

  const choose = (relPath?: string) => {
    if (!relPath) return
    setQuickOpenModalOpen(false)
    void openFileInPane(relPath)
  }

  const cite = (relPath?: string) => {
    if (!relPath) return
    setQuickOpenModalOpen(false)
    insertCitation(`@${relPath}`, 'agent')
  }

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center pt-[12vh] px-4">
      <div
        className="absolute inset-0 bg-black/35 backdrop-blur-[4px]"
        onClick={() => setQuickOpenModalOpen(false)}
      />
      <div className="dodo-glass-sheet relative w-full max-w-lg overflow-hidden flex flex-col">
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
                setQuickOpenModalOpen(false)
              } else if (e.key === 'ArrowDown') {
                e.preventDefault()
                if (ranked.length > 0) setCursor((c) => (c + 1) % ranked.length)
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                if (ranked.length > 0) setCursor((c) => (c - 1 + ranked.length) % ranked.length)
              } else if (e.key === 'Enter' && e.shiftKey) {
                e.preventDefault()
                cite(ranked[cursor]?.path)
              } else if (e.key === 'Enter') {
                e.preventDefault()
                choose(ranked[cursor]?.path)
              }
            }}
            placeholder="Open file by path..."
            className="flex-1 bg-transparent outline-none text-[13px] font-mono-code"
            style={{ color: 'var(--fg)' }}
          />
          <kbd className="dodo-kbd">ESC</kbd>
        </div>

        <div className="max-h-80 overflow-y-auto p-1.5 flex flex-col gap-0.5">
          {ranked.length === 0 ? (
            <div className="py-8 text-center text-[12px]" style={{ color: 'var(--muted)' }}>
              No matching files
            </div>
          ) : (
            ranked.map(({ path: f, matches }, idx) => {
              const slashIdx = f.lastIndexOf('/')
              const dir = slashIdx >= 0 ? f.slice(0, slashIdx) : ''
              const base = slashIdx >= 0 ? f.slice(slashIdx + 1) : f
              const dirMatches = matches.filter((m) => m < slashIdx)
              const baseMatches = matches.filter((m) => m > slashIdx).map((m) => m - (slashIdx + 1))
              return (
                <div
                  key={f}
                  ref={(el) => {
                    itemRefs.current[idx] = el
                  }}
                  onMouseEnter={() => setCursor(idx)}
                  onClick={() => choose(f)}
                  className="group w-full px-2.5 py-1.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-2 text-left cursor-pointer transition-colors"
                  style={{ background: idx === cursor ? 'var(--selection)' : 'transparent' }}
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <FileTypeIcon name={base} size={14} />
                    <div className="flex items-baseline gap-1.5 min-w-0 font-mono-code">
                      <span className="text-[12.5px] font-semibold truncate">
                        {highlightMatches(base, baseMatches).map((p, i) =>
                          p.hit ? (
                            <span key={i} style={{ color: 'var(--accent)' }}>
                              {p.text}
                            </span>
                          ) : (
                            <span key={i}>{p.text}</span>
                          ),
                        )}
                      </span>
                      {dir && (
                        <span className="text-[11px] truncate" style={{ color: 'var(--muted)' }}>
                          {highlightMatches(dir, dirMatches).map((p, i) =>
                            p.hit ? (
                              <span key={i} style={{ color: 'var(--accent)' }}>
                                {p.text}
                              </span>
                            ) : (
                              <span key={i}>{p.text}</span>
                            ),
                          )}
                        </span>
                      )}
                    </div>
                  </div>
                  <button
                    type="button"
                    title="Cite file in Agent (Shift+Enter)"
                    onClick={(e) => {
                      e.stopPropagation()
                      cite(f)
                    }}
                    className={`h-5 px-1.5 rounded text-[10px] font-mono-code inline-flex items-center gap-0.5 shrink-0 transition-opacity cursor-pointer ${
                      idx === cursor ? 'opacity-100' : 'opacity-0 group-hover:opacity-100'
                    }`}
                    style={{
                      background: 'var(--raised)',
                      color: 'var(--accent)',
                      border: '1px solid var(--glass-border-strong)',
                    }}
                  >
                    <AtSign size={9} />
                    <span>Cite</span>
                  </button>
                </div>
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
              <kbd className="dodo-kbd">↵</kbd> Open
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="dodo-kbd">⇧↵</kbd> Cite in Agent
            </span>
            <span className="inline-flex items-center gap-1">
              <kbd className="dodo-kbd">Esc</kbd> Close
            </span>
          </div>
          <span className="tabular-nums opacity-75">{ranked.length} files</span>
        </div>
      </div>
    </div>
  )
}
