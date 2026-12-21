import React from 'react'

interface ToggleSwitchProps {
  id?: string
  checked: boolean
  onChange: (checked: boolean) => void
  disabled?: boolean
  ariaLabel?: string
  label?: React.ReactNode
  description?: React.ReactNode
  className?: string
}

export const ToggleSwitch: React.FC<ToggleSwitchProps> = ({
  id,
  checked,
  onChange,
  disabled = false,
  ariaLabel,
  label,
  description,
  className = '',
}) => {
  return (
    <label
      className={`inline-flex items-center gap-2.5 select-none ${
        disabled ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer'
      } ${className}`}
    >
      <input
        id={id}
        type="checkbox"
        className="sr-only peer"
        checked={checked}
        disabled={disabled}
        aria-label={ariaLabel}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span
        aria-hidden="true"
        className="relative inline-flex h-[18px] w-[32px] shrink-0 items-center rounded-full transition-colors duration-150 peer-focus-visible:ring-2 peer-focus-visible:ring-[var(--border-focus)]"
        style={{
          background: checked
            ? 'var(--accent)'
            : 'color-mix(in srgb, var(--fg) 18%, var(--raised))',
          border: `1px solid ${checked ? 'transparent' : 'var(--glass-border-strong)'}`,
        }}
      >
        <span
          className="inline-block h-[13px] w-[13px] rounded-full bg-white shadow-sm transition-transform duration-150"
          style={{
            transform: checked ? 'translateX(15px)' : 'translateX(2px)',
          }}
        />
      </span>
      {(label || description) && (
        <span className="flex flex-col min-w-0">
          {label && (
            <span className="text-[12.5px] font-medium leading-tight" style={{ color: 'var(--fg)' }}>
              {label}
            </span>
          )}
          {description && (
            <span className="text-[11px] leading-snug mt-0.5" style={{ color: 'var(--muted)' }}>
              {description}
            </span>
          )}
        </span>
      )}
    </label>
  )
}
