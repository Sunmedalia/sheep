import React, { useState } from 'react'
import { ChevronDown, ChevronUp, GitCommitHorizontal, Loader2 } from 'lucide-react'
import { isIMEComposing } from '../../../utils/ime'
import { ToggleSwitch } from '../../shared/ToggleSwitch'

interface GitCommitBoxProps {
  stagedCount: number
  totalChanges: number
  committing: boolean
  onStageAll: () => void
  onUnstageAll: () => void
  onCommit: (message: string, opts: { amend: boolean; stageAll: boolean }) => Promise<boolean>
}

export const GitCommitBox: React.FC<GitCommitBoxProps> = ({
  stagedCount,
  totalChanges,
  committing,
  onStageAll,
  onUnstageAll,
  onCommit,
}) => {
  const [expanded, setExpanded] = useState(true)
  const [message, setMessage] = useState('')
  const [amend, setAmend] = useState(false)

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault()
    const trimmed = message.trim()
    if (!trimmed || committing) return
    const needsStageAll = !amend && stagedCount === 0 && totalChanges > 0
    const ok = await onCommit(trimmed, { amend, stageAll: needsStageAll })
    if (ok) {
      setMessage('')
      setAmend(false)
    }
  }

  const label = amend
    ? stagedCount > 0
      ? `Amend Commit (${stagedCount} staged)`
      : 'Amend Commit'
    : stagedCount > 0
      ? `Commit Staged (${stagedCount})`
      : totalChanges > 0
        ? `Stage All & Commit (${totalChanges})`
        : 'Nothing to Commit'

  const disabled = committing || !message.trim() || (!amend && totalChanges === 0)

  return (
    <div
      className="shrink-0"
      style={{
        background: 'color-mix(in srgb, var(--raised) 78%, var(--surface))',
        borderTop: '1px solid var(--border)',
      }}
    >
      <div className="px-2.5 py-1.5 flex items-center justify-between gap-2 text-[10.5px]">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex items-center gap-1 font-semibold cursor-pointer"
          style={{ color: 'var(--fg)' }}
        >
          <GitCommitHorizontal size={12} style={{ color: 'var(--accent)' }} />
          <span>Commit</span>
          {expanded ? <ChevronDown size={11} /> : <ChevronUp size={11} />}
        </button>
        <div className="flex items-center gap-1.5">
          {totalChanges > stagedCount && (
            <button
              type="button"
              onClick={onStageAll}
              className="hover:underline cursor-pointer"
              style={{ color: 'var(--info)' }}
            >
              Stage all
            </button>
          )}
          {stagedCount > 0 && (
            <button
              type="button"
              onClick={onUnstageAll}
              className="hover:underline cursor-pointer"
              style={{ color: 'var(--muted)' }}
            >
              Unstage all
            </button>
          )}
        </div>
      </div>

      {expanded && (
        <form onSubmit={(e) => void handleSubmit(e)} className="px-2.5 pb-2.5 flex flex-col gap-1.5">
          <textarea
            value={message}
            onChange={(e) => setMessage(e.target.value)}
            onKeyDown={(e) => {
              if (isIMEComposing(e)) return
              if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                e.preventDefault()
                void handleSubmit()
              }
            }}
            rows={2}
            placeholder="Commit message (Cmd/Ctrl+Enter)"
            className="p-2 rounded-[7px] text-[11.5px] outline-none resize-none"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
          <div className="flex items-center justify-between gap-2">
            <label className="inline-flex items-center gap-1.5 text-[10.5px] cursor-pointer" style={{ color: 'var(--muted)' }}>
              <ToggleSwitch ariaLabel="Amend commit" checked={amend} onChange={setAmend} />
              <span>Amend</span>
            </label>
            <button
              type="submit"
              disabled={disabled}
              className="h-6 px-2.5 rounded-[6px] text-[10.5px] font-semibold inline-flex items-center gap-1 disabled:opacity-45 disabled:cursor-not-allowed cursor-pointer"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              {committing && <Loader2 size={10} className="animate-spin" />}
              <span>{label}</span>
            </button>
          </div>
        </form>
      )}
    </div>
  )
}
