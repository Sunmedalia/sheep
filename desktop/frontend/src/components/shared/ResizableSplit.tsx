import React, { useEffect, useRef, useState } from 'react'

interface ResizableSplitProps {
  storageKey: string
  defaultWidth: number
  minWidth?: number
  maxWidth?: number
  side?: 'left' | 'right'
  primary: React.ReactNode
  secondary: React.ReactNode
  className?: string
  primaryClassName?: string
  secondaryClassName?: string
}

function readSavedWidth(storageKey: string, fallback: number, min: number, max: number): number {
  try {
    const n = Number(localStorage.getItem(storageKey))
    if (Number.isFinite(n) && n >= min && n <= max) return n
  } catch {
    // ignore storage errors
  }
  return fallback
}

export const ResizableSplit: React.FC<ResizableSplitProps> = ({
  storageKey,
  defaultWidth,
  minWidth = 170,
  maxWidth = 480,
  side = 'left',
  primary,
  secondary,
  className = '',
  primaryClassName = '',
  secondaryClassName = '',
}) => {
  const [width, setWidth] = useState(() => readSavedWidth(storageKey, defaultWidth, minWidth, maxWidth))
  const dragCleanupRef = useRef<(() => void) | null>(null)

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.()
    }
  }, [])

  const persist = (w: number) => {
    try {
      localStorage.setItem(storageKey, String(w))
    } catch {
      // ignore
    }
  }

  const startDrag = (e: React.PointerEvent) => {
    e.preventDefault()
    dragCleanupRef.current?.()
    const startX = e.clientX
    const startW = width
    let latest = startW
    const prevUserSelect = document.body.style.userSelect
    document.body.style.userSelect = 'none'
    const onMove = (mv: PointerEvent) => {
      const delta = side === 'left' ? mv.clientX - startX : startX - mv.clientX
      latest = Math.max(minWidth, Math.min(maxWidth, Math.round(startW + delta)))
      setWidth(latest)
    }
    const cleanup = () => {
      document.body.style.userSelect = prevUserSelect
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }
    const onUp = () => {
      cleanup()
      persist(latest)
    }
    dragCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
  }

  const resetWidth = () => {
    setWidth(defaultWidth)
    persist(defaultWidth)
  }

  const divider = (
    <div
      onPointerDown={startDrag}
      onDoubleClick={resetWidth}
      title="Drag to resize · Double-click to reset"
      className="relative w-[5px] -mx-[2px] shrink-0 cursor-col-resize group z-10 flex items-center justify-center"
    >
      <div
        className="w-[1px] h-full transition-all group-hover:w-[3px] group-hover:rounded-full"
        style={{ background: 'var(--border)' }}
      />
      <div
        className="pointer-events-none absolute inset-y-4 w-[3px] rounded-full opacity-0 group-hover:opacity-100 transition-opacity"
        style={{ background: 'var(--accent)' }}
      />
    </div>
  )

  if (side === 'right') {
    return (
      <div className={`flex w-full h-full min-w-0 min-h-0 overflow-hidden ${className}`}>
        <div className={`flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden ${secondaryClassName}`}>
          {secondary}
        </div>
        {divider}
        <div style={{ width }} className={`shrink-0 min-h-0 flex flex-col overflow-hidden ${primaryClassName}`}>
          {primary}
        </div>
      </div>
    )
  }

  return (
    <div className={`flex w-full h-full min-w-0 min-h-0 overflow-hidden ${className}`}>
      <div style={{ width }} className={`shrink-0 min-h-0 flex flex-col overflow-hidden ${primaryClassName}`}>
        {primary}
      </div>
      {divider}
      <div className={`flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden ${secondaryClassName}`}>
        {secondary}
      </div>
    </div>
  )
}
