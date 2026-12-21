import React, { useEffect, useMemo, useState } from 'react'
import { FileCode2, Send, X } from 'lucide-react'
import { callRPC } from '../../../api/client'
import type { GUIFilesSearchResponse, GUISnapshotResponse } from '../../../api/types'
import { isIMEComposing } from '../../../utils/ime'
import { PopoverSelect, type PopoverOption } from '../../shared/PopoverSelect'
import { VALID_COMPOSE_KINDS } from './inboxUtils'

interface InboxComposeModalProps {
  open: boolean
  projectId: string
  workspaceId: number
  snapshot: GUISnapshotResponse | null
  onClose: () => void
  onSend: (payload: {
    to: string
    kind: string
    title: string
    body: string
    filePath?: string
  }) => Promise<void>
}

export const InboxComposeModal: React.FC<InboxComposeModalProps> = ({
  open,
  projectId,
  workspaceId,
  snapshot,
  onClose,
  onSend,
}) => {
  const [recipient, setRecipient] = useState('*')
  const [customRecipientMode, setCustomRecipientMode] = useState(false)
  const [customRecipient, setCustomRecipient] = useState('')
  const [kind, setKind] = useState<string>('message')
  const [title, setTitle] = useState('')
  const [body, setBody] = useState('')
  const [filePath, setFilePath] = useState('')
  const [fileMatches, setFileMatches] = useState<string[]>([])
  const [sending, setSending] = useState(false)

  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        onClose()
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [open, onClose])

  useEffect(() => {
    if (!open || !projectId || !filePath.trim()) {
      setFileMatches([])
      return
    }
    const q = filePath.trim()
    const timer = window.setTimeout(() => {
      void callRPC<GUIFilesSearchResponse>(projectId, 'gui.files.search', {
        workspaceId,
        query: q,
        limit: 6,
      })
        .then((res) => setFileMatches(res.files || []))
        .catch(() => setFileMatches([]))
    }, 100)
    return () => window.clearTimeout(timer)
  }, [open, projectId, workspaceId, filePath])

  const recipientOptions = useMemo<PopoverOption[]>(() => {
    const opts: PopoverOption[] = [
      { value: '*', label: 'Broadcast (*)', group: 'General', description: 'Deliver to all listeners' },
      { value: 'dodo', label: 'Native Sheep (dodo)', group: 'General', description: 'Built-in Sheep agent mailbox' },
    ]
    const seenAgents = new Set<string>(['dodo'])
    for (const ws of snapshot?.workspaces || []) {
      for (const tab of ws.tabs) {
        for (const p of tab.panes) {
          if (p.kind === 'agent' || p.externalAgent || p.agentName) {
            opts.push({
              value: p.ref,
              label: `${p.agentName || p.externalAgent || p.title} (${p.ref})`,
              group: ws.title,
              description: p.model || p.kind,
              badge: p.running ? 'live' : undefined,
            })
          }
          const ext = (p.externalAgent || p.agentId || '').toLowerCase()
          if (ext && !seenAgents.has(ext) && ext !== 'native') {
            seenAgents.add(ext)
            opts.push({
              value: ext,
              label: `All ${ext} panes`,
              group: 'Harness Channels',
            })
          }
        }
      }
    }
    return opts
  }, [snapshot])

  if (!open) return null

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    const to = (customRecipientMode ? customRecipient.trim() : recipient) || '*'
    if (!title.trim() && !body.trim()) return
    setSending(true)
    try {
      await onSend({
        to,
        kind,
        title: title.trim() || body.trim().slice(0, 80),
        body: body.trim(),
        filePath: filePath.trim() || undefined,
      })
      setTitle('')
      setBody('')
      setFilePath('')
      setFileMatches([])
      setCustomRecipient('')
      onClose()
    } finally {
      setSending(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[4px]" onClick={onClose} />
      <form
        onSubmit={(e) => void submit(e)}
        data-testid="inbox-compose-modal"
        className="dodo-glass-sheet relative w-full max-w-lg p-5 flex flex-col gap-3"
      >
        <div className="flex items-center justify-between">
          <span className="font-semibold text-[15px]">New Inbox Message</span>
          <button
            type="button"
            onClick={onClose}
            className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <X size={15} />
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
          <div className="sm:col-span-2 flex flex-col gap-1">
            <div className="flex items-center justify-between text-[11px]" style={{ color: 'var(--muted)' }}>
              <span>Recipient</span>
              <button
                type="button"
                onClick={() => setCustomRecipientMode((v) => !v)}
                className="text-[10.5px] hover:underline cursor-pointer"
                style={{ color: 'var(--accent)' }}
              >
                {customRecipientMode ? 'Pick pane' : 'Custom address'}
              </button>
            </div>
            {customRecipientMode ? (
              <input
                value={customRecipient}
                onChange={(e) => setCustomRecipient(e.target.value)}
                placeholder="claude, codex, task:..., w1:t1:p2"
                className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[12px] font-mono-code outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
            ) : (
              <PopoverSelect
                value={recipient}
                options={recipientOptions}
                onChange={setRecipient}
                variant="field"
                searchable
                ariaLabel="Recipient"
                placeholder="Select recipient..."
              />
            )}
          </div>

          <div className="flex flex-col gap-1">
            <span className="text-[11px]" style={{ color: 'var(--muted)' }}>Kind</span>
            <PopoverSelect
              value={kind}
              options={VALID_COMPOSE_KINDS.map((k) => ({
                value: k.value,
                label: k.label,
                description: k.description,
              }))}
              onChange={setKind}
              variant="field"
              ariaLabel="Message kind"
            />
          </div>
        </div>

        <input
          value={title}
          onChange={(e) => setTitle(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && isIMEComposing(e)) e.preventDefault()
          }}
          placeholder="Subject / concise summary"
          className="h-9 px-3 rounded-[var(--radius-sm)] text-[12.5px] outline-none"
          style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
        />

        <textarea
          value={body}
          onChange={(e) => setBody(e.target.value)}
          onKeyDown={(e) => {
            if (isIMEComposing(e)) return
            if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
              e.preventDefault()
              void submit(e)
            }
          }}
          placeholder="Write context, instructions, or handoff notes... (Cmd/Ctrl+Enter to send)"
          rows={5}
          autoFocus
          className="p-3 rounded-[var(--radius-sm)] text-[12.5px] outline-none resize-none"
          style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
        />

        <div className="relative">
          <FileCode2 size={12} className="absolute left-2.5 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
          <input
            value={filePath}
            onChange={(e) => setFilePath(e.target.value)}
            placeholder="Optional linked file path (e.g. internal/auth.go)"
            className="w-full h-8 pl-7 pr-2.5 rounded-[var(--radius-sm)] text-[11.5px] font-mono-code outline-none"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
          {fileMatches.length > 0 && !fileMatches.includes(filePath) && (
            <div className="dodo-context-menu absolute left-0 right-0 bottom-full mb-1 p-1 max-h-36 overflow-y-auto z-20">
              {fileMatches.map((f) => (
                <button
                  key={f}
                  type="button"
                  onClick={() => {
                    setFilePath(f)
                    setFileMatches([])
                  }}
                  className="w-full text-left px-2 py-1 rounded text-[11px] font-mono-code hover:bg-[var(--selection)] cursor-pointer truncate"
                >
                  {f}
                </button>
              ))}
            </div>
          )}
        </div>

        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onClick={onClose}
            className="h-8 px-3 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)] cursor-pointer"
            style={{ border: '1px solid var(--border)' }}
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={sending || (!title.trim() && !body.trim())}
            className="h-8 px-4 rounded-[var(--radius-sm)] text-[12px] font-semibold inline-flex items-center gap-1.5 disabled:opacity-45 cursor-pointer"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <Send size={12} />
            <span>{sending ? 'Sending...' : 'Send Message'}</span>
          </button>
        </div>
      </form>
    </div>
  )
}
