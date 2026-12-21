import React from 'react'
import { ArrowUpRight, Columns2, FileDiff, FolderTree, Inbox, Settings, Sparkles, Terminal, Users } from 'lucide-react'
import { useWorkbenchStore } from '../../stores/workbenchStore'

function DragIcon({ kind }: { kind: string }) {
  switch (kind) {
    case 'agent': return <Sparkles size={13} style={{ color: 'var(--accent)' }} />
    case 'terminal': return <Terminal size={13} style={{ color: 'var(--success)' }} />
    case 'diff': return <FileDiff size={13} style={{ color: 'var(--accent-2)' }} />
    case 'files': return <FolderTree size={13} style={{ color: 'var(--info)' }} />
    case 'group': return <Users size={13} style={{ color: 'var(--accent)' }} />
    case 'inbox': return <Inbox size={13} style={{ color: 'var(--warning)' }} />
    case 'config': return <Settings size={13} style={{ color: 'var(--muted)' }} />
    default: return <Columns2 size={13} style={{ color: 'var(--accent)' }} />
  }
}

export const PaneDragOverlay: React.FC = () => {
  const paneDrag = useWorkbenchStore((s) => s.paneDrag)
  if (!paneDrag) return null

  let actionLabel = 'Drag to pane edge, tab, or +'
  if (paneDrag.targetNewTab) {
    actionLabel = 'Break to New Tab'
  } else if (paneDrag.targetTabId !== null) {
    actionLabel = paneDrag.targetTabLabel ? `Move to ${paneDrag.targetTabLabel}` : 'Move to Tab'
  } else if (paneDrag.targetPaneUid && paneDrag.targetZone) {
    actionLabel = paneDrag.targetZone === 'swap' ? 'Swap Panes' : `Dock ${paneDrag.targetZone}`
  }

  return (
    <div
      data-testid="pane-drag-overlay"
      className="dodo-glass-sheet pointer-events-none fixed z-[95] px-3 py-2 flex items-center gap-2.5 select-none"
      style={{
        left: paneDrag.x + 14,
        top: paneDrag.y + 14,
        borderRadius: 11,
        borderColor: 'color-mix(in srgb, var(--accent) 65%, var(--glass-border-strong))',
      }}
    >
      <DragIcon kind={paneDrag.kind} />
      <div className="flex flex-col leading-tight">
        <span className="text-[12px] font-semibold" style={{ color: 'var(--fg)' }}>
          {paneDrag.title}
        </span>
        <span className="text-[10.5px] inline-flex items-center gap-1" style={{ color: 'var(--accent)' }}>
          <ArrowUpRight size={10} />
          <span>{actionLabel}</span>
        </span>
      </div>
    </div>
  )
}
