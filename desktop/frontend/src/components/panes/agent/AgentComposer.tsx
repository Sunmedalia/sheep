import React, { useEffect, useMemo, useRef, useState } from 'react'
import { AtSign, ImagePlus, ListPlus, Send, Slash, Square, Upload, X } from 'lucide-react'
import { callRPC } from '../../../api/client'
import type {
  GUIAvailableModel,
  GUIFilesSearchResponse,
  GUIImageAttachment,
  GUISlashCommandDTO,
} from '../../../api/types'
import { fuzzyMatch, highlightMatches } from '../../../utils/fuzzyMatch'
import { isIMEComposing } from '../../../utils/ime'
import { FileTypeIcon } from '../../shared/FileTypeIcon'
import { PopoverSelect, type PopoverOption } from '../../shared/PopoverSelect'
import { ContextRing } from './ContextRing'

export interface LongPaste {
  id: string
  text: string
  lines: number
}

interface AgentComposerProps {
  projectId: string
  workspaceId: number
  prompt: string
  setPrompt: React.Dispatch<React.SetStateAction<string>>
  images: GUIImageAttachment[]
  setImages: React.Dispatch<React.SetStateAction<GUIImageAttachment[]>>
  pastes: LongPaste[]
  setPastes: React.Dispatch<React.SetStateAction<LongPaste[]>>
  queued: string[]
  turnActive: boolean
  availableModels: GUIAvailableModel[]
  providerId?: string
  model?: string
  mode: string
  effort: string
  onChangeModel: (providerId: string, model: string) => void
  onChangeMode: (mode: string) => void
  onChangeEffort: (effort: string) => void
  onSubmit: (queue?: boolean) => void
  onCancel: () => void
  onCompact: () => void
  slashCommands: GUISlashCommandDTO[]
  ctxPct: number
  ctxUsed: number
  ctxWindow: number
  cachePct: number
  costUsd?: number
  hasPricing?: boolean
  speedTps?: number
  stateLabel: string
  textareaRef: React.RefObject<HTMLTextAreaElement | null>
}

export const AgentComposer: React.FC<AgentComposerProps> = ({
  projectId,
  workspaceId,
  prompt,
  setPrompt,
  images,
  setImages,
  pastes,
  setPastes,
  queued,
  turnActive,
  availableModels,
  providerId,
  model,
  mode,
  effort,
  onChangeModel,
  onChangeMode,
  onChangeEffort,
  onSubmit,
  onCancel,
  onCompact,
  slashCommands,
  ctxPct,
  ctxUsed,
  ctxWindow,
  cachePct,
  costUsd,
  hasPricing,
  speedTps,
  stateLabel,
  textareaRef,
}) => {
  const [editingPaste, setEditingPaste] = useState<string | null>(null)
  const [slashCursor, setSlashCursor] = useState(0)
  const [mentionFiles, setMentionFiles] = useState<string[]>([])
  const [mentionCursor, setMentionCursor] = useState(0)
  const [dragOver, setDragOver] = useState(false)
  const prevMentionQueryRef = useRef<string | null>(null)
  const slashItemRefs = useRef<Array<HTMLButtonElement | null>>([])
  const mentionItemRefs = useRef<Array<HTMLButtonElement | null>>([])

  // Auto-grow textarea between 44px and 180px.
  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.max(44, Math.min(180, el.scrollHeight))}px`
  }, [prompt, textareaRef])

  // Slash command autocomplete (exact trigger: leading /token) with fuzzy ranking
  const slashToken = /^\/([^\s\n]*)$/.exec(prompt)
  const slashMatches = useMemo(() => {
    if (!slashToken) return []
    const q = slashToken[1]
    if (!q) {
      return slashCommands.slice(0, 16).map((cmd) => ({ cmd, matches: [] as number[] }))
    }
    return slashCommands
      .map((cmd) => {
        const nameRes = fuzzyMatch(q, cmd.name.slice(1)) || fuzzyMatch(q, cmd.name)
        const descRes = cmd.description ? fuzzyMatch(q, cmd.description) : null
        const best = Math.max(nameRes?.score ?? -1, (descRes?.score ?? -1) * 0.5)
        if (best < 0) return null
        return { cmd, matches: nameRes?.matches ?? [], score: best }
      })
      .filter((x): x is { cmd: GUISlashCommandDTO; matches: number[]; score: number } => x !== null)
      .sort((a, b) => b.score - a.score)
      .slice(0, 16)
  }, [slashToken?.[1], slashCommands])

  useEffect(() => {
    const el = slashItemRefs.current[slashCursor]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [slashCursor])

  useEffect(() => {
    const el = mentionItemRefs.current[mentionCursor]
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ block: 'nearest' })
    }
  }, [mentionCursor])

  // @file mention autocomplete (active anywhere at end of current text)
  const mentionMatch = !slashToken ? /(?:^|\s)@([^\s@]*)$/.exec(prompt) : null
  const mentionQuery = mentionMatch ? mentionMatch[1] : null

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
        limit: 10,
      })
        .then((res) => {
          if (prevMentionQueryRef.current === mentionQuery) {
            setMentionFiles(res.files || [])
            setMentionCursor(0)
          }
        })
        .catch(() => setMentionFiles([]))
    }, 90)
    return () => window.clearTimeout(timer)
  }, [mentionQuery, projectId, workspaceId])

  const acceptMention = (relPath: string) => {
    setPrompt((prev) => prev.replace(/@([^\s@]*)$/, `@${relPath} `))
    setMentionFiles([])
    setMentionCursor(0)
    textareaRef.current?.focus()
  }

  const readImageFile = (file: File) => {
    if (!file.type.startsWith('image/')) return
    const reader = new FileReader()
    reader.onload = () => {
      const result = String(reader.result || '')
      const comma = result.indexOf(',')
      const data = comma >= 0 ? result.slice(comma + 1) : result
      setImages((prev) => [...prev, { label: file.name || 'image', mimeType: file.type, data }])
    }
    reader.readAsDataURL(file)
  }

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const files = Array.from(e.clipboardData.files || [])
    const imgFiles = files.filter((f) => f.type.startsWith('image/'))
    if (imgFiles.length > 0) {
      e.preventDefault()
      imgFiles.forEach(readImageFile)
      return
    }
    const text = e.clipboardData.getData('text/plain')
    const lines = text.split('\n').length
    if (lines > 6 || text.length > 600) {
      e.preventDefault()
      setPastes((prev) => [
        ...prev,
        { id: `p-${Date.now()}-${Math.random().toString(36).slice(2, 5)}`, text, lines },
      ])
    }
  }

  const handleDrop = (e: React.DragEvent) => {
    setDragOver(false)
    const dodoFile = e.dataTransfer.getData('application/x-dodo-file')
    if (dodoFile) {
      e.preventDefault()
      setPrompt((prev) => (prev ? `${prev.trimEnd()} @${dodoFile} ` : `@${dodoFile} `))
      textareaRef.current?.focus()
      return
    }
    const files = Array.from(e.dataTransfer.files || []).filter((f) => f.type.startsWith('image/'))
    if (files.length > 0) {
      e.preventDefault()
      files.forEach(readImageFile)
    }
  }

  const modelOptions: PopoverOption[] = availableModels.map((m) => ({
    value: `${m.providerId}/${m.model}`,
    label: m.label || m.model,
    group: m.providerId,
    description: m.model,
  }))
  const currentModelValue = providerId && model ? `${providerId}/${model}` : ''
  if (model && !modelOptions.some((o) => o.value === currentModelValue)) {
    modelOptions.unshift({ value: currentModelValue, label: model, group: providerId || 'Active' })
  }

  const modeTone: PopoverOption['tone'] =
    mode === 'bypass' ? 'danger' : mode === 'plan' ? 'info' : mode === 'ask' ? 'warning' : 'success'

  const modeOptions: PopoverOption[] = [
    { value: 'auto', label: 'Auto', description: 'Run safe actions automatically', tone: 'success' },
    { value: 'plan', label: 'Plan', description: 'Design before editing files', tone: 'info' },
    { value: 'ask', label: 'Ask', description: 'Confirm every tool action', tone: 'warning' },
    { value: 'bypass', label: 'Bypass', description: 'Skip all approval prompts', tone: 'danger' },
  ]

  const effortOptions: PopoverOption[] = [
    { value: '', label: 'Default', description: 'Model default reasoning' },
    { value: 'off', label: 'Off' },
    { value: 'low', label: 'Low' },
    { value: 'medium', label: 'Medium' },
    { value: 'high', label: 'High' },
    { value: 'max', label: 'Max' },
  ]

  return (
    <div className="mx-3 mb-2.5 pt-1 shrink-0" style={{ background: 'transparent' }}>
      <div className="max-w-[960px] w-full mx-auto">
        {queued.length > 0 && (
          <div
            className="mb-1.5 px-2.5 py-1.5 rounded-[8px] text-[11px] flex items-center gap-2"
            style={{ background: 'var(--raised)', color: 'var(--muted)', border: '1px solid var(--border)' }}
          >
            <span className="font-semibold shrink-0" style={{ color: 'var(--accent)' }}>
              Queued ({queued.length}):
            </span>
            <span className="truncate">{queued[0]}</span>
          </div>
        )}

        {(pastes.length > 0 || images.length > 0) && (
          <div className="mb-1.5 flex flex-wrap gap-1.5">
            {pastes.map((ps) => (
              <div
                key={ps.id}
                className="inline-flex items-center gap-1.5 px-2 py-1 rounded-[7px] text-[11px] font-mono-code"
                style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
              >
                <button
                  type="button"
                  onClick={() => setEditingPaste(editingPaste === ps.id ? null : ps.id)}
                  className="hover:underline"
                >
                  Pasted {ps.lines} lines
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setPastes((prev) => prev.filter((x) => x.id !== ps.id))
                    setEditingPaste((prev) => (prev === ps.id ? null : prev))
                  }}
                >
                  <X size={11} />
                </button>
              </div>
            ))}
            {images.map((im, idx) => (
              <div
                key={idx}
                className="inline-flex items-center gap-1.5 px-1.5 py-1 rounded-[7px] text-[11px]"
                style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
              >
                <img
                  src={`data:${im.mimeType};base64,${im.data}`}
                  alt={im.label || 'attachment'}
                  className="w-6 h-6 object-cover rounded"
                />
                <span className="max-w-[100px] truncate">{im.label || 'image'}</span>
                <button type="button" onClick={() => setImages((prev) => prev.filter((_, i) => i !== idx))}>
                  <X size={11} />
                </button>
              </div>
            ))}
          </div>
        )}

        {editingPaste && (
          <textarea
            value={pastes.find((p) => p.id === editingPaste)?.text || ''}
            onChange={(e) => {
              const val = e.target.value
              setPastes((prev) =>
                prev.map((p) => (p.id === editingPaste ? { ...p, text: val, lines: val.split('\n').length } : p)),
              )
            }}
            rows={5}
            className="w-full mb-1.5 p-2 rounded-[var(--radius-sm)] text-[11.5px] font-mono-code outline-none resize-y"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
          />
        )}

        <div
          className="relative"
          onDragOver={(e) => {
            e.preventDefault()
            setDragOver(true)
          }}
          onDragLeave={() => setDragOver(false)}
          onDrop={handleDrop}
        >
          {/* Slash Command Autocomplete */}
          {slashMatches.length > 0 && (
            <div
              data-testid="slash-autocomplete"
              className="dodo-context-menu absolute bottom-full left-0 right-0 mb-1.5 max-h-60 overflow-y-auto p-1.5 z-30"
            >
              <div className="px-2.5 pb-1 text-[9.5px] uppercase tracking-wider font-semibold flex items-center justify-between" style={{ color: 'var(--muted)' }}>
                <span>Slash Commands</span>
                <span className="font-mono-code opacity-75">↑↓ · Tab/↵</span>
              </div>
              {slashMatches.map(({ cmd, matches }, idx) => {
                const nameBody = cmd.name.startsWith('/') ? cmd.name.slice(1) : cmd.name
                return (
                  <button
                    key={cmd.name}
                    ref={(el) => {
                      slashItemRefs.current[idx] = el
                    }}
                    type="button"
                    onMouseEnter={() => setSlashCursor(idx)}
                    onClick={() => {
                      setPrompt(`${cmd.name} `)
                      setSlashCursor(0)
                      textareaRef.current?.focus()
                    }}
                    className="w-full px-2.5 py-1.5 rounded-[6px] text-left flex items-center justify-between gap-2 text-[11.5px] cursor-pointer"
                    style={{ background: idx === slashCursor ? 'var(--selection)' : 'transparent' }}
                  >
                    <span className="font-mono-code font-semibold shrink-0" style={{ color: 'var(--accent)' }}>
                      /{highlightMatches(nameBody, matches).map((p, i) =>
                        p.hit ? (
                          <span key={i} style={{ textDecoration: 'underline', textUnderlineOffset: 2 }}>
                            {p.text}
                          </span>
                        ) : (
                          <span key={i}>{p.text}</span>
                        ),
                      )}
                    </span>
                    <span className="text-[10.5px] truncate" style={{ color: 'var(--muted)' }}>
                      {cmd.description}
                    </span>
                  </button>
                )
              })}
            </div>
          )}

          {/* @ File Mention Autocomplete */}
          {mentionFiles.length > 0 && (
            <div
              data-testid="mention-autocomplete"
              className="dodo-context-menu absolute bottom-full left-0 right-0 mb-1.5 max-h-52 overflow-y-auto p-1 z-30"
            >
              <div className="px-2.5 py-1 text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                Mention file
              </div>
              {mentionFiles.map((relPath, idx) => (
                <button
                  key={relPath}
                  ref={(el) => {
                    mentionItemRefs.current[idx] = el
                  }}
                  type="button"
                  onMouseEnter={() => setMentionCursor(idx)}
                  onClick={() => acceptMention(relPath)}
                  className="w-full px-2.5 py-1.5 rounded-[6px] text-left flex items-center gap-2 text-[11.5px] font-mono-code"
                  style={{ background: idx === mentionCursor ? 'var(--selection)' : 'transparent' }}
                >
                  <FileTypeIcon name={relPath} size={12} />
                  <span className="truncate">{relPath}</span>
                </button>
              ))}
            </div>
          )}

          <div
            className="dodo-glass-composer relative p-2.5 flex flex-col gap-2"
            style={dragOver ? { borderColor: 'var(--accent)', boxShadow: '0 0 0 3px color-mix(in srgb, var(--accent) 22%, transparent)' } : undefined}
          >
            {dragOver && (
              <div
                className="pointer-events-none absolute inset-1 z-20 rounded-[12px] border-2 border-dashed flex items-center justify-center gap-2 text-[12px] font-semibold"
                style={{
                  borderColor: 'var(--accent)',
                  background: 'color-mix(in srgb, var(--accent) 10%, var(--surface))',
                  color: 'var(--accent)',
                }}
              >
                <Upload size={14} />
                <span>Drop files or images to attach</span>
              </div>
            )}
            <textarea
              ref={textareaRef}
              value={prompt}
              onChange={(e) => {
                setPrompt(e.target.value)
                setSlashCursor(0)
              }}
              onPaste={handlePaste}
              onKeyDown={(e) => {
                if (isIMEComposing(e)) return
                if (slashMatches.length > 0) {
                  if (e.key === 'ArrowDown') {
                    e.preventDefault()
                    setSlashCursor((c) => Math.min(slashMatches.length - 1, c + 1))
                    return
                  }
                  if (e.key === 'ArrowUp') {
                    e.preventDefault()
                    setSlashCursor((c) => Math.max(0, c - 1))
                    return
                  }
                  if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
                    const picked = slashMatches[slashCursor]?.cmd || slashMatches[0]?.cmd
                    if (
                      e.key === 'Enter' &&
                      picked &&
                      picked.name.toLowerCase() === prompt.trim().toLowerCase()
                    ) {
                      e.preventDefault()
                      onSubmit(false)
                      return
                    }
                    e.preventDefault()
                    if (picked) setPrompt(`${picked.name} `)
                    return
                  }
                  if (e.key === 'Escape') {
                    e.preventDefault()
                    e.stopPropagation()
                    setPrompt('')
                    return
                  }
                }
                if (mentionFiles.length > 0) {
                  if (e.key === 'ArrowDown') {
                    e.preventDefault()
                    setMentionCursor((c) => Math.min(mentionFiles.length - 1, c + 1))
                    return
                  }
                  if (e.key === 'ArrowUp') {
                    e.preventDefault()
                    setMentionCursor((c) => Math.max(0, c - 1))
                    return
                  }
                  if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) {
                    e.preventDefault()
                    acceptMention(mentionFiles[mentionCursor] || mentionFiles[0])
                    return
                  }
                  if (e.key === 'Escape') {
                    e.preventDefault()
                    e.stopPropagation()
                    setMentionFiles([])
                    return
                  }
                }
                if (e.key === 'Enter' && !e.shiftKey) {
                  e.preventDefault()
                  onSubmit(false)
                } else if (e.key === 'g' && e.ctrlKey) {
                  e.preventDefault()
                  onSubmit(true)
                }
              }}
              rows={2}
              placeholder="Ask Sheep... (@ files · / commands · Enter send · Shift+Enter newline)"
              className="w-full bg-transparent outline-none resize-none text-[var(--ui-fs)] px-0.5 leading-relaxed"
              style={{ color: 'var(--fg)', minHeight: 44, maxHeight: 180 }}
            />

            {/* Integrated Compact Controls Bar */}
            <div className="flex items-center justify-between gap-2 flex-wrap">
              <div className="flex items-center gap-1.5 flex-wrap">
                <PopoverSelect
                  compact
                  placement="top"
                  value={currentModelValue}
                  options={modelOptions}
                  placeholder={model || 'Model'}
                  ariaLabel="Select model"
                  maxWidth={190}
                  onChange={(val) => {
                    const slash = val.indexOf('/')
                    if (slash > 0) onChangeModel(val.slice(0, slash), val.slice(slash + 1))
                  }}
                />
                <PopoverSelect
                  compact
                  placement="top"
                  searchable={false}
                  value={mode}
                  options={modeOptions}
                  tone={modeTone}
                  ariaLabel="Select mode"
                  maxWidth={100}
                  onChange={onChangeMode}
                />
                <PopoverSelect
                  compact
                  placement="top"
                  searchable={false}
                  value={effort}
                  options={effortOptions}
                  placeholder="Effort"
                  ariaLabel="Reasoning effort"
                  title="Reasoning Effort"
                  maxWidth={100}
                  onChange={onChangeEffort}
                />
                <button
                  type="button"
                  title="Slash commands (/)"
                  aria-label="Slash commands"
                  onClick={() => {
                    setPrompt((prev) => (prev.startsWith('/') ? prev : '/'))
                    textareaRef.current?.focus()
                  }}
                  className="h-6 w-6 flex items-center justify-center rounded-full hover:bg-[var(--raised)] cursor-pointer"
                  style={{ color: 'var(--muted)' }}
                >
                  <Slash size={12} />
                </button>
                <button
                  type="button"
                  title="Mention file (@)"
                  onClick={() => {
                    setPrompt((prev) => (prev && !prev.endsWith(' ') ? `${prev} @` : `${prev}@`))
                    textareaRef.current?.focus()
                  }}
                  className="h-6 w-6 flex items-center justify-center rounded-full hover:bg-[var(--raised)]"
                  style={{ color: 'var(--muted)' }}
                >
                  <AtSign size={13} />
                </button>
                <label
                  title="Attach image"
                  className="h-6 w-6 flex items-center justify-center rounded-full cursor-pointer hover:bg-[var(--raised)]"
                  style={{ color: 'var(--muted)' }}
                >
                  <ImagePlus size={13} />
                  <input
                    type="file"
                    accept="image/*"
                    multiple
                    hidden
                    onChange={(e) => {
                      Array.from(e.target.files || []).forEach(readImageFile)
                      e.target.value = ''
                    }}
                  />
                </label>
              </div>

              <div className="flex items-center gap-1.5 shrink-0">
                {speedTps && speedTps > 0 ? (
                  <span className="hidden sm:inline text-[10.5px] font-mono-code tabular-nums mr-0.5" style={{ color: 'var(--muted)' }}>
                    {speedTps.toFixed(0)} t/s
                  </span>
                ) : null}
                <ContextRing
                  ctxPct={ctxPct}
                  ctxUsed={ctxUsed}
                  ctxWindow={ctxWindow}
                  cachePct={cachePct}
                  costUsd={costUsd}
                  hasPricing={hasPricing}
                  speedTps={speedTps}
                  stateLabel={stateLabel}
                  onCompact={onCompact}
                />
                {turnActive && (
                  <>
                    <button
                      type="button"
                      onClick={() => onSubmit(true)}
                      title="Queue follow-up (Ctrl+G)"
                      className="h-7 px-2.5 rounded-full text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)]"
                      style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    >
                      <ListPlus size={12} />
                      <span>Queue</span>
                    </button>
                    <button
                      type="button"
                      onClick={onCancel}
                      className="h-7 px-2.5 rounded-full text-[11px] font-semibold inline-flex items-center gap-1"
                      style={{ background: 'color-mix(in srgb, var(--danger) 16%, transparent)', color: 'var(--danger)' }}
                    >
                      <Square size={10} />
                      <span>Stop</span>
                    </button>
                  </>
                )}
                <button
                  type="button"
                  disabled={!prompt.trim() && pastes.length === 0 && images.length === 0}
                  onClick={() => onSubmit(false)}
                  className="h-7 px-3.5 rounded-full inline-flex items-center gap-1.5 text-[11.5px] font-semibold shrink-0 transition-all hover:scale-[1.02] disabled:opacity-45 disabled:hover:scale-100 disabled:cursor-not-allowed cursor-pointer"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  <Send size={12} />
                  <span>Send</span>
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
