import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { DiffPane } from '../components/panes/DiffPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('DiffPane Git Workbench', () => {
  beforeEach(() => {
    mockCallRPC.mockReset()
    mockCallRPC.mockImplementation(async (_proj: string, action: string, payload?: unknown) => {
      const p = payload as { op?: string } | undefined
      if (action === 'gui.diff.snapshot' || action === 'gui.diff.action') {
        return {
          workspaceId: 1,
          root: '/repo',
          branch: 'main',
          summary: { pendingFiles: 1, pendingHunks: 1, added: 1, removed: 1 },
          issues: [],
          gitFiles: [
            { path: 'src/main.go', index: ' ', worktree: 'M', unstaged: true, staged: false },
            { path: 'README.md', index: 'M', worktree: ' ', staged: true, unstaged: false },
          ],
          files: [
            {
              absPath: '/repo/src/main.go',
              relPath: 'src/main.go',
              rev: 1,
              source: 'native-agent',
              agentName: 'dodo',
              baseExists: true,
              currExists: true,
              added: 1,
              removed: 1,
              canUndo: false,
              gitUnstaged: true,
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
      if (action === 'gui.git' && p?.op === 'log') {
        return {
          ok: true,
          branches: [],
          commits: [
            {
              hash: 'abcdef1234567890',
              short: 'abcdef1',
              author: 'Alice',
              age: '1h ago',
              subject: 'Initial refactor',
              files: [{ path: 'src/main.go', status: 'M' }],
            },
          ],
        }
      }
      if (action === 'gui.git' && p?.op === 'commit_diff') {
        return {
          ok: true,
          branches: [],
          commits: [],
          commitDiff: {
            hash: 'abcdef1234567890',
            path: 'src/main.go',
            oldLabel: '1111111',
            newLabel: 'abcdef1',
            added: 1,
            removed: 0,
            hunks: [
              {
                id: 'ch1',
                index: 0,
                baseStartLine: 0,
                baseLineCount: 0,
                currStartLine: 0,
                currLineCount: 1,
                added: 1,
                removed: 0,
                rows: [{ oldLine: '', newLine: 'commit-line', oldNum: 0, newNum: 1, added: true, oldSpans: [], newSpans: [] }],
              },
            ],
          },
        }
      }
      if (action === 'gui.git' && p?.op === 'branches') {
        return {
          ok: true,
          branch: 'main',
          commits: [],
          branches: [
            { name: 'main', ref: 'refs/heads/main', current: true, hash: 'abcdef1', subject: 'Initial refactor' },
            { name: 'feat/ui', ref: 'refs/heads/feat/ui', current: false, hash: '1234567', subject: 'WIP' },
          ],
        }
      }
      return { ok: true, branches: [], commits: [], gitFiles: [] }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      diffRevision: 0,
      diffTargetPath: null,
      clearDiffTargetPath: vi.fn(),
      refreshSnapshot: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
      insertCitation: vi.fn(),
      openFileInPane: vi.fn().mockResolvedValue(undefined),
      openContextMenu: vi.fn(),
      requestConfirm: vi.fn().mockResolvedValue(true),
    })
  })

  it('supports Review actions, inline comments, Commit Composer, History commit_diff, and Branches creation', async () => {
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
    expect(screen.getByText('README.md')).toBeInTheDocument()

    // Switch to Split view
    fireEvent.click(screen.getByRole('button', { name: /split/i }))
    expect(screen.getByText('world')).toBeInTheDocument()

    // Inline hunk comment sent to Group
    fireEvent.click(screen.getByRole('button', { name: /comment/i }))
    fireEvent.click(screen.getByRole('button', { name: /^group$/i }))
    fireEvent.change(screen.getByPlaceholderText(/review note for group/i), { target: { value: 'Check edge case' } })
    fireEvent.click(screen.getByRole('button', { name: /^send$/i }))
    expect(useWorkbenchStore.getState().insertCitation).toHaveBeenCalledWith('@src/main.go:L1 Check edge case', 'group')

    // Accept hunk
    fireEvent.click(screen.getByRole('button', { name: /^accept$/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'gui.diff.action',
        expect.objectContaining({ op: 'accept_hunk', absPath: '/repo/src/main.go', hunkIdx: 0 }),
      )
    })

    // Commit staged file via Commit Composer
    fireEvent.change(screen.getByPlaceholderText(/commit message/i), { target: { value: 'chore: update readme' } })
    fireEvent.click(screen.getByRole('button', { name: /commit staged \(1\)/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'gui.git',
        expect.objectContaining({ op: 'commit', message: 'chore: update readme', amend: false }),
      )
    })

    // Switch to History and verify commit_diff loads
    fireEvent.click(screen.getByRole('tab', { name: /history/i }))
    await waitFor(() => expect(screen.getByText('commit-line')).toBeInTheDocument())

    // Switch to Branches and create a new branch
    fireEvent.click(screen.getByRole('tab', { name: /branches/i }))
    await waitFor(() => expect(screen.getByText('feat/ui')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: /new branch/i }))
    fireEvent.change(screen.getByPlaceholderText('feat/new-branch'), { target: { value: 'feat/next' } })
    fireEvent.click(screen.getByRole('button', { name: /create branch/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'gui.git',
        expect.objectContaining({ op: 'create_branch', branch: 'feat/next', switchTo: true }),
      )
    })
  })

  it('does not auto-stage all files when amending a commit', async () => {
    mockCallRPC.mockImplementation(async (_proj: string, action: string) => {
      if (action === 'gui.diff.snapshot') {
        return {
          workspaceId: 1,
          root: '/repo',
          branch: 'main',
          summary: { pendingFiles: 0, pendingHunks: 0, added: 0, removed: 0 },
          issues: [],
          files: [],
          gitFiles: [{ path: 'unstaged.txt', index: ' ', worktree: 'M', unstaged: true, staged: false }],
        }
      }
      return { ok: true, branches: [], commits: [], gitFiles: [] }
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

    await waitFor(() => expect(screen.getByRole('button', { name: /stage all & commit \(1\)/i })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('checkbox', { name: 'Amend commit' }))
    fireEvent.change(screen.getByPlaceholderText(/commit message/i), { target: { value: 'fix: message only' } })
    fireEvent.click(screen.getByRole('button', { name: /^amend commit$/i }))

    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'gui.git',
        expect.objectContaining({ op: 'commit', message: 'fix: message only', amend: true, stageAll: false }),
      )
    })
  })
})
