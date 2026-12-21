import { getDesktopConfig } from './desktop'

export const WS_FRAME_DATA = 0x00
export const WS_FRAME_CONTROL = 0x01

export interface PTYControlEvent {
  type: 'pty.init' | 'pty.data' | 'pty.exited' | 'pty.error'
  paneUid?: string
  termTabId?: number
  title?: string
  cwd?: string
  cols?: number
  rows?: number
  exited?: boolean
  exitCode?: number
  error?: string
}

export interface PTYStreamOptions {
  projectId: string
  target: string
  termTabId?: number
  onData: (chunk: Uint8Array) => void
  onControl: (ev: PTYControlEvent) => void
  onStatus?: (status: 'connecting' | 'open' | 'closed') => void
}

export interface PTYStreamHandle {
  sendInput: (text: string) => void
  sendBytes: (bytes: Uint8Array) => void
  sendResize: (cols: number, rows: number) => void
  close: () => void
}

const encoder = new TextEncoder()
const decoder = new TextDecoder()

export function connectPTYStream(opts: PTYStreamOptions): PTYStreamHandle {
  const cfg = getDesktopConfig()
  const wsProto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const params = new URLSearchParams({
    projectId: opts.projectId,
    target: opts.target,
  })
  if (opts.termTabId && opts.termTabId > 0) {
    params.set('tabId', String(opts.termTabId))
  }
  if (cfg.isDesktop && cfg.token) {
    params.set('token', cfg.token)
  }
  const wsBase = cfg.isDesktop ? cfg.wsBaseUrl : `${wsProto}//${window.location.host}`
  const url = `${wsBase}/api/v1/pty/ws?${params.toString()}`

  let closed = false
  let ws: WebSocket | null = null
  let reconnectTimer: number | null = null
  let attempt = 0

  const sendFramed = (tag: number, body: Uint8Array) => {
    if (!ws || ws.readyState !== WebSocket.OPEN) return
    const frame = new Uint8Array(1 + body.length)
    frame[0] = tag
    frame.set(body, 1)
    ws.send(frame)
  }

  const open = () => {
    if (closed) return
    opts.onStatus?.('connecting')
    ws = new WebSocket(url)
    ws.binaryType = 'arraybuffer'

    ws.onopen = () => {
      attempt = 0
      opts.onStatus?.('open')
    }

    ws.onmessage = (ev) => {
      if (!(ev.data instanceof ArrayBuffer)) return
      const view = new Uint8Array(ev.data)
      if (view.length === 0) return
      const tag = view[0]
      const body = view.subarray(1)
      if (tag === WS_FRAME_DATA) {
        opts.onData(body)
      } else if (tag === WS_FRAME_CONTROL) {
        try {
          const ctrl = JSON.parse(decoder.decode(body)) as PTYControlEvent
          opts.onControl(ctrl)
        } catch {
          // ignore malformed control frame
        }
      }
    }

    ws.onclose = () => {
      if (closed) return
      opts.onStatus?.('closed')
      if (attempt < 4) {
        attempt++
        reconnectTimer = window.setTimeout(open, 500 * attempt)
      }
    }

    ws.onerror = () => {
      ws?.close()
    }
  }

  open()

  return {
    sendInput: (text: string) => sendFramed(WS_FRAME_DATA, encoder.encode(text)),
    sendBytes: (bytes: Uint8Array) => sendFramed(WS_FRAME_DATA, bytes),
    sendResize: (cols: number, rows: number) => {
      if (cols <= 0 || rows <= 0) return
      const payload = encoder.encode(JSON.stringify({ type: 'resize', cols, rows }))
      sendFramed(WS_FRAME_CONTROL, payload)
    },
    close: () => {
      closed = true
      if (reconnectTimer !== null) window.clearTimeout(reconnectTimer)
      if (ws) {
        ws.onclose = null
        ws.close()
      }
    },
  }
}
