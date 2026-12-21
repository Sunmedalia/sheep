import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { DiffPane } from '../components/panes/DiffPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn().mockImplementation(async (_proj: string, action: string) => {
    if (action === 'gui.diff.snapshot' || action === 'gui.diff.action') {
      return {
        workspaceId: 1,
        root: '/repo',
        branch: 'main',
        summary: { pendingFiles: 1, pendingHunks: 1, added: 1, removed: 1 },
        issues: [],
        files: [
          {
            absPath: '/repo/main.go',
            relPath: 'main.go',
            rev: 1,
            source: 'workspace-git',
            baseExists: true,
            currExists: true,
            added: 1,
            removed: 1,
            canUndo: false,
            hunks: [
              {
                id: 'h1',
                index: 0,
                baseStartLine: 0,
                baseLineCount: 1,
                currStartLine: 0,
                currLineCount: 1,
                added: 1,
                removed: 1,
                rows: [
                  {
                    oldLine: 'hello',
                    newLine: 'world',
                    oldNum: 1,
                    newNum: 1,
                    removed: true,
                    added: true,
                    oldSpans: [{ start: 0, end: 5 }],
                    newSpans: [{ start: 0, end: 5 }],
                  },
                ],
              },
            ],
          },
        ],
      }
    }
    return { ok: true }
  }),
}))

describe('DiffPane', () => {
  it('renders unified/split views and accepts a hunk', async () => {
    const client = await import('../api/client')
    useWorkbenchStore.setState({
      activeProjectId: 'local',
      diffRevision: 0,
      refreshSnapshot: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
      insertCitation: vi.fn(),
      openFileInPane: vi.fn().mockResolvedValue(undefined),
    })

    render(
      <DiffPane
        pane={{
          id: 2,
          ref: 'w1:t1:p2',
          uid: 'pn_diff',
          workspaceId: 1,
          tabId: 1,
          kind: 'diff',
          title: 'Diff',
          active: true,
        }}
      />,
    )

    await waitFor(() => expect(screen.getAllByText('main.go').length).toBeGreaterThan(0))
    expect(screen.getByText('hello')).toBeInTheDocument()
    expect(screen.getByText('world')).toBeInTheDocument()

    // Switch to Side-by-Side split view.
    fireEvent.click(screen.getByText('Split'))
    expect(screen.getByText('world')).toBeInTheDocument()

    // Accept hunk triggers gui.diff.action.
    fireEvent.click(screen.getByText('Accept'))
    await waitFor(() =>
      expect(client.callRPC).toHaveBeenCalledWith(
        'local',
        'gui.diff.action',
        expect.objectContaining({ op: 'accept_hunk', absPath: '/repo/main.go', hunkIdx: 0 }),
      ),
    )
  })
})
