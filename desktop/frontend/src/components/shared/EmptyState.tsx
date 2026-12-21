import React from 'react'

export interface EmptyStateAction {
  label: string
  onClick: () => void
  variant?: 'primary' | 'secondary'
  icon?: React.ReactNode
}

interface EmptyStateProps {
  icon: React.ReactNode
  title: string
  description?: string
  shortcut?: string
  actions?: EmptyStateAction[]
  compact?: boolean
  className?: string
}

export const EmptyState: React.FC<EmptyStateProps> = ({
  icon,
  title,
  description,
  shortcut,
  actions,
  compact = false,
  className = '',
}) => {
  return (
    <div
      className={`flex flex-col items-center justify-center text-center ${
        compact ? 'py-7 px-4 gap-2' : 'py-12 px-6 gap-3'
      } ${className}`}
    >
      <div
        className={`${compact ? 'w-10 h-10 rounded-[12px]' : 'w-12 h-12 rounded-[14px]'} flex items-center justify-center`}
        style={{
          background: 'color-mix(in srgb, var(--accent) 10%, var(--raised))',
          border: '1px solid var(--glass-border)',
          color: 'var(--accent)',
          boxShadow: 'inset 0 1px 0 rgba(255,255,255,0.18)',
        }}
      >
        {icon}
      </div>
      <div className="flex flex-col gap-1 max-w-xs">
        <div
          className={`${compact ? 'text-[12.5px]' : 'text-[14px]'} font-semibold tracking-tight`}
          style={{ color: 'var(--fg)' }}
        >
          {title}
        </div>
        {description && (
          <p
            className={`${compact ? 'text-[11px]' : 'text-[12px]'} leading-relaxed`}
            style={{ color: 'var(--muted)' }}
          >
            {description}
          </p>
        )}
      </div>
      {actions && actions.length > 0 && (
        <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
          {actions.map((action, idx) => {
            const isPrimary = action.variant !== 'secondary' && idx === 0
            return (
              <button
                key={action.label}
                type="button"
                onClick={action.onClick}
                className="dodo-focus-ring h-8 px-3.5 rounded-[var(--radius-sm)] text-[12px] font-semibold inline-flex items-center gap-1.5 transition hover:brightness-105 cursor-pointer"
                style={
                  isPrimary
                    ? { background: 'var(--accent)', color: 'var(--on-accent)' }
                    : {
                        background: 'var(--raised)',
                        color: 'var(--fg)',
                        border: '1px solid var(--glass-border-strong)',
                      }
                }
              >
                {action.icon}
                <span>{action.label}</span>
              </button>
            )
          })}
        </div>
      )}
      {shortcut && (
        <div className="pt-0.5 flex items-center gap-1.5 text-[10.5px]" style={{ color: 'var(--muted)' }}>
          <kbd className="dodo-kbd">{shortcut}</kbd>
        </div>
      )}
    </div>
  )
}
