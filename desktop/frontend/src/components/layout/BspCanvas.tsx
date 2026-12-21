import React, { useMemo, useRef, useState } from 'react'
import type { GUILayoutNode, GUIPaneInfo, GUIWorkspaceTabInfo } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { AgentPane } from '../panes/AgentPane'
import { DiffPane } from '../panes/DiffPane'
import { FilesPane } from '../panes/FilesPane'
import { GroupPane } from '../panes/GroupPane'
import { InboxPane } from '../panes/InboxPane'
import { PhaseStubPane } from '../panes/PhaseStubPane'
import { SettingsPane } from '../panes/SettingsPane'
import { TerminalPane } from '../panes/TerminalPane'
import { PaneFrame, type DockZone } from './PaneFrame'

interface BspCanvasProps {
  workspaceId: number
  tab: GUIWorkspaceTabInfo
}

export const BspCanvas: React.FC<BspCanvasProps> = ({ workspaceId, tab }) => {
  const { focusPane, setLayoutRatio, dockPane } = useWorkbenchStore()
  const [draggingUID, setDraggingUID] = useState<string | null>(null)
  const [ratioOverrides, setRatioOverrides] = useState<Record<string, number>>({})

  const panesByID = useMemo(() => {
    const map = new Map<number, GUIPaneInfo>()
    for (const p of tab.panes) map.set(p.id, p)
    return map
  }, [tab.panes])

  const renderPaneContent = (pane: GUIPaneInfo) => {
    switch (pane.kind) {
      case 'agent':
        return <AgentPane pane={pane} />
      case 'terminal':
        return <TerminalPane pane={pane} />
      case 'diff':
        return <DiffPane pane={pane} />
      case 'files':
        return <FilesPane pane={pane} />
      case 'group':
        return <GroupPane pane={pane} />
      case 'inbox':
        return <InboxPane pane={pane} />
      case 'config':
        return <SettingsPane pane={pane} />
      default:
        return <PhaseStubPane pane={pane} />
    }
  }

  const renderLeaf = (paneID: number, isZoomed: boolean) => {
    const pane = panesByID.get(paneID)
    if (!pane) return null
    return (
      <PaneFrame
        pane={pane}
        focused={pane.id === tab.activePaneId}
        zoomed={isZoomed}
        onFocus={() => {
          if (pane.id !== tab.activePaneId) void focusPane(pane.uid)
        }}
        onDragStartPane={(uid) => setDraggingUID(uid)}
        onDragEndPane={() => setDraggingUID(null)}
        isDragTarget={draggingUID !== null && draggingUID !== pane.uid}
        onDockDrop={(zone: DockZone) => {
          if (!draggingUID || draggingUID === pane.uid) return
          const src = draggingUID
          setDraggingUID(null)
          void dockPane(workspaceId, tab.id, src, pane.uid, zone)
        }}
      >
        {renderPaneContent(pane)}
      </PaneFrame>
    )
  }

  if (tab.zoomedPaneId && panesByID.has(tab.zoomedPaneId)) {
    return (
      <div className="dodo-canvas w-full h-full min-w-0 min-h-0 p-2.5">
        {renderLeaf(tab.zoomedPaneId, true)}
      </div>
    )
  }

  if (!tab.layout) {
    return (
      <div className="dodo-canvas w-full h-full flex items-center justify-center text-[13px]" style={{ color: 'var(--muted)' }}>
        No visible panes in this tab.
      </div>
    )
  }

  return (
    <div className="dodo-canvas w-full h-full min-w-0 min-h-0 p-2.5">
      <SplitNode
        node={tab.layout}
        path={[]}
        ratioOverrides={ratioOverrides}
        onRatioChange={(key, ratio) => setRatioOverrides((prev) => ({ ...prev, [key]: ratio }))}
        onRatioCommit={(path, key, ratio) => {
          setRatioOverrides((prev) => {
            const next = { ...prev }
            delete next[key]
            return next
          })
          void setLayoutRatio(workspaceId, tab.id, path, ratio)
        }}
        renderLeaf={(id) => renderLeaf(id, false)}
      />
    </div>
  )
}

interface SplitNodeProps {
  node: GUILayoutNode
  path: string[]
  ratioOverrides: Record<string, number>
  onRatioChange: (key: string, ratio: number) => void
  onRatioCommit: (path: string[], key: string, ratio: number) => void
  renderLeaf: (paneId: number) => React.ReactNode
}

const SplitNode: React.FC<SplitNodeProps> = ({
  node,
  path,
  ratioOverrides,
  onRatioChange,
  onRatioCommit,
  renderLeaf,
}) => {
  const containerRef = useRef<HTMLDivElement>(null)

  if (node.paneId && !node.left && !node.right) {
    return <div className="w-full h-full min-w-0 min-h-0">{renderLeaf(node.paneId)}</div>
  }
  if (!node.left || !node.right) {
    return null
  }

  const key = path.join('') || 'ROOT'
  const isHorizontal = node.axis !== 'vertical'
  const ratio = Math.max(0.15, Math.min(0.85, ratioOverrides[key] ?? node.ratio ?? 0.5))

  const onPointerDown = (e: React.PointerEvent) => {
    e.preventDefault()
    const el = containerRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    let latest = ratio
    const prevSelect = document.body.style.userSelect
    document.body.style.userSelect = 'none'
    const onMove = (mv: PointerEvent) => {
      const next = isHorizontal
        ? (mv.clientX - rect.left) / Math.max(1, rect.width)
        : (mv.clientY - rect.top) / Math.max(1, rect.height)
      latest = Math.max(0.15, Math.min(0.85, next))
      onRatioChange(key, latest)
    }
    const onUp = () => {
      document.body.style.userSelect = prevSelect
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      onRatioCommit(path, key, latest)
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
  }

  return (
    <div
      ref={containerRef}
      className={`flex w-full h-full min-w-0 min-h-0 ${isHorizontal ? 'flex-row' : 'flex-col'}`}
    >
      <div className="min-w-0 min-h-0 overflow-hidden" style={{ flex: `${ratio} 1 0%` }}>
        <SplitNode
          node={node.left}
          path={[...path, 'L']}
          ratioOverrides={ratioOverrides}
          onRatioChange={onRatioChange}
          onRatioCommit={onRatioCommit}
          renderLeaf={renderLeaf}
        />
      </div>

      {/* 8px floating rounded-pill gutter (double-click resets to 50/50) */}
      <div
        onPointerDown={onPointerDown}
        onDoubleClick={() => onRatioCommit(path, key, 0.5)}
        title="Drag to resize · Double-click to reset 50/50"
        className={`relative shrink-0 group z-10 flex items-center justify-center ${
          isHorizontal ? 'w-[8px] cursor-col-resize' : 'h-[8px] cursor-row-resize'
        }`}
      >
        <div
          className={`rounded-full transition-all duration-150 opacity-0 group-hover:opacity-100 ${
            isHorizontal ? 'w-[3px] h-12' : 'h-[3px] w-12'
          }`}
          style={{
            background: 'var(--accent)',
            boxShadow: '0 0 8px color-mix(in srgb, var(--accent) 55%, transparent)',
          }}
        />
      </div>

      <div className="min-w-0 min-h-0 overflow-hidden" style={{ flex: `${1 - ratio} 1 0%` }}>
        <SplitNode
          node={node.right}
          path={[...path, 'R']}
          ratioOverrides={ratioOverrides}
          onRatioChange={onRatioChange}
          onRatioCommit={onRatioCommit}
          renderLeaf={renderLeaf}
        />
      </div>
    </div>
  )
}
