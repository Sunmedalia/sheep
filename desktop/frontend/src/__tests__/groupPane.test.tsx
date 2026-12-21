import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { NewGroupModal } from '../components/chrome/NewGroupModal'
import { GroupPane } from '../components/panes/GroupPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('GroupPane & NewGroupModal', () => {
  beforeEach(() => {
    mockCallRPC.mockReset()
    mockCallRPC.mockImplementation(async (_proj: string, _action: string, payload?: unknown) => {
      const p = payload as { op?: string } | undefined
      switch (p?.op) {
        case 'group.show':
          return {
            ok: true,
            group: {
              id: 'g1',
              name: 'arch',
              topic: 'API Design Review',
              policy: {
                dispatchMode: 'parallel',
                requireMention: true,
                allowAgentMentions: true,
                maxAgentHops: 4,
                replyTimeoutSec: 120,
              },
              loopGuard: {
                consecutiveHops: 4,
                paused: true,
                pauseReason: 'Hop limit reached',
                pending: [
                  {
                    roundSeq: 1,
                    reason: 'hops',
                    hopDepth: 4,
                    triggerMsgSeq: 2,
                    triggerMsgCode: '2',
                    senderAlias: 'claude',
                    targetAliases: ['codex'],
                  },
                ],
              },
            },
            members: [
              { id: 'm1', groupId: 'g1', alias: 'claude', agentId: 'claude', displayName: 'Claude', source: 'spawned', status: 'idle' },
              { id: 'm2', groupId: 'g1', alias: 'codex', agentId: 'codex', displayName: 'Codex', source: 'spawned', status: 'working' },
            ],
            dispatches: [],
          }
        case 'group.history':
          return {
            ok: true,
            messages: [
              { roundSeq: 1, seq: 1, groupSeq: 1, code: '1', groupId: 'g1', senderType: 'human', senderAlias: 'human', body: 'Review API', createdAt: new Date().toISOString() },
              { roundSeq: 1, seq: 2, groupSeq: 2, code: '2', groupId: 'g1', senderType: 'agent', senderAlias: 'claude', body: 'Looks clean', createdAt: new Date().toISOString() },
              { roundSeq: 1, seq: 3, groupSeq: 3, code: '3', groupId: 'g1', senderType: 'agent', senderAlias: 'codex', body: 'Add rate limits', createdAt: new Date().toISOString() },
            ],
            hasMore: false,
          }
        case 'group.decisions':
          return {
            ok: true,
            messages: [
              { roundSeq: 1, seq: 4, groupSeq: 4, code: '4', groupId: 'g1', senderType: 'human', senderAlias: 'human', intent: 'decision', body: 'Use JWT RS256', createdAt: new Date().toISOString() },
            ],
          }
        case 'group.presets':
          return {
            ok: true,
            presets: [
              { id: 'council', label: 'Blind Council', description: 'Peer review', members: [{ alias: 'rev1', agentId: 'claude' }] },
            ],
          }
        case 'group.candidates':
          return {
            ok: true,
            candidates: [
              { kind: 'native', agentId: 'dodo', displayName: 'Sheep Native', suggestedAlias: 'sheep', supportsHook: true, hooked: true },
              { kind: 'installed_cli', agentId: 'claude', displayName: 'Claude Code', suggestedAlias: 'claude', supportsHook: true, hooked: true },
            ],
          }
        case 'group.create':
          return { ok: true, group: { id: 'g_new', name: 'my-room' } }
        default:
          return { ok: true }
      }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      groupList: [
        {
          id: 'g1',
          name: 'arch',
          topic: 'API Design Review',
          policy: { dispatchMode: 'parallel', requireMention: true, allowAgentMentions: true, maxAgentHops: 4, replyTimeoutSec: 120 },
        },
      ],
      groupRevision: 0,
      groupDrafts: {},
      pendingCitation: null,
      newGroupModalOpen: false,
      refreshGroups: vi.fn().mockResolvedValue(undefined),
      setNewGroupModalOpen: vi.fn(),
      setPermissionDrawerOpen: vi.fn(),
      openFileInPane: vi.fn().mockResolvedValue(undefined),
      openGroupInPane: vi.fn().mockResolvedValue(undefined),
      focusPane: vi.fn().mockResolvedValue(undefined),
      clearCitation: vi.fn(),
      openContextMenu: vi.fn(),
      requestConfirm: vi.fn().mockResolvedValue(true),
      toast: vi.fn(),
    })
  })

  it('renders round cards, inline Compare toggle, LoopGuard continue, visual Council mode, and Inspector Policy', async () => {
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

    await waitFor(() => expect(screen.getByText('Looks clean')).toBeInTheDocument())
    expect(screen.getByText('Add rate limits')).toBeInTheDocument()
    expect(screen.getByTestId('loop-guard-banner')).toBeInTheDocument()

    // Continue Loop Guard
    fireEvent.click(screen.getByRole('button', { name: /continue \(\+3 hops\)/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.group', expect.objectContaining({ op: 'group.continue', group: 'g1', extraHops: 3 }))
    })

    // Inline Compare toggle inside the round card
    fireEvent.click(screen.getAllByRole('button', { name: /compare/i })[1])
    expect(screen.getByText('Looks clean')).toBeInTheDocument()

    // Visual Council mode (no slash command required!)
    fireEvent.click(screen.getByRole('tab', { name: /council/i }))
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Evaluate caching strategy' } })
    fireEvent.click(screen.getByRole('button', { name: /run council/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'mux.group',
        expect.objectContaining({ op: 'group.council', group: 'g1', body: 'Evaluate caching strategy', anonymous: true }),
      )
    })

    // Switch Inspector to Policy tab and toggle Require Mention
    fireEvent.click(screen.getByRole('button', { name: /policy/i }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Require mention' }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith(
        'local',
        'mux.group',
        expect.objectContaining({ op: 'group.policy', group: 'g1', policyPatch: { requireMention: false } }),
      )
    })
  })

  it('NewGroupModal supports picking initial members in Custom Room mode', async () => {
    useWorkbenchStore.setState({ newGroupModalOpen: true })
    render(<NewGroupModal />)

    await waitFor(() => expect(screen.getByText('Sheep Native')).toBeInTheDocument())
    fireEvent.change(screen.getByPlaceholderText('arch-review'), { target: { value: 'my-room' } })
    fireEvent.click(screen.getByText('Sheep Native'))
    fireEvent.click(screen.getByText('Claude Code'))
    fireEvent.click(screen.getByRole('button', { name: /create group \(2\)/i }))

    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.group', expect.objectContaining({ op: 'group.create', name: 'my-room' }))
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.group', expect.objectContaining({ op: 'group.add_member', group: 'g_new', agentId: 'dodo' }))
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.group', expect.objectContaining({ op: 'group.add_member', group: 'g_new', agentId: 'claude' }))
    })
  })

  it('isolates drafts when switching between groups', async () => {
    useWorkbenchStore.setState({
      groupList: [
        { id: 'g1', name: 'arch', policy: { dispatchMode: 'parallel', requireMention: true, allowAgentMentions: true, maxAgentHops: 4, replyTimeoutSec: 120 } },
        { id: 'g2', name: 'ops', policy: { dispatchMode: 'parallel', requireMention: true, allowAgentMentions: true, maxAgentHops: 4, replyTimeoutSec: 120 } },
      ],
      groupDrafts: {},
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

    await waitFor(() => expect(screen.getByText('Looks clean')).toBeInTheDocument())
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Draft for g1' } })
    expect(useWorkbenchStore.getState().groupDrafts.g1?.draft).toBe('Draft for g1')

    // Switch to g2 — g1's draft must NOT leak into g2!
    fireEvent.click(screen.getByRole('button', { name: 'Switch group' }))
    fireEvent.click(await screen.findByRole('option', { name: /#ops/i }))
    await waitFor(() => expect(screen.getByRole('textbox')).toHaveValue(''))
    expect(useWorkbenchStore.getState().groupDrafts.g1?.draft).toBe('Draft for g1')
    expect(useWorkbenchStore.getState().groupDrafts.g2).toBeUndefined()
  })
})
