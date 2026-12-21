import React, { useEffect, useRef, useState } from 'react'
import { Minimize2 } from 'lucide-react'

interface ContextRingProps {
  ctxPct: number
  ctxUsed: number
  ctxWindow: number
  cachePct: number
  costUsd?: number
  hasPricing?: boolean
  speedTps?: number
  stateLabel: string
  onCompact: () => void
}

function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

export const ContextRing: React.FC<ContextRingProps> = ({
  ctxPct,
  ctxUsed,
  ctxWindow,
  cachePct,
  costUsd,
  hasPricing,
  speedTps,
  stateLabel,
  onCompact,
}) => {
  const [open, setOpen] = useState(false)
  const [pinned, setPinned] = useState(false)
  const wrapRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!pinned) return
    const onDocDown = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setPinned(false)
        setOpen(false)
      }
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        setPinned(false)
        setOpen(false)
      }
    }
    document.addEventListener('mousedown', onDocDown)
    window.addEventListener('keydown', onKey, true)
    return () => {
      document.removeEventListener('mousedown', onDocDown)
      window.removeEventListener('keydown', onKey, true)
    }
  }, [pinned])

  const clamped = Math.max(0, Math.min(100, ctxPct))
  const r = 7.2
  const circumference = 2 * Math.PI * r
  const dashOffset = circumference * (1 - clamped / 100)
  const ringColor =
    clamped > 85 ? 'var(--danger)' : clamped > 65 ? 'var(--warning)' : 'var(--accent)'

  const visible = open || pinned

  return (
    <div
      ref={wrapRef}
      className="relative inline-flex items-center"
      onMouseEnter={() => setOpen(true)}
      onMouseLeave={() => {
        if (!pinned) setOpen(false)
      }}
    >
      <button
        type="button"
        data-testid="ctx-ring"
        aria-label={`Context usage ${clamped}%`}
        aria-expanded={visible}
        onClick={() => {
          setPinned((v) => {
            const next = !v
            setOpen(next)
            return next
          })
        }}
        className="h-7 px-2 rounded-full inline-flex items-center gap-1.5 text-[11px] font-mono-code tabular-nums hover:bg-[var(--raised)] transition-colors cursor-pointer"
        style={{ color: clamped > 85 ? 'var(--danger)' : clamped > 65 ? 'var(--warning)' : 'var(--muted)' }}
      >
        <svg width="18" height="18" viewBox="0 0 18 18" className="-rotate-90 shrink-0" aria-hidden="true">
          <circle
            cx="9"
            cy="9"
            r={r}
            fill="none"
            stroke="color-mix(in srgb, var(--fg) 14%, transparent)"
            strokeWidth="2.3"
          />
          <circle
            cx="9"
            cy="9"
            r={r}
            fill="none"
            stroke={ringColor}
            strokeWidth="2.3"
            strokeLinecap="round"
            strokeDasharray={circumference}
            strokeDashoffset={dashOffset}
            style={{ transition: 'stroke-dashoffset 220ms ease, stroke 180ms ease' }}
          />
        </svg>
        <span>{clamped}%</span>
      </button>

      {visible && (
        <div
          role="dialog"
          aria-label="Context details"
          className="dodo-context-menu absolute bottom-full right-0 mb-2 w-60 p-3 z-40 flex flex-col gap-2 text-[11.5px]"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="font-semibold" style={{ color: 'var(--fg)' }}>Context Window</span>
            <span
              className="px-1.5 py-0.2 rounded-full text-[9.5px] uppercase font-semibold"
              style={{ background: 'var(--raised)', color: 'var(--muted)' }}
            >
              {stateLabel}
            </span>
          </div>

          <div className="flex flex-col gap-1 font-mono-code text-[11px] tabular-nums">
            <div className="flex items-center justify-between">
              <span style={{ color: 'var(--muted)' }}>Usage</span>
              <span style={{ color: ringColor, fontWeight: 600 }}>
                {clamped}%{ctxWindow > 0 ? ` · ${fmtTokens(ctxUsed)} / ${fmtTokens(ctxWindow)}` : ''}
              </span>
            </div>
            {cachePct > 0 && (
              <div className="flex items-center justify-between">
                <span style={{ color: 'var(--muted)' }}>KV Cache</span>
                <span style={{ color: 'var(--info)' }}>{cachePct}% hit</span>
              </div>
            )}
            {hasPricing && costUsd && costUsd > 0 ? (
              <div className="flex items-center justify-between">
                <span style={{ color: 'var(--muted)' }}>Est. Cost</span>
                <span>${costUsd.toFixed(4)}</span>
              </div>
            ) : null}
            {speedTps && speedTps > 0 ? (
              <div className="flex items-center justify-between">
                <span style={{ color: 'var(--muted)' }}>Speed</span>
                <span>{speedTps.toFixed(0)} t/s</span>
              </div>
            ) : null}
          </div>

          <button
            type="button"
            onClick={() => {
              setPinned(false)
              setOpen(false)
              onCompact()
            }}
            className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium inline-flex items-center justify-center gap-1.5 hover:brightness-95 transition cursor-pointer"
            style={{
              background: 'color-mix(in srgb, var(--accent) 14%, var(--raised))',
              color: 'var(--accent)',
              border: '1px solid color-mix(in srgb, var(--accent) 30%, transparent)',
            }}
          >
            <Minimize2 size={11} />
            <span>Compact</span>
            <kbd className="dodo-kbd ml-0.5 text-[9.5px] h-[16px] px-1">/compact</kbd>
          </button>
        </div>
      )}
    </div>
  )
}
