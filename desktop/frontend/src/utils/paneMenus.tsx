import {
  Bot,
  FileDiff,
  Inbox,
  Settings,
  Sparkles,
  Terminal,
  Users,
} from 'lucide-react'
import type { GUILaunchTool } from '../api/types'
import type { ContextMenuItem } from '../components/shared/ContextMenu'

export interface NewTabMenuOptions {
  launchTools: GUILaunchTool[]
  newTab: (kind?: string, agent?: string) => Promise<void> | void
  togglePaneKind: (kind: 'diff' | 'files' | 'group' | 'inbox' | 'config' | 'terminal' | 'agent') => Promise<void> | void
}

export interface SplitMenuOptions {
  axis: 'horizontal' | 'vertical'
  targetUid: string
  launchTools: GUILaunchTool[]
  splitPane: (
    axis: 'horizontal' | 'vertical',
    kind: string,
    opts?: { target?: string; agent?: string; title?: string },
  ) => Promise<void> | void
}

function toolDisplayLabel(tool: GUILaunchTool): string {
  const suffix = tool.hooked ? 'hooked' : 'installed'
  return `${tool.label} · ${suffix}`
}

export function buildNewTabMenuItems({
  launchTools,
  newTab,
  togglePaneKind,
}: NewTabMenuOptions): ContextMenuItem[] {
  const items: ContextMenuItem[] = [
    { type: 'header', label: 'New Tab' },
    {
      id: 'nt-agent',
      label: 'Agent (Sheep)',
      icon: <Sparkles size={13} style={{ color: 'var(--accent)' }} />,
      onSelect: () => void newTab('agent'),
    },
    {
      id: 'nt-terminal',
      label: 'Terminal',
      icon: <Terminal size={13} style={{ color: 'var(--success)' }} />,
      onSelect: () => void newTab('terminal'),
    },
  ]

  if (launchTools.length > 0) {
    items.push({ type: 'separator', id: 'nt-sep-tools' })
    items.push({ type: 'header', id: 'nt-hdr-tools', label: 'CLI Agents' })
    for (const tool of launchTools) {
      items.push({
        id: `nt-tool-${tool.id}`,
        label: toolDisplayLabel(tool),
        icon: <Bot size={13} style={{ color: tool.hooked ? 'var(--accent)' : 'var(--muted)' }} />,
        onSelect: () => void newTab('terminal', tool.id),
      })
    }
  }

  items.push({ type: 'separator', id: 'nt-sep-views' })
  items.push({ type: 'header', id: 'nt-hdr-views', label: 'Views' })
  items.push(
    {
      id: 'nt-diff',
      label: 'Diff Review',
      icon: <FileDiff size={13} style={{ color: 'var(--accent-2)' }} />,
      onSelect: () => void togglePaneKind('diff'),
    },
    {
      id: 'nt-group',
      label: 'Group Room',
      icon: <Users size={13} style={{ color: 'var(--accent)' }} />,
      onSelect: () => void togglePaneKind('group'),
    },
    {
      id: 'nt-inbox',
      label: 'Inbox',
      icon: <Inbox size={13} style={{ color: 'var(--warning)' }} />,
      onSelect: () => void togglePaneKind('inbox'),
    },
    {
      id: 'nt-settings',
      label: 'Settings',
      icon: <Settings size={13} style={{ color: 'var(--muted)' }} />,
      onSelect: () => void togglePaneKind('config'),
    },
  )

  return items
}

export function buildSplitMenuItems({
  axis,
  targetUid,
  launchTools,
  splitPane,
}: SplitMenuOptions): ContextMenuItem[] {
  const dirLabel = axis === 'horizontal' ? 'Split Right' : 'Split Down'

  const items: ContextMenuItem[] = [
    { type: 'header', label: dirLabel },
    {
      id: `sp-${axis}-agent`,
      label: 'Agent (Sheep)',
      icon: <Sparkles size={13} style={{ color: 'var(--accent)' }} />,
      onSelect: () => void splitPane(axis, 'agent', { target: targetUid }),
    },
    {
      id: `sp-${axis}-terminal`,
      label: 'Terminal',
      icon: <Terminal size={13} style={{ color: 'var(--success)' }} />,
      onSelect: () => void splitPane(axis, 'terminal', { target: targetUid }),
    },
  ]

  if (launchTools.length > 0) {
    items.push({ type: 'separator', id: `sp-${axis}-sep-tools` })
    items.push({ type: 'header', id: `sp-${axis}-hdr-tools`, label: 'CLI Agents' })
    for (const tool of launchTools) {
      items.push({
        id: `sp-${axis}-tool-${tool.id}`,
        label: toolDisplayLabel(tool),
        icon: <Bot size={13} style={{ color: tool.hooked ? 'var(--accent)' : 'var(--muted)' }} />,
        onSelect: () => void splitPane(axis, 'terminal', { target: targetUid, agent: tool.id }),
      })
    }
  }

  items.push({ type: 'separator', id: `sp-${axis}-sep-views` })
  items.push({ type: 'header', id: `sp-${axis}-hdr-views`, label: 'Views' })
  items.push(
    {
      id: `sp-${axis}-diff`,
      label: 'Diff Review',
      icon: <FileDiff size={13} style={{ color: 'var(--accent-2)' }} />,
      onSelect: () => void splitPane(axis, 'diff', { target: targetUid }),
    },
    {
      id: `sp-${axis}-group`,
      label: 'Group Room',
      icon: <Users size={13} style={{ color: 'var(--accent)' }} />,
      onSelect: () => void splitPane(axis, 'group', { target: targetUid }),
    },
    {
      id: `sp-${axis}-inbox`,
      label: 'Inbox',
      icon: <Inbox size={13} style={{ color: 'var(--warning)' }} />,
      onSelect: () => void splitPane(axis, 'inbox', { target: targetUid }),
    },
  )

  return items
}
