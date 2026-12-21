import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { callRPC } from '../api/client'
import { openExternalURL } from '../api/desktop'
import { AgentPane } from '../components/panes/AgentPane'
import { DiffPane } from '../components/panes/DiffPane'
import { FilesPane } from '../components/panes/FilesPane'
import { GroupPane } from '../components/panes/GroupPane'
import { SettingsPane } from '../components/panes/SettingsPane'
import { useWorkbenchStore } from '../stores/workbenchStore'
import { DEFAULT_MIST_NAVY_THEME } from '../theme/applyTheme'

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
const mockOpenExternal = vi.mocked(openExternalURL)

function baseSnapshot() {
  return {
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
              { id: 1, ref: 'w1:t1:p1', uid: 'pn_ag', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Sheep', active: true },
              { id: 2, ref: 'w1:t1:p2', uid: 'pn_files', workspaceId: 1, tabId: 1, kind: 'files', title: 'Files', active: false },
              { id: 3, ref: 'w1:t1:p3', uid: 'pn_diff', workspaceId: 1, tabId: 1, kind: 'diff', title: 'Diff', active: false },
              { id: 4, ref: 'w1:t1:p4', uid: 'pn_grp', workspaceId: 1, tabId: 1, kind: 'group', title: 'Group', groupId: 'g1', active: false },
            ],
          },
        ],
      },
    ],
    groups: [
      { id: 'g1', name: 'alpha', archived: false, memberCount: 1, messageCount: 0, activeDispatches: 0 },
      { id: 'g2', name: 'beta', archived: false, memberCount: 1, messageCount: 0, activeDispatches: 0 },
    ],
    permissions: [],
    ports: [],
    launchTools: [],
  }
}

describe('Audit Fixes Regressions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useWorkbenchStore.setState({
      activeProjectId: 'local',
      snapshot: baseSnapshot() as never,
      activeTheme: DEFAULT_MIST_NAVY_THEME,
      previewTheme: null,
      filesOpenRevision: 0,
      pendingFileJump: null,
      pendingCitation: null,
      passthroughLock: false,
      groupList: [
        { id: 'g1', name: 'alpha', archived: false, memberCount: 1, messageCount: 0, activeDispatches: 0 },
        { id: 'g2', name: 'beta', archived: false, memberCount: 1, messageCount: 0, activeDispatches: 0 },
      ] as never,
      agentSnapshots: {},
      toast: vi.fn(),
    })
  })

  it('short-circuits setPreviewTheme(null) when previewTheme is already null', () => {
    const listener = vi.fn()
    const unsub = useWorkbenchStore.subscribe(listener)
    act(() => {
      useWorkbenchStore.getState().setPreviewTheme(null)
    })
    expect(listener).not.toHaveBeenCalled()
    unsub()
  })

  it('insertCitation focuses an already-open AgentPane without toggling it hidden', async () => {
    mockCallRPC.mockResolvedValue({ ok: true })
    const snap = baseSnapshot()
    snap.activePaneId = 2
    snap.workspaces[0].tabs[0].activePaneId = 2
    useWorkbenchStore.setState({ snapshot: snap as never })
    act(() => {
      useWorkbenchStore.getState().insertCitation('@src/main.ts:L10', 'agent')
    })
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'mux.focus', { target: 'pn_ag' })
    })
    expect(mockCallRPC).not.toHaveBeenCalledWith('local', 'mux.toggle', expect.anything())
    expect(useWorkbenchStore.getState().pendingCitation).toEqual(
      expect.objectContaining({
        text: '@src/main.ts:L10',
        targetKind: 'agent',
      }),
    )
  })

  it('FilesPane reloads current file when filesOpenRevision increments', async () => {
    mockCallRPC.mockImplementation(async (_proj, action) => {
      if (action === 'gui.files.tree') return { root: '/repo', rev: 1, rows: [], allFilesCount: 0 }
      if (action === 'gui.files.read') {
        return { absPath: '/repo/a.ts', relPath: 'a.ts', lines: ['line 1', 'line 2'], lineSpans: [[], []] }
      }
      return { ok: true }
    })
    render(
      <FilesPane
        pane={{ id: 2, ref: 'w1:t1:p2', uid: 'pn_files', workspaceId: 1, tabId: 1, kind: 'files', title: 'Files', active: true }}
      />,
    )
    await waitFor(() => {
      expect(mockCallRPC.mock.calls.filter((c) => c[1] === 'gui.files.read').length).toBe(1)
    })
    act(() => {
      useWorkbenchStore.setState((s) => ({ filesOpenRevision: s.filesOpenRevision + 1 }))
    })
    await waitFor(() => {
      expect(mockCallRPC.mock.calls.filter((c) => c[1] === 'gui.files.read').length).toBe(2)
    })
  })

  it('GroupPane selector persists switch via gui.group.set_pane and exposes Decisions tab when empty', async () => {
    mockCallRPC.mockImplementation(async (_proj, action, payload) => {
      if (action === 'mux.group') {
        const op = (payload as { op?: string })?.op
        if (op === 'group.show') return { group: { id: 'g1', name: 'alpha' }, members: [], dispatches: [] }
        if (op === 'group.history') return { messages: [], hasMore: false }
        if (op === 'group.decisions') return { messages: [] }
        if (op === 'group.list') return { groups: [{ id: 'g1', name: 'alpha' }, { id: 'g2', name: 'beta' }] }
      }
      return { ok: true }
    })
    render(
      <GroupPane
        pane={{ id: 4, ref: 'w1:t1:p4', uid: 'pn_grp', workspaceId: 1, tabId: 1, kind: 'group', title: 'Group', groupId: 'g1', active: true }}
      />,
    )
    const pinsTab = await screen.findByRole('button', { name: /pins 0/i })
    fireEvent.click(pinsTab)
    expect(screen.getByPlaceholderText(/pin an authoritative human decision/i)).toBeInTheDocument()

    // Switch group via PopoverSelect
    fireEvent.click(screen.getByRole('button', { name: 'Switch group' }))
    fireEvent.click(await screen.findByRole('option', { name: /#beta/i }))
    await waitFor(() => {
      expect(mockCallRPC).toHaveBeenCalledWith('local', 'gui.group.set_pane', { target: 'pn_grp', groupId: 'g2' })
    })
  })

  it('DiffPane normalizes null nested arrays returned by gui.diff.action', async () => {
    mockCallRPC.mockImplementation(async (_proj, action) => {
      if (action === 'gui.diff.snapshot') {
        return {
          workspaceId: 1,
          root: '/repo',
          branch: 'main',
          summary: { pendingFiles: 1, pendingHunks: 1, added: 1, removed: 0 },
          issues: [],
          files: [
            {
              absPath: '/repo/a.ts',
              relPath: 'a.ts',
              rev: 1,
              baseExists: true,
              currExists: true,
              added: 1,
              removed: 0,
              hunks: [
                {
                  id: 'h1',
                  index: 0,
                  baseStartLine: 0,
                  baseLineCount: 1,
                  currStartLine: 0,
                  currLineCount: 2,
                  added: 1,
                  removed: 0,
                  rows: [{ oldNum: 0, newNum: 1, oldLine: '', newLine: 'const x = 1', added: true, removed: false }],
                },
              ],
            },
          ],
        }
      }
      if (action === 'gui.diff.action') {
        return {
          workspaceId: 1,
          root: '/repo',
          branch: 'main',
          summary: { pendingFiles: 1, pendingHunks: 1, added: 1, removed: 0 },
          issues: null,
          files: [
            {
              absPath: '/repo/b.ts',
              relPath: 'b.ts',
              rev: 2,
              baseExists: true,
              currExists: true,
              added: 1,
              removed: 0,
              hunks: null,
            },
          ],
        }
      }
      return { ok: true }
    })
    render(
      <DiffPane
        pane={{ id: 3, ref: 'w1:t1:p3', uid: 'pn_diff', workspaceId: 1, tabId: 1, kind: 'diff', title: 'Diff', active: true }}
      />,
    )
    const acceptBtn = await screen.findByRole('button', { name: 'Accept File' })
    fireEvent.click(acceptBtn)
    await waitFor(() => {
      expect(screen.getAllByText('b.ts').length).toBeGreaterThan(0)
    })
  })

  it('AgentPane routes external Markdown links to openExternalURL and renders safe pre blocks', async () => {
    useWorkbenchStore.setState({
      refreshAgent: vi.fn().mockResolvedValue(undefined),
      agentSnapshots: {
        pn_ag: {
          workspaceId: 1,
          tabId: 1,
          paneId: 1,
          paneUid: 'pn_ag',
          paneRef: 'w1:t1:p1',
          revision: 1,
          agentId: 'dodo',
          agentName: 'dodo',
          isNative: true,
          mode: 'auto',
          state: 'ready',
          turnActive: false,
          items: [
            {
              id: 'm1',
              kind: 'assistant',
              text: 'Visit [Docs](https://example.com/docs)\n\n```\nplain text\n```',
            },
          ],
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
        } as never,
      },
    })
    render(
      <AgentPane
        pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_ag', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Sheep', active: true }}
      />,
    )
    const link = await screen.findByRole('link', { name: 'Docs' })
    fireEvent.click(link)
    expect(mockOpenExternal).toHaveBeenCalledWith('https://example.com/docs')
    expect(screen.getByText('plain text')).toBeInTheDocument()
  })

  it('SettingsPane clears previewTheme on unmount', async () => {
    mockCallRPC.mockImplementation(async (_proj, action) => {
      if (action === 'gui.settings.snapshot') {
        return {
          configPath: '/tmp/config.json',
          defaultMode: 'auto',
          sensitiveFilePolicy: 'confirm',
          autoVerify: 'on_failure',
          thinkingDisplay: 'stream_collapse',
          desktopNotifications: 'auto',
          terminalScrollback: 12000,
          web: { enabled: false, requirePermission: true },
          providers: [],
          harnesses: [],
        }
      }
      return { ok: true }
    })
    useWorkbenchStore.setState({ previewTheme: DEFAULT_MIST_NAVY_THEME })
    const { unmount } = render(<SettingsPane />)
    unmount()
    expect(useWorkbenchStore.getState().previewTheme).toBeNull()
  })

  it('FilesPane matches pendingFileJump with leading ./ prefix and clears jump state', async () => {
    mockCallRPC.mockImplementation(async (_proj, action) => {
      if (action === 'gui.files.tree') return { root: '/repo', rev: 1, rows: [], allFilesCount: 0 }
      if (action === 'gui.files.read') {
        return { absPath: '/repo/src/foo.ts', relPath: 'src/foo.ts', lines: ['a', 'b', 'c'], lineSpans: [[], [], []] }
      }
      return { ok: true }
    })
    useWorkbenchStore.setState({ pendingFileJump: { path: './src/foo.ts', line: 2 } })
    render(
      <FilesPane
        pane={{ id: 2, ref: 'w1:t1:p2', uid: 'pn_files', workspaceId: 1, tabId: 1, kind: 'files', title: 'Files', active: true }}
      />,
    )
    await waitFor(() => {
      expect(useWorkbenchStore.getState().pendingFileJump).toBeNull()
    })
  })

  it('syncs terminalScrollback from refreshSnapshot payload', async () => {
    const snap = baseSnapshot()
    mockCallRPC.mockResolvedValue({ ...snap, terminalScrollback: 25000 })
    await act(async () => {
      await useWorkbenchStore.getState().refreshSnapshot()
    })
    expect(useWorkbenchStore.getState().terminalScrollback).toBe(25000)
  })
})
