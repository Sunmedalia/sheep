import React, { useCallback, useEffect, useMemo, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  Check,
  CheckCheck,
  FileCode2,
  Inbox as InboxIcon,
  MailOpen,
  Plus,
  RefreshCw,
  Reply,
  Search,
  Send,
  Trash2,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import { openExternalURL } from '../../api/desktop'
import type { GUIPaneInfo, InboxMessageDTO, MuxInboxResponseDTO } from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { EmptyState } from '../shared/EmptyState'
import { ResizableSplit } from '../shared/ResizableSplit'

type InboxFilter = 'unread' | 'all' | 'hooks' | 'permissions'

function formatRelTime(iso: string): string {
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return ''
  const diff = Math.max(0, Math.floor((Date.now() - ts) / 1000))
  if (diff < 60) return `${diff}s ago`
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`
  return `${Math.floor(diff / 86400)}d ago`
}

function isMessageUnread(msg: InboxMessageDTO): boolean {
  return !msg.readBy?.human
}

function matchesCategory(msg: InboxMessageDTO, filter: InboxFilter): boolean {
  if (filter === 'unread') return isMessageUnread(msg)
  if (filter === 'hooks') {
    const k = (msg.kind || '').toLowerCase()
    const ev = (msg.event || '').toLowerCase()
    return k === 'event' || k === 'hook' || k === 'notification' || ev.includes('hook') || ev.includes('stop') || ev.includes('notify')
  }
  if (filter === 'permissions') {
    const text = `${msg.kind || ''} ${msg.event || ''} ${msg.title || ''}`.toLowerCase()
    return text.includes('permission') || text.includes('approval') || text.includes('confirm') || text.includes('question') || text.includes('gate')
  }
  return true
}

function kindBadgeColor(kind?: string): string {
  switch ((kind || '').toLowerCase()) {
    case 'handoff':
      return 'var(--accent)'
    case 'question':
    case 'permission':
    case 'decision':
      return 'var(--warning)'
    case 'error':
      return 'var(--danger)'
    case 'event':
    case 'hook':
      return 'var(--info)'
    default:
      return 'var(--muted)'
  }
}

export const InboxPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const { activeProjectId, inboxRevision, openFileInPane, openContextMenu, refreshSnapshot, toast } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    inboxRevision: s.inboxRevision,
    openFileInPane: s.openFileInPane,
    openContextMenu: s.openContextMenu,
    refreshSnapshot: s.refreshSnapshot,
    toast: s.toast,
  })))

  const [messages, setMessages] = useState<InboxMessageDTO[]>([])
  const [loading, setLoading] = useState(false)
  const [filter, setFilter] = useState<InboxFilter>('all')
  const [allWorkspaces, setAllWorkspaces] = useState(true)
  const [search, setSearch] = useState('')
  const [selectedId, setSelectedId] = useState<number | null>(null)

  const [composeOpen, setComposeOpen] = useState(false)
  const [composeTo, setComposeTo] = useState('claude')
  const [composeKind, setComposeKind] = useState('note')
  const [composeTitle, setComposeTitle] = useState('')
  const [composeBody, setComposeBody] = useState('')

  const [replyOpen, setReplyOpen] = useState(false)
  const [replyBody, setReplyBody] = useState('')

  const loadMessages = useCallback(async () => {
    if (!activeProjectId) return
    setLoading(true)
    try {
      const res = await callRPC<MuxInboxResponseDTO>(activeProjectId, 'mux.inbox', {
        action: 'list',
        allWorkspaces,
        workspaceId: allWorkspaces ? 0 : pane.workspaceId,
        reader: 'human',
        limit: 200,
      })
      const list = [...(res.messages || [])].sort((a, b) => {
        const ta = Date.parse(a.timestamp) || 0
        const tb = Date.parse(b.timestamp) || 0
        return tb - ta || b.id - a.id
      })
      setMessages(list)
      setSelectedId((prev) => {
        if (prev && list.some((m) => m.id === prev)) return prev
        return list[0]?.id ?? null
      })
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load inbox', 'danger')
    } finally {
      setLoading(false)
    }
  }, [activeProjectId, allWorkspaces, pane.workspaceId, toast])

  useEffect(() => {
    void loadMessages()
  }, [loadMessages, inboxRevision])

  const unreadCount = useMemo(() => messages.filter(isMessageUnread).length, [messages])

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    return messages.filter((m) => {
      if (!matchesCategory(m, filter)) return false
      if (!q) return true
      return (
        (m.title || '').toLowerCase().includes(q) ||
        (m.body || '').toLowerCase().includes(q) ||
        (m.from || '').toLowerCase().includes(q) ||
        (m.to || '').toLowerCase().includes(q) ||
        (m.code || '').toLowerCase().includes(q)
      )
    })
  }, [messages, filter, search])

  const selected = useMemo(
    () => filtered.find((m) => m.id === selectedId) || filtered[0] || null,
    [filtered, selectedId],
  )

  const handleAckToggle = async (msg: InboxMessageDTO) => {
    if (!activeProjectId) return
    const unread = isMessageUnread(msg)
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: unread ? 'ack' : 'unack',
        reader: 'human',
        messageId: msg.id,
      })
      await Promise.all([loadMessages(), refreshSnapshot()])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to update read state', 'danger')
    }
  }

  const handleAckAll = async () => {
    if (!activeProjectId) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'ack',
        reader: 'human',
        allMessages: true,
        workspaceId: allWorkspaces ? 0 : pane.workspaceId,
      })
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast('Marked all messages as read', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to ack all', 'danger')
    }
  }

  const handleDelete = async (msg: InboxMessageDTO) => {
    if (!activeProjectId) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'delete',
        messageId: msg.id,
      })
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast('Message deleted', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to delete message', 'danger')
    }
  }

  const handleSendCompose = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeProjectId || (!composeTitle.trim() && !composeBody.trim())) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'send',
        from: 'human',
        to: composeTo.trim() || '*',
        kind: composeKind,
        title: composeTitle.trim() || composeBody.trim().slice(0, 60),
        body: composeBody.trim(),
        workspaceId: pane.workspaceId,
      })
      setComposeTitle('')
      setComposeBody('')
      setComposeOpen(false)
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast('Message sent', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to send message', 'danger')
    }
  }

  const handleSendReply = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeProjectId || !selected || !replyBody.trim()) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'send',
        from: 'human',
        to: selected.from || '*',
        kind: 'note',
        replyTo: selected.id,
        replyToRef: selected.code || undefined,
        title: `Re: ${selected.title}`,
        body: replyBody.trim(),
        workspaceId: selected.workspaceId || pane.workspaceId,
      })
      setReplyBody('')
      setReplyOpen(false)
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast(`Replied to ${selected.from}`, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to reply', 'danger')
    }
  }

  return (
    <div className="w-full h-full flex flex-col min-h-0" style={{ background: 'transparent', color: 'var(--fg)' }} data-testid="pane-inbox-body">
      {/* Minimal toolbar */}
      <div
        className="min-h-8 px-2.5 py-1 flex flex-wrap items-center justify-between gap-2 shrink-0"
        style={{ background: 'transparent', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="dodo-segmented">
          {(['unread', 'all', 'hooks', 'permissions'] as InboxFilter[]).map((f) => {
            const active = filter === f
            return (
              <button
                key={f}
                type="button"
                onClick={() => setFilter(f)}
                className={`dodo-segmented-item capitalize cursor-pointer ${active ? 'dodo-segmented-active' : ''}`}
              >
                {f}
                {f === 'unread' && unreadCount > 0 ? ` (${unreadCount})` : ''}
              </button>
            )
          })}
        </div>
        <button
          type="button"
          onClick={() => setAllWorkspaces((v) => !v)}
          className="h-6 px-2 rounded-[var(--radius-sm)] text-[10.5px] font-medium cursor-pointer"
          style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
        >
          {allWorkspaces ? 'All WS' : 'This WS'}
        </button>

        <div className="flex items-center gap-1.5">
          <div className="relative">
            <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search inbox..."
              className="h-6 w-36 pl-6 pr-2 rounded-[var(--radius-sm)] text-[11px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
          </div>
          {unreadCount > 0 && (
            <button
              type="button"
              onClick={() => void handleAckAll()}
              className="h-6 px-2 rounded-[var(--radius-sm)] text-[11px] flex items-center gap-1 hover:bg-[var(--selection)]"
              style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              title="Mark all as read"
            >
              <CheckCheck size={12} />
              <span>Ack All</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => setComposeOpen((v) => !v)}
            className="h-6 px-2 rounded-[var(--radius-sm)] text-[11px] font-medium flex items-center gap-1"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <Plus size={12} />
            <span>New</span>
          </button>
          <button
            type="button"
            onClick={() => void loadMessages()}
            className="h-6 w-6 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
            title="Refresh"
          >
            <RefreshCw size={12} className={loading ? 'animate-spin' : ''} />
          </button>
        </div>
      </div>

      {/* Inline Compose Panel */}
      {composeOpen && (
        <form
          onSubmit={(e) => void handleSendCompose(e)}
          className="p-2.5 flex flex-col gap-2 shrink-0"
          style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
        >
          <div className="flex items-center justify-between">
            <span className="text-[11.5px] font-semibold">Compose Inbox Message</span>
            <button type="button" onClick={() => setComposeOpen(false)} style={{ color: 'var(--muted)' }}>
              <X size={13} />
            </button>
          </div>
          <div className="flex items-center gap-2">
            <input
              value={composeTo}
              onChange={(e) => setComposeTo(e.target.value)}
              placeholder="To (claude, codex, *, w1:t1:p2)"
              className="h-7 flex-1 px-2 rounded-[var(--radius-sm)] text-[11.5px] font-mono-code outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
            <select
              value={composeKind}
              onChange={(e) => setComposeKind(e.target.value)}
              className="h-7 px-2 rounded-[var(--radius-sm)] text-[11.5px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            >
              <option value="note">note</option>
              <option value="handoff">handoff</option>
              <option value="question">question</option>
              <option value="decision">decision</option>
            </select>
          </div>
          <input
            value={composeTitle}
            onChange={(e) => setComposeTitle(e.target.value)}
            placeholder="Subject / Title"
            className="h-7 px-2 rounded-[var(--radius-sm)] text-[12px] outline-none"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
          <textarea
            value={composeBody}
            onChange={(e) => setComposeBody(e.target.value)}
            placeholder="Message body..."
            rows={3}
            className="p-2 rounded-[var(--radius-sm)] text-[12px] outline-none resize-none"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
          <div className="flex justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setComposeOpen(false)}
              className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11.5px]"
              style={{ background: 'var(--raised)', color: 'var(--muted)' }}
            >
              Cancel
            </button>
            <button
              type="submit"
              className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              <Send size={11} />
              <span>Send</span>
            </button>
          </div>
        </form>
      )}

      {/* Split List + Detail */}
      <div className="flex-1 min-h-0 overflow-hidden">
        <ResizableSplit
          storageKey="dodo-inbox-list-w"
          defaultWidth={290}
          minWidth={200}
          maxWidth={460}
          primary={
            <div className="h-full overflow-y-auto" style={{ background: 'color-mix(in srgb, var(--raised) 55%, var(--surface))' }}>
              {filtered.length === 0 ? (
                <EmptyState
                  compact
                  icon={<InboxIcon size={20} />}
                  title={filter === 'unread' ? 'Inbox zero' : 'No messages'}
                  description={filter === 'unread' ? 'You are all caught up on unread notifications.' : 'Messages and hook alerts will appear here.'}
                />
              ) : (
                filtered.map((msg) => {
                  const isUnread = isMessageUnread(msg)
                  const active = selected?.id === msg.id
                  return (
                    <button
                      key={msg.id}
                      type="button"
                      onClick={() => {
                        setSelectedId(msg.id)
                        setReplyOpen(false)
                      }}
                      onContextMenu={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        openContextMenu(e.clientX, e.clientY, [
                          { type: 'header', label: msg.title || '(no subject)' },
                          {
                            id: 'in-ack',
                            label: isUnread ? 'Mark as Read' : 'Mark as Unread',
                            icon: isUnread ? <Check size={13} /> : <MailOpen size={13} />,
                            onSelect: () => void handleAckToggle(msg),
                          },
                          {
                            id: 'in-reply',
                            label: 'Reply',
                            icon: <Reply size={13} />,
                            onSelect: () => {
                              setSelectedId(msg.id)
                              setReplyOpen(true)
                            },
                          },
                          ...(msg.filePath
                            ? [{ id: 'in-file', label: 'Open Linked File', icon: <FileCode2 size={13} />, onSelect: () => void openFileInPane(msg.filePath!) }]
                            : []),
                          { type: 'separator' },
                          { id: 'in-del', label: 'Delete Message', icon: <Trash2 size={13} />, danger: true, onSelect: () => void handleDelete(msg) },
                        ])
                      }}
                      className="w-full text-left px-3 py-2.5 flex flex-col gap-1 transition-colors"
                      style={{
                        borderBottom: '1px solid color-mix(in srgb, var(--border) 65%, transparent)',
                        background: active ? 'var(--selection)' : isUnread ? 'color-mix(in srgb, var(--accent) 6%, transparent)' : 'transparent',
                      }}
                    >
                      <div className="flex items-center justify-between gap-1.5">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span
                            className="w-1.5 h-1.5 rounded-full shrink-0"
                            style={{ background: isUnread ? 'var(--accent)' : 'transparent' }}
                          />
                          <span className="text-[11px] font-mono-code font-medium truncate">
                            {msg.from}
                            {msg.to ? ` → ${msg.to}` : ''}
                          </span>
                        </div>
                        <span className="text-[10px] shrink-0" style={{ color: 'var(--muted)' }}>
                          {formatRelTime(msg.timestamp)}
                        </span>
                      </div>
                      <div className="text-[12px] truncate" style={{ fontWeight: isUnread ? 600 : 400 }}>
                        {msg.title || '(no subject)'}
                      </div>
                      <div className="flex items-center gap-1.5 text-[10px]">
                        {msg.kind && (
                          <span
                            className="px-1.5 py-0.5 rounded uppercase font-semibold"
                            style={{
                              background: `color-mix(in srgb, ${kindBadgeColor(msg.kind)} 18%, transparent)`,
                              color: kindBadgeColor(msg.kind),
                            }}
                          >
                            {msg.kind}
                          </span>
                        )}
                        {msg.code && (
                          <span className="font-mono-code" style={{ color: 'var(--muted)' }}>
                            #{msg.code}
                          </span>
                        )}
                        {msg.workspace && (
                          <span className="truncate" style={{ color: 'var(--muted)' }}>
                            {msg.workspace}
                          </span>
                        )}
                      </div>
                    </button>
                  )
                })
              )}
            </div>
          }
          secondary={
            <div className="flex-1 min-w-0 h-full overflow-y-auto p-4 flex flex-col gap-3" style={{ background: 'var(--surface)' }}>
          {!selected ? (
            <div className="flex-1 flex items-center justify-center text-[12.5px]" style={{ color: 'var(--muted)' }}>
              Select a message to view details
            </div>
          ) : (
            <>
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-[15px] font-semibold leading-snug">{selected.title}</div>
                  <div className="mt-1 flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--muted)' }}>
                    <span className="font-mono-code">
                      {selected.from}
                      {selected.to ? ` → ${selected.to}` : ''}
                    </span>
                    {selected.code && <span className="font-mono-code">#{selected.code}</span>}
                    {selected.event && (
                      <span className="px-1.5 py-0.5 rounded font-mono-code" style={{ background: 'var(--raised)', color: 'var(--info)' }}>
                        {selected.event}
                      </span>
                    )}
                    {selected.paneRef && <span className="font-mono-code">{selected.paneRef}</span>}
                    <span>{new Date(selected.timestamp).toLocaleString()}</span>
                  </div>
                </div>

                <div className="flex items-center gap-1 shrink-0">
                  <button
                    type="button"
                    onClick={() => void handleAckToggle(selected)}
                    className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium flex items-center gap-1 hover:bg-[var(--selection)]"
                    style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    {isMessageUnread(selected) ? <Check size={12} /> : <MailOpen size={12} />}
                    <span>{isMessageUnread(selected) ? 'Mark Read' : 'Mark Unread'}</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setReplyOpen((v) => !v)}
                    className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium flex items-center gap-1"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    <Reply size={12} />
                    <span>Reply</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => void handleDelete(selected)}
                    className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
                    style={{ color: 'var(--danger)' }}
                    title="Delete message"
                  >
                    <Trash2 size={13} />
                  </button>
                </div>
              </div>

              {selected.filePath && (
                <button
                  type="button"
                  onClick={() => void openFileInPane(selected.filePath!)}
                  className="self-start px-2.5 py-1 rounded-[var(--radius-sm)] text-[11.5px] font-mono-code flex items-center gap-1.5 hover:underline"
                  style={{ background: 'var(--surface)', color: 'var(--accent)', border: '1px solid var(--border)' }}
                >
                  <FileCode2 size={13} />
                  <span>{selected.filePath}</span>
                </button>
              )}

              <div
                className="dodo-md p-4 rounded-[var(--radius)] text-[12.5px] leading-relaxed"
                style={{ background: 'color-mix(in srgb, var(--raised) 35%, var(--surface))', border: '1px solid var(--glass-border)' }}
              >
                <ReactMarkdown
                  remarkPlugins={[remarkGfm]}
                  components={{
                    a({ href, children, ...rest }) {
                      return (
                        <a
                          {...rest}
                          href={href}
                          onClick={(e) => {
                            e.preventDefault()
                            if (href && /^https?:\/\//i.test(href)) {
                              void openExternalURL(href)
                            }
                          }}
                        >
                          {children}
                        </a>
                      )
                    },
                  }}
                >
                  {selected.body || selected.title}
                </ReactMarkdown>
              </div>

              {replyOpen && (
                <form
                  onSubmit={(e) => void handleSendReply(e)}
                  className="p-3 rounded-[var(--radius)] flex flex-col gap-2"
                  style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
                >
                  <div className="text-[11px] font-medium" style={{ color: 'var(--muted)' }}>
                    Reply to <span className="font-mono-code" style={{ color: 'var(--fg)' }}>{selected.from}</span>
                  </div>
                  <textarea
                    value={replyBody}
                    onChange={(e) => setReplyBody(e.target.value)}
                    placeholder="Write your reply..."
                    rows={3}
                    autoFocus
                    className="p-2 rounded-[var(--radius-sm)] text-[12px] outline-none resize-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <div className="flex justify-end gap-1.5">
                    <button
                      type="button"
                      onClick={() => setReplyOpen(false)}
                      className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px]"
                      style={{ background: 'var(--raised)', color: 'var(--muted)' }}
                    >
                      Cancel
                    </button>
                    <button
                      type="submit"
                      className="h-7 px-3 rounded-[var(--radius-sm)] text-[11px] font-medium flex items-center gap-1"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      <Send size={11} />
                      <span>Send Reply</span>
                    </button>
                  </div>
                </form>
              )}
            </>
          )}
            </div>
          }
        />
      </div>
    </div>
  )
}
