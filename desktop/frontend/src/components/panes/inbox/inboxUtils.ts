import type { InboxMessageDTO } from '../../../api/types'

export type InboxBucket = 'all' | 'action' | 'unread' | 'hooks' | 'sent'

export const VALID_COMPOSE_KINDS = [
  { value: 'message', label: 'Message', description: 'General note or instruction' },
  { value: 'handoff', label: 'Handoff', description: 'Transfer task context to an agent' },
  { value: 'question', label: 'Question', description: 'Request input or clarification' },
  { value: 'status', label: 'Status', description: 'Share progress or checkpoint update' },
  { value: 'alert', label: 'Alert', description: 'Important warning or notice' },
] as const

export const ACTION_KINDS = new Set([
  'permission',
  'blocked',
  'question',
  'error',
  'worker_failed',
  'handoff',
  'merge_ready',
])

export const HOOK_KINDS = new Set([
  'hook',
  'done',
  'worker_done',
  'status',
  'dispatch',
  'alert',
  'event',
])

export interface InboxThread {
  id: number
  code?: string
  title: string
  root: InboxMessageDTO
  messages: InboxMessageDTO[] // chronological ascending
  latest: InboxMessageDTO
  unreadIds: number[]
  participants: string[]
  hasAction: boolean
  hasPermission: boolean
  hasHook: boolean
  hasHuman: boolean
  hasSuperseded: boolean
  allExpired: boolean
  filePath?: string
  paneRef?: string
  paneId?: number
  workspaceId?: number
  workspace?: string
}

export function isMessageUnread(msg: InboxMessageDTO): boolean {
  return !msg.expired && !msg.readBy?.human
}

export function isMessageSuperseded(msg: InboxMessageDTO): boolean {
  return Boolean(msg.supersededBy || msg.supersededByCode)
}

export function formatInboxRelTime(iso?: string): string {
  if (!iso) return ''
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return ''
  const diff = Math.max(0, Math.floor((Date.now() - ts) / 1000))
  if (diff < 10) return 'now'
  if (diff < 60) return `${diff}s ago`
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`
  return `${Math.floor(diff / 86400)}d ago`
}

export function kindBadgeColor(kind?: string): string {
  switch ((kind || '').toLowerCase()) {
    case 'handoff':
    case 'merge_ready':
      return 'var(--accent)'
    case 'question':
    case 'permission':
    case 'blocked':
    case 'alert':
      return 'var(--warning)'
    case 'error':
    case 'worker_failed':
      return 'var(--danger)'
    case 'done':
    case 'worker_done':
      return 'var(--success)'
    case 'hook':
    case 'status':
    case 'dispatch':
    case 'event':
      return 'var(--info)'
    default:
      return 'var(--muted)'
  }
}

export function groupMessagesIntoThreads(messages: InboxMessageDTO[]): InboxThread[] {
  const byId = new Map<number, InboxMessageDTO>()
  const byCode = new Map<string, InboxMessageDTO>()
  for (const m of messages) {
    byId.set(m.id, m)
    if (m.code) byCode.set(m.code, m)
  }

  const findRootId = (msg: InboxMessageDTO): number => {
    const visited = new Set<number>([msg.id])
    let cur: InboxMessageDTO = msg
    while (true) {
      let parent: InboxMessageDTO | undefined
      if (cur.replyTo && byId.has(cur.replyTo)) {
        parent = byId.get(cur.replyTo)
      } else if (cur.replyToCode && byCode.has(cur.replyToCode)) {
        parent = byCode.get(cur.replyToCode)
      }
      if (!parent || visited.has(parent.id)) {
        return cur.id
      }
      visited.add(parent.id)
      cur = parent
    }
  }

  const buckets = new Map<number, InboxMessageDTO[]>()
  for (const m of messages) {
    const rootId = findRootId(m)
    const list = buckets.get(rootId)
    if (list) list.push(m)
    else buckets.set(rootId, [m])
  }

  const threads: InboxThread[] = []
  for (const [rootId, rawList] of buckets.entries()) {
    const sorted = [...rawList].sort((a, b) => {
      const ta = Date.parse(a.timestamp) || 0
      const tb = Date.parse(b.timestamp) || 0
      return ta - tb || a.id - b.id
    })
    const root = byId.get(rootId) || sorted[0]
    const latest = sorted[sorted.length - 1]
    const participantsSet = new Set<string>()
    const unreadIds: number[] = []
    let hasPermission = false
    let hasHook = false
    let hasHuman = false
    let hasAction = false
    let filePath: string | undefined
    let paneRef: string | undefined
    let paneId: number | undefined
    let workspaceId: number | undefined
    let workspace: string | undefined

    for (const m of sorted) {
      if (m.from) participantsSet.add(m.from)
      if (m.to && m.to !== '*') participantsSet.add(m.to)
      if (isMessageUnread(m)) unreadIds.push(m.id)
      const k = (m.kind || '').toLowerCase()
      const ev = (m.event || '').toLowerCase()
      if (k === 'permission' || k === 'blocked' || ev.includes('permission')) {
        hasPermission = true
      }
      if (HOOK_KINDS.has(k) || ev.includes('hook') || ev.includes('stop') || ev.includes('notify')) {
        hasHook = true
      }
      if (m.from === 'human' || k === 'message' || k === 'reply') {
        hasHuman = true
      }
      if (
        !m.expired &&
        !isMessageSuperseded(m) &&
        (ACTION_KINDS.has(k) || ev.includes('permission') || ev.includes('error'))
      ) {
        hasAction = true
      }
      if (m.filePath) filePath = m.filePath
      if (m.paneRef) paneRef = m.paneRef
      if (m.paneId) paneId = m.paneId
      if (m.workspaceId) workspaceId = m.workspaceId
      if (m.workspace) workspace = m.workspace
    }

    const allExpired = sorted.every((m) => Boolean(m.expired))
    const hasSuperseded = sorted.some((m) => isMessageSuperseded(m))
    // Action bucket also captures unread direct non-expired messages needing triage
    if (!allExpired && unreadIds.some((id) => {
      const msg = byId.get(id)
      return msg && !isMessageSuperseded(msg) && msg.from !== 'human' && (ACTION_KINDS.has((msg.kind || '').toLowerCase()) || !HOOK_KINDS.has((msg.kind || '').toLowerCase()))
    })) {
      hasAction = true
    }

    threads.push({
      id: root.id,
      code: root.code,
      title: root.title || latest.title || '(no subject)',
      root,
      messages: sorted,
      latest,
      unreadIds,
      participants: Array.from(participantsSet),
      hasAction,
      hasPermission,
      hasHook,
      hasHuman,
      hasSuperseded,
      allExpired,
      filePath,
      paneRef,
      paneId,
      workspaceId,
      workspace,
    })
  }

  return threads.sort((a, b) => {
    const ta = Date.parse(a.latest.timestamp) || 0
    const tb = Date.parse(b.latest.timestamp) || 0
    return tb - ta || b.latest.id - a.latest.id
  })
}

export function matchesInboxBucket(thread: InboxThread, bucket: InboxBucket): boolean {
  switch (bucket) {
    case 'action':
      return thread.hasAction
    case 'unread':
      return thread.unreadIds.length > 0
    case 'hooks':
      return thread.hasHook
    case 'sent':
      return thread.hasHuman
    case 'all':
    default:
      return true
  }
}

export function defaultReplyTarget(thread: InboxThread): string {
  for (let i = thread.messages.length - 1; i >= 0; i--) {
    const m = thread.messages[i]
    if (m.from && m.from !== 'human') return m.from
  }
  return thread.root.to || '*'
}
