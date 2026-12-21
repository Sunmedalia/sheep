import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { FileViewerWindow } from '../components/chrome/FileViewerWindow'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn(),
}))

vi.mock('../api/desktop', () => ({
  initDesktopBridge: vi.fn().mockResolvedValue({ isDesktop: false, platform: 'web', supportsLiquidGlass: true }),
  getDesktopConfig: vi.fn().mockReturnValue({ isDesktop: false, platform: 'web', supportsLiquidGlass: true }),
  openExternalURL: vi.fn().mockResolvedValue(undefined),
  revealInFinder: vi.fn().mockResolvedValue(undefined),
  setDesktopAppearance: vi.fn(),
  setDesktopDockBadge: vi.fn(),
}))

const mockCallRPC = vi.mocked(callRPC)

describe('FileViewerWindow & toggleFileViewer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockCallRPC.mockImplementation(async (_proj, action, payload) => {
      if (action === 'gui.files.read') {
        const p = (payload as { path?: string })?.path || 'app.ts'
        return {
          absPath: `/repo/${p}`,
          relPath: p,
          lines: ['line 1', 'line 2', 'line 3', 'line 4'],
          lineSpans: [[], [], [], []],
        }
      }
      return { ok: true }
    })
    useWorkbenchStore.setState({
      activeProjectId: 'local',
      fileViewer: null,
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
            branch: 'main',
            active: true,
            activeTabId: 1,
            tabs: [],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      } as never,
      insertCitation: vi.fn(),
      toast: vi.fn(),
    })
  })

  it('opens a file, toggles it hidden on second click, and switches cleanly to another file', () => {
    act(() => {
      useWorkbenchStore.getState().toggleFileViewer('src/a.ts')
    })
    expect(useWorkbenchStore.getState().fileViewer?.open).toBe(true)
    expect(useWorkbenchStore.getState().fileViewer?.path).toBe('src/a.ts')

    // Second click with ./ prefix normalizes and hides the window.
    act(() => {
      useWorkbenchStore.getState().toggleFileViewer('./src/a.ts')
    })
    expect(useWorkbenchStore.getState().fileViewer).toBeNull()

    // Open a.ts then click b.ts -> switches content without hiding.
    act(() => {
      useWorkbenchStore.getState().toggleFileViewer('src/a.ts')
      useWorkbenchStore.getState().toggleFileViewer('src/b.ts')
    })
    expect(useWorkbenchStore.getState().fileViewer?.path).toBe('src/b.ts')
  })

  it('renders file content, supports Shift+Click citation, and closes on closeTopmostOverlay', async () => {
    const insertCitation = vi.fn()
    useWorkbenchStore.setState({ insertCitation })

    render(<FileViewerWindow />)
    act(() => {
      useWorkbenchStore.getState().toggleFileViewer('src/app.ts', { workspaceId: 1, line: 2 })
    })

    expect(await screen.findByTestId('file-viewer-window')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('line-num-2')).toBeInTheDocument())
    fireEvent.click(screen.getByTestId('line-num-2'))
    fireEvent.click(screen.getByTestId('line-num-4'), { shiftKey: true })

    expect(screen.getByText('@src/app.ts:L2-L4')).toBeInTheDocument()
    fireEvent.click(screen.getByText('Send to Agent'))
    expect(insertCitation).toHaveBeenCalledWith('@src/app.ts:L2-L4', 'agent')

    expect(useWorkbenchStore.getState().closeTopmostOverlay()).toBe(true)
    expect(useWorkbenchStore.getState().fileViewer).toBeNull()
  })
})
