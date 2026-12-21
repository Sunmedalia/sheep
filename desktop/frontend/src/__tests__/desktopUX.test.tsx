import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { Sidebar } from '../components/chrome/Sidebar'
import { ConfirmDialog } from '../components/shared/ConfirmDialog'
import { ContextMenu } from '../components/shared/ContextMenu'
import { useWorkbenchStore } from '../stores/workbenchStore'

vi.mock('../api/client', () => ({
  callRPC: vi.fn().mockImplementation(async (_proj: string, action: string) => {
    if (action === 'gui.files.tree') {
      return {
        root: '/repo',
        rev: 1,
        rows: [{ path: '/repo/README.md', relPath: 'README.md', name: 'README.md', depth: 0, dir: false }],
        allFilesCount: 1,
      }
    }
    if (action === 'gui.diff.snapshot') {
      return {
        workspaceId: 1,
        root: '/repo',
        branch: 'main',
        summary: { pendingFiles: 1, pendingHunks: 1, added: 3, removed: 1 },
        issues: [],
        files: [
          {
            absPath: '/repo/app.ts',
            relPath: 'app.ts',
            rev: 1,
            source: 'workspace-git',
            baseExists: true,
            currExists: true,
            added: 3,
            removed: 1,
            hunks: [],
          },
        ],
      }
    }
    return { ok: true, groups: [] }
  }),
}))

describe('Desktop UX primitives and two-tier Sidebar', () => {
  beforeEach(() => {
    useWorkbenchStore.setState({
      activeProjectId: 'local',
      sidebarPanelOpen: true,
      sidebarMode: 'spaces',
      sidebarWidth: 268,
      zenMode: false,
      contextMenu: null,
      confirmState: null,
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
            tabs: [
              {
                id: 1,
                ref: 'w1:t1',
                index: 1,
                title: 'Main',
                active: true,
                activePaneId: 1,
                panes: [
                  { id: 1, ref: 'w1:t1:p1', uid: 'pn_1', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Dodo', active: true },
                ],
              },
            ],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      },
      toast: vi.fn(),
    })
  })

  it('opens ContextMenu, selects item, and dismisses on Escape', () => {
    const onSelect = vi.fn()
    render(<ContextMenu />)
    act(() => {
      useWorkbenchStore.getState().openContextMenu(100, 120, [
        { id: 'copy', label: 'Copy Path', onSelect },
      ])
    })
    expect(screen.getByTestId('dodo-context-menu')).toBeInTheDocument()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByTestId('dodo-context-menu')).not.toBeInTheDocument()

    act(() => {
      useWorkbenchStore.getState().openContextMenu(100, 120, [
        { id: 'copy', label: 'Copy Path', onSelect },
      ])
    })
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy Path' }))
    expect(onSelect).toHaveBeenCalledTimes(1)
  })

  it('resolves ConfirmDialog promise on confirm and cancel', async () => {
    render(<ConfirmDialog />)
    let p1!: Promise<boolean>
    act(() => {
      p1 = useWorkbenchStore.getState().requestConfirm({
        title: 'Delete item?',
        confirmLabel: 'Delete',
        tone: 'danger',
      })
    })
    expect(await screen.findByText('Delete item?')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    expect(await p1).toBe(true)

    let p2!: Promise<boolean>
    act(() => {
      p2 = useWorkbenchStore.getState().requestConfirm({
        title: 'Cancel me?',
        tone: 'warning',
      })
    })
    expect(await screen.findByText('Cancel me?')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(await p2).toBe(false)
  })

  it('switches two-tier Sidebar rail across Spaces/Files/Changes and collapses active panel', async () => {
    render(
      <>
        <Sidebar />
        <ContextMenu />
      </>,
    )

    expect(screen.getByTestId('sidebar-panel-spaces')).toBeInTheDocument()
    expect(screen.getByText('main-ws')).toBeInTheDocument()

    // Right-click workspace opens desktop context menu
    fireEvent.contextMenu(screen.getByText('main-ws'))
    expect(screen.getByTestId('dodo-context-menu')).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Copy Root Path' })).toBeInTheDocument()
    fireEvent.keyDown(window, { key: 'Escape' })

    // Switch to Files view
    fireEvent.click(screen.getByTestId('rail-files'))
    await waitFor(() => expect(screen.getByText('README.md')).toBeInTheDocument())

    // Switch to Changes view
    fireEvent.click(screen.getByTestId('rail-changes'))
    await waitFor(() => expect(screen.getByText('app.ts')).toBeInTheDocument())

    // Clicking active rail button collapses the panel while keeping rail visible
    fireEvent.click(screen.getByTestId('rail-changes'))
    expect(screen.queryByTestId('sidebar-panel-changes')).not.toBeInTheDocument()
    expect(screen.getByTestId('rail-spaces')).toBeInTheDocument()
  })
})
