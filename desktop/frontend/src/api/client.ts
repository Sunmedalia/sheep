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

export async function fetchHealth(): Promise<HealthResponse> {
  const res = await fetch(apiURL('/api/v1/health'), {
    credentials: apiCreds(),
    headers: apiHeaders(),
  })
  const data = await res.json()
  if (!res.ok || !data.ok) {
    throw new RPCError(data.error || 'Health check failed', res.status, data.code)
  }
  return data as HealthResponse
}

export async function fetchProjects(): Promise<ProjectSummary[]> {
  const res = await fetch(apiURL('/api/v1/projects'), {
    credentials: apiCreds(),
    headers: apiHeaders(),
  })
  const data = await res.json()
  if (!res.ok || !data.ok) {
    throw new RPCError(data.error || 'Failed to load projects', res.status, data.code)
  }
  return (data.projects || []) as ProjectSummary[]
}

export async function openProject(path: string): Promise<ProjectSummary> {
  const res = await fetch(apiURL('/api/v1/projects/open'), {
    method: 'POST',
    credentials: apiCreds(),
    headers: apiHeaders({ 'Content-Type': 'application/json' }),
    body: JSON.stringify({ path }),
  })
  const data = await res.json()
  if (!res.ok || !data.ok) {
    throw new RPCError(data.error || 'Failed to open project', res.status, data.code)
  }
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
  const data = await res.json()
  if (!res.ok || !data.ok) {
    throw new RPCError(data.error || `RPC ${action} failed`, res.status, data.code)
  }
  return data.result as T
}
