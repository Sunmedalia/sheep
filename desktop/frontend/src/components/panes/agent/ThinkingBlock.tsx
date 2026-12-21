import React, { useEffect, useRef, useState } from 'react'
import { ChevronDown, ChevronRight, Sparkles } from 'lucide-react'
import type { GUITranscriptItem } from '../../../api/types'

export const ThinkingBlock: React.FC<{ item: GUITranscriptItem }> = ({ item }) => {
  const [open, setOpen] = useState(!item.collapsed)
  const prevCollapsedRef = useRef(item.collapsed)

  useEffect(() => {
    if (!prevCollapsedRef.current && item.collapsed) {
      setOpen(false)
    }
    prevCollapsedRef.current = item.collapsed
  }, [item.collapsed])

  return (
    <div
      className="pl-3 relative"
      style={{ borderLeft: `2px solid ${item.finished ? 'var(--border)' : 'var(--accent)'}` }}
    >
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className={`flex items-center gap-1.5 py-0.5 text-[11.5px] font-medium hover:underline ${
          !item.finished ? 'dodo-shimmer' : ''
        }`}
        style={{ color: item.finished ? 'var(--muted)' : 'var(--accent)' }}
      >
        <Sparkles size={11} />
        <span>{item.finished ? 'Thought process' : 'Thinking...'}</span>
        {item.durationMs ? (
          <span className="tabular-nums text-[10.5px] opacity-75">
            {(item.durationMs / 1000).toFixed(1)}s
          </span>
        ) : null}
        {open ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
      </button>
      {open && item.text && (
        <div
          className="mt-1 mb-1 text-[12px] whitespace-pre-wrap leading-relaxed"
          style={{ color: 'var(--muted)' }}
        >
          {item.text}
        </div>
      )}
    </div>
  )
}
