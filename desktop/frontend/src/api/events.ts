import { getDesktopConfig } from './desktop'
import type { MuxEvent, ProjectSummary } from './types'

export type EventsMessage =
  | { type: 'ready'; projectId: string }
  | { type: 'projects'; projects: ProjectSummary[] }
  | { type: 'event'; projectId: string; event: MuxEvent }
  | { type: 'ping'; ts: number }
  | { type: 'error'; error: string }

export interface EventsClientOptions {
  projectId: string
  onMessage: (msg: EventsMessage) => void
  onStatus: (status: 'connected' | 'reconnecting' | 'disconnected', isReconnect?: boolean) => void
}

export function connectEventsWS(opts: EventsClientOptions): () => void {
  let closed = false
  let ws: WebSocket | null = null
  let timer: number | null = null
  let attempt = 0
  let everOpened = false

  const cfg = getDesktopConfig()
  const wsProto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const params = new URLSearchParams({ projectId: opts.projectId })
  if (cfg.isDesktop && cfg.token) params.set('token', cfg.token)
  const wsBase = cfg.isDesktop ? cfg.wsBaseUrl : `${wsProto}//${window.location.host}`
  const url = `${wsBase}/api/v1/events/ws?${params.toString()}`

  const connect = () => {
    if (closed) return
    if (attempt > 0) opts.onStatus('reconnecting')
    ws = new WebSocket(url)

    ws.onopen = () => {
      if (closed) {
        ws?.close()
        return
      }
      const isReconnect = everOpened
      everOpened = true
      attempt = 0
      opts.onStatus('connected', isReconnect)
    }

    ws.onmessage = (ev) => {
      if (closed) return
      try {
        const msg = JSON.parse(String(ev.data)) as EventsMessage
        opts.onMessage(msg)
      } catch {
        // ignore malformed frame
      }
    }

    ws.onclose = () => {
      if (closed) return
      opts.onStatus('reconnecting')
      attempt = Math.min(attempt + 1, 6)
      const delay = Math.min(500 * Math.pow(1.6, attempt), 8000)
      timer = window.setTimeout(connect, delay)
    }

    ws.onerror = () => {
      ws?.close()
    }
  }

  connect()

  return () => {
    closed = true
    if (timer !== null) window.clearTimeout(timer)
    if (ws) {
      ws.onclose = null
      ws.close()
    }
    opts.onStatus('disconnected')
  }
}
