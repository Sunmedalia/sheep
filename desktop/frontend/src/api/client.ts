import { getDesktopConfig } from './desktop'
import type { HealthResponse, ProjectSummary } from './types'

export class RPCError extends Error {
  code?: string
  status: number
  constructor(message: string, status: number, code?: string) {
    super(message)
    this.name = 'RPCError'
    this.status = status
    this.code = code
  }
}

function apiURL(path: string): string {
  const cfg = getDesktopConfig()
  return cfg.isDesktop ? `${cfg.baseUrl}${path}` : path
}

function apiHeaders(extra?: Record<string, string>): Record<string, string> {
  const cfg = getDesktopConfig()
  const headers: Record<string, string> = { ...(extra || {}) }
  if (cfg.isDesktop && cfg.token) {
    headers.Authorization = `Bearer ${cfg.token}`
  }
  return headers
}

function apiCreds(): RequestCredentials {
  return getDesktopConfig().isDesktop ? 'omit' : 'same-origin'
}

async function parseJSONResponse(res: Response, fallbackMsg: string): Promise<Record<string, unknown>> {
  const text = await res.text()
  let data: Record<string, unknown> | null = null
  if (text) {
    try {
      data = JSON.parse(text) as Record<string, unknown>
    } catch {
      data = null
    }
  }
  if (!data) {
    throw new RPCError(text.trim() || res.statusText || fallbackMsg, res.status)
  }
  if (!res.ok || !data.ok) {
    const errMsg = typeof data.error === 'string' && data.error ? data.error : fallbackMsg
    const code = typeof data.code === 'string' ? data.code : undefined
    throw new RPCError(errMsg, res.status, code)
  }
  return data
}

export async function fetchHealth(): Promise<HealthResponse> {
  const res = await fetch(apiURL('/api/v1/health'), {
    credentials: apiCreds(),
    headers: apiHeaders(),
  })
  return (await parseJSONResponse(res, 'Health check failed')) as unknown as HealthResponse
}

export async function fetchProjects(): Promise<ProjectSummary[]> {
  const res = await fetch(apiURL('/api/v1/projects'), {
    credentials: apiCreds(),
    headers: apiHeaders(),
  })
  const data = await parseJSONResponse(res, 'Failed to load projects')
  return ((data.projects as ProjectSummary[] | undefined) || [])
}

export async function openProject(path: string): Promise<ProjectSummary> {
  const res = await fetch(apiURL('/api/v1/projects/open'), {
    method: 'POST',
    credentials: apiCreds(),
    headers: apiHeaders({ 'Content-Type': 'application/json' }),
    body: JSON.stringify({ path }),
  })
  const data = await parseJSONResponse(res, 'Failed to open project')
  return data.project as ProjectSummary
}

export async function callRPC<T = unknown>(
  projectId: string,
  action: string,
  payload?: unknown,
): Promise<T> {
  const res = await fetch(apiURL(`/api/v1/projects/${encodeURIComponent(projectId)}/rpc`), {
    method: 'POST',
    credentials: apiCreds(),
    headers: apiHeaders({ 'Content-Type': 'application/json' }),
    body: JSON.stringify({ action, payload: payload ?? null }),
  })
  const data = await parseJSONResponse(res, `RPC ${action} failed`)
  return data.result as T
}
