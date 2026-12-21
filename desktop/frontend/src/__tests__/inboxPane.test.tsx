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
        return {
          ok: true,
          unread: 1,
          messages: [
            {
              id: 1,
              code: 'm1',
              timestamp: new Date(Date.now() + 1000).toISOString(),
              from: 'claude',
              to: 'human',
              kind: 'handoff',
              title: 'Auth refactor ready',
              body: 'All tests passed.',
              filePath: 'internal/auth.go',
            },
            {
              id: 2,
              code: 'm2',
              timestamp: new Date(Date.now() - 5000).toISOString(),
              from: 'codex',
              to: 'human',
              kind: 'event',
              event: 'hook.stop',
              title: 'Worker finished',
              body: 'Done.',
              readBy: { human: new Date().toISOString() },
            },
          ],
        }
      }
      return { ok: true }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      inboxRevision: 0,
      openFileInPane: vi.fn().mockResolvedValue(undefined),
      refreshSnapshot: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
    })
  })

  it('renders messages, filters unread/hooks, acks and replies', async () => {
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
    expect(screen.getByText('Worker finished')).toBeInTheDocument()

    // Filter unread only
    fireEvent.click(screen.getByRole('button', { name: /unread/i }))
    expect(screen.queryByText('Worker finished')).not.toBeInTheDocument()
    expect(screen.getAllByText('Auth refactor ready').length).toBeGreaterThan(0)

    // Filter hooks
    fireEvent.click(screen.getByRole('button', { name: /hooks/i }))
    expect(screen.getAllByText('Worker finished').length).toBeGreaterThan(0)

    // Switch back to all and mark read
    fireEvent.click(screen.getByRole('button', { name: /^all$/i }))
    fireEvent.click(screen.getAllByText('Auth refactor ready')[0])
    fireEvent.click(screen.getByRole('button', { name: /mark read/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.inbox', expect.objectContaining({ action: 'ack', messageId: 1 }))
    })

    // Reply
    fireEvent.click(screen.getByRole('button', { name: /^reply$/i }))
    fireEvent.change(screen.getByPlaceholderText('Write your reply...'), { target: { value: 'Looks good!' } })
    fireEvent.click(screen.getByRole('button', { name: /send reply/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.inbox', expect.objectContaining({ action: 'send', replyTo: 1, body: 'Looks good!' }))
    })
  })
})
