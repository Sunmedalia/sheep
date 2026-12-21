import React from 'react'
import { Layers } from 'lucide-react'
import type { GUIPaneInfo } from '../../api/types'

const PHASE_MAP: Record<string, string> = {
  diff: 'Phase 2 · CodeMirror 6 hunk-level Diff Review & Git workbench',
  files: 'Phase 2 · Read-only code preview with @path:L1-L2 citations',
  group: 'Phase 2 · Multi-agent Group Chat & /council review hall',
  inbox: 'Phase 3 · Async multi-harness Inbox',
  config: 'Phase 3 · Visual Settings, Providers & Hooks matrix',
}

export const PhaseStubPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const note = PHASE_MAP[pane.kind] || `Scheduled for upcoming GUI phase (${pane.kind})`
  return (
    <div
      className="w-full h-full flex items-center justify-center p-6"
      style={{ background: 'var(--bg)' }}
    >
      <div
        className="max-w-sm w-full rounded-[var(--radius)] p-5 text-center flex flex-col items-center gap-2"
        style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
      >
        <Layers size={22} style={{ color: 'var(--accent)' }} />
        <div className="font-semibold text-[14px]">{pane.title}</div>
        <div className="text-[12px]" style={{ color: 'var(--muted)' }}>
          {note}
        </div>
        <div className="mt-1 px-2 py-0.5 rounded font-mono-code text-[10.5px]" style={{ background: 'var(--raised)', color: 'var(--disabled)' }}>
          {pane.ref} · {pane.uid}
        </div>
      </div>
    </div>
  )
}
