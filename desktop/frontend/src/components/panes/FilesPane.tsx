import React, { useCallback, useEffect, useRef, useState } from 'react'
import {
  ChevronDown,
  ChevronRight,
  Copy,
  ExternalLink,
  FileCode2,
  Folder,
  FolderOpen,
  MessageSquarePlus,
  RefreshCw,
  Search,
  Users,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import { revealInFinder } from '../../api/desktop'
import type {
  GUIFilesReadResponse,
  GUIFilesTreeResponse,
  GUIPaneInfo,
} from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { FileTypeIcon } from '../shared/FileTypeIcon'
import { ResizableSplit } from '../shared/ResizableSplit'
import { SyntaxLine } from '../shared/SyntaxLine'

export const FilesPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    filesOpenRevision,
    pendingFileJump,
    clearPendingFileJump,
    insertCitation,
    openContextMenu,
    isDesktop,
    toast,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    filesOpenRevision: s.filesOpenRevision,
    pendingFileJump: s.pendingFileJump,
    clearPendingFileJump: s.clearPendingFileJump,
    insertCitation: s.insertCitation,
    openContextMenu: s.openContextMenu,
    isDesktop: s.isDesktop,
    toast: s.toast,
  })))

  const previewScrollRef = useRef<HTMLDivElement>(null)

  const [tree, setTree] = useState<GUIFilesTreeResponse | null>(null)
  const [filter, setFilter] = useState('')
  const [file, setFile] = useState<GUIFilesReadResponse | null>(null)
  const [loadingTree, setLoadingTree] = useState(false)
  const [selAnchor, setSelAnchor] = useState<number | null>(null)
  const [selEnd, setSelEnd] = useState<number | null>(null)

  const loadTree = useCallback(
    async (opts?: { togglePath?: string; refresh?: boolean; filterText?: string }) => {
      if (!activeProjectId) return
      setLoadingTree(true)
      try {
        const res = await callRPC<GUIFilesTreeResponse>(activeProjectId, 'gui.files.tree', {
          workspaceId: pane.workspaceId,
          paneUid: pane.uid,
          filter: opts?.filterText ?? filter,
          togglePath: opts?.togglePath,
          refresh: opts?.refresh,
        })
        setTree({ ...res, rows: res.rows || [] })
      } catch (err) {
        toast(err instanceof Error ? err.message : 'Failed to load files', 'danger')
      } finally {
        setLoadingTree(false)
      }
    },
    [activeProjectId, pane.workspaceId, pane.uid, filter, toast],
  )

  const loadCurrentFile = useCallback(
    async (path?: string) => {
      if (!activeProjectId) return
      try {
        const res = await callRPC<GUIFilesReadResponse>(activeProjectId, 'gui.files.read', {
          workspaceId: pane.workspaceId,
          paneUid: pane.uid,
          path,
        })
        setFile({
          ...res,
          lines: res.lines || [],
          lineSpans: (res.lineSpans || []).map((ls) => ls || []),
        })
        setSelAnchor(null)
        setSelEnd(null)
      } catch (err) {
        toast(err instanceof Error ? err.message : 'Failed to read file', 'danger')
      }
    },
    [activeProjectId, pane.workspaceId, pane.uid, toast],
  )

  useEffect(() => {
    void loadTree({ refresh: false })
    void loadCurrentFile()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeProjectId, pane.uid, filesOpenRevision])

  useEffect(() => {
    if (!pendingFileJump?.line || !file?.relPath) return
    const targetLine = pendingFileJump.line
    const normJump = (pendingFileJump.path || '').replace(/\\/g, '/').replace(/^\.\//, '')
    const normRel = file.relPath.replace(/\\/g, '/').replace(/^\.\//, '')
    const normAbs = (file.absPath || '').replace(/\\/g, '/')
    if (normJump && !normRel.endsWith(normJump) && !normAbs.endsWith(normJump)) {
      return
    }
    setSelAnchor(targetLine)
    setSelEnd(targetLine)
    clearPendingFileJump()
    window.requestAnimationFrame(() => {
      const row = previewScrollRef.current?.querySelector(`[data-line-num="${targetLine}"]`)
      if (row && typeof row.scrollIntoView === 'function') {
        row.scrollIntoView({ block: 'center' })
      }
    })
  }, [pendingFileJump, file, clearPendingFileJump])

  useEffect(() => {
    const id = window.setTimeout(() => {
      void loadTree({ filterText: filter })
    }, 150)
    return () => window.clearTimeout(id)
  }, [filter, loadTree])

  const handleLineClick = (lineNum: number, shiftKey: boolean) => {
    if (shiftKey && selAnchor !== null) {
      setSelEnd(lineNum)
    } else {
      setSelAnchor(lineNum)
      setSelEnd(lineNum)
    }
  }

  const selLo = selAnchor !== null && selEnd !== null ? Math.min(selAnchor, selEnd) : null
  const selHi = selAnchor !== null && selEnd !== null ? Math.max(selAnchor, selEnd) : null
  const citation =
    file?.relPath && selLo !== null && selHi !== null
      ? selHi > selLo
        ? `@${file.relPath}:L${selLo}-L${selHi}`
        : `@${file.relPath}:L${selLo}`
      : null

  const treePanel = (
    <div className="flex flex-col h-full min-h-0" style={{ background: 'color-mix(in srgb, var(--raised) 55%, var(--surface))' }}>
      <div className="p-1.5 flex items-center gap-1 shrink-0" style={{ borderBottom: '1px solid var(--border)' }}>
        <div className="relative flex-1">
          <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
          <input
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder="Filter files..."
            className="w-full h-7 pl-6 pr-2 rounded-[var(--radius-sm)] text-[11.5px] outline-none font-mono-code"
            style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
        </div>
        <button
          type="button"
          onClick={() => void loadTree({ refresh: true })}
          title="Refresh Tree"
          className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)] shrink-0"
          style={{ color: 'var(--muted)' }}
        >
          <RefreshCw size={12} className={loadingTree ? 'animate-spin' : ''} />
        </button>
      </div>

      <div className="flex-1 overflow-y-auto p-1 flex flex-col gap-0.5">
        {(tree?.rows || []).map((row) => {
          const isActive = !row.dir && file?.absPath === row.path
          return (
            <button
              key={row.path}
              type="button"
              draggable={!row.dir}
              onDragStart={(e) => {
                if (row.dir) return
                e.dataTransfer.setData('application/x-dodo-file', row.relPath)
                e.dataTransfer.setData('text/plain', `@${row.relPath}`)
              }}
              onClick={() => {
                if (row.dir) void loadTree({ togglePath: row.path })
                else void loadCurrentFile(row.path)
              }}
              onContextMenu={(e) => {
                e.preventDefault()
                e.stopPropagation()
                openContextMenu(e.clientX, e.clientY, [
                  { type: 'header', label: row.relPath },
                  ...(!row.dir
                    ? [
                        { id: 'ft-open', label: 'Open Preview', icon: <FileCode2 size={13} />, onSelect: () => void loadCurrentFile(row.path) },
                        { id: 'ft-ag', label: 'Send @Citation to Agent', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(`@${row.relPath}`, 'agent') },
                        { id: 'ft-gr', label: 'Send @Citation to Group', icon: <Users size={13} />, onSelect: () => insertCitation(`@${row.relPath}`, 'group') },
                        { type: 'separator' as const },
                      ]
                    : []),
                  {
                    id: 'ft-copy-rel',
                    label: 'Copy Relative Path',
                    icon: <Copy size={13} />,
                    onSelect: () => {
                      void navigator.clipboard?.writeText(row.relPath)
                      toast(`Copied ${row.relPath}`, 'success')
                    },
                  },
                  {
                    id: 'ft-copy-abs',
                    label: 'Copy Absolute Path',
                    icon: <Copy size={13} />,
                    onSelect: () => {
                      void navigator.clipboard?.writeText(row.path)
                      toast('Copied absolute path', 'success')
                    },
                  },
                  ...(isDesktop
                    ? [
                        { type: 'separator' as const },
                        { id: 'ft-finder', label: 'Reveal in Finder', icon: <ExternalLink size={13} />, onSelect: () => void revealInFinder(row.path) },
                      ]
                    : []),
                ])
              }}
              style={{
                paddingLeft: `${8 + row.depth * 12}px`,
                background: isActive ? 'var(--selection)' : undefined,
                color: isActive ? 'var(--fg)' : row.dir ? 'var(--fg)' : 'var(--muted)',
              }}
              className="w-full pr-2 py-1 rounded-[5px] flex items-center gap-1.5 text-left text-[11.5px] hover:bg-[var(--raised)]"
            >
              {row.dir ? (
                <>
                  {row.expanded ? <ChevronDown size={11} /> : <ChevronRight size={11} />}
                  {row.expanded ? (
                    <FolderOpen size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />
                  ) : (
                    <Folder size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />
                  )}
                </>
              ) : (
                <FileTypeIcon name={row.name} size={12} className="ml-3" />
              )}
              <span className="truncate font-mono-code">{row.name}</span>
            </button>
          )
        })}
        {(tree?.rows || []).length === 0 && (
          <div className="p-3 text-[11.5px]" style={{ color: 'var(--muted)' }}>
            No matching files.
          </div>
        )}
      </div>
    </div>
  )

  const previewPanel = (
    <div className="flex-1 min-w-0 min-h-0 flex flex-col relative" style={{ background: 'var(--surface)' }}>
      <div
        className="h-9 px-3 flex items-center justify-between gap-2 shrink-0"
        style={{ background: 'var(--raised)', borderBottom: '1px solid var(--border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          {file?.relPath ? (
            <>
              <FileTypeIcon name={file.relPath} size={13} />
              <div className="flex items-center gap-1 min-w-0 overflow-hidden font-mono-code text-[11.5px]">
                {file.relPath.split('/').map((seg, i, arr) => {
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
            </>
          ) : (
            <span className="font-mono-code text-[12px] font-medium truncate" style={{ color: 'var(--muted)' }}>
              Select a file
            </span>
          )}
          {file?.lines.length ? (
            <span className="text-[10.5px] tabular-nums shrink-0 ml-1" style={{ color: 'var(--muted)' }}>
              {file.lines.length} lines{file.truncated ? ' (truncated)' : ''}
            </span>
          ) : null}
        </div>
        {file?.relPath && (
          <button
            type="button"
            onClick={() => {
              void navigator.clipboard?.writeText(citation || file.relPath)
              toast(`Copied ${citation || file.relPath}`, 'success')
            }}
            className="h-6 px-2 rounded-full text-[11px] inline-flex items-center gap-1 hover:bg-[var(--selection)]"
            style={{ color: 'var(--muted)', border: '1px solid var(--border)' }}
          >
            <Copy size={11} />
            <span>Copy Ref</span>
          </button>
        )}
      </div>

      <div
        ref={previewScrollRef}
        className="flex-1 min-h-0 overflow-auto font-mono-code text-[12px] leading-[1.55]"
        onContextMenu={(e) => {
          if (!file?.relPath) return
          e.preventDefault()
          e.stopPropagation()
          const refText = citation || `@${file.relPath}`
          openContextMenu(e.clientX, e.clientY, [
            { type: 'header', label: refText },
            { id: 'fc-ag', label: 'Send Citation to Agent', icon: <MessageSquarePlus size={13} />, onSelect: () => insertCitation(refText, 'agent') },
            { id: 'fc-gr', label: 'Send Citation to Group', icon: <Users size={13} />, onSelect: () => insertCitation(refText, 'group') },
            { type: 'separator' },
            {
              id: 'fc-copy-ref',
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
                    id: 'fc-copy-code',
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
            ...(isDesktop
              ? [
                  { type: 'separator' as const },
                  { id: 'fc-finder', label: 'Reveal in Finder', icon: <ExternalLink size={13} />, onSelect: () => void revealInFinder(file.absPath) },
                ]
              : []),
          ])
        }}
      >
        {!file || !file.relPath ? (
          <div className="w-full h-full flex items-center justify-center text-[13px] font-sans" style={{ color: 'var(--muted)' }}>
            Pick a file from the tree (or press Ctrl+P) to preview and cite line ranges.
          </div>
        ) : file.loadErr ? (
          <div className="p-4 text-[12.5px]" style={{ color: 'var(--danger)' }}>{file.loadErr}</div>
        ) : file.binary ? (
          <div className="p-4 text-[12.5px] font-sans" style={{ color: 'var(--muted)' }}>Binary file preview unavailable.</div>
        ) : (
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
        )}
      </div>

      {/* Floating citation action bar */}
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
            className="h-6 px-2.5 rounded-full font-semibold inline-flex items-center gap-1"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <MessageSquarePlus size={11} />
            <span>Send to Agent</span>
          </button>
          <button
            type="button"
            onClick={() => insertCitation(citation, 'group')}
            className="h-6 px-2.5 rounded-full font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)]"
            style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          >
            <Users size={11} />
            <span>Group</span>
          </button>
          <button
            type="button"
            onClick={() => { setSelAnchor(null); setSelEnd(null) }}
            className="p-0.5 rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
            title="Clear selection"
          >
            <X size={12} />
          </button>
        </div>
      )}
    </div>
  )

  return (
    <ResizableSplit
      storageKey="dodo-files-tree-w"
      defaultWidth={240}
      minWidth={160}
      maxWidth={420}
      primary={treePanel}
      secondary={previewPanel}
    />
  )
}
