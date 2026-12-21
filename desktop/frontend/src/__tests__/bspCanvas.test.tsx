import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { GUIWorkspaceTabInfo } from '../api/types'
import { BspCanvas } from '../components/layout/BspCanvas'

// Stub TerminalPane so jsdom tests don't require canvas/WebGL.
vi.mock('../components/panes/TerminalPane', () => ({
  TerminalPane: ({ pane }: { pane: { title: string } }) => <div>TERM:{pane.title}</div>,
}))

vi.mock('../components/panes/AgentPane', () => ({
  AgentPane: ({ pane }: { pane: { title: string } }) => <div>AGENT:{pane.title}</div>,
}))

describe('BspCanvas', () => {
  const tab: GUIWorkspaceTabInfo = {
    id: 1,
    ref: 'w1:t1',
    index: 1,
    title: 'Main',
    active: true,
    activePaneId: 1,
    layout: {
      axis: 'horizontal',
      ratio: 0.6,
      left: { paneId: 1 },
      right: { paneId: 2 },
    },
    panes: [
      { id: 1, ref: 'w1:t1:p1', uid: 'pn_a', workspaceId: 1, tabId: 1, kind: 'agent', title: 'dodo', active: true },
      { id: 2, ref: 'w1:t1:p2', uid: 'pn_t', workspaceId: 1, tabId: 1, kind: 'terminal', title: 'zsh', active: false },
    ],
  }

  it('renders recursive BSP split layout leaves', () => {
    render(<BspCanvas workspaceId={1} tab={tab} />)
    expect(screen.getByText('AGENT:dodo')).toBeInTheDocument()
    expect(screen.getByText('TERM:zsh')).toBeInTheDocument()
  })

  it('renders only zoomed pane when zoomedPaneId is set', () => {
    render(<BspCanvas workspaceId={1} tab={{ ...tab, zoomedPaneId: 2 }} />)
    expect(screen.queryByText('AGENT:dodo')).not.toBeInTheDocument()
    expect(screen.getByText('TERM:zsh')).toBeInTheDocument()
  })
})
