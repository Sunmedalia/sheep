import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { FloatingTerminal } from '../components/chrome/FloatingTerminal'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../components/panes/TerminalPane', () => ({
  TerminalPane: ({ pane }: { pane: { title: string; uid: string } }) => (
    <div data-testid="mock-terminal-pane">
      {pane.title} ({pane.uid})
    </div>
  ),
}))

describe('FloatingTerminal', () => {
  it('renders floating overlay when visible and triggers hide/close actions', () => {
    const toggleFloatingTerminal = vi.fn().mockResolvedValue(undefined)
    const closeFloatingTerminal = vi.fn().mockResolvedValue(undefined)

    useWorkbenchStore.setState({
      snapshot: {
        root: '/tmp/repo',
        eventSeq: 1,
        activeWorkspaceId: 1,
        activeTabId: 1,
        activePaneId: 1,
        workspaces: [
          {
            id: 1,
            ref: 'w1',
            title: 'main',
            root: '/tmp/repo',
            active: true,
            activeTabId: 1,
            floating: {
              visible: true,
              title: 'Scratchpad',
              paneId: 99,
              paneUid: 'pn_float99',
              widthPct: 80,
              heightPct: 70,
              cwd: '/tmp/repo',
            },
            tabs: [],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      },
      toggleFloatingTerminal,
      closeFloatingTerminal,
    })

    render(<FloatingTerminal />)
    expect(screen.getByTestId('floating-terminal')).toBeInTheDocument()
    expect(screen.getByTestId('mock-terminal-pane')).toHaveTextContent('Scratchpad (pn_float99)')

    fireEvent.click(screen.getByLabelText('Hide floating terminal'))
    expect(toggleFloatingTerminal).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByLabelText('Close floating terminal'))
    expect(closeFloatingTerminal).toHaveBeenCalledTimes(1)
  })
})
