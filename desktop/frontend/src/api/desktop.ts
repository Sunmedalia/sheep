export interface DesktopConfig {
  isDesktop: boolean
  platform: string
  baseUrl: string
  wsBaseUrl: string
  token: string
  supportsLiquidGlass: boolean
}

const DEFAULT_DESKTOP_CONFIG: DesktopConfig = {
  isDesktop: false,
  platform: 'web',
  baseUrl: '',
  wsBaseUrl: '',
  token: '',
  supportsLiquidGlass: false,
}

let cachedConfig: DesktopConfig = DEFAULT_DESKTOP_CONFIG

export async function initDesktopBridge(): Promise<DesktopConfig> {
  try {
    const res = await fetch('/__dodo_desktop/config', { cache: 'no-store' })
    if (!res.ok) {
      cachedConfig = DEFAULT_DESKTOP_CONFIG
      return DEFAULT_DESKTOP_CONFIG
    }
    const ct = res.headers.get('content-type') || ''
    if (!ct.includes('application/json')) {
      cachedConfig = DEFAULT_DESKTOP_CONFIG
      return DEFAULT_DESKTOP_CONFIG
    }
    const data = (await res.json()) as Partial<DesktopConfig>
    if (!data.isDesktop || !data.baseUrl) {
      cachedConfig = DEFAULT_DESKTOP_CONFIG
      return DEFAULT_DESKTOP_CONFIG
    }
    cachedConfig = {
      isDesktop: true,
      platform: data.platform || 'darwin',
      baseUrl: data.baseUrl.replace(/\/+$/, ''),
      wsBaseUrl: (data.wsBaseUrl || data.baseUrl.replace(/^http/, 'ws')).replace(/\/+$/, ''),
      token: data.token || '',
      supportsLiquidGlass: Boolean(data.supportsLiquidGlass),
    }
    document.documentElement.setAttribute('data-desktop', cachedConfig.platform)
    return cachedConfig
  } catch {
    cachedConfig = DEFAULT_DESKTOP_CONFIG
    return DEFAULT_DESKTOP_CONFIG
  }
}

export function getDesktopConfig(): DesktopConfig {
  return cachedConfig
}

export async function openNativeFolderDialog(): Promise<string | null> {
  if (!cachedConfig.isDesktop) return null
  try {
    const res = await fetch('/__dodo_desktop/pick-folder', { method: 'POST' })
    if (!res.ok) return null
    const data = (await res.json()) as { ok?: boolean; path?: string }
    return data.ok && data.path ? data.path : null
  } catch {
    return null
  }
}

export function setDesktopAppearance(isLight: boolean): void {
  if (!cachedConfig.isDesktop) return
  void fetch('/__dodo_desktop/appearance', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ isLight }),
  }).catch(() => {})
}

export function setDesktopDockBadge(count: number): void {
  if (!cachedConfig.isDesktop) return
  void fetch('/__dodo_desktop/badge', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ count: Math.max(0, Math.floor(count)) }),
  }).catch(() => {})
}

export function openExternalURL(url: string): void {
  if (!url) return
  if (cachedConfig.isDesktop) {
    void fetch('/__dodo_desktop/open-external', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url }),
    }).catch(() => {})
    return
  }
  window.open(url, '_blank', 'noopener,noreferrer')
}

export async function revealInFinder(path: string): Promise<boolean> {
  if (!cachedConfig.isDesktop || !path) return false
  try {
    const res = await fetch('/__dodo_desktop/reveal-in-finder', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path }),
    })
    if (!res.ok) return false
    const data = (await res.json()) as { ok?: boolean }
    return Boolean(data.ok)
  } catch {
    return false
  }
}
