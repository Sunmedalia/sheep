import React, { useEffect, useRef, useState } from 'react'
import { FileCode2, Search } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type { GUIFilesSearchResponse } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export const QuickOpenModal: React.FC = () => {
  const { quickOpenModalOpen, setQuickOpenModalOpen, activeProjectId, openFileInPane } =
    useWorkbenchStore(
      useShallow((s) => ({
        quickOpenModalOpen: s.quickOpenModalOpen,
        setQuickOpenModalOpen: s.setQuickOpenModalOpen,
        activeProjectId: s.activeProjectId,
        openFileInPane: s.openFileInPane,
      })),
    )
  const [query, setQuery] = useState('')
  const [files, setFiles] = useState<string[]>([])
  const [cursor, setCursor] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)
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

  if (!quickOpenModalOpen) return null

  const choose = (relPath?: string) => {
    if (!relPath) return
    setQuickOpenModalOpen(false)
    void openFileInPane(relPath)
  }

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center pt-[12vh] px-4">
      <div
        className="absolute inset-0 bg-black/35 backdrop-blur-[4px]"
        onClick={() => setQuickOpenModalOpen(false)}
      />
      <div className="dodo-glass-sheet relative w-full max-w-lg overflow-hidden flex flex-col">
        <div className="flex items-center gap-2 px-3.5 h-12" style={{ borderBottom: '1px solid var(--glass-border)' }}>
          <Search size={15} style={{ color: 'var(--muted)' }} />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault()
                setQuickOpenModalOpen(false)
              } else if (e.key === 'ArrowDown') {
                e.preventDefault()
                setCursor((c) => Math.min(files.length - 1, c + 1))
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                setCursor((c) => Math.max(0, c - 1))
              } else if (e.key === 'Enter') {
                e.preventDefault()
                choose(files[cursor])
              }
            }}
            placeholder="Open file by path..."
            className="flex-1 bg-transparent outline-none text-[13px] font-mono-code"
            style={{ color: 'var(--fg)' }}
          />
          <kbd className="text-[10px] px-1.5 py-0.5 rounded font-mono-code" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
            ESC
          </kbd>
        </div>

        <div className="max-h-80 overflow-y-auto p-1.5">
          {files.length === 0 ? (
            <div className="py-8 text-center text-[12px]" style={{ color: 'var(--muted)' }}>
              No matching files
            </div>
          ) : (
            files.map((f, idx) => (
              <button
                key={f}
                type="button"
                onMouseEnter={() => setCursor(idx)}
                onClick={() => choose(f)}
                className="w-full px-2.5 py-1.5 rounded-[var(--radius-sm)] flex items-center gap-2 text-left text-[12px] font-mono-code"
                style={{ background: idx === cursor ? 'var(--selection)' : 'transparent' }}
              >
                <FileCode2 size={13} style={{ color: 'var(--accent)' }} className="shrink-0" />
                <span className="truncate">{f}</span>
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  )
}
