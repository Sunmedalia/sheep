import { getDesktopConfig, setDesktopAppearance } from '../api/desktop'
import type { DensityMode, GlassMaterial, GUIThemeDTO } from '../api/types'

export const DEFAULT_MIST_NAVY_THEME: GUIThemeDTO = {
  name: 'mist-navy',
  label: 'Mist & Navy',
  description: 'Light · porcelain & deep navy',
  category: 'contrast',
  tagline: 'Porcelain & Navy — airy porcelain canvas with deep navy chrome',
  tone: 'light',
  isLight: true,
  background: '#e9eef6',
  foreground: '#182234',
  surface: '#f2f5fa',
  raised: '#e9eef6',
  chromeBg: '#121c30',
  muted: '#4d5b73',
  disabled: '#6c7a91',
  accent: '#2563eb',
  accentSecondary: '#d97706',
  onAccent: '#ffffff',
  border: '#cdd6e5',
  borderFocus: '#2563eb',
  selection: '#d5e2f8',
  success: '#157a4b',
  warning: '#a35700',
  danger: '#c42b3b',
  info: '#1668a8',
  diffAddBg: '#dcf2e6',
  diffAddFg: '#115d38',
  diffDelBg: '#fae2e4',
  diffDelFg: '#9e1f2d',
  ansi: [
    '#182234', '#c42b3b', '#157a4b', '#945000',
    '#1e56b8', '#7a3eb1', '#0e6b78', '#4e5b70',
    '#5c697e', '#a6202e', '#10603a', '#7a4200',
    '#174696', '#642e96', '#0a5863', '#24324a',
  ],
  canvasBg: '#e2e8f2',
  sidebarBg: '#131e33',
  sidebarSurface: '#1b2a47',
  sidebarFg: '#eaf0fa',
  sidebarMuted: '#95a9c7',
  sidebarBorder: '#223456',
  sidebarActiveBg: '#203254',
  sidebarAccent: '#6ea6ff',
  sidebarIsLight: false,
  railBg: '#0e1728',
  railFg: '#a1b4d2',
  railActiveBg: '#1d2d4d',
  topbarBg: '#121c30',
  topbarFg: '#eef3fc',
  topbarMuted: '#95a9c7',
  topbarBorder: '#203152',
  topbarActiveBg: '#1f3050',
  swatches: ['#131e33', '#e2e8f2', '#2563eb', '#d97706'],
}

export const DEFAULT_DODO_THEME: GUIThemeDTO = {
  name: 'dodo',
  label: 'dodo',
  description: 'Dark · slate & sky blue',
  tone: 'dark',
  isLight: false,
  background: '#1e1f24',
  foreground: '#f6f8ff',
  surface: '#23252c',
  raised: '#2b2e37',
  chromeBg: '#23252c',
  muted: '#c5cddf',
  disabled: '#a9b3c7',
  accent: '#8dbeff',
  onAccent: '#101318',
  border: '#424653',
  borderFocus: '#8dbeff',
  selection: '#35445d',
  success: '#94dbb3',
  warning: '#f2e09c',
  danger: '#ff96a8',
  info: '#86d9e2',
  diffAddBg: '#20332f',
  diffAddFg: '#a3e5ba',
  diffDelBg: '#38262f',
  diffDelFg: '#ffa0b0',
  ansi: [
    '#191a20', '#ee8094', '#84cda0', '#e3d38b',
    '#83b4f5', '#c4a1f2', '#76cacd', '#e1e6f2',
    '#b8c2d7', '#ff96a8', '#a3e5ba', '#f2e09c',
    '#9bc9ff', '#d5b9ff', '#94e4e9', '#fdfeff',
  ],
}

export function themeToCSSVars(theme: GUIThemeDTO): Record<string, string> {
  const vars: Record<string, string> = {
    '--bg': theme.background,
    '--surface': theme.surface,
    '--raised': theme.raised,
    '--chrome': theme.chromeBg,
    '--fg': theme.foreground,
    '--muted': theme.muted,
    '--disabled': theme.disabled,
    '--accent': theme.accent,
    '--accent-2': theme.accentSecondary || theme.info || theme.accent,
    '--on-accent': theme.onAccent,
    '--on-success': theme.isLight ? '#ffffff' : '#0b1410',
    '--on-warning': theme.isLight ? '#ffffff' : '#1a1306',
    '--on-danger': theme.isLight ? '#ffffff' : '#1c080c',
    '--on-info': theme.isLight ? '#ffffff' : '#081519',
    '--border': theme.border,
    '--border-focus': theme.borderFocus || theme.accent,
    '--selection': theme.selection,
    '--success': theme.success,
    '--warning': theme.warning,
    '--danger': theme.danger,
    '--info': theme.info,
    '--diff-add-bg': theme.diffAddBg,
    '--diff-add-fg': theme.diffAddFg,
    '--diff-del-bg': theme.diffDelBg,
    '--diff-del-fg': theme.diffDelFg,
    '--canvas-bg': theme.canvasBg || theme.background,
    '--sidebar-bg': theme.sidebarBg || theme.chromeBg,
    '--sidebar-surface': theme.sidebarSurface || theme.raised,
    '--sidebar-fg': theme.sidebarFg || theme.foreground,
    '--sidebar-muted': theme.sidebarMuted || theme.muted,
    '--sidebar-border': theme.sidebarBorder || theme.border,
    '--sidebar-active': theme.sidebarActiveBg || theme.selection,
    '--sidebar-accent': theme.sidebarAccent || theme.accent,
    '--rail-bg': theme.railBg || theme.sidebarBg || theme.chromeBg,
    '--rail-fg': theme.railFg || theme.sidebarMuted || theme.muted,
    '--rail-active': theme.railActiveBg || theme.sidebarActiveBg || theme.selection,
    '--topbar-bg': theme.topbarBg || theme.chromeBg,
    '--topbar-fg': theme.topbarFg || theme.foreground,
    '--topbar-muted': theme.topbarMuted || theme.muted,
    '--topbar-border': theme.topbarBorder || theme.border,
    '--topbar-active': theme.topbarActiveBg || theme.raised,
  }
  theme.ansi.forEach((hex, idx) => {
    vars[`--ansi-${idx}`] = hex
  })
  return vars
}

export function applyTheme(theme: GUIThemeDTO): void {
  const root = document.documentElement
  const vars = themeToCSSVars(theme)
  for (const [k, v] of Object.entries(vars)) {
    root.style.setProperty(k, v)
  }
  const chromeIsLight = theme.sidebarIsLight ?? theme.isLight
  root.style.colorScheme = theme.isLight ? 'light' : 'dark'
  root.setAttribute('data-tone', theme.isLight ? 'light' : 'dark')
  root.setAttribute('data-chrome-tone', chromeIsLight ? 'light' : 'dark')
  setDesktopAppearance(Boolean(chromeIsLight))
}

export function applyDensity(density: DensityMode): void {
  document.documentElement.setAttribute('data-density', density)
  try {
    localStorage.setItem('dodo-gui-density', density)
  } catch {
    // ignore storage errors
  }
}

export function loadSavedDensity(): DensityMode {
  try {
    const raw = localStorage.getItem('dodo-gui-density')
    if (raw === 'compact' || raw === 'balanced' || raw === 'comfortable') {
      return raw
    }
  } catch {
    // ignore
  }
  return 'balanced'
}

export function applyMaterial(material: GlassMaterial): void {
  document.documentElement.setAttribute('data-material', material)
  try {
    localStorage.setItem('dodo-gui-material', material)
  } catch {
    // ignore storage errors
  }
}

export function loadSavedMaterial(): GlassMaterial {
  const cfg = getDesktopConfig()
  const forceNoLG = cfg.isDesktop && !cfg.supportsLiquidGlass
  try {
    const raw = localStorage.getItem('dodo-gui-material')
    if (raw === 'liquid-glass') {
      return forceNoLG ? 'frosted' : 'liquid-glass'
    }
    if (raw === 'frosted' || raw === 'solid') {
      return raw
    }
  } catch {
    // ignore
  }
  return forceNoLG ? 'frosted' : 'liquid-glass'
}

function hexToRgba(hex: string, alpha: number): string {
  const clean = hex.replace('#', '').trim()
  if (clean.length !== 6) return hex
  const r = parseInt(clean.slice(0, 2), 16)
  const g = parseInt(clean.slice(2, 4), 16)
  const b = parseInt(clean.slice(4, 6), 16)
  return `rgba(${r}, ${g}, ${b}, ${alpha})`
}

export function themeToXterm(theme: GUIThemeDTO, material: GlassMaterial = 'solid') {
  const a = theme.ansi
  const alpha = material === 'liquid-glass' ? 0.0 : material === 'frosted' ? 0.35 : 1.0
  return {
    background: alpha === 0 ? 'rgba(0,0,0,0)' : alpha < 1 ? hexToRgba(theme.background, alpha) : theme.background,
    foreground: theme.foreground,
    cursor: theme.accent,
    cursorAccent: theme.background,
    selectionBackground: theme.selection,
    black: a[0],
    red: a[1],
    green: a[2],
    yellow: a[3],
    blue: a[4],
    magenta: a[5],
    cyan: a[6],
    white: a[7],
    brightBlack: a[8],
    brightRed: a[9],
    brightGreen: a[10],
    brightYellow: a[11],
    brightBlue: a[12],
    brightMagenta: a[13],
    brightCyan: a[14],
    brightWhite: a[15],
  }
}
