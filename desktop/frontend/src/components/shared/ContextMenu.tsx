import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Check } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export type ContextMenuItem =
  | {
      type?: 'item'
      id: string
      label: string
      icon?: React.ReactNode
      shortcut?: string
      danger?: boolean
      disabled?: boolean
      checked?: boolean
      onSelect: () => void
    }
  | { type: 'separator'; id?: string }
  | { type: 'header'; id?: string; label: string }

export const ContextMenu: React.FC = () => {
  const { contextMenu, closeContextMenu } = useWorkbenchStore(
    useShallow((s) => ({
      contextMenu: s.contextMenu,
      closeContextMenu: s.closeContextMenu,
    })),
  )
  const menuRef = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number }>({ left: 0, top: 0 })
  const [activeIdx, setActiveIdx] = useState<number>(-1)

  const selectableIndices = useMemo(() => {
    if (!contextMenu) return []
    const idxs: number[] = []
    contextMenu.items.forEach((it, i) => {
      if ((it.type === undefined || it.type === 'item') && !it.disabled) {
        idxs.push(i)
      }
    })
    return idxs
  }, [contextMenu])

  useLayoutEffect(() => {
    if (!contextMenu) return
    const pad = 8
    const el = menuRef.current
    const rect = el ? el.getBoundingClientRect() : { width: 220, height: 200 }
    const maxLeft = Math.max(pad, window.innerWidth - rect.width - pad)
    const maxTop = Math.max(pad, window.innerHeight - rect.height - pad)
    setPos({
      left: Math.min(Math.max(pad, contextMenu.x), maxLeft),
      top: Math.min(Math.max(pad, contextMenu.y), maxTop),
    })
    setActiveIdx(selectableIndices[0] ?? -1)
  }, [contextMenu, selectableIndices])

  useEffect(() => {
    if (!contextMenu) return
    const onPointerDown = (e: PointerEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        closeContextMenu()
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        closeContextMenu()
        return
      }
      if (selectableIndices.length === 0) return
      if (e.key === 'ArrowDown') {
        e.preventDefault()
        const curPos = selectableIndices.indexOf(activeIdx)
        const nextPos = curPos < 0 ? 0 : (curPos + 1) % selectableIndices.length
        setActiveIdx(selectableIndices[nextPos])
      } else if (e.key === 'ArrowUp') {
        e.preventDefault()
        const curPos = selectableIndices.indexOf(activeIdx)
        const nextPos = curPos <= 0 ? selectableIndices.length - 1 : curPos - 1
        setActiveIdx(selectableIndices[nextPos])
      } else if (e.key === 'Enter' && activeIdx >= 0) {
        const item = contextMenu.items[activeIdx]
        if (item && (item.type === undefined || item.type === 'item') && !item.disabled) {
          e.preventDefault()
          closeContextMenu()
          item.onSelect()
        }
      }
    }
    const onDismiss = () => closeContextMenu()

    window.addEventListener('pointerdown', onPointerDown, true)
    window.addEventListener('keydown', onKeyDown, true)
    window.addEventListener('blur', onDismiss)
    window.addEventListener('resize', onDismiss)
    window.addEventListener('scroll', onDismiss, true)
    return () => {
      window.removeEventListener('pointerdown', onPointerDown, true)
      window.removeEventListener('keydown', onKeyDown, true)
      window.removeEventListener('blur', onDismiss)
      window.removeEventListener('resize', onDismiss)
      window.removeEventListener('scroll', onDismiss, true)
    }
  }, [contextMenu, closeContextMenu, selectableIndices, activeIdx])

  if (!contextMenu || contextMenu.items.length === 0) return null

  return createPortal(
    <div
      ref={menuRef}
      role="menu"
      data-testid="dodo-context-menu"
      onContextMenu={(e) => e.preventDefault()}
      className="dodo-context-menu fixed z-[90] min-w-[196px] max-w-[300px] py-1.5 px-1 select-none"
      style={{ left: pos.left, top: pos.top }}
    >
      {contextMenu.items.map((item, idx) => {
        if (item.type === 'separator') {
          return (
            <div
              key={item.id || `sep-${idx}`}
              className="my-1 mx-1.5"
              style={{ borderTop: '1px solid var(--border)' }}
            />
          )
        }
        if (item.type === 'header') {
          return (
            <div
              key={item.id || `hdr-${idx}`}
              className="px-2.5 pt-1 pb-0.5 text-[10px] uppercase tracking-wider font-semibold truncate"
              style={{ color: 'var(--muted)' }}
            >
              {item.label}
            </div>
          )
        }
        const isActive = idx === activeIdx
        return (
          <button
            key={item.id}
            role="menuitem"
            type="button"
            disabled={item.disabled}
            onMouseEnter={() => !item.disabled && setActiveIdx(idx)}
            onClick={(e) => {
              e.stopPropagation()
              if (item.disabled) return
              closeContextMenu()
              item.onSelect()
            }}
            className="w-full px-2.5 py-1.5 rounded-[6px] flex items-center justify-between gap-3 text-left text-[12px] transition-colors"
            style={{
              background: isActive && !item.disabled ? (item.danger ? 'color-mix(in srgb, var(--danger) 14%, transparent)' : 'var(--selection)') : 'transparent',
              color: item.disabled
                ? 'var(--disabled)'
                : item.danger
                  ? 'var(--danger)'
                  : 'var(--fg)',
              cursor: item.disabled ? 'default' : 'pointer',
            }}
          >
            <span className="flex items-center gap-2 min-w-0">
              {item.checked !== undefined ? (
                <span className="w-3.5 h-3.5 flex items-center justify-center shrink-0" style={{ color: 'var(--accent)' }}>
                  {item.checked ? <Check size={12} /> : null}
                </span>
              ) : item.icon ? (
                <span className="w-3.5 h-3.5 flex items-center justify-center shrink-0 opacity-85">
                  {item.icon}
                </span>
              ) : null}
              <span className="truncate font-medium">{item.label}</span>
            </span>
            {item.shortcut && (
              <span className="text-[10.5px] font-mono-code shrink-0 opacity-65" style={{ color: 'var(--muted)' }}>
                {item.shortcut}
              </span>
            )}
          </button>
        )
      })}
    </div>,
    document.body,
  )
}
