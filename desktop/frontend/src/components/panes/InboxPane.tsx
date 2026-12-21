import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Check,
  CheckCheck,
  FileCode2,
  Inbox as InboxIcon,
  MailOpen,
  MoreHorizontal,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  X,
} from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type { GUIPaneInfo, InboxMessageDTO, MuxInboxResponseDTO } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { EmptyState } from '../shared/EmptyState'
import { ResizableSplit } from '../shared/ResizableSplit'
import { InboxComposeModal } from './inbox/InboxComposeModal'
import { InboxThreadView } from './inbox/InboxThreadView'
import {
  formatInboxRelTime,
  groupMessagesIntoThreads,
  isMessageUnread,
  kindBadgeColor,
  matchesInboxBucket,
  type InboxBucket,
  type InboxThread,
} from './inbox/inboxUtils'

const BUCKETS: Array<{ id: InboxBucket; label: string }> = [
  { id: 'all', label: 'All' },
  { id: 'action', label: 'Action' },
  { id: 'unread', label: 'Unread' },
  { id: 'hooks', label: 'Hooks' },
  { id: 'sent', label: 'Sent' },
]

function isEditableTarget(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable
}

export const InboxPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    snapshot,
    inboxRevision,
    openFileInPane,
    insertCitation,
    jumpToPaneTarget,
    setPermissionDrawerOpen,
    openContextMenu,
    requestConfirm,
    refreshSnapshot,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      activeProjectId: s.activeProjectId,
      snapshot: s.snapshot,
      inboxRevision: s.inboxRevision,
      openFileInPane: s.openFileInPane,
      insertCitation: s.insertCitation,
      jumpToPaneTarget: s.jumpToPaneTarget,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      openContextMenu: s.openContextMenu,
      requestConfirm: s.requestConfirm,
      refreshSnapshot: s.refreshSnapshot,
      toast: s.toast,
    })),
  )

  const [messages, setMessages] = useState<InboxMessageDTO[]>([])
  const [loading, setLoading] = useState(false)
  const [bucket, setBucket] = useState<InboxBucket>('all')
  const [allWorkspaces, setAllWorkspaces] = useState(true)
  const [search, setSearch] = useState('')
  const [selectedThreadId, setSelectedThreadId] = useState<number | null>(null)
  const [pinnedUnreadId, setPinnedUnreadId] = useState<number | null>(null)
  const [composeOpen, setComposeOpen] = useState(false)

  const loadSeqRef = useRef(0)
  const searchRef = useRef<HTMLInputElement>(null)
  const replyInputRef = useRef<HTMLTextAreaElement>(null)

  const loadMessages = useCallback(async () => {
    if (!activeProjectId) return
    const seq = ++loadSeqRef.current
    setLoading(true)
    try {
      const res = await callRPC<MuxInboxResponseDTO>(activeProjectId, 'mux.inbox', {
        action: 'list',
        allWorkspaces,
        workspaceId: allWorkspaces ? 0 : pane.workspaceId,
        reader: 'human',
        limit: 250,
      })
      if (seq !== loadSeqRef.current) return
      setMessages(res.messages || [])
    } catch (err) {
      if (seq !== loadSeqRef.current) return
      toast(err instanceof Error ? err.message : 'Failed to load inbox', 'danger')
    } finally {
      if (seq === loadSeqRef.current) setLoading(false)
    }
  }, [activeProjectId, allWorkspaces, pane.workspaceId, toast])

  useEffect(() => {
    void loadMessages()
  }, [loadMessages, inboxRevision])

  const allThreads = useMemo(() => groupMessagesIntoThreads(messages), [messages])

  const counts = useMemo(
    () => ({
      all: allThreads.length,
      action: allThreads.filter((t) => t.hasAction).length,
      unread: allThreads.filter((t) => t.unreadIds.length > 0).length,
      hooks: allThreads.filter((t) => t.hasHook).length,
      sent: allThreads.filter((t) => t.hasHuman).length,
    }),
    [allThreads],
  )

  const filteredThreads = useMemo(() => {
    const q = search.trim().toLowerCase()
    return allThreads.filter((t) => {
      const keepPinned = bucket === 'unread' && pinnedUnreadId === t.id
      if (!keepPinned && !matchesInboxBucket(t, bucket)) return false
      if (!q) return true
      return t.messages.some(
        (m) =>
          (m.title || '').toLowerCase().includes(q) ||
          (m.body || '').toLowerCase().includes(q) ||
          (m.from || '').toLowerCase().includes(q) ||
          (m.to || '').toLowerCase().includes(q) ||
          (m.code || '').toLowerCase().includes(q) ||
          (m.filePath || '').toLowerCase().includes(q),
      )
    })
  }, [allThreads, bucket, pinnedUnreadId, search])

  const selectedThread = useMemo(
    () => filteredThreads.find((t) => t.id === selectedThreadId) || filteredThreads[0] || null,
    [filteredThreads, selectedThreadId],
  )

  const ackIds = useCallback(
    async (ids: number[], unread = false) => {
      if (!activeProjectId || ids.length === 0) return
      const nowMs = Date.now()
      const idSet = new Set(ids)
      // Optimistic update
      setMessages((prev) =>
        prev.map((m) => {
          if (!idSet.has(m.id)) return m
          const nextRead = { ...(m.readBy || {}) }
          if (unread) delete nextRead.human
          else nextRead.human = nowMs
          return { ...m, readBy: nextRead }
        }),
      )
      try {
        await callRPC(activeProjectId, 'mux.inbox', {
          action: unread ? 'unack' : 'ack',
          reader: 'human',
          ids,
        })
        void refreshSnapshot()
      } catch (err) {
        toast(err instanceof Error ? err.message : 'Failed to update read state', 'danger')
        void loadMessages()
      }
    },
    [activeProjectId, loadMessages, refreshSnapshot, toast],
  )

  const selectThread = useCallback(
    (thread: InboxThread, autoMarkRead = true) => {
      setSelectedThreadId(thread.id)
      if (bucket === 'unread') {
        setPinnedUnreadId(thread.id)
      }
      if (autoMarkRead && thread.unreadIds.length > 0) {
        void ackIds(thread.unreadIds, false)
      }
    },
    [ackIds, bucket],
  )

  const toggleThreadRead = useCallback(
    (thread: InboxThread) => {
      if (thread.unreadIds.length > 0) {
        void ackIds(thread.unreadIds, false)
      } else {
        void ackIds(thread.messages.map((m) => m.id), true)
      }
    },
    [ackIds],
  )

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

  const handleDeleteThread = async (thread: InboxThread) => {
    if (!activeProjectId) return
    const ids = thread.messages.map((m) => m.id)
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'delete',
        ids,
      })
      if (selectedThreadId === thread.id) setSelectedThreadId(null)
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast(ids.length > 1 ? `Deleted thread (${ids.length} msgs)` : 'Message deleted', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to delete message', 'danger')
    }
  }

  const handleDeleteRead = async () => {
    if (!activeProjectId) return
    const readIds = messages.filter((m) => !isMessageUnread(m)).map((m) => m.id)
    if (readIds.length === 0) {
      toast('No read messages to delete', 'info')
      return
    }
    const ok = await requestConfirm({
      title: `Delete ${readIds.length} read message(s)?`,
      confirmLabel: 'Delete Read',
      tone: 'warning',
    })
    if (!ok) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', { action: 'delete', ids: readIds })
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast(`Deleted ${readIds.length} read message(s)`, 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Cleanup failed', 'danger')
    }
  }

  const handleClearWorkspace = async () => {
    if (!activeProjectId) return
    const ok = await requestConfirm({
      title: allWorkspaces ? 'Clear ALL inbox messages?' : 'Clear inbox for this workspace?',
      description: 'This permanently removes messages from the inbox store.',
      confirmLabel: 'Clear Inbox',
      tone: 'danger',
    })
    if (!ok) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'clear',
        workspaceId: allWorkspaces ? 0 : pane.workspaceId,
      })
      setSelectedThreadId(null)
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast('Inbox cleared', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Clear failed', 'danger')
    }
  }

  const handleSendCompose = async (payload: {
    to: string
    kind: string
    title: string
    body: string
    filePath?: string
  }) => {
    if (!activeProjectId) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'send',
        from: 'human',
        to: payload.to,
        kind: payload.kind,
        title: payload.title,
        body: payload.body,
        filePath: payload.filePath,
        workspaceId: pane.workspaceId,
      })
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast('Message sent', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to send message', 'danger')
      throw err
    }
  }

  const handleSendReply = async (thread: InboxThread, to: string, body: string) => {
    if (!activeProjectId) return
    try {
      await callRPC(activeProjectId, 'mux.inbox', {
        action: 'send',
        from: 'human',
        to,
        kind: 'reply',
        replyTo: thread.latest.id,
        replyToRef: thread.latest.code || undefined,
        title: thread.title.startsWith('Re: ') ? thread.title : `Re: ${thread.title}`,
        body,
        workspaceId: thread.workspaceId || pane.workspaceId,
      })
      await Promise.all([loadMessages(), refreshSnapshot()])
      toast(`Replied to ${to}`, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to reply', 'danger')
      throw err
    }
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (isIMEComposing(e) || e.metaKey || e.ctrlKey || e.altKey || isEditableTarget(e.target)) {
      return
    }
    if (e.key === '/') {
      e.preventDefault()
      searchRef.current?.focus()
      return
    }
    if (e.key === 'c') {
      e.preventDefault()
      setComposeOpen(true)
      return
    }
    if (filteredThreads.length === 0) return
    const curIdx = selectedThread ? filteredThreads.findIndex((t) => t.id === selectedThread.id) : -1
    if (e.key === 'j' || e.key === 'ArrowDown') {
      e.preventDefault()
      const next = filteredThreads[Math.min(filteredThreads.length - 1, curIdx + 1)]
      if (next) selectThread(next, true)
    } else if (e.key === 'k' || e.key === 'ArrowUp') {
      e.preventDefault()
      const prev = filteredThreads[Math.max(0, curIdx <= 0 ? 0 : curIdx - 1)]
      if (prev) selectThread(prev, true)
    } else if ((e.key === 'u' || e.key === 'e') && selectedThread) {
      e.preventDefault()
      toggleThreadRead(selectedThread)
    } else if (e.key === 'r' && selectedThread) {
      e.preventDefault()
      replyInputRef.current?.focus()
    }
  }

  return (
    <div
      tabIndex={0}
      onKeyDown={handleKeyDown}
      className="w-full h-full flex flex-col min-h-0 outline-none"
      style={{ background: 'transparent', color: 'var(--fg)' }}
      data-testid="pane-inbox-body"
    >
      {/* Toolbar */}
      <div
        className="min-h-8 px-2.5 py-1 flex flex-wrap items-center justify-between gap-2 shrink-0"
        style={{ background: 'transparent', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="flex items-center gap-1.5 flex-wrap">
          <div className="dodo-segmented" role="tablist" aria-label="Inbox filter">
            {BUCKETS.map((b) => {
              const active = bucket === b.id
              const cnt = counts[b.id]
              return (
                <button
                  key={b.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => {
                    setBucket(b.id)
                    setPinnedUnreadId(null)
                  }}
                  className={`dodo-segmented-item cursor-pointer ${active ? 'dodo-segmented-active' : ''}`}
                >
                  <span>{b.label}</span>
                  {(b.id === 'action' || b.id === 'unread') && cnt > 0 && (
                    <span
                      className="px-1 rounded-full text-[9.5px] font-bold tabular-nums"
                      style={{
                        background: b.id === 'action' ? 'color-mix(in srgb, var(--warning) 22%, transparent)' : 'color-mix(in srgb, var(--accent) 18%, transparent)',
                        color: b.id === 'action' ? 'var(--warning)' : 'var(--accent)',
                      }}
                    >
                      {cnt}
                    </span>
                  )}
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
        </div>

        <div className="flex items-center gap-1.5">
          <div className="relative">
            <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
            <input
              ref={searchRef}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search... (/)"
              className="h-6 w-36 pl-6 pr-5 rounded-[var(--radius-sm)] text-[11px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch('')}
                className="absolute right-1.5 top-1/2 -translate-y-1/2 opacity-65 hover:opacity-100 cursor-pointer"
                style={{ color: 'var(--muted)' }}
              >
                <X size={10} />
              </button>
            )}
          </div>

          {counts.unread > 0 && (
            <button
              type="button"
              onClick={() => void handleAckAll()}
              className="h-6 px-2 rounded-[var(--radius-sm)] text-[11px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              title="Mark all as read"
            >
              <CheckCheck size={12} />
              <span className="hidden sm:inline">Ack All</span>
            </button>
          )}

          <button
            type="button"
            onClick={(e) => {
              const rect = e.currentTarget.getBoundingClientRect()
              openContextMenu(rect.left, rect.bottom + 4, [
                { type: 'header', label: 'Inbox Cleanup' },
                { id: 'in-del-read', label: 'Delete Read Messages', icon: <Trash2 size={13} />, onSelect: () => void handleDeleteRead() },
                { type: 'separator' },
                { id: 'in-clear', label: allWorkspaces ? 'Clear All Messages' : 'Clear This Workspace', icon: <Trash2 size={13} />, danger: true, onSelect: () => void handleClearWorkspace() },
              ])
            }}
            className="h-6 w-6 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: 'var(--muted)', border: '1px solid var(--border)', background: 'var(--bg)' }}
            title="Cleanup options"
          >
            <MoreHorizontal size={12} />
          </button>

          <button
            type="button"
            onClick={() => setComposeOpen(true)}
            className="h-6 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-semibold inline-flex items-center gap-1 cursor-pointer"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <Plus size={12} />
            <span>New</span>
          </button>

          <button
            type="button"
            onClick={() => void loadMessages()}
            className="h-6 w-6 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
            title="Refresh"
          >
            <RefreshCw size={12} className={loading ? 'animate-spin' : ''} />
          </button>
        </div>
      </div>

      {/* Split Thread List + Detail */}
      <div className="flex-1 min-h-0 overflow-hidden">
        <ResizableSplit
          storageKey="dodo-inbox-list-w"
          defaultWidth={310}
          minWidth={220}
          maxWidth={480}
          primary={
            <div className="h-full overflow-y-auto" style={{ background: 'color-mix(in srgb, var(--raised) 50%, var(--surface))' }}>
              {filteredThreads.length === 0 ? (
                <EmptyState
                  compact
                  icon={<InboxIcon size={20} />}
                  title={bucket === 'unread' || bucket === 'action' ? 'Inbox zero' : 'No threads'}
                  description={
                    bucket === 'unread'
                      ? 'You are all caught up on unread notifications.'
                      : 'Agent handoffs, replies, and hook alerts appear grouped here.'
                  }
                />
              ) : (
                filteredThreads.map((thread) => {
                  const isUnread = thread.unreadIds.length > 0
                  const active = selectedThread?.id === thread.id
                  const badgeCol = kindBadgeColor(thread.root.kind)
                  return (
                    <div
                      key={thread.id}
                      role="button"
                      tabIndex={0}
                      onClick={() => selectThread(thread, true)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          selectThread(thread, true)
                        }
                      }}
                      onContextMenu={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        openContextMenu(e.clientX, e.clientY, [
                          { type: 'header', label: thread.title },
                          {
                            id: 'in-ack',
                            label: isUnread ? 'Mark Thread Read' : 'Mark Thread Unread',
                            icon: isUnread ? <Check size={13} /> : <MailOpen size={13} />,
                            onSelect: () => toggleThreadRead(thread),
                          },
                          ...(thread.filePath
                            ? [{ id: 'in-file', label: 'Open Linked File', icon: <FileCode2 size={13} />, onSelect: () => void openFileInPane(thread.filePath!) }]
                            : []),
                          { type: 'separator' },
                          { id: 'in-del', label: 'Delete Thread', icon: <Trash2 size={13} />, danger: true, onSelect: () => void handleDeleteThread(thread) },
                        ])
                      }}
                      className="group/row relative w-full text-left px-3 py-2.5 flex flex-col gap-1 transition-colors cursor-pointer"
                      style={{
                        borderBottom: '1px solid color-mix(in srgb, var(--border) 62%, transparent)',
                        background: active
                          ? 'var(--selection)'
                          : isUnread
                            ? 'color-mix(in srgb, var(--accent) 6%, transparent)'
                            : 'transparent',
                        opacity: thread.allExpired ? 0.65 : 1,
                      }}
                    >
                      {isUnread && (
                        <span
                          className="absolute left-0 top-2 bottom-2 w-[3px] rounded-r-full"
                          style={{ background: thread.hasPermission ? 'var(--warning)' : 'var(--accent)' }}
                        />
                      )}
                      <div className="flex items-center justify-between gap-1.5">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="text-[11px] font-mono-code font-medium truncate">
                            {thread.participants.slice(0, 2).join(' ↔ ')}
                          </span>
                          {thread.messages.length > 1 && (
                            <span
                              className="px-1 rounded text-[9.5px] font-mono-code font-semibold shrink-0"
                              style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                            >
                              {thread.messages.length}
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1 shrink-0">
                          <span className="text-[10px] group-hover/row:hidden" style={{ color: 'var(--muted)' }}>
                            {formatInboxRelTime(thread.latest.timestamp)}
                          </span>
                          <div className="hidden group-hover/row:flex items-center gap-0.5">
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation()
                                toggleThreadRead(thread)
                              }}
                              title={isUnread ? 'Mark read' : 'Mark unread'}
                              className="p-0.5 rounded hover:bg-[var(--bg)] cursor-pointer"
                              style={{ color: 'var(--muted)' }}
                            >
                              {isUnread ? <Check size={11} /> : <MailOpen size={11} />}
                            </button>
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation()
                                void handleDeleteThread(thread)
                              }}
                              title="Delete thread"
                              className="p-0.5 rounded hover:bg-[var(--bg)] cursor-pointer"
                              style={{ color: 'var(--danger)' }}
                            >
                              <Trash2 size={11} />
                            </button>
                          </div>
                        </div>
                      </div>

                      <div className="text-[12px] truncate" style={{ fontWeight: isUnread ? 650 : 450 }}>
                        {thread.title}
                      </div>

                      <div className="text-[11px] truncate" style={{ color: 'var(--muted)' }}>
                        {thread.latest.body || thread.latest.title}
                      </div>

                      <div className="flex items-center gap-1.5 text-[9.5px] pt-0.5">
                        {thread.root.kind && (
                          <span
                            className="px-1.5 py-0.2 rounded-full uppercase font-semibold"
                            style={{
                              background: `color-mix(in srgb, ${badgeCol} 16%, transparent)`,
                              color: badgeCol,
                            }}
                          >
                            {thread.root.kind}
                          </span>
                        )}
                        {thread.hasPermission && (
                          <span className="px-1.5 py-0.2 rounded-full font-semibold" style={{ background: 'color-mix(in srgb, var(--warning) 18%, transparent)', color: 'var(--warning)' }}>
                            approval
                          </span>
                        )}
                        {thread.filePath && (
                          <FileCode2 size={10} style={{ color: 'var(--info)' }} />
                        )}
                        {thread.workspace && (
                          <span className="truncate ml-auto" style={{ color: 'var(--disabled)' }}>
                            {thread.workspace}
                          </span>
                        )}
                      </div>
                    </div>
                  )
                })
              )}
            </div>
          }
          secondary={
            <InboxThreadView
              thread={selectedThread}
              replyInputRef={replyInputRef}
              onToggleRead={toggleThreadRead}
              onDeleteThread={(t) => void handleDeleteThread(t)}
              onSendReply={handleSendReply}
              onJumpToPane={(t) => {
                void jumpToPaneTarget({
                  paneRef: t.paneRef,
                  paneId: t.paneId,
                  workspaceId: t.workspaceId,
                })
              }}
              onOpenApprovals={() => setPermissionDrawerOpen(true)}
              onOpenFile={(path) => void openFileInPane(path)}
              onCiteFile={(path) => insertCitation(`@${path}`, 'agent')}
            />
          }
        />
      </div>

      <InboxComposeModal
        open={composeOpen}
        projectId={activeProjectId}
        workspaceId={pane.workspaceId}
        snapshot={snapshot}
        onClose={() => setComposeOpen(false)}
        onSend={handleSendCompose}
      />
    </div>
  )
}
