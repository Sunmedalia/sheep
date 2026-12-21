import React, { useEffect, useRef, useState } from 'react'
import {
  AlertTriangle,
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  MessageSquarePlus,
  Minus,
  Plus,
  Send,
  Undo2,
  X,
} from 'lucide-react'
import type { GUIDiffHunkDTO } from '../../../api/types'
import { isIMEComposing } from '../../../utils/ime'
import type { ContextMenuItem } from '../../shared/ContextMenu'
import { FileTypeIcon } from '../../shared/FileTypeIcon'
import { WordDiffLine } from '../../shared/SyntaxLine'
import { splitFilePath } from './diffUtils'

export interface DiffHunkViewProps {
  relPath: string
  absPath?: string
  rev?: number
  source?: string
  agentName?: string
  added: number
  removed: number
  binary?: boolean
  tooLarge?: boolean
  externalConflict?: boolean
  canUndo?: boolean
  gitStaged?: boolean
  gitUnstaged?: boolean
  labels?: { oldLabel?: string; newLabel?: string }
  hunks: GUIDiffHunkDTO[]
  viewMode: 'unified' | 'split'
  wrapLines: boolean
  readOnly?: boolean
  focusedHunkIdx?: number
  onFocusHunk?: (idx: number) => void
  onOpenFile?: () => void
  onToggleStage?: (staged: boolean) => void
  onAcceptFile?: () => void
  onRejectFile?: () => void
  onUndoAccept?: () => void
  onAcceptHunk?: (hunkIdx: number) => void
  onRejectHunk?: (hunkIdx: number) => void
  onComment?: (cite: string, note: string, target: 'agent' | 'group') => void
  onContextMenu?: (x: number, y: number, items: ContextMenuItem[]) => void
}

export const DiffHunkView: React.FC<DiffHunkViewProps> = ({
  relPath,
  source,
  agentName,
  added,
  removed,
  binary,
  tooLarge,
  externalConflict,
  canUndo,
  gitStaged,
  gitUnstaged,
  labels,
  hunks,
  viewMode,
  wrapLines,
  readOnly,
  focusedHunkIdx,
  onFocusHunk,
  onOpenFile,
  onToggleStage,
  onAcceptFile,
  onRejectFile,
  onUndoAccept,
  onAcceptHunk,
  onRejectHunk,
  onComment,
  onContextMenu,
}) => {
  const [collapsedHunks, setCollapsedHunks] = useState<Set<number>>(new Set())
  const [commentHunkIdx, setCommentHunkIdx] = useState<number | null>(null)
  const [commentText, setCommentText] = useState('')
  const [commentTarget, setCommentTarget] = useState<'agent' | 'group'>('agent')
  const hunkRefs = useRef<Array<HTMLDivElement | null>>([])

  useEffect(() => {
    hunkRefs.current = []
    setCollapsedHunks(new Set())
    setCommentHunkIdx(null)
    setCommentText('')
  }, [relPath])

  useEffect(() => {
    if (focusedHunkIdx === undefined || focusedHunkIdx < 0) return
    const el = hunkRefs.current[focusedHunkIdx]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [focusedHunkIdx])

  const { dir, name } = splitFilePath(relPath)

  const toggleCollapse = (idx: number) => {
    setCollapsedHunks((prev) => {
      const next = new Set(prev)
      if (next.has(idx)) next.delete(idx)
      else next.add(idx)
      return next
    })
  }

  return (
    <div className="flex flex-col min-w-0">
      {/* Sticky File Header */}
      <div
        className="sticky top-0 z-10 px-3 py-2 flex items-center justify-between gap-2 flex-wrap"
        style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <FileTypeIcon name={name} size={13} />
          <div className="font-mono-code text-[12px] truncate min-w-0">
            {dir && <span style={{ color: 'var(--muted)' }}>{dir}/</span>}
            <span className="font-semibold">{name}</span>
          </div>
          {source && (
            <span
              className="px-1.5 py-0.2 rounded-full text-[9.5px] font-medium shrink-0"
              style={{
                background: source === 'native-agent' ? 'color-mix(in srgb, var(--accent) 14%, transparent)' : 'var(--raised)',
                color: source === 'native-agent' ? 'var(--accent)' : 'var(--muted)',
              }}
            >
              {source === 'native-agent' ? `agent${agentName ? `: ${agentName}` : ''}` : 'git'}
            </span>
          )}
          {gitStaged && (
            <span
              className="px-1.5 py-0.2 rounded-full text-[9.5px] font-semibold shrink-0"
              style={{ background: 'color-mix(in srgb, var(--success) 16%, transparent)', color: 'var(--success)' }}
            >
              staged
            </span>
          )}
          {labels?.oldLabel && labels?.newLabel && (
            <span className="text-[10px] font-mono-code shrink-0" style={{ color: 'var(--disabled)' }}>
              {labels.oldLabel} → {labels.newLabel}
            </span>
          )}
          <span className="text-[11px] font-mono-code tabular-nums shrink-0 ml-1">
            <span style={{ color: 'var(--diff-add-fg)' }}>+{added}</span>{' '}
            <span style={{ color: 'var(--diff-del-fg)' }}>-{removed}</span>
          </span>
        </div>

        <div className="flex items-center gap-1.5 shrink-0 flex-wrap">
          {onOpenFile && (
            <button
              type="button"
              onClick={onOpenFile}
              className="h-6 px-2 rounded-[6px] text-[11px] inline-flex items-center gap-1 hover:bg-[var(--raised)] cursor-pointer"
              style={{ color: 'var(--muted)', border: '1px solid var(--border)' }}
            >
              <ExternalLink size={11} />
              <span>Open</span>
            </button>
          )}
          {onToggleStage && (
            <button
              type="button"
              onClick={() => onToggleStage(Boolean(gitStaged && !gitUnstaged))}
              className="h-6 px-2 rounded-[6px] text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
              style={{
                background: 'var(--bg)',
                color: gitStaged && !gitUnstaged ? 'var(--warning)' : 'var(--info)',
                border: '1px solid var(--border)',
              }}
            >
              {gitStaged && !gitUnstaged ? <Minus size={11} /> : <Plus size={11} />}
              <span>{gitStaged && !gitUnstaged ? 'Unstage' : 'Stage'}</span>
            </button>
          )}
          {!readOnly && canUndo && onUndoAccept && (
            <button
              type="button"
              onClick={onUndoAccept}
              className="h-6 px-2 rounded-[6px] text-[11px] inline-flex items-center gap-1 hover:bg-[var(--raised)] cursor-pointer"
              style={{ color: 'var(--info)', border: '1px solid var(--border)' }}
            >
              <Undo2 size={11} />
              <span>Undo</span>
            </button>
          )}
          {!readOnly && onAcceptFile && (
            <button
              type="button"
              onClick={onAcceptFile}
              className="h-6 px-2.5 rounded-[6px] text-[11px] font-semibold inline-flex items-center gap-1 cursor-pointer"
              style={{ background: 'var(--success)', color: 'var(--on-success)' }}
            >
              <Check size={11} />
              <span>Accept File</span>
            </button>
          )}
          {!readOnly && onRejectFile && (
            <button
              type="button"
              onClick={onRejectFile}
              className="h-6 px-2.5 rounded-[6px] text-[11px] font-semibold inline-flex items-center gap-1 cursor-pointer"
              style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
            >
              <X size={11} />
              <span>Reject File</span>
            </button>
          )}
        </div>
      </div>

      {externalConflict && (
        <div
          className="mx-2.5 mt-2.5 px-3 py-2 rounded-[8px] flex items-center gap-2 text-[11.5px]"
          style={{
            background: 'color-mix(in srgb, var(--warning) 14%, var(--surface))',
            border: '1px solid color-mix(in srgb, var(--warning) 48%, var(--border))',
            color: 'var(--warning)',
          }}
        >
          <AlertTriangle size={14} className="shrink-0" />
          <span>This file changed externally on disk. Review carefully or refresh before rejecting.</span>
        </div>
      )}

      {binary ? (
        <div className="p-6 text-[12.5px]" style={{ color: 'var(--muted)' }}>
          Binary file — inline diff preview unavailable.
        </div>
      ) : tooLarge ? (
        <div className="p-6 text-[12.5px]" style={{ color: 'var(--muted)' }}>
          File too large for inline diff preview.
        </div>
      ) : hunks.length === 0 ? (
        <div className="p-6 text-[12.5px]" style={{ color: 'var(--muted)' }}>
          No text hunks to display for this file.
        </div>
      ) : (
        <div className="p-2.5 flex flex-col gap-3">
          {hunks.map((h, hi) => {
            const lStart = Math.max(1, h.currStartLine + 1)
            const lEnd = Math.max(lStart, h.currStartLine + h.currLineCount)
            const cite = lEnd > lStart ? `@${relPath}:L${lStart}-L${lEnd}` : `@${relPath}:L${lStart}`
            const isCollapsed = collapsedHunks.has(hi)
            const isFocused = focusedHunkIdx === hi
            const isCommenting = commentHunkIdx === hi

            return (
              <div
                key={h.id || `${hi}-${h.index}`}
                ref={(el) => {
                  hunkRefs.current[hi] = el
                }}
                onClick={() => onFocusHunk?.(hi)}
                className="rounded-[9px] overflow-hidden relative"
                style={{
                  border: `1px solid ${isFocused ? 'var(--accent)' : 'var(--border)'}`,
                  background: 'var(--bg)',
                  boxShadow: isFocused ? '0 0 0 1px color-mix(in srgb, var(--accent) 35%, transparent)' : undefined,
                }}
              >
                {/* Hunk Header */}
                <div
                  onContextMenu={(e) => {
                    if (!onContextMenu) return
                    e.preventDefault()
                    e.stopPropagation()
                    onContextMenu(e.clientX, e.clientY, [
                      { type: 'header', label: cite },
                      ...(onComment
                        ? [
                            { id: 'dh-ask', label: 'Ask Agent About Hunk', icon: <MessageSquarePlus size={13} />, onSelect: () => onComment(cite, '', 'agent') },
                            { id: 'dh-grp', label: 'Send Hunk to Group', icon: <MessageSquarePlus size={13} />, onSelect: () => onComment(cite, '', 'group') },
                          ]
                        : []),
                      ...(!readOnly && onAcceptHunk
                        ? [{ id: 'dh-acc', label: 'Accept Hunk', icon: <Check size={13} />, onSelect: () => onAcceptHunk(h.index) }]
                        : []),
                      ...(!readOnly && onRejectHunk
                        ? [{ id: 'dh-rej', label: 'Reject Hunk', icon: <X size={13} />, danger: true, onSelect: () => onRejectHunk(h.index) }]
                        : []),
                    ])
                  }}
                  className="px-2.5 py-1.5 flex items-center justify-between gap-2 text-[11px] font-mono-code"
                  style={{ background: 'var(--raised)', borderBottom: isCollapsed ? undefined : '1px solid var(--border)' }}
                >
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation()
                      toggleCollapse(hi)
                    }}
                    className="inline-flex items-center gap-1 min-w-0 text-left cursor-pointer"
                    style={{ color: 'var(--info)' }}
                  >
                    {isCollapsed ? <ChevronRight size={12} /> : <ChevronDown size={12} />}
                    <span className="truncate">
                      @@ -{h.baseStartLine + 1},{h.baseLineCount} +{h.currStartLine + 1},{h.currLineCount} @@
                    </span>
                    <span className="ml-1.5 shrink-0" style={{ color: 'var(--diff-add-fg)' }}>+{h.added}</span>
                    <span className="shrink-0" style={{ color: 'var(--diff-del-fg)' }}>-{h.removed}</span>
                  </button>

                  <div className="flex items-center gap-1 font-sans shrink-0">
                    {onComment && (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          setCommentHunkIdx(isCommenting ? null : hi)
                          setCommentText('')
                        }}
                        title="Add inline comment or ask Agent/Group about this hunk"
                        className="h-5 px-1.5 rounded text-[10.5px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
                        style={{ color: 'var(--accent)' }}
                      >
                        <MessageSquarePlus size={10} />
                        <span>Comment</span>
                      </button>
                    )}
                    {!readOnly && onAcceptHunk && (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          onAcceptHunk(h.index)
                        }}
                        className="h-5 px-2 rounded text-[10.5px] font-semibold cursor-pointer"
                        style={{ background: 'color-mix(in srgb, var(--success) 20%, transparent)', color: 'var(--success)' }}
                      >
                        Accept
                      </button>
                    )}
                    {!readOnly && onRejectHunk && (
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation()
                          onRejectHunk(h.index)
                        }}
                        className="h-5 px-2 rounded text-[10.5px] font-semibold cursor-pointer"
                        style={{ background: 'color-mix(in srgb, var(--danger) 18%, transparent)', color: 'var(--danger)' }}
                      >
                        Reject
                      </button>
                    )}
                  </div>
                </div>

                {/* Inline Review Comment Popover */}
                {isCommenting && onComment && (
                  <form
                    onSubmit={(e) => {
                      e.preventDefault()
                      onComment(cite, commentText.trim(), commentTarget)
                      setCommentHunkIdx(null)
                      setCommentText('')
                    }}
                    onClick={(e) => e.stopPropagation()}
                    className="px-2.5 py-2 flex flex-col gap-1.5"
                    style={{
                      background: 'color-mix(in srgb, var(--accent) 7%, var(--surface))',
                      borderBottom: '1px solid var(--border)',
                    }}
                  >
                    <div className="flex items-center justify-between gap-2 text-[10.5px]">
                      <span className="font-mono-code font-medium truncate" style={{ color: 'var(--accent)' }}>
                        {cite}
                      </span>
                      <div className="dodo-segmented">
                        <button
                          type="button"
                          onClick={() => setCommentTarget('agent')}
                          className={`dodo-segmented-item cursor-pointer ${commentTarget === 'agent' ? 'dodo-segmented-active' : ''}`}
                        >
                          Agent
                        </button>
                        <button
                          type="button"
                          onClick={() => setCommentTarget('group')}
                          className={`dodo-segmented-item cursor-pointer ${commentTarget === 'group' ? 'dodo-segmented-active' : ''}`}
                        >
                          Group
                        </button>
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <input
                        autoFocus
                        value={commentText}
                        onChange={(e) => setCommentText(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' && isIMEComposing(e)) e.preventDefault()
                        }}
                        placeholder={`Review note for ${commentTarget === 'group' ? 'Group' : 'Agent'} (optional)...`}
                        className="flex-1 h-7 px-2 rounded-[6px] text-[11.5px] outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <button
                        type="submit"
                        className="h-7 px-2.5 rounded-[6px] text-[11px] font-semibold inline-flex items-center gap-1 cursor-pointer"
                        style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                      >
                        <Send size={10.5} />
                        <span>Send</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => setCommentHunkIdx(null)}
                        className="h-7 w-7 flex items-center justify-center rounded-[6px] hover:bg-[var(--raised)] cursor-pointer"
                        style={{ color: 'var(--muted)' }}
                      >
                        <X size={12} />
                      </button>
                    </div>
                  </form>
                )}

                {/* Hunk Body */}
                {!isCollapsed && (
                  <div className="font-mono-code text-[12px] leading-[1.5] overflow-x-auto">
                    {viewMode === 'unified' ? (
                      h.rows.map((r, ri) => (
                        <React.Fragment key={ri}>
                          {r.removed && (
                            <div className="flex min-w-fit" style={{ background: 'var(--diff-del-bg)', color: 'var(--diff-del-fg)' }}>
                              <span className="w-10 px-1.5 text-right select-none opacity-60 shrink-0 tabular-nums">{r.oldNum || ''}</span>
                              <span className="w-10 px-1.5 text-right select-none opacity-30 shrink-0" />
                              <span className="w-4 text-center select-none shrink-0">-</span>
                              <span className={`${wrapLines ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'} pr-3 flex-1`}>
                                <WordDiffLine text={r.oldLine} spans={r.oldSpans} kind="del" />
                              </span>
                            </div>
                          )}
                          {r.added && (
                            <div className="flex min-w-fit" style={{ background: 'var(--diff-add-bg)', color: 'var(--diff-add-fg)' }}>
                              <span className="w-10 px-1.5 text-right select-none opacity-30 shrink-0" />
                              <span className="w-10 px-1.5 text-right select-none opacity-60 shrink-0 tabular-nums">{r.newNum || ''}</span>
                              <span className="w-4 text-center select-none shrink-0">+</span>
                              <span className={`${wrapLines ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'} pr-3 flex-1`}>
                                <WordDiffLine text={r.newLine} spans={r.newSpans} kind="add" />
                              </span>
                            </div>
                          )}
                          {!r.added && !r.removed && (
                            <div className="flex min-w-fit" style={{ color: 'var(--muted)' }}>
                              <span className="w-10 px-1.5 text-right select-none opacity-50 shrink-0 tabular-nums">{r.oldNum || ''}</span>
                              <span className="w-10 px-1.5 text-right select-none opacity-50 shrink-0 tabular-nums">{r.newNum || ''}</span>
                              <span className="w-4 text-center select-none shrink-0"> </span>
                              <span className={`${wrapLines ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'} pr-3 flex-1`}>
                                {r.oldLine || r.newLine || ' '}
                              </span>
                            </div>
                          )}
                        </React.Fragment>
                      ))
                    ) : (
                      <table className={`w-full border-collapse ${wrapLines ? 'table-fixed' : 'min-w-full table-auto'}`}>
                        <colgroup>
                          <col className="w-10" />
                          <col className={wrapLines ? 'w-[calc(50%-2.5rem)]' : 'w-1/2 min-w-[260px]'} />
                          <col className="w-10" />
                          <col className={wrapLines ? 'w-[calc(50%-2.5rem)]' : 'w-1/2 min-w-[260px]'} />
                        </colgroup>
                        <tbody>
                          {h.rows.map((r, ri) => (
                            <tr key={ri}>
                              <td
                                className="px-1.5 text-right select-none opacity-60 tabular-nums align-top"
                                style={{
                                  background: r.removed ? 'var(--diff-del-bg)' : undefined,
                                  color: r.removed ? 'var(--diff-del-fg)' : 'var(--muted)',
                                }}
                              >
                                {r.oldNum || ''}
                              </td>
                              <td
                                className={`pr-3 pl-1 align-top ${wrapLines ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'}`}
                                style={{
                                  borderRight: '1px solid var(--border)',
                                  background: r.removed ? 'var(--diff-del-bg)' : undefined,
                                  color: r.removed ? 'var(--diff-del-fg)' : 'var(--muted)',
                                }}
                              >
                                {r.oldNum ? (
                                  <WordDiffLine text={r.oldLine} spans={r.oldSpans} kind={r.removed ? 'del' : 'ctx'} />
                                ) : (
                                  ' '
                                )}
                              </td>
                              <td
                                className="px-1.5 text-right select-none opacity-60 tabular-nums align-top"
                                style={{
                                  background: r.added ? 'var(--diff-add-bg)' : undefined,
                                  color: r.added ? 'var(--diff-add-fg)' : 'var(--muted)',
                                }}
                              >
                                {r.newNum || ''}
                              </td>
                              <td
                                className={`pr-3 pl-1 align-top ${wrapLines ? 'whitespace-pre-wrap break-all' : 'whitespace-pre'}`}
                                style={{
                                  background: r.added ? 'var(--diff-add-bg)' : undefined,
                                  color: r.added ? 'var(--diff-add-fg)' : 'var(--muted)',
                                }}
                              >
                                {r.newNum ? (
                                  <WordDiffLine text={r.newLine} spans={r.newSpans} kind={r.added ? 'add' : 'ctx'} />
                                ) : (
                                  ' '
                                )}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
