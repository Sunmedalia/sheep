import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  applyMaterial,
  applyTheme,
  DEFAULT_DODO_THEME,
  loadSavedMaterial,
  themeToXterm,
} from '../theme/applyTheme'
import { getDesktopConfig, initDesktopBridge, openExternalURL } from '../api/desktop'

function installMemoryLocalStorage() {
  const store = new Map<string, string>()
  const mock: Storage = {
    get length() {
      return store.size
    },
    clear: () => store.clear(),
    getItem: (key: string) => (store.has(key) ? store.get(key)! : null),
    key: (index: number) => Array.from(store.keys())[index] ?? null,
    removeItem: (key: string) => {
      store.delete(key)
    },
    setItem: (key: string, value: string) => {
      store.set(key, String(value))
    },
  }
  vi.stubGlobal('localStorage', mock)
}

describe('Liquid Glass Material & Desktop Bridge', () => {
  beforeEach(() => {
    installMemoryLocalStorage()
  })

  afterEach(() => {
    document.documentElement.removeAttribute('data-material')
    document.documentElement.removeAttribute('data-tone')
    document.documentElement.removeAttribute('data-desktop')
    localStorage.clear()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('produces translucent xterm backgrounds matching the selected material', () => {
    expect(themeToXterm(DEFAULT_DODO_THEME, 'liquid-glass').background).toBe('rgba(0,0,0,0)')
    expect(themeToXterm(DEFAULT_DODO_THEME, 'frosted').background).toBe('rgba(30, 31, 36, 0.35)')
    expect(themeToXterm(DEFAULT_DODO_THEME, 'solid').background).toBe('#1e1f24')
  })

  it('applies and persists glass material attribute on document root', () => {
    applyMaterial('frosted')
    expect(document.documentElement.getAttribute('data-material')).toBe('frosted')
    expect(localStorage.getItem('dodo-gui-material')).toBe('frosted')
    expect(loadSavedMaterial(true)).toBe('frosted')

    applyMaterial('solid')
    expect(document.documentElement.getAttribute('data-material')).toBe('solid')
    expect(loadSavedMaterial(false)).toBe('solid')
  })

  it('defaults to liquid-glass when no material preference is stored', () => {
    expect(loadSavedMaterial(false)).toBe('liquid-glass')
    expect(loadSavedMaterial(true)).toBe('liquid-glass')
  })

  it('syncs data-tone attribute when applying dark and light themes', () => {
    applyTheme(DEFAULT_DODO_THEME)
    expect(document.documentElement.getAttribute('data-tone')).toBe('dark')

    applyTheme({ ...DEFAULT_DODO_THEME, isLight: true, tone: 'light' })
    expect(document.documentElement.getAttribute('data-tone')).toBe('light')
  })

  it('falls back cleanly to browser mode when desktop bridge endpoint is unavailable', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false, status: 404 }))
    const cfg = await initDesktopBridge()
    expect(cfg.isDesktop).toBe(false)
    expect(cfg.platform).toBe('web')
    expect(getDesktopConfig().isDesktop).toBe(false)

    const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
    openExternalURL('https://example.com')
    expect(openSpy).toHaveBeenCalledWith('https://example.com', '_blank', 'noopener,noreferrer')
  })
})
