import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  FileCode2,
  MessageSquare,
  Scale,
  Send,
  Sparkles,
  Users,
  X,
} from 'lucide-react'
import { callRPC } from '../../../api/client'
import type { GUIFilesSearchResponse, GroupMemberDTO } from '../../../api/types'
import type { GroupComposerMode } from '../../../stores/workbenchStore'
import { isIMEComposing } from '../../../utils/ime'
import { FileTypeIcon } from '../../shared/FileTypeIcon'
import { PopoverSelect, type PopoverOption } from '../../shared/PopoverSelect'
import { ToggleSwitch } from '../../shared/ToggleSwitch'
import { memberStatusColor } from './groupUtils'

interface GroupComposerProps {
  projectId: string
  workspaceId: number
  members: GroupMemberDTO[]
  requireMention: boolean
  mode: GroupComposerMode
  onChangeMode: (mode: GroupComposerMode) => void
  selectedTargets: string[]
  onChangeTargets: (targets: string[]) => void
  draft: string
  setDraft: React.Dispatch<React.SetStateAction<string>>
  replyToCode: string | null
  onClearReply: () => void
  sending: boolean
  textareaRef: React.RefObject<HTMLTextAreaElement | null>
  onSubmit: (opts: {
    mode: GroupComposerMode
    body: string
    targets: string[]
    chair?: string
    anonymous?: boolean
    summarizer?: string
  }) => Promise<void>
}

interface AutocompleteItem {
  kind: 'member' | 'file'
  value: string
  label: string
  sub?: string
}

const MODE_META: Array<{ id: GroupComposerMode; label: string; icon: React.ReactNode }> = [
  { id: 'ask', label: 'Ask', icon: <MessageSquare size={10.5} /> },
  { id: 'discuss', label: 'Discuss', icon: <Users size={10.5} /> },
  { id: 'council', label: 'Council', icon: <Scale size={10.5} /> },
  { id: 'critique', label: 'Critique', icon: <Scale size={10.5} /> },
  { id: 'summarize', label: 'Synthesize', icon: <Sparkles size={10.5} /> },
]

export const GroupComposer: React.FC<GroupComposerProps> = ({
  projectId,
  workspaceId,
  members,
  requireMention,
  mode,
  onChangeMode,
  selectedTargets,
  onChangeTargets,
  draft,
  setDraft,
  replyToCode,
  onClearReply,
  sending,
  textareaRef,
  onSubmit,
}) => {
  const [chair, setChair] = useState('')
  const [summarizer, setSummarizer] = useState('')
  const [anonymous, setAnonymous] = useState(true)
  const [mentionRange, setMentionRange] = useState<{ start: number; end: number; query: string } | null>(null)
  const mentionQuery = mentionRange?.query ?? null
  const [mentionFiles, setMentionFiles] = useState<string[]>([])
  const [mentionCursor, setMentionCursor] = useState(0)
  const [dragOver, setDragOver] = useState(false)
  const prevMentionQueryRef = useRef<string | null>(null)
  const acItemRefs = useRef<Array<HTMLButtonElement | null>>([])

  // Default chair / summarizer when members load
  useEffect(() => {
    if (members.length === 0) return
    if (!chair || !members.some((m) => m.alias === chair)) {
      setChair(members[members.length - 1].alias)
    }
    if (!summarizer || !members.some((m) => m.alias === summarizer)) {
      setSummarizer(members[0].alias)
    }
  }, [members, chair, summarizer])

  // Auto-grow textarea
  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.max(46, Math.min(168, el.scrollHeight))}px`
  }, [draft, textareaRef])

  // Fetch matching workspace files when @mentioning
  useEffect(() => {
    if (mentionQuery === null || !projectId) {
      setMentionFiles([])
      prevMentionQueryRef.current = null
      return
    }
    prevMentionQueryRef.current = mentionQuery
    const timer = window.setTimeout(() => {
      void callRPC<GUIFilesSearchResponse>(projectId, 'gui.files.search', {
        workspaceId,
        query: mentionQuery,
        limit: 8,
      })
        .then((res) => {
          if (prevMentionQueryRef.current === mentionQuery) {
            setMentionFiles(res.files || [])
            setMentionCursor(0)
          }
        })
        .catch(() => {
          if (prevMentionQueryRef.current === mentionQuery) {
            setMentionFiles([])
          }
        })
    }, 90)
    return () => window.clearTimeout(timer)
  }, [mentionQuery, projectId, workspaceId])

  const acItems = useMemo<AutocompleteItem[]>(() => {
    if (mentionQuery === null) return []
    const q = mentionQuery.toLowerCase()
    const memberHits: AutocompleteItem[] = ['all', ...members.map((m) => m.alias)]
      .filter((a) => a.toLowerCase().includes(q))
      .map((a) => ({
        kind: 'member',
        value: a,
        label: `@${a}`,
        sub: a === 'all' ? 'Everyone' : members.find((m) => m.alias === a)?.displayName,
      }))
    const fileHits: AutocompleteItem[] = mentionFiles.map((f) => ({
      kind: 'file',
      value: f,
      label: f,
    }))
    return [...memberHits, ...fileHits]
  }, [mentionQuery, members, mentionFiles])

  useEffect(() => {
    const el = acItemRefs.current[mentionCursor]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [mentionCursor])

  const acceptAutocomplete = (item: AutocompleteItem) => {
    const range = mentionRange
    setDraft((prev) => {
      if (!range) return prev
      return `${prev.slice(0, range.start)}@${item.value} ${prev.slice(range.end)}`
    })
    const nextPos = (range?.start ?? 0) + item.value.length + 2
    setMentionRange(null)
    setMentionFiles([])
    setMentionCursor(0)
    window.setTimeout(() => {
      const el = textareaRef.current
      if (el) {
        el.focus()
        el.setSelectionRange?.(nextPos, nextPos)
      }
    }, 0)
  }

  const toggleTarget = (alias: string) => {
    if (alias === 'all') {
      onChangeTargets(selectedTargets.includes('all') ? [] : ['all'])
      return
    }
    const withoutAll = selectedTargets.filter((t) => t !== 'all')
    if (withoutAll.includes(alias)) {
      onChangeTargets(withoutAll.filter((t) => t !== alias))
    } else {
      onChangeTargets([...withoutAll, alias])
    }
  }

  const memberOptions: PopoverOption[] = members.map((m) => ({
    value: m.alias,
    label: `@${m.alias}`,
    description: m.effectiveModel || m.displayName,
  }))

  const canSubmit =
    mode === 'critique' || mode === 'summarize'
      ? !sending && members.length > 0
      : !sending && Boolean(draft.trim())

  const submitLabel =
    mode === 'council'
      ? 'Run Council'
      : mode === 'critique'
        ? 'Run Critique'
        : mode === 'summarize'
          ? 'Synthesize'
          : mode === 'discuss'
            ? 'Discuss'
            : 'Send'

  const triggerSubmit = () => {
    if (!canSubmit) return
    void onSubmit({
      mode,
      body: draft,
      targets: selectedTargets,
      chair: chair || undefined,
      anonymous,
      summarizer: summarizer || undefined,
    })
  }

  const placeholder =
    mode === 'council'
      ? 'Describe the question or code review topic for blind council...'
      : mode === 'discuss'
        ? 'Start an open multi-agent discussion...'
        : mode === 'critique'
          ? 'Optional focus note (triggers anonymous peer critique on latest round)...'
          : mode === 'summarize'
            ? 'Optional synthesis instructions...'
            : 'Ask selected members, cite @file:L1-L2, or type /council...'

  return (
    <div
      className="px-3 py-2.5 shrink-0 relative flex flex-col gap-1.5"
      style={{ background: 'var(--surface)', borderTop: '1px solid var(--border)' }}
      onDragOver={(e) => {
        if (e.dataTransfer.types.includes('application/x-dodo-file')) {
          e.preventDefault()
          setDragOver(true)
        }
      }}
      onDragLeave={() => setDragOver(false)}
      onDrop={(e) => {
        setDragOver(false)
        const file = e.dataTransfer.getData('application/x-dodo-file')
        if (file) {
          e.preventDefault()
          setDraft((prev) => (prev ? `${prev.trimEnd()} @${file} ` : `@${file} `))
          textareaRef.current?.focus()
        }
      }}
    >
      {/* Visual Action Mode Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="dodo-segmented" role="tablist" aria-label="Group composer mode">
          {MODE_META.map((m) => (
            <button
              key={m.id}
              type="button"
              role="tab"
              aria-selected={mode === m.id}
              onClick={() => {
                onChangeMode(m.id)
                textareaRef.current?.focus()
              }}
              className={`dodo-segmented-item cursor-pointer ${mode === m.id ? 'dodo-segmented-active' : ''}`}
            >
              {m.icon}
              <span>{m.label}</span>
            </button>
          ))}
        </div>

        {replyToCode && (
          <span
            className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10.5px] font-mono-code font-medium"
            style={{ background: 'var(--selection)', color: 'var(--accent)', border: '1px solid color-mix(in srgb, var(--accent) 35%, transparent)' }}
          >
            <span>Replying #{replyToCode}</span>
            <button type="button" onClick={onClearReply} className="cursor-pointer hover:opacity-80">
              <X size={10} />
            </button>
          </span>
        )}
      </div>

      {/* Mode-specific Visual Target / Orchestration Row */}
      {(mode === 'ask' || mode === 'council' || mode === 'critique') && members.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
          <span className="text-[10.5px] font-medium mr-0.5" style={{ color: 'var(--muted)' }}>
            {mode === 'council' ? 'Reviewers:' : mode === 'critique' ? 'Targets:' : 'To:'}
          </span>
          {mode === 'ask' && (
            <button
              type="button"
              onClick={() => toggleTarget('all')}
              className="h-5 px-2 rounded-full font-mono-code text-[10.5px] font-medium cursor-pointer transition-colors"
              style={{
                background: selectedTargets.includes('all') ? 'var(--accent)' : 'var(--raised)',
                color: selectedTargets.includes('all') ? 'var(--on-accent)' : 'var(--muted)',
                border: `1px solid ${selectedTargets.includes('all') ? 'var(--accent)' : 'var(--border)'}`,
              }}
            >
              @all
            </button>
          )}
          {members.map((m) => {
            const active = selectedTargets.includes(m.alias)
            return (
              <button
                key={m.id}
                type="button"
                onClick={() => toggleTarget(m.alias)}
                className="h-5 px-2 rounded-full font-mono-code text-[10.5px] inline-flex items-center gap-1 cursor-pointer transition-colors"
                style={{
                  background: active ? 'color-mix(in srgb, var(--accent) 18%, var(--surface))' : 'var(--raised)',
                  color: active ? 'var(--accent)' : 'var(--fg)',
                  border: `1px solid ${active ? 'var(--accent)' : 'var(--border)'}`,
                }}
              >
                <span className="w-1.5 h-1.5 rounded-full" style={{ background: memberStatusColor(m.status) }} />
                <span>@{m.alias}</span>
              </button>
            )
          })}

          {mode === 'council' && (
            <div className="ml-auto flex items-center gap-2">
              <span className="text-[10.5px]" style={{ color: 'var(--muted)' }}>Chair:</span>
              <PopoverSelect
                value={chair}
                options={memberOptions}
                onChange={setChair}
                placement="top"
                align="right"
                compact
                ariaLabel="Council chair"
                placeholder="Chair"
              />
              <label className="inline-flex items-center gap-1.5 text-[10.5px] cursor-pointer" style={{ color: 'var(--muted)' }}>
                <span>Blind</span>
                <ToggleSwitch ariaLabel="Anonymous council" checked={anonymous} onChange={setAnonymous} />
              </label>
            </div>
          )}

          {mode === 'critique' && (
            <label className="ml-auto inline-flex items-center gap-1.5 text-[10.5px] cursor-pointer" style={{ color: 'var(--muted)' }}>
              <span>Anonymous</span>
              <ToggleSwitch ariaLabel="Anonymous critique" checked={anonymous} onChange={setAnonymous} />
            </label>
          )}
        </div>
      )}

      {mode === 'summarize' && members.length > 0 && (
        <div className="flex items-center gap-2 text-[11px]">
          <span className="text-[10.5px]" style={{ color: 'var(--muted)' }}>Synthesizer:</span>
          <PopoverSelect
            value={summarizer}
            options={memberOptions}
            onChange={setSummarizer}
            placement="top"
            compact
            ariaLabel="Summarizer agent"
            placeholder="Select member"
          />
          <span className="text-[10.5px]" style={{ color: 'var(--disabled)' }}>
            Produces a structured consensus summary of the latest round
          </span>
        </div>
      )}

      {mode === 'discuss' && (
        <div className="text-[10.5px]" style={{ color: 'var(--muted)' }}>
          Open discussion: dispatches all active members to weigh in and cross-reply within loop guard bounds.
        </div>
      )}

      {mode === 'ask' && requireMention && selectedTargets.length === 0 && !/@[a-z0-9_-]+/i.test(draft) && (
        <div className="text-[10.5px]" style={{ color: 'var(--disabled)' }}>
          Tip: Select target chips above or type <span className="font-mono-code">@alias</span> to dispatch members (mention-gated room).
        </div>
      )}

      {/* Unified @member + @file Autocomplete Popover */}
      {acItems.length > 0 && (
        <div
          className="dodo-context-menu absolute bottom-full left-3 mb-1.5 w-72 max-h-60 overflow-y-auto p-1 z-30"
          role="listbox"
        >
          {acItems.some((x) => x.kind === 'member') && (
            <div className="px-2 pt-1 pb-0.5 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
              Members
            </div>
          )}
          {acItems.map((item, idx) => {
            const showFileHeader =
              item.kind === 'file' && (idx === 0 || acItems[idx - 1].kind !== 'file')
            const active = idx === mentionCursor
            return (
              <React.Fragment key={`${item.kind}-${item.value}`}>
                {showFileHeader && (
                  <div className="px-2 pt-1.5 pb-0.5 text-[9.5px] uppercase tracking-wider font-semibold flex items-center gap-1" style={{ color: 'var(--muted)' }}>
                    <FileCode2 size={10} />
                    <span>Files</span>
                  </div>
                )}
                <button
                  ref={(el) => {
                    acItemRefs.current[idx] = el
                  }}
                  type="button"
                  role="option"
                  aria-selected={active}
                  onMouseEnter={() => setMentionCursor(idx)}
                  onClick={() => acceptAutocomplete(item)}
                  className="w-full text-left px-2 py-1 rounded-[6px] text-[11.5px] font-mono-code flex items-center justify-between gap-2 cursor-pointer"
                  style={{ background: active ? 'var(--selection)' : undefined }}
                >
                  <span className="flex items-center gap-1.5 min-w-0">
                    {item.kind === 'file' && <FileTypeIcon name={item.value} size={12} />}
                    <span className="truncate">{item.label}</span>
                  </span>
                  {item.sub && (
                    <span className="text-[10px] font-sans shrink-0 truncate max-w-[100px]" style={{ color: 'var(--muted)' }}>
                      {item.sub}
                    </span>
                  )}
                </button>
              </React.Fragment>
            )
          })}
        </div>
      )}

      {/* Composer Box */}
      <div
        className="dodo-glass-composer p-2 flex items-end gap-2"
        style={dragOver ? { borderColor: 'var(--accent)', boxShadow: '0 0 0 2px color-mix(in srgb, var(--accent) 22%, transparent)' } : undefined}
      >
        <textarea
          ref={textareaRef}
          value={draft}
          onChange={(e) => {
            const val = e.target.value
            const cursor = e.target.selectionStart ?? val.length
            setDraft(val)
            const before = val.slice(0, cursor)
            const m = /(?:^|\s)@([^\s@]*)$/.exec(before)
            if (m) {
              const token = m[1]
              setMentionRange({ start: cursor - token.length - 1, end: cursor, query: token })
            } else {
              setMentionRange(null)
            }
          }}
          onKeyDown={(e) => {
            if (isIMEComposing(e)) return
            if (acItems.length > 0) {
              if (e.key === 'ArrowDown') {
                e.preventDefault()
                setMentionCursor((i) => (i + 1) % acItems.length)
                return
              }
              if (e.key === 'ArrowUp') {
                e.preventDefault()
                setMentionCursor((i) => (i - 1 + acItems.length) % acItems.length)
                return
              }
              if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
                e.preventDefault()
                acceptAutocomplete(acItems[mentionCursor] || acItems[0])
                return
              }
              if (e.key === 'Escape') {
                e.preventDefault()
                e.stopPropagation()
                setMentionRange(null)
                return
              }
            }
            if (e.key === 'Enter' && !e.shiftKey) {
              e.preventDefault()
              triggerSubmit()
            } else if (e.key === 'Escape' && mentionRange) {
              e.preventDefault()
              e.stopPropagation()
              setMentionRange(null)
            }
          }}
          rows={2}
          placeholder={placeholder}
          className="flex-1 bg-transparent outline-none resize-none text-[var(--ui-fs)]"
          style={{ color: 'var(--fg)' }}
        />
        <button
          type="button"
          disabled={!canSubmit}
          onClick={triggerSubmit}
          className="h-7 px-3 rounded-full text-[11.5px] font-semibold inline-flex items-center gap-1.5 shrink-0 disabled:opacity-45 disabled:cursor-not-allowed cursor-pointer"
          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
        >
          <Send size={11.5} />
          <span>{submitLabel}</span>
        </button>
      </div>
    </div>
  )
}
