import React, { useEffect } from 'react'
import { createPortal } from 'react-dom'
import { AlertTriangle, HelpCircle, ShieldAlert } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'

export const ConfirmDialog: React.FC = () => {
  const { confirmState, resolveConfirm } = useWorkbenchStore(
    useShallow((s) => ({
      confirmState: s.confirmState,
      resolveConfirm: s.resolveConfirm,
    })),
  )

  useEffect(() => {
    if (!confirmState) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        resolveConfirm(false)
      } else if (e.key === 'Enter') {
        e.preventDefault()
        e.stopPropagation()
        resolveConfirm(true)
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [confirmState, resolveConfirm])

  if (!confirmState) return null

  const tone = confirmState.tone || 'danger'
  const color =
    tone === 'danger' ? 'var(--danger)' : tone === 'warning' ? 'var(--warning)' : 'var(--accent)'
  const onColor =
    tone === 'danger'
      ? 'var(--on-danger)'
      : tone === 'warning'
        ? 'var(--on-warning)'
        : 'var(--on-accent)'
  const Icon =
    tone === 'danger' ? ShieldAlert : tone === 'warning' ? AlertTriangle : HelpCircle

  return createPortal(
    <div
      className="fixed inset-0 z-[95] flex items-center justify-center p-4"
      data-testid="dodo-confirm-dialog"
      role="dialog"
      aria-modal="true"
      aria-labelledby="dodo-confirm-title"
    >
      <div
        className="absolute inset-0 bg-black/40 backdrop-blur-[3px]"
        onClick={() => resolveConfirm(false)}
      />
      <div
        className="dodo-glass-sheet relative w-full max-w-sm p-5 flex flex-col gap-3.5"
        style={{ background: 'var(--surface)', borderColor: `color-mix(in srgb, ${color} 45%, var(--border))` }}
      >
        <div className="flex items-start gap-3">
          <div
            className="w-9 h-9 rounded-[10px] flex items-center justify-center shrink-0"
            style={{ background: `color-mix(in srgb, ${color} 15%, transparent)`, color }}
          >
            <Icon size={18} />
          </div>
          <div className="min-w-0 flex-1">
            <h3 id="dodo-confirm-title" className="text-[14.5px] font-semibold leading-snug">
              {confirmState.title}
            </h3>
            {confirmState.description && (
              <p className="mt-1 text-[12.5px] leading-relaxed" style={{ color: 'var(--muted)' }}>
                {confirmState.description}
              </p>
            )}
          </div>
        </div>

        <div className="flex items-center justify-between gap-2 pt-1">
          <div className="flex items-center gap-1.5 text-[10.5px]" style={{ color: 'var(--muted)' }}>
            <kbd className="dodo-kbd">Esc</kbd>
            <span>Cancel</span>
            <span className="opacity-40">·</span>
            <kbd className="dodo-kbd">↵</kbd>
            <span>Confirm</span>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => resolveConfirm(false)}
              className="dodo-focus-ring h-8 px-3.5 rounded-[var(--radius-sm)] text-[12.5px] font-medium hover:bg-[var(--raised)] cursor-pointer"
              style={{ background: 'transparent', color: 'var(--fg)', border: '1px solid var(--border)' }}
            >
              {confirmState.cancelLabel || 'Cancel'}
            </button>
            <button
              type="button"
              autoFocus
              onClick={() => resolveConfirm(true)}
              className="dodo-focus-ring h-8 px-3.5 rounded-[var(--radius-sm)] text-[12.5px] font-semibold hover:brightness-110 transition cursor-pointer"
              style={{
                background: color,
                color: onColor,
              }}
            >
              {confirmState.confirmLabel || 'Confirm'}
            </button>
          </div>
        </div>
      </div>
    </div>,
    document.body,
  )
}
