import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { ScriptsModal } from '../components/chrome/ScriptsModal'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('ScriptsModal', () => {
  beforeEach(() => {
    mockCallRPC.mockReset()
    mockCallRPC.mockImplementation(async (_proj: string, action: string) => {
      if (action === 'mux.scripts') {
        return {
          workspaceId: 1,
          workspaceRoot: '/tmp/repo',
          workspaceTrusted: true,
          scripts: [
            { name: 'dev', cmd: 'pnpm dev', mode: 'service', source: 'package.json', trusted: true },
            { name: 'test', cmd: 'go test ./...', mode: 'once', source: 'Makefile', trusted: true },
          ],
        }
      }
      return { ok: true }
    })

    useWorkbenchStore.setState({
      activeProjectId: 'local',
      scriptsModalOpen: true,
      setScriptsModalOpen: vi.fn(),
      refreshSnapshot: vi.fn().mockResolvedValue(undefined),
      toast: vi.fn(),
    })
  })

  it('renders discovered scripts, filters, and triggers popup run', async () => {
    render(<ScriptsModal />)

    await waitFor(() => expect(screen.getByText('dev')).toBeInTheDocument())
    expect(screen.getByText('test')).toBeInTheDocument()

    fireEvent.change(screen.getByPlaceholderText(/filter scripts/i), { target: { value: 'make' } })
    expect(screen.queryByText('dev')).not.toBeInTheDocument()
    expect(screen.getByText('test')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Popup' }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.run_script', expect.objectContaining({
        name: 'test',
        popup: true,
      }))
    })
  })
})
