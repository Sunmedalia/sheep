import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { TasksDrawer } from '../components/chrome/TasksDrawer'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('TasksDrawer', () => {
  beforeEach(() => {
    mockCallRPC.mockReset()
    mockCallRPC.mockImplementation(async (_proj: string, action: string, payload?: unknown) => {
      const p = payload as { op?: string } | undefined
      if (action === 'mux.orchestration' && p?.op === 'run.list') {
        return {
          runs: [
            {
              runId: 'run_1',
              title: 'Phase 3 Rollout',
              maxParallel: 3,
              status: 'blocked',
              tasks: [
                {
                  taskId: 'task_a',
                  title: 'Build API',
                  spec: 'Implement endpoints',
                  agent: 'dodo',
                  worktree: 'new',
                  status: 'succeeded',
                },
                {
                  taskId: 'task_b',
                  title: 'Add GUI',
                  spec: 'Wire drawer',
                  agent: 'claude',
                  worktree: 'new',
                  dependsOn: ['task_a'],
                  status: 'blocked',
                  gates: [
                    {
                      gateId: 'gate_1',
                      question: 'Use JWT or cookie?',
                      options: ['Cookie', 'JWT'],
                    },
                  ],
                },
              ],
            },
          ],
        }
      }
      if (action === 'mux.ps') {
        return {
          root: '/tmp/repo',
          workspaces: [
            { id: 1, ref: 'w1', title: 'main', active: true, root: '/tmp/repo', branch: 'main', agentState: 'running', tabCount: 1, paneCount: 2 },
          ],
        }
      }
      if (action === 'gui.workflow.action') {
        return {
          ok: true,
          runId: 'run_wf',
          schedules: [
            { id: 'sch_1', name: 'nightly-check', everySec: 1800, nextMs: Date.now() + 1800000, taskCount: 2, maxParallel: 2 },
          ],
        }
      }
      return { ok: true, runId: 'run_1' }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      tasksDrawerOpen: true,
      orchestrationRevision: 0,
      setTasksDrawerOpen: vi.fn(),
      focusPane: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
    })
  })

  it('renders Kanban columns, resolves a Decision Gate, and switches to DAG view', async () => {
    render(<TasksDrawer />)

    await waitFor(() => expect(screen.getByText('Build API')).toBeInTheDocument())
    expect(screen.getByText('Add GUI')).toBeInTheDocument()
    expect(screen.getByText('Use JWT or cookie?')).toBeInTheDocument()

    // Resolve gate via option button
    fireEvent.click(screen.getByRole('button', { name: 'Cookie' }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.orchestration', {
        op: 'gate.resolve',
        id: 'gate_1',
        choice: 'Cookie',
      })
    })

    // Switch to DAG SVG view
    fireEvent.click(screen.getByRole('button', { name: /^dag$/i }))
    expect(screen.getByTestId('tasks-dag-svg')).toBeInTheDocument()

    // Switch to Worktrees (PS) view
    fireEvent.click(screen.getByRole('button', { name: /worktrees \(ps\)/i }))
    await waitFor(() => expect(screen.getAllByText('main').length).toBeGreaterThan(0))

    // Switch to Workflows view
    fireEvent.click(screen.getByRole('button', { name: /workflows/i }))
    await waitFor(() => expect(screen.getByText('nightly-check')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: /run workflow/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'gui.workflow.action', expect.objectContaining({ op: 'run' }))
    })
  })
})
