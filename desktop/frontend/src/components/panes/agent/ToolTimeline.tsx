import React, { useState } from 'react'
import {
  AlertTriangle,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  FileCode2,
  FileDiff,
  Globe,
  Layers,
  Loader2,
  Plug,
  Search,
  Terminal,
  Wrench,
} from 'lucide-react'
import type { GUITranscriptItem } from '../../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../../stores/workbenchStore'

type ToolCategory = 'read' | 'edit' | 'shell' | 'search' | 'web' | 'mcp' | 'other'

function classifyTool(name?: string): ToolCategory {
  const n = (name || '').toLowerCase()
  if (!n) return 'other'
  if (/read|view|open_file|cat|list_dir|inspect|outline/.test(n)) return 'read'
  if (/search|grep|find|glob|lookup|symbol/.test(n)) return 'search'
  if (/edit|write|patch|create_file|delete_file|replace|apply/.test(n)) return 'edit'
  if (/bash|shell|exec|run_command|terminal|command|sh\b/.test(n)) return 'shell'
  if (/web|fetch|http|browse|url/.test(n)) return 'web'
  if (/mcp/.test(n)) return 'mcp'
  return 'other'
}

function isReadOnlyCategory(cat: ToolCategory): boolean {
  return cat === 'read' || cat === 'search'
}

function extractFilePath(item: GUITranscriptItem): string | null {
  const blob = `${item.summary || ''} ${item.args || ''}`
  const match = blob.match(/(?:^|[\s"'`(=:])([A-Za-z0-9_./-]+\.[A-Za-z0-9]{1,8})(?:$|[\s"'`),:])/)
  if (!match) return null
  const p = match[1]
  if (/^https?:/.test(p) || p.startsWith('.')) return p.startsWith('./') ? p.slice(2) : null
  return p
}

function ToolCategoryIcon({ category, status }: { category: ToolCategory; status?: string }) {
  if (status === 'running') return <Loader2 size={12} className="animate-spin shrink-0" style={{ color: 'var(--accent)' }} />
  if (status === 'failed') return <AlertTriangle size={12} className="shrink-0" style={{ color: 'var(--danger)' }} />
  switch (category) {
    case 'read': return <FileCode2 size={12} className="shrink-0" style={{ color: 'var(--info)' }} />
    case 'search': return <Search size={12} className="shrink-0" style={{ color: 'var(--info)' }} />
    case 'edit': return <FileDiff size={12} className="shrink-0" style={{ color: 'var(--accent-2)' }} />
    case 'shell': return <Terminal size={12} className="shrink-0" style={{ color: 'var(--success)' }} />
    case 'web': return <Globe size={12} className="shrink-0" style={{ color: 'var(--accent)' }} />
    case 'mcp': return <Plug size={12} className="shrink-0" style={{ color: 'var(--accent)' }} />
    default: return <Wrench size={12} className="shrink-0" style={{ color: 'var(--success)' }} />
  }
}

export const ToolCard: React.FC<{ item: GUITranscriptItem; compact?: boolean }> = ({ item, compact }) => {
  const { openFileInPane, openContextMenu, toast } = useWorkbenchStore(useShallow((s) => ({
    openFileInPane: s.openFileInPane,
    openContextMenu: s.openContextMenu,
    toast: s.toast,
  })))
  const [open, setOpen] = useState(false)
  const cat = classifyTool(item.toolName || item.title)
  const filePath = extractFilePath(item)
  const isFailed = item.toolStatus === 'failed'
  const isRunning = item.toolStatus === 'running'

  const openMenu = (e: React.MouseEvent) => {
    e.preventDefault()
    e.stopPropagation()
    openContextMenu(e.clientX, e.clientY, [
      { type: 'header', label: item.toolName || item.title || 'tool' },
      ...(filePath
        ? [{ id: 'tc-file', label: `Open ${filePath}`, icon: <FileCode2 size={13} />, onSelect: () => void openFileInPane(filePath) }]
        : []),
      {
        id: 'tc-copy-args',
        label: 'Copy Tool Args',
        icon: <Copy size={13} />,
        disabled: !item.args && !item.summary,
        onSelect: () => {
          void navigator.clipboard?.writeText(item.args || item.summary || '')
          toast('Copied tool args', 'success')
        },
      },
      {
        id: 'tc-copy-out',
        label: 'Copy Output',
        icon: <Copy size={13} />,
        disabled: !item.detail && !item.text,
        onSelect: () => {
          void navigator.clipboard?.writeText(item.detail || item.text || '')
          toast('Copied tool output', 'success')
        },
      },
    ])
  }

  return (
    <div
      onContextMenu={openMenu}
      className={`rounded-[9px] overflow-hidden transition-colors ${compact ? '' : 'shadow-[0_1px_2px_rgba(15,23,42,0.04)]'}`}
      style={{
        background: isFailed ? 'color-mix(in srgb, var(--danger) 6%, var(--surface))' : 'var(--surface)',
        border: `1px solid ${
          isFailed
            ? 'color-mix(in srgb, var(--danger) 42%, var(--border))'
            : isRunning
              ? 'color-mix(in srgb, var(--accent) 45%, var(--border))'
              : 'var(--border)'
        }`,
      }}
    >
      <div className="w-full px-2.5 py-1.5 flex items-center justify-between gap-2 hover:bg-[var(--raised)] transition-colors">
        <button
          type="button"
          onClick={() => setOpen((v) => !v)}
          className="flex items-center gap-2 min-w-0 flex-1 text-left"
        >
          <ToolCategoryIcon category={cat} status={item.toolStatus} />
          <span className="font-mono-code text-[11.5px] font-semibold shrink-0" style={{ color: 'var(--fg)' }}>
            {item.toolName || item.title || 'tool'}
          </span>
          {(item.summary || item.args) && (
            <span className="text-[11px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
              {item.summary || item.args}
            </span>
          )}
        </button>

        <div className="flex items-center gap-1.5 shrink-0 text-[10.5px] tabular-nums" style={{ color: 'var(--muted)' }}>
          {filePath && !compact && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                void openFileInPane(filePath)
              }}
              className="hidden sm:inline-flex items-center gap-1 px-1.5 py-0.5 rounded-[5px] text-[10px] font-mono-code hover:underline"
              style={{ background: 'var(--raised)', color: 'var(--accent)' }}
              title={`Open ${filePath}`}
            >
              {filePath.split('/').pop()}
            </button>
          )}
          {item.durationMs ? <span>{item.durationMs}ms</span> : null}
          {!isRunning && !isFailed && <Check size={11} style={{ color: 'var(--success)' }} />}
          <button type="button" onClick={() => setOpen((v) => !v)} className="p-0.5">
            {open ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
          </button>
        </div>
      </div>

      {open && (item.args || item.detail || item.text) && (
        <div
          className="relative px-2.5 py-2 text-[11px] font-mono-code max-h-64 overflow-auto"
          style={{ background: 'var(--bg)', borderTop: '1px solid var(--border)' }}
        >
          {(item.detail || item.text) && (
            <button
              type="button"
              title="Copy output"
              onClick={() => {
                void navigator.clipboard?.writeText(item.detail || item.text || '')
                toast('Copied tool output', 'success')
              }}
              className="sticky float-right top-0 h-5 px-1.5 rounded-[5px] text-[10px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
              style={{
                background: 'var(--raised)',
                color: 'var(--muted)',
                border: '1px solid var(--glass-border)',
              }}
            >
              <Copy size={9.5} />
              <span>Copy</span>
            </button>
          )}
          {item.args && (
            <div className="mb-1.5 whitespace-pre-wrap break-all" style={{ color: 'var(--muted)' }}>
              {item.args}
            </div>
          )}
          {item.isDiff && (item.detail || item.text) ? (
            <div className="flex flex-col">
              {(item.detail || item.text).split('\n').map((line, i) => {
                const bg =
                  line.startsWith('+') && !line.startsWith('+++')
                    ? 'var(--diff-add-bg)'
                    : line.startsWith('-') && !line.startsWith('---')
                      ? 'var(--diff-del-bg)'
                      : 'transparent'
                const fg =
                  line.startsWith('+') && !line.startsWith('+++')
                    ? 'var(--diff-add-fg)'
                    : line.startsWith('-') && !line.startsWith('---')
                      ? 'var(--diff-del-fg)'
                      : line.startsWith('@@')
                        ? 'var(--info)'
                        : 'var(--fg)'
                return (
                  <div key={i} className="px-1 whitespace-pre" style={{ background: bg, color: fg }}>
                    {line || ' '}
                  </div>
                )
              })}
            </div>
          ) : (
            <pre className="whitespace-pre-wrap break-all m-0">{item.detail || item.text}</pre>
          )}
        </div>
      )}
    </div>
  )
}

export const ToolActivityGroup: React.FC<{ items: GUITranscriptItem[] }> = ({ items }) => {
  const [expanded, setExpanded] = useState(false)
  const totalMs = items.reduce((acc, it) => acc + (it.durationMs || 0), 0)
  const readCount = items.filter((it) => classifyTool(it.toolName || it.title) === 'read').length
  const searchCount = items.length - readCount

  const summaryParts: string[] = []
  if (readCount > 0) summaryParts.push(`read ${readCount} file${readCount === 1 ? '' : 's'}`)
  if (searchCount > 0) summaryParts.push(`${searchCount} search${searchCount === 1 ? '' : 'es'}`)

  return (
    <div
      data-testid="tool-activity-group"
      className="rounded-[9px] overflow-hidden"
      style={{ background: 'color-mix(in srgb, var(--raised) 70%, transparent)', border: '1px solid var(--border)' }}
    >
      <button
        type="button"
        onClick={() => setExpanded((v) => !v)}
        className="w-full px-3 py-1.5 flex items-center justify-between gap-2 text-[11.5px] hover:bg-[var(--raised)] transition-colors"
      >
        <span className="flex items-center gap-2 min-w-0">
          <Layers size={12} style={{ color: 'var(--info)' }} className="shrink-0" />
          <span className="font-medium truncate" style={{ color: 'var(--fg)' }}>
            Explored {summaryParts.join(' · ')}
          </span>
        </span>
        <span className="flex items-center gap-1.5 text-[10.5px] tabular-nums shrink-0" style={{ color: 'var(--muted)' }}>
          {totalMs > 0 && <span>{totalMs}ms</span>}
          {expanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
        </span>
      </button>

      {expanded && (
        <div
          className="p-2 pl-4 flex flex-col gap-1.5 relative"
          style={{ borderTop: '1px solid var(--border)', background: 'var(--bg)' }}
        >
          <span
            aria-hidden="true"
            className="pointer-events-none absolute left-[11px] top-3 bottom-3 w-px"
            style={{ background: 'var(--glass-border-strong)' }}
          />
          {items.map((it) => (
            <ToolCard key={it.id} item={it} compact />
          ))}
        </div>
      )}
    </div>
  )
}

export type TranscriptEntry =
  | { type: 'item'; item: GUITranscriptItem }
  | { type: 'tool-group'; id: string; items: GUITranscriptItem[] }

export function groupTranscriptItems(items: GUITranscriptItem[]): TranscriptEntry[] {
  const out: TranscriptEntry[] = []
  let buf: GUITranscriptItem[] = []

  const flush = () => {
    if (buf.length === 0) return
    if (buf.length === 1) {
      out.push({ type: 'item', item: buf[0] })
    } else {
      out.push({ type: 'tool-group', id: `tg-${buf[0].id}`, items: buf })
    }
    buf = []
  }

  for (const item of items) {
    const canGroup =
      item.kind === 'tool' &&
      item.toolStatus !== 'running' &&
      item.toolStatus !== 'failed' &&
      isReadOnlyCategory(classifyTool(item.toolName || item.title))
    if (canGroup) {
      buf.push(item)
    } else {
      flush()
      out.push({ type: 'item', item })
    }
  }
  flush()
  return out
}
