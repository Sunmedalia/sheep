import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { InboxPane } from '../components/panes/InboxPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('InboxPane', () => {
  beforeEach(() => {
    mockCallRPC.mockReset()
    mockCallRPC.mockImplementation(async (_proj: string, action: string, payload?: unknown) => {
      const p = payload as { action?: string } | undefined
      if (action === 'mux.inbox' && p?.action === 'list') {
        const now = Date.now()
        return {
          ok: true,
          unread: 1,
          messages: [
            {
              id: 1,
              code: 'msg_root1',
              timestamp: new Date(now - 10_000).toISOString(),
              from: 'claude',
              to: 'human',
              paneId: 2,
              paneRef: 'w1:t1:p2',
              workspaceId: 1,
              kind: 'handoff',
              title: 'Auth refactor ready',
              body: 'All tests passed.',
              filePath: 'internal/auth.go',
            },
            {
              id: 3,
              code: 'msg_reply1',
              replyTo: 1,
              replyToCode: 'msg_root1',
              timestamp: new Date(now - 5_000).toISOString(),
              from: 'human',
              to: 'claude',
              kind: 'reply',
              title: 'Re: Auth refactor ready',
              body: 'Checking now.',
              readBy: { human: now },
            },
            {
              id: 2,
              code: 'msg_hook1',
              timestamp: new Date(now - 20_000).toISOString(),
              from: 'codex',
              to: 'human',
              kind: 'done',
              event: 'hook.stop',
              title: 'Worker finished',
              body: 'Done.',
              readBy: { human: now },
            },
          ],
        }
      }
      return { ok: true, files: [] }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      inboxRevision: 0,
      snapshot: {
        root: '/repo',
        eventSeq: 1,
        activeWorkspaceId: 1,
        activeTabId: 1,
        activePaneId: 1,
        workspaces: [
          {
            id: 1,
            ref: 'w1',
            title: 'main-ws',
            root: '/repo',
            active: true,
            activeTabId: 1,
            tabs: [
              {
                id: 1,
                ref: 'w1:t1',
                index: 1,
                title: 'Main',
                active: true,
                activePaneId: 1,
                panes: [
                  { id: 2, ref: 'w1:t1:p2', uid: 'pn_claude', workspaceId: 1, tabId: 1, kind: 'agent', agentName: 'Claude', title: 'Claude', active: false },
                ],
              },
            ],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      } as never,
      openFileInPane: vi.fn().mockResolvedValue(undefined),
      insertCitation: vi.fn(),
      jumpToPaneTarget: vi.fn().mockResolvedValue(true),
      setPermissionDrawerOpen: vi.fn(),
      openContextMenu: vi.fn(),
      requestConfirm: vi.fn().mockResolvedValue(true),
      refreshSnapshot: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
    })
  })

  it('groups threads, auto-marks read on click, replies with valid kind=reply, jumps to pane, and composes valid handoff kind', async () => {
    render(
      <InboxPane
        pane={{
          id: 5,
          ref: 'w1:t1:p5',
          uid: 'pn_inbox',
          workspaceId: 1,
          tabId: 1,
          kind: 'inbox',
          title: 'Inbox',
          active: true,
        }}
      />,
    )

    // Thread aggregation: root #1 and reply #3 share one thread showing "Checking now." inside detail
    await waitFor(() => expect(screen.getAllByText('Auth refactor ready').length).toBeGreaterThan(0))
    expect(screen.getAllByText('Checking now.').length).toBeGreaterThan(0)
    expect(screen.getByText('Worker finished')).toBeInTheDocument()

    // Explicit thread click marks unread thread read
    fireEvent.click(screen.getAllByText('Auth refactor ready')[0])
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.inbox', expect.objectContaining({ action: 'ack', reader: 'human', ids: [1] }))
    })

    // Filter hooks shows Worker finished
    fireEvent.click(screen.getByRole('tab', { name: /hooks/i }))
    expect(screen.getAllByText('Worker finished').length).toBeGreaterThan(0)
    expect(screen.queryByText('Auth refactor ready')).not.toBeInTheDocument()

    // Back to All and send docked quick reply with valid kind="reply"
    fireEvent.click(screen.getByRole('tab', { name: /^all$/i }))
    fireEvent.change(screen.getByPlaceholderText(/reply to claude/i), { target: { value: 'Looks good!' } })
    fireEvent.click(screen.getByRole('button', { name: /send reply/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'mux.inbox',
        expect.objectContaining({ action: 'send', kind: 'reply', replyTo: 3, body: 'Looks good!' }),
      )
    })

    // Jump to source pane
    fireEvent.click(screen.getByRole('button', { name: /jump to pane/i }))
    expect(useWorkbenchStore.getState().jumpToPaneTarget).toHaveBeenCalledWith(
      expect.objectContaining({ paneRef: 'w1:t1:p2', paneId: 2, workspaceId: 1 }),
    )

    // Compose modal sends valid backend kind ("handoff" or "message", never "note")
    fireEvent.click(screen.getByRole('button', { name: /^new$/i }))
    await waitFor(() => expect(screen.getByTestId('inbox-compose-modal')).toBeInTheDocument())
    fireEvent.change(screen.getByPlaceholderText(/subject/i), { target: { value: 'Run suite' } })
    fireEvent.change(screen.getByPlaceholderText(/write context/i), { target: { value: 'Please run tests' } })
    fireEvent.click(screen.getByRole('button', { name: /send message/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'mux.inbox',
        expect.objectContaining({ action: 'send', kind: 'message', title: 'Run suite', body: 'Please run tests' }),
      )
    })
  })

  it('keeps the selected thread visible in the Unread bucket after auto-marking read', async () => {
    render(
      <InboxPane
        pane={{
          id: 5,
          ref: 'w1:t1:p5',
          uid: 'pn_inbox',
          workspaceId: 1,
          tabId: 1,
          kind: 'inbox',
          title: 'Inbox',
          active: true,
        }}
      />,
    )

    await waitFor(() => expect(screen.getAllByText('Auth refactor ready').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('tab', { name: /unread/i }))
    fireEvent.click(screen.getAllByText('Auth refactor ready')[0])

    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.inbox', expect.objectContaining({ action: 'ack', reader: 'human', ids: [1] }))
    })
    // Still visible and readable (did not vanish to empty state)
    expect(screen.getAllByText('Auth refactor ready').length).toBeGreaterThan(0)
    expect(screen.getByText('All tests passed.')).toBeInTheDocument()
  })
})
