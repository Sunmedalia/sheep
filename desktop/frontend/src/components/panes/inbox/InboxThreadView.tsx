import React, { useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  Check,
  ExternalLink,
  FileCode2,
  Inbox as InboxIcon,
  MailOpen,
  MessageSquarePlus,
  Send,
  ShieldAlert,
  Trash2,
} from 'lucide-react'
import { openExternalURL } from '../../../api/desktop'
import { isIMEComposing } from '../../../utils/ime'
import { EmptyState } from '../../shared/EmptyState'
import { FileTypeIcon } from '../../shared/FileTypeIcon'
import { CodeBlock } from '../agent/CodeBlock'
import {
  defaultReplyTarget,
  formatInboxRelTime,
  isMessageSuperseded,
  kindBadgeColor,
  type InboxThread,
} from './inboxUtils'

const mdComponents = {
  a({ href, children, ...rest }: React.AnchorHTMLAttributes<HTMLAnchorElement>) {
    return (
      <a
        {...rest}
        href={href}
        onClick={(e) => {
          e.preventDefault()
          if (href && /^https?:\/\//i.test(href)) void openExternalURL(href)
        }}
      >
        {children}
      </a>
    )
  },
  pre({ children }: { children?: React.ReactNode }) {
    const arr = React.Children.toArray(children)
    const child = React.isValidElement<{ className?: string; children?: React.ReactNode }>(arr[0]) ? arr[0] : null
    if (!child) return <CodeBlock code={String(children ?? '').replace(/\n$/, '')} />
    const langMatch = /language-([^\s]+)/.exec(child.props?.className || '')
    return <CodeBlock language={langMatch?.[1]} code={String(child.props?.children || '').replace(/\n$/, '')} />
  },
}

interface InboxThreadViewProps {
  thread: InboxThread | null
  replyInputRef: React.RefObject<HTMLTextAreaElement | null>
  onToggleRead: (thread: InboxThread) => void
  onDeleteThread: (thread: InboxThread) => void
  onSendReply: (thread: InboxThread, to: string, body: string) => Promise<void>
  onJumpToPane: (thread: InboxThread) => void
  onOpenApprovals: () => void
  onOpenFile: (path: string) => void
  onCiteFile: (path: string) => void
}

export const InboxThreadView: React.FC<InboxThreadViewProps> = ({
  thread,
  replyInputRef,
  onToggleRead,
  onDeleteThread,
  onSendReply,
  onJumpToPane,
  onOpenApprovals,
  onOpenFile,
  onCiteFile,
}) => {
  const [replyDrafts, setReplyDrafts] = useState<Record<number, string>>({})
  const [sending, setSending] = useState(false)

  if (!thread) {
    return (
      <div className="flex-1 h-full flex items-center justify-center p-6" style={{ background: 'var(--surface)' }}>
        <EmptyState
          icon={<InboxIcon size={20} />}
          title="Select a thread to triage"
          description="Use j / k to step through threads, u to toggle unread, or r to jump straight to quick reply."
        />
      </div>
    )
  }

  const replyBody = replyDrafts[thread.id] ?? ''
  const setReplyBody = (val: string) => {
    setReplyDrafts((prev) => ({ ...prev, [thread.id]: val }))
  }

  const isUnread = thread.unreadIds.length > 0
  const replyTo = defaultReplyTarget(thread)
  const badgeColor = kindBadgeColor(thread.root.kind)

  const handleReplySubmit = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (!replyBody.trim() || sending) return
    setSending(true)
    try {
      await onSendReply(thread, replyTo, replyBody.trim())
      setReplyDrafts((prev) => {
        const next = { ...prev }
        delete next[thread.id]
        return next
      })
    } finally {
      setSending(false)
    }
  }

  return (
    <div className="flex-1 min-w-0 h-full flex flex-col min-h-0" style={{ background: 'var(--surface)' }}>
      {/* Thread Header */}
      <div
        className="px-4 py-3 shrink-0 flex flex-col gap-2"
        style={{ background: 'color-mix(in srgb, var(--raised) 55%, var(--surface))', borderBottom: '1px solid var(--border)' }}
      >
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2 flex-wrap">
              <span className="text-[15px] font-semibold leading-snug break-words">{thread.title}</span>
              {thread.root.kind && (
                <span
                  className="px-1.5 py-0.5 rounded-full text-[9.5px] uppercase font-semibold shrink-0"
                  style={{
                    background: `color-mix(in srgb, ${badgeColor} 16%, transparent)`,
                    color: badgeColor,
                  }}
                >
                  {thread.root.kind}
                </span>
              )}
              {thread.messages.length > 1 && (
                <span
                  className="px-1.5 py-0.5 rounded-full text-[10px] font-mono-code shrink-0"
                  style={{ background: 'var(--raised)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                >
                  {thread.messages.length} msgs
                </span>
              )}
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--muted)' }}>
              <span className="font-mono-code">{thread.participants.join(' ↔ ')}</span>
              {thread.workspace && <span>· {thread.workspace}</span>}
              {thread.paneRef && <span className="font-mono-code">· {thread.paneRef}</span>}
              <span>· {formatInboxRelTime(thread.latest.timestamp)}</span>
            </div>
          </div>

          <div className="flex items-center gap-1 shrink-0 flex-wrap justify-end">
            {thread.hasPermission && (
              <button
                type="button"
                onClick={onOpenApprovals}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-semibold inline-flex items-center gap-1 cursor-pointer"
                style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
              >
                <ShieldAlert size={12} />
                <span>Approvals</span>
              </button>
            )}
            {(thread.paneRef || thread.paneId) && (
              <button
                type="button"
                onClick={() => onJumpToPane(thread)}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
                style={{ background: 'var(--bg)', color: 'var(--accent)', border: '1px solid var(--border)' }}
              >
                <ExternalLink size={12} />
                <span>Jump to Pane</span>
              </button>
            )}
            <button
              type="button"
              onClick={() => onToggleRead(thread)}
              className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              title="Toggle read state (u)"
            >
              {isUnread ? <Check size={12} /> : <MailOpen size={12} />}
              <span>{isUnread ? 'Mark Read' : 'Mark Unread'}</span>
            </button>
            <button
              type="button"
              onClick={() => onDeleteThread(thread)}
              className="h-7 w-7 flex items-center justify-center rounded-[7px] hover:bg-[color-mix(in_srgb,var(--danger)_14%,transparent)] cursor-pointer"
              style={{ color: 'var(--danger)', border: '1px solid var(--border)' }}
              title="Delete thread"
            >
              <Trash2 size={12.5} />
            </button>
          </div>
        </div>

        {thread.filePath && (
          <div
            className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[8px]"
            style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
          >
            <div className="flex items-center gap-1.5 min-w-0">
              <FileTypeIcon name={thread.filePath} size={13} />
              <span className="font-mono-code text-[11.5px] truncate">{thread.filePath}</span>
            </div>
            <div className="flex items-center gap-1 shrink-0">
              <button
                type="button"
                onClick={() => onOpenFile(thread.filePath!)}
                className="h-6 px-2 rounded text-[10.5px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
                style={{ color: 'var(--accent)' }}
              >
                <FileCode2 size={11} />
                <span>Open</span>
              </button>
              <button
                type="button"
                onClick={() => onCiteFile(thread.filePath!)}
                className="h-6 px-2 rounded text-[10.5px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
                style={{ color: 'var(--muted)' }}
              >
                <MessageSquarePlus size={11} />
                <span>Cite in Agent</span>
              </button>
            </div>
          </div>
        )}
      </div>

      {/* Chronological Messages in Thread */}
      <div className="flex-1 min-h-0 overflow-y-auto px-4 py-3 flex flex-col gap-2.5">
        {thread.messages.map((m) => {
          const isHuman = m.from === 'human'
          const superseded = isMessageSuperseded(m)
          const kCol = kindBadgeColor(m.kind)
          return (
            <div
              key={m.id}
              data-testid={`inbox-msg-${m.id}`}
              className="rounded-[11px] p-3.5 flex flex-col gap-1.5"
              style={{
                background: isHuman
                  ? 'color-mix(in srgb, var(--selection) 65%, var(--bg))'
                  : 'color-mix(in srgb, var(--raised) 38%, var(--surface))',
                border: `1px solid ${m.expired || superseded ? 'color-mix(in srgb, var(--border) 60%, transparent)' : 'var(--glass-border)'}`,
                opacity: m.expired || superseded ? 0.72 : 1,
              }}
            >
              <div className="flex items-center justify-between gap-2 text-[11px]">
                <div className="flex items-center gap-1.5 min-w-0 flex-wrap">
                  <span className="font-mono-code font-semibold" style={{ color: isHuman ? 'var(--accent)' : 'var(--fg)' }}>
                    {m.from}
                  </span>
                  {m.to && (
                    <span className="font-mono-code" style={{ color: 'var(--muted)' }}>
                      → {m.to}
                    </span>
                  )}
                  {m.code && (
                    <span className="font-mono-code text-[10px] opacity-60">#{m.code}</span>
                  )}
                  {m.kind && (
                    <span
                      className="px-1.5 rounded-full text-[9px] uppercase font-semibold"
                      style={{ background: `color-mix(in srgb, ${kCol} 15%, transparent)`, color: kCol }}
                    >
                      {m.kind}
                    </span>
                  )}
                  {m.event && (
                    <span className="px-1.5 rounded font-mono-code text-[9.5px]" style={{ background: 'var(--raised)', color: 'var(--info)' }}>
                      {m.event}
                    </span>
                  )}
                  {m.expired && (
                    <span className="px-1.5 rounded text-[9px] uppercase font-semibold" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                      expired{m.expiredReason ? `: ${m.expiredReason}` : ''}
                    </span>
                  )}
                  {superseded && (
                    <span className="px-1.5 rounded text-[9px] font-mono-code" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                      superseded{m.supersededByCode ? ` by #${m.supersededByCode}` : ''}
                    </span>
                  )}
                </div>
                <span className="text-[10.5px] shrink-0" style={{ color: 'var(--muted)' }}>
                  {new Date(m.timestamp).toLocaleString()}
                </span>
              </div>

              <div className="dodo-md text-[12.5px] leading-relaxed">
                <ReactMarkdown remarkPlugins={[remarkGfm]} components={mdComponents}>
                  {m.body || m.title}
                </ReactMarkdown>
              </div>
            </div>
          )
        })}
      </div>

      {/* Docked Quick Reply Bar */}
      <form
        onSubmit={(e) => void handleReplySubmit(e)}
        className="px-3.5 py-2.5 shrink-0"
        style={{ background: 'var(--surface)', borderTop: '1px solid var(--border)' }}
      >
        <div className="dodo-glass-composer p-2 flex items-end gap-2">
          <textarea
            ref={replyInputRef}
            value={replyBody}
            onChange={(e) => setReplyBody(e.target.value)}
            onKeyDown={(e) => {
              if (isIMEComposing(e)) return
              if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                e.preventDefault()
                void handleReplySubmit()
              }
            }}
            rows={2}
            placeholder={`Reply to ${replyTo}... (Cmd/Ctrl+Enter to send)`}
            className="flex-1 bg-transparent outline-none resize-none text-[12.5px]"
            style={{ color: 'var(--fg)' }}
          />
          <button
            type="submit"
            disabled={sending || !replyBody.trim()}
            className="h-7 px-3 rounded-full text-[11.5px] font-semibold inline-flex items-center gap-1 shrink-0 disabled:opacity-45 disabled:cursor-not-allowed cursor-pointer"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <Send size={11.5} />
            <span>Send Reply</span>
          </button>
        </div>
      </form>
    </div>
  )
}
