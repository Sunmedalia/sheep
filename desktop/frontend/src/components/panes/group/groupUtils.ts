import type { GroupDispatchDTO, GroupMessageDTO } from '../../../api/types'

export interface GroupRound {
  roundSeq: number
  code: string
  createdAt: string
  rootPrompt: GroupMessageDTO | null
  responses: GroupMessageDTO[]
  decisions: GroupMessageDTO[]
  activeDispatches: GroupDispatchDTO[]
}

export function avatarColor(alias: string): string {
  const palette = ['#2563eb', '#7c3aed', '#db2777', '#0d9488', '#d97706', '#059669', '#4f46e5', '#ea580c']
  let hash = 0
  for (let i = 0; i < alias.length; i++) hash = (hash * 31 + alias.charCodeAt(i)) | 0
  return palette[Math.abs(hash) % palette.length]
}

export function memberStatusColor(status?: string): string {
  switch (status) {
    case 'working':
    case 'delivering':
      return 'var(--success)'
    case 'permission':
      return 'var(--warning)'
    case 'error':
    case 'failed':
    case 'timeout':
      return 'var(--danger)'
    case 'offline':
    case 'cancelled':
      return 'var(--disabled)'
    case 'queued':
      return 'var(--info)'
    default:
      return 'var(--accent)'
  }
}

export function formatGroupRelTime(iso?: string): string {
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

export function formatTokens(n?: number): string {
  if (!n || n <= 0) return ''
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

export function buildGroupRounds(
  messages: GroupMessageDTO[],
  dispatches: GroupDispatchDTO[],
): GroupRound[] {
  const map = new Map<number, GroupRound>()
  const seqToRound = new Map<number, number>()

  for (const m of messages) {
    const r = m.roundSeq || m.groupSeq || m.seq
    seqToRound.set(m.seq, r)
    if (m.groupSeq) seqToRound.set(m.groupSeq, r)
    let round = map.get(r)
    if (!round) {
      round = {
        roundSeq: r,
        code: m.code || String(r),
        createdAt: m.createdAt || '',
        rootPrompt: null,
        responses: [],
        decisions: [],
        activeDispatches: [],
      }
      map.set(r, round)
    }
    if (m.intent === 'decision') {
      round.decisions.push(m)
      continue
    }
    if (!round.rootPrompt && m.senderType === 'human') {
      round.rootPrompt = m
      round.code = m.code || round.code
      round.createdAt = m.createdAt || round.createdAt
    } else {
      round.responses.push(m)
    }
  }

  const rounds = Array.from(map.values()).sort((a, b) => a.roundSeq - b.roundSeq)
  if (rounds.length === 0 && dispatches.length > 0) {
    const first = dispatches[0]
    return [
      {
        roundSeq: first.triggerMsgSeq || 0,
        code: first.triggerMsgCode || 'live',
        createdAt: first.createdAt || '',
        rootPrompt: null,
        responses: [],
        decisions: [],
        activeDispatches: [...dispatches],
      },
    ]
  }
  const latestRound = rounds[rounds.length - 1]

  for (const d of dispatches) {
    const rSeq = seqToRound.get(d.triggerMsgSeq)
    const target = rSeq !== undefined ? map.get(rSeq) : latestRound
    if (target) {
      target.activeDispatches.push(d)
    }
  }

  return rounds
}

export function prependMentionsIfNeeded(body: string, targets: string[]): string {
  const trimmed = body.trim()
  if (!targets.length) return trimmed
  if (targets.includes('all')) {
    return /(^|\s)@all\b/i.test(trimmed) ? trimmed : `@all ${trimmed}`.trim()
  }
  const missing = targets.filter((t) => {
    const esc = t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    return !new RegExp(`(^|\\s)@${esc}\\b`, 'i').test(trimmed)
  })
  if (missing.length === 0) return trimmed
  return `${missing.map((t) => `@${t}`).join(' ')} ${trimmed}`.trim()
}

export interface ParsedSlashAction {
  op:
    | 'decision'
    | 'stop'
    | 'clear'
    | 'compact'
    | 'discuss'
    | 'critique'
    | 'council'
    | 'summarize'
    | 'invalid'
    | 'send'
  body?: string
  error?: string
  alias?: string
  targets?: string[]
  reviewers?: string[]
  chair?: string
}

export function parseSlashShortcut(raw: string): ParsedSlashAction {
  const text = raw.trim()
  if (text === '/decision') {
    return { op: 'invalid', error: 'Usage: /decision <text>' }
  }
  if (text.startsWith('/decision ')) {
    const body = text.slice('/decision '.length).trim()
    return body ? { op: 'decision', body } : { op: 'invalid', error: 'Usage: /decision <text>' }
  }
  if (text === '/stop' || text.startsWith('/stop ')) {
    const alias = text.slice('/stop'.length).trim().replace(/^@/, '')
    return { op: 'stop', alias: alias || undefined }
  }
  if (text === '/clear') {
    return { op: 'clear' }
  }
  if (text === '/compact' || text.startsWith('/compact ')) {
    const alias = text.slice('/compact'.length).trim().replace(/^@/, '')
    return { op: 'compact', alias: alias || undefined }
  }
  if (text === '/discuss') {
    return { op: 'invalid', error: 'Usage: /discuss <topic>' }
  }
  if (text.startsWith('/discuss ')) {
    const body = text.slice('/discuss '.length).trim()
    return body ? { op: 'discuss', body } : { op: 'invalid', error: 'Usage: /discuss <topic>' }
  }
  if (text === '/critique' || text.startsWith('/critique ')) {
    const rest = text.slice('/critique'.length).trim()
    const targets = rest
      .split(/\s+/)
      .filter((t) => t.startsWith('@'))
      .map((t) => t.slice(1))
    return { op: 'critique', targets: targets.length > 0 ? targets : undefined }
  }
  if (text === '/council') {
    return { op: 'invalid', error: 'Usage: /council [@a @b] [--chair @c] <prompt>' }
  }
  if (text.startsWith('/council ')) {
    const rest = text.slice('/council '.length).trim()
    const chairMatch = rest.match(/--chair\s+@?(\S+)/)
    const chair = chairMatch ? chairMatch[1] : ''
    const cleaned = rest.replace(/--chair\s+@?\S+/, '').trim()
    const tokens = cleaned.split(/\s+/)
    const reviewers: string[] = []
    let promptIdx = 0
    for (let i = 0; i < tokens.length; i++) {
      if (tokens[i].startsWith('@')) {
        reviewers.push(tokens[i].slice(1))
        promptIdx = i + 1
      } else {
        break
      }
    }
    const body = tokens.slice(promptIdx).join(' ').trim() || cleaned
    if (!body) return { op: 'invalid', error: 'Usage: /council [@a @b] [--chair @c] <prompt>' }
    return {
      op: 'council',
      reviewers: reviewers.length > 0 ? reviewers : undefined,
      chair: chair || undefined,
      body,
    }
  }
  if (text.startsWith('/summarize')) {
    const alias = text.slice('/summarize'.length).trim().split(/\s+/)[0]?.replace(/^@/, '')
    return { op: 'summarize', alias: alias || undefined }
  }
  return { op: 'send', body: text }
}
