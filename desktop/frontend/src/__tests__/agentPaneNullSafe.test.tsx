import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AgentPane } from '../components/panes/AgentPane'
import { useWorkbenchStore } from '../stores/workbenchStore'

describe('AgentPane null-safety', () => {
  it('renders cleanly when backend returns null arrays', () => {
    const refreshAgent = vi.fn().mockResolvedValue(undefined)
    useWorkbenchStore.setState({
      refreshAgent,
      agentSnapshots: {
        pn_null: {
          workspaceId: 1,
          tabId: 1,
          paneId: 1,
          paneUid: 'pn_null',
          paneRef: 'w1:t1:p1',
          revision: 1,
          agentId: 'dodo',
          agentName: 'dodo',
          isNative: true,
          mode: 'auto',
          state: 'ready',
          turnActive: false,
          items: null,
          plan: null,
          permissions: null,
          queued: null,
          inputTokens: 0,
          outputTokens: 0,
          lastPrompt: 0,
          contextWindow: 0,
          lastCacheRead: 0,
          cacheReadTokens: 0,
          cacheWriteTokens: 0,
          costUsd: 0,
          outputTokensPerSecond: 0,
          availableModels: null,
        } as unknown as import('../api/types').GUIAgentSnapshotResponse,
      },
    })

    render(
      <AgentPane
        pane={{
          id: 1,
          ref: 'w1:t1:p1',
          uid: 'pn_null',
          workspaceId: 1,
          tabId: 1,
          kind: 'agent',
          title: 'dodo',
          active: true,
        }}
      />,
    )

    expect(screen.getByText('Start with Sheep')).toBeInTheDocument()
  })
})
