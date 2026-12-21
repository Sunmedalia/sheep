import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { AgentPane } from '../components/panes/AgentPane'
import { CodeBlock } from '../components/panes/agent/CodeBlock'
import { groupTranscriptItems, ToolActivityGroup } from '../components/panes/agent/ToolTimeline'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('AgentPane Phase 4 power features', () => {
  const agentOp = vi.fn().mockResolvedValue(undefined)
  const refreshAgent = vi.fn().mockResolvedValue(undefined)

  beforeEach(() => {
    mockCallRPC.mockReset()
    agentOp.mockClear()
    refreshAgent.mockClear()

    mockCallRPC.mockImplementation(async (_proj: string, action: string) => {
      if (action === 'gui.agent.sessions') {
        return {
          sessions: [
            { sessionId: 'sess_1', title: 'Old Auth Session', model: 'gpt-4o', turnCount: 4, totalCostUsd: 0.012 },
          ],
        }
      }
      if (action === 'gui.agent.rewinds') {
        return {
          points: [
            { checkpointId: 'cp_1', beforeNodeId: 'node_1', prompt: 'Refactor auth', filesCount: 2, files: ['a.go', 'b.go'] },
          ],
        }
      }
      return { ok: true, message: 'Rewound 2 files' }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      agentSnapshots: {
        pn_ag1: {
          workspaceId: 1,
          tabId: 1,
          paneId: 1,
          paneUid: 'pn_ag1',
          paneRef: 'w1:t1:p1',
          revision: 1,
          agentId: 'dodo',
          agentName: 'Sheep',
          isNative: true,
          mode: 'auto',
          state: 'idle',
          turnActive: false,
          items: [],
          plan: [],
          permissions: [],
          queued: [],
          inputTokens: 0,
          outputTokens: 0,
          lastPrompt: 0,
          contextWindow: 0,
          lastCacheRead: 0,
          cacheReadTokens: 0,
          cacheWriteTokens: 0,
          costUsd: 0,
          outputTokensPerSecond: 0,
          availableModels: [],
          availableAgents: [{ id: 'dodo', label: 'Sheep (Native)', isNative: true }],
          slashCommands: [{ name: '/compact', description: 'Compact context' }],
          rewindCount: 1,
        },
      },
      refreshAgent,
      agentOp,
      sendAgentPrompt: vi.fn().mockResolvedValue(undefined),
      approvePermission: vi.fn().mockResolvedValue(undefined),
      newTab: vi.fn().mockResolvedValue(undefined),
      pendingCitation: null,
      clearCitation: vi.fn(),
      toast: vi.fn(),
    })
  })

  it('supports slash autocomplete, slash /history resume, slash /rewind, and circular ctx-ring', async () => {
    render(
      <AgentPane
        pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_ag1', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Agent', active: true }}
      />,
    )

    // Redundant top toolbar is gone
    expect(screen.queryByTitle('Session History')).not.toBeInTheDocument()
    expect(screen.queryByTitle('Rewind Checkpoints')).not.toBeInTheDocument()

    // Circular CTX indicator exists
    expect(screen.getByTestId('ctx-ring')).toBeInTheDocument()

    // Slash autocomplete
    const input = screen.getByPlaceholderText(/Ask Sheep/i)
    fireEvent.change(input, { target: { value: '/com' } })
    expect(screen.getByTestId('slash-autocomplete')).toBeInTheDocument()
    fireEvent.click(screen.getByText(/compact/i).closest('button')!)
    expect((input as HTMLTextAreaElement).value).toBe('/compact ')

    // /history opens History overlay & Resume
    fireEvent.change(input, { target: { value: '/history' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(screen.getByText('Old Auth Session')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(agentOp).toHaveBeenCalledWith('pn_ag1', 'resume', { value: 'sess_1' })

    // /rewind opens Rewind overlay & action
    fireEvent.change(input, { target: { value: '/rewind' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(screen.getByText('Refactor auth')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Rewind' }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'gui.agent.rewind', {
        target: 'pn_ag1',
        checkpointId: 'cp_1',
        beforeNodeId: 'node_1',
        restoreFiles: true,
      })
    })
  })

  it('supports @file mention autocomplete, CodeBlock run action, and read-tool grouping', async () => {
    const runCommandInTerminal = vi.fn().mockResolvedValue(undefined)
    useWorkbenchStore.setState({ runCommandInTerminal })
    mockCallRPC.mockImplementation(async (_proj: string, action: string) => {
      if (action === 'gui.files.search') {
        return { root: '/repo', files: ['src/App.tsx', 'src/theme/applyTheme.ts'] }
      }
      return { ok: true }
    })

    render(
      <AgentPane
        pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_ag1', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Agent', active: true }}
      />,
    )

    const input = screen.getByPlaceholderText(/Ask Sheep/i)
    fireEvent.change(input, { target: { value: 'Check @apply' } })
    await waitFor(() => expect(screen.getByTestId('mention-autocomplete')).toBeInTheDocument())
    fireEvent.click(screen.getByText('src/theme/applyTheme.ts'))
    expect((input as HTMLTextAreaElement).value).toBe('Check @src/theme/applyTheme.ts ')

    // CodeBlock runnable button
    render(<CodeBlock language="bash" code="pnpm test" />)
    fireEvent.click(screen.getByRole('button', { name: 'Run' }))
    expect(runCommandInTerminal).toHaveBeenCalledWith('pnpm test')

    // ToolTimeline groups consecutive completed read-only tool calls
    const grouped = groupTranscriptItems([
      { id: 't1', kind: 'tool', text: '', toolName: 'read_file', toolStatus: 'done', durationMs: 12 },
      { id: 't2', kind: 'tool', text: '', toolName: 'grep_search', toolStatus: 'done', durationMs: 18 },
      { id: 't3', kind: 'tool', text: '', toolName: 'edit_file', toolStatus: 'done', durationMs: 25 },
    ])
    expect(grouped).toHaveLength(2)
    expect(grouped[0].type).toBe('tool-group')
    if (grouped[0].type === 'tool-group') {
      render(<ToolActivityGroup items={grouped[0].items} />)
      expect(screen.getByTestId('tool-activity-group')).toBeInTheDocument()
      expect(screen.getByText(/Explored read 1 file · 1 search/i)).toBeInTheDocument()
    }
  })
})
