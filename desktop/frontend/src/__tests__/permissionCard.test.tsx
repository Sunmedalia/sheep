import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { PermissionCard } from '../components/panes/AgentPane'

describe('PermissionCard', () => {
  it('triggers allow, always, and deny decisions and toggles full payload', () => {
    const onDecision = vi.fn()
    render(
      <PermissionCard
        perm={{
          id: 'perm-1',
          workspaceId: 1,
          tabId: 1,
          paneId: 1,
          paneRef: 'w1:t1:p1',
          paneUid: 'pn_1',
          source: 'native',
          agentName: 'dodo',
          toolName: 'run_command',
          title: 'Run go test',
          detail: 'go test ./...',
          fullDetail: '{"cmd":"go test ./..."}',
          risk: 'high',
          canAlways: true,
        }}
        onDecision={onDecision}
      />,
    )

    expect(screen.getByText('Run go test')).toBeInTheDocument()
    expect(screen.getByText('high risk')).toBeInTheDocument()

    fireEvent.click(screen.getByText('View full payload'))
    expect(screen.getByText('{"cmd":"go test ./..."}')).toBeInTheDocument()

    fireEvent.click(screen.getByText('Allow Once'))
    fireEvent.click(screen.getByText('Allow Always'))
    fireEvent.click(screen.getByText('Deny'))

    expect(onDecision.mock.calls).toEqual([['allow'], ['always'], ['deny']])
  })
})
