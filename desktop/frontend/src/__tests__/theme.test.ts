import { afterEach, describe, expect, it } from 'vitest'
import {
  applyTheme,
  DEFAULT_DODO_THEME,
  DEFAULT_MIST_NAVY_THEME,
  themeToCSSVars,
  themeToXterm,
} from '../theme/applyTheme'

describe('theme mapping', () => {
  afterEach(() => {
    document.documentElement.removeAttribute('data-tone')
    document.documentElement.removeAttribute('data-chrome-tone')
  })

  it('maps Dodo theme palette to CSS variables and ANSI slots', () => {
    const vars = themeToCSSVars(DEFAULT_DODO_THEME)
    expect(vars['--bg']).toBe('#1e1f24')
    expect(vars['--accent']).toBe('#8dbeff')
    expect(vars['--ansi-0']).toBe('#191a20')
    expect(vars['--ansi-15']).toBe('#fdfeff')
  })

  it('maps Dodo theme palette to xterm.js theme object', () => {
    const xt = themeToXterm(DEFAULT_DODO_THEME)
    expect(xt.background).toBe(DEFAULT_DODO_THEME.background)
    expect(xt.foreground).toBe(DEFAULT_DODO_THEME.foreground)
    expect(xt.cursor).toBe(DEFAULT_DODO_THEME.accent)
    expect(xt.brightGreen).toBe(DEFAULT_DODO_THEME.ansi[10])
  })

  it('maps Mist & Navy dual-tone contrast tokens and chrome polarity', () => {
    const vars = themeToCSSVars(DEFAULT_MIST_NAVY_THEME)
    expect(vars['--canvas-bg']).toBe('#e2e8f2')
    expect(vars['--sidebar-bg']).toBe('#131e33')
    expect(vars['--topbar-bg']).toBe('#121c30')
    expect(vars['--rail-bg']).toBe('#0e1728')
    expect(vars['--accent']).toBe('#2563eb')
    expect(vars['--accent-2']).toBe('#d97706')

    applyTheme(DEFAULT_MIST_NAVY_THEME)
    expect(document.documentElement.getAttribute('data-tone')).toBe('light')
    expect(document.documentElement.getAttribute('data-chrome-tone')).toBe('dark')
  })
})
