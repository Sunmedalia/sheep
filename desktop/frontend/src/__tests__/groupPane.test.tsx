import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { GroupPane } from '../components/panes/GroupPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn().mockImplementation(async (_proj: string, _action: string, payload?: { op?: string }) => {
    switch (payload?.op) {
      case 'group.show':
        return {
          ok: true,
          group: {
            id: 'g1',
            name: 'arch',
            policy: { dispatchMode: 'parallel', requireMention: true, allowAgentMentions: true, maxAgentHops: 4, replyTimeoutSec: 120 },
          },
          members: [{ id: 'm1', groupId: 'g1', alias: 'claude', agentId: 'claude', displayName: 'Claude', source: 'spawned', status: 'idle' }],
          dispatches: [],
        }
      case 'group.history':
        return {
          ok: true,
          messages: [
            { roundSeq: 1, seq: 1, groupSeq: 1, code: '1', groupId: 'g1', senderType: 'human', senderAlias: 'human', body: 'Review API', createdAt: '' },
            { roundSeq: 1, seq: 2, groupSeq: 2, code: '2', groupId: 'g1', senderType: 'agent', senderAlias: 'claude', body: 'Looks clean', createdAt: '' },
          ],
          hasMore: false,
        }
      case 'group.decisions':
        return {
          ok: true,
          messages: [
            { roundSeq: 1, seq: 3, groupSeq: 3, code: '3', groupId: 'g1', senderType: 'human', senderAlias: 'human', intent: 'decision', body: 'Use JWT RS256', createdAt: '' },
          ],
        }
      default:
        return { ok: true }
    }
  }),
}))

describe('GroupPane', () => {
  it('renders pinned decisions, timeline, and Compare Round view', async () => {
    useWorkbenchStore.setState({
      activeProjectId: 'local',
      groupList: [
        { id: 'g1', name: 'arch', policy: { dispatchMode: 'parallel', requireMention: true, allowAgentMentions: true, maxAgentHops: 4, replyTimeoutSec: 120 } },
      ],
      groupRevision: 0,
      pendingCitation: null,
      refreshGroups: vi.fn().mockResolvedValue(undefined),
      setNewGroupModalOpen: vi.fn(),
      openFileInPane: vi.fn().mockResolvedValue(undefined),
      focusPane: vi.fn().mockResolvedValue(undefined),
      clearCitation: vi.fn(),
      toast: vi.fn(),
    })

    render(
      <GroupPane
        pane={{
          id: 4,
          ref: 'w1:t1:p4',
          uid: 'pn_grp',
          workspaceId: 1,
          tabId: 1,
          kind: 'group',
          groupId: 'g1',
          title: 'Group',
          active: true,
        }}
      />,
    )

    await waitFor(() => expect(screen.getByText('Use JWT RS256')).toBeInTheDocument())
    expect(screen.getByText('Looks clean')).toBeInTheDocument()

    // Switch to Compare Round view.
    fireEvent.click(screen.getByText('Compare Round'))
    expect(screen.getByText('Looks clean')).toBeInTheDocument()
    expect(screen.getByText(/Prompt · @human #1/)).toBeInTheDocument()
  })
})
