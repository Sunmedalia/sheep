import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Check, ChevronDown, Search } from 'lucide-react'

export interface PopoverOption {
  value: string
  label: string
  group?: string
  description?: string
  badge?: string
  tone?: 'default' | 'accent' | 'success' | 'warning' | 'danger' | 'info'
}

interface PopoverSelectProps {
  value: string
  options: PopoverOption[]
  onChange: (value: string) => void
  placeholder?: string
  ariaLabel?: string
  title?: string
  icon?: React.ReactNode
  searchable?: boolean
  align?: 'left' | 'right'
  placement?: 'bottom' | 'top'
  compact?: boolean
  tone?: PopoverOption['tone']
  className?: string
  maxWidth?: number | string
}

function toneColor(tone?: PopoverOption['tone']): string {
  switch (tone) {
    case 'accent': return 'var(--accent)'
    case 'success': return 'var(--success)'
    case 'warning': return 'var(--warning)'
    case 'danger': return 'var(--danger)'
    case 'info': return 'var(--info)'
    default: return 'var(--fg)'
  }
}

export const PopoverSelect: React.FC<PopoverSelectProps> = ({
  value,
  options,
  onChange,
  placeholder = 'Select...',
  ariaLabel,
  title,
  icon,
  searchable,
  align = 'left',
  placement = 'bottom',
  compact,
  tone,
  className = '',
  maxWidth = 220,
}) => {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const rootRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<HTMLInputElement>(null)

  const selected = useMemo(
    () => options.find((o) => o.value === value),
    [options, value],
  )

  const showSearch = searchable ?? options.length > 8

  useEffect(() => {
    if (!open) return
    setQuery('')
    if (showSearch) {
      window.setTimeout(() => searchRef.current?.focus(), 10)
    }
    const onDocDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false)
      }
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', onDocDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onDocDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open, showSearch])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return options
    return options.filter(
      (o) =>
        o.label.toLowerCase().includes(q) ||
        (o.group || '').toLowerCase().includes(q) ||
        (o.description || '').toLowerCase().includes(q) ||
        o.value.toLowerCase().includes(q),
    )
  }, [options, query])

  const grouped = useMemo(() => {
    const sections: Array<{ group: string; items: PopoverOption[] }> = []
    const byKey = new Map<string, PopoverOption[]>()
    for (const opt of filtered) {
      const g = opt.group || ''
      let arr = byKey.get(g)
      if (!arr) {
        arr = []
        byKey.set(g, arr)
        sections.push({ group: g, items: arr })
      }
      arr.push(opt)
    }
    return sections
  }, [filtered])

  const effectiveTone = tone || selected?.tone

  return (
    <div ref={rootRef} className={`relative inline-flex ${className}`}>
      <button
        type="button"
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        title={title}
        onClick={() => setOpen((v) => !v)}
        style={{
          maxWidth,
          background:
            effectiveTone && effectiveTone !== 'default'
              ? `color-mix(in srgb, ${toneColor(effectiveTone)} 11%, var(--raised))`
              : 'var(--raised)',
          color: effectiveTone && effectiveTone !== 'default' ? toneColor(effectiveTone) : 'var(--fg)',
          border: `1px solid ${
            open
              ? 'var(--accent)'
              : effectiveTone && effectiveTone !== 'default'
                ? `color-mix(in srgb, ${toneColor(effectiveTone)} 35%, var(--border))`
                : 'var(--border)'
          }`,
        }}
        className={`${compact ? 'h-6 px-2 text-[11px]' : 'h-7 px-2.5 text-[11.5px]'} rounded-full inline-flex items-center gap-1.5 font-medium transition-colors hover:brightness-95 whitespace-nowrap`}
      >
        {icon && <span className="shrink-0 opacity-85 flex items-center">{icon}</span>}
        <span className="truncate">{selected?.label || placeholder}</span>
        <ChevronDown size={11} className="shrink-0 opacity-60" />
      </button>

      {open && (
        <div
          role="listbox"
          className={`dodo-context-menu absolute z-[70] min-w-[210px] max-w-[300px] p-1.5 flex flex-col gap-1 ${
            placement === 'top' ? 'bottom-full mb-1.5' : 'top-full mt-1.5'
          } ${align === 'right' ? 'right-0' : 'left-0'}`}
        >
          {showSearch && (
            <div className="relative mb-0.5">
              <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
              <input
                ref={searchRef}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter..."
                className="w-full h-7 pl-6 pr-2 rounded-[6px] text-[11.5px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
            </div>
          )}

          <div className="max-h-64 overflow-y-auto flex flex-col gap-0.5">
            {grouped.length === 0 ? (
              <div className="px-2.5 py-3 text-center text-[11.5px]" style={{ color: 'var(--muted)' }}>
                No matches
              </div>
            ) : (
              grouped.map((sec) => (
                <div key={sec.group || '__default'}>
                  {sec.group && (
                    <div
                      className="px-2 pt-1.5 pb-0.5 text-[9.5px] uppercase tracking-wider font-semibold"
                      style={{ color: 'var(--muted)' }}
                    >
                      {sec.group}
                    </div>
                  )}
                  {sec.items.map((opt) => {
                    const isSel = opt.value === value
                    return (
                      <button
                        key={opt.value}
                        type="button"
                        role="option"
                        aria-selected={isSel}
                        onClick={() => {
                          onChange(opt.value)
                          setOpen(false)
                        }}
                        className="w-full px-2 py-1.5 rounded-[6px] flex items-center justify-between gap-2 text-left text-[11.5px] transition-colors hover:bg-[var(--raised)]"
                        style={{
                          background: isSel ? 'var(--selection)' : undefined,
                          color: opt.tone && opt.tone !== 'default' ? toneColor(opt.tone) : 'var(--fg)',
                        }}
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate font-medium">{opt.label}</span>
                            {opt.badge && (
                              <span
                                className="px-1 py-0.2 rounded text-[9px] uppercase font-semibold shrink-0"
                                style={{ background: 'var(--raised)', color: 'var(--muted)' }}
                              >
                                {opt.badge}
                              </span>
                            )}
                          </div>
                          {opt.description && (
                            <div className="text-[10.5px] truncate mt-0.5" style={{ color: 'var(--muted)' }}>
                              {opt.description}
                            </div>
                          )}
                        </div>
                        {isSel && <Check size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />}
                      </button>
                    )
                  })}
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  )
}
