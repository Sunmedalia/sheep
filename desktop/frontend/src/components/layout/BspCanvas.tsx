import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Layers, Sparkles, Terminal, Trash2 } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import type { GUILayoutNode, GUIPaneInfo, GUIWorkspaceTabInfo } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { EmptyState } from '../shared/EmptyState'
import { AgentPane } from '../panes/AgentPane'
import { DiffPane } from '../panes/DiffPane'
import { GroupPane } from '../panes/GroupPane'
import { InboxPane } from '../panes/InboxPane'
import { SettingsPane } from '../panes/SettingsPane'
import { TerminalPane } from '../panes/TerminalPane'
import { PaneFrame } from './PaneFrame'

interface BspCanvasProps {
  workspaceId: number
  tab: GUIWorkspaceTabInfo
}

export const BspCanvas: React.FC<BspCanvasProps> = ({ workspaceId, tab }) => {
  const { focusPane, setLayoutRatio, splitPane, newTab, killPane, toggleSidebarMode } = useWorkbenchStore(
    useShallow((s) => ({
      focusPane: s.focusPane,
      setLayoutRatio: s.setLayoutRatio,
      splitPane: s.splitPane,
      newTab: s.newTab,
      killPane: s.killPane,
      toggleSidebarMode: s.toggleSidebarMode,
    })),
  )
  const [ratioOverrides, setRatioOverrides] = useState<Record<string, number>>({})

  useEffect(() => {
    setRatioOverrides({})
  }, [workspaceId, tab.id])

  const panesByID = useMemo(() => {
    const map = new Map<number, GUIPaneInfo>()
    for (const p of tab.panes) map.set(p.id, p)
    return map
  }, [tab.panes])

  const renderPaneContent = (pane: GUIPaneInfo) => {
    switch (pane.kind) {
      case 'agent':
        return <AgentPane key={pane.uid} pane={pane} />
      case 'terminal':
        return <TerminalPane key={pane.uid} pane={pane} />
      case 'diff':
        return <DiffPane key={pane.uid} pane={pane} />
      case 'files':
        return (
          <div className="w-full h-full flex items-center justify-center" style={{ background: 'var(--bg)' }}>
            <EmptyState
              compact
              icon={<Layers size={20} />}
              title="Files view moved"
              description="Click any file in the left Files sidebar to open it in a floating preview window."
              actions={[
                {
                  label: 'Open Files Sidebar',
                  onClick: () => toggleSidebarMode('files'),
                },
                {
                  label: 'Close Pane',
                  variant: 'secondary',
                  icon: <Trash2 size={13} />,
                  onClick: () => void killPane(pane.uid),
                },
              ]}
            />
          </div>
        )
      case 'group':
        return <GroupPane key={pane.uid} pane={pane} />
      case 'inbox':
        return <InboxPane key={pane.uid} pane={pane} />
      case 'config':
        return <SettingsPane key={pane.uid} />
      default:
        return (
          <div className="w-full h-full flex items-center justify-center" style={{ background: 'var(--bg)' }}>
            <EmptyState
              compact
              icon={<Layers size={20} />}
              title={pane.title || pane.kind}
              description={`Unsupported pane kind: ${pane.kind}`}
              actions={[
                {
                  label: 'Close Pane',
                  variant: 'secondary',
                  icon: <Trash2 size={13} />,
                  onClick: () => void killPane(pane.uid),
                },
              ]}
            />
          </div>
        )
    }
  }

  const visiblePaneCount = useMemo(
    () => tab.panes.filter((p) => !p.hidden).length,
    [tab.panes],
  )

  const renderLeaf = (paneID: number, isZoomed: boolean) => {
    const pane = panesByID.get(paneID)
    if (!pane) return null
    return (
      <PaneFrame
        key={pane.uid}
        pane={pane}
        focused={pane.id === tab.activePaneId}
        zoomed={isZoomed}
        isSinglePane={visiblePaneCount <= 1 && !isZoomed}
        onFocus={() => {
          if (pane.id !== tab.activePaneId) void focusPane(pane.uid)
        }}
      >
        {renderPaneContent(pane)}
      </PaneFrame>
    )
  }

  if (tab.zoomedPaneId && panesByID.has(tab.zoomedPaneId)) {
    return (
      <div className="dodo-canvas w-full h-full min-w-0 min-h-0 p-1">
        {renderLeaf(tab.zoomedPaneId, true)}
      </div>
    )
  }

  if (!tab.layout) {
    return (
      <div className="dodo-canvas w-full h-full flex items-center justify-center">
        <EmptyState
          icon={<Layers size={22} />}
          title="Empty canvas"
          description="Launch an Agent or Terminal pane to populate this tab."
          actions={[
            {
              label: 'New Agent',
              icon: <Sparkles size={14} />,
              onClick: () => void splitPane('horizontal', 'agent'),
            },
            {
              label: 'New Terminal',
              variant: 'secondary',
              icon: <Terminal size={14} />,
              onClick: () => void newTab('terminal'),
            },
          ]}
        />
      </div>
    )
  }

  return (
    <div className={`dodo-canvas w-full h-full min-w-0 min-h-0 ${visiblePaneCount <= 1 ? 'p-1' : 'p-1.5'}`}>
      <SplitNode
        node={tab.layout}
        path={[]}
        ratioOverrides={ratioOverrides}
        onRatioChange={(key, ratio) => setRatioOverrides((prev) => ({ ...prev, [key]: ratio }))}
        onRatioCommit={(path, key, ratio) => {
          setRatioOverrides((prev) => ({ ...prev, [key]: ratio }))
          void setLayoutRatio(workspaceId, tab.id, path, ratio).finally(() => {
            setRatioOverrides((prev) => {
              if (!(key in prev)) return prev
              const next = { ...prev }
              delete next[key]
              return next
            })
          })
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
  const dragCleanupRef = useRef<(() => void) | null>(null)

  useEffect(() => {
    return () => {
      dragCleanupRef.current?.()
    }
  }, [])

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
    dragCleanupRef.current?.()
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
    const cleanup = () => {
      document.body.style.userSelect = prevSelect
      window.removeEventListener('pointermove', onMove)
      window.removeEventListener('pointerup', onUp)
      window.removeEventListener('pointercancel', onUp)
      if (dragCleanupRef.current === cleanup) dragCleanupRef.current = null
    }
    const onUp = () => {
      cleanup()
      onRatioCommit(path, key, latest)
    }
    dragCleanupRef.current = cleanup
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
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
