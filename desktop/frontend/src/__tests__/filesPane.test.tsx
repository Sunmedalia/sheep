import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { FilesPane } from '../components/panes/FilesPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn().mockImplementation(async (_proj: string, action: string) => {
    if (action === 'gui.files.tree') {
      return {
        root: '/repo',
        rev: 1,
        rows: [{ path: '/repo/app.ts', relPath: 'app.ts', name: 'app.ts', depth: 0, dir: false }],
        allFilesCount: 1,
      }
    }
    if (action === 'gui.files.read') {
      return {
        absPath: '/repo/app.ts',
        relPath: 'app.ts',
        lines: ['line 1', 'line 2', 'line 3', 'line 4'],
        lineSpans: [[], [], [], []],
      }
    }
    return {}
  }),
}))

describe('FilesPane', () => {
  it('selects line ranges with Shift+Click and sends citation to Agent', async () => {
    const insertCitation = vi.fn()
    useWorkbenchStore.setState({
      activeProjectId: 'local',
      insertCitation,
      toast: vi.fn(),
    })

    render(
      <FilesPane
        pane={{
          id: 3,
          ref: 'w1:t1:p3',
          uid: 'pn_files',
          workspaceId: 1,
          tabId: 1,
          kind: 'files',
          title: 'Files',
          active: true,
        }}
      />,
    )

    await waitFor(() => expect(screen.getByTestId('line-num-2')).toBeInTheDocument())
    fireEvent.click(screen.getByTestId('line-num-2'))
    fireEvent.click(screen.getByTestId('line-num-4'), { shiftKey: true })

    expect(screen.getByText('@app.ts:L2-L4')).toBeInTheDocument()
    fireEvent.click(screen.getByText('Send to Agent'))
    expect(insertCitation).toHaveBeenCalledWith('@app.ts:L2-L4', 'agent')
  })
})
