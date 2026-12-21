import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createRef } from 'react'
import { AgentComposer } from '../components/panes/agent/AgentComposer'
import { CodeBlock } from '../components/panes/agent/CodeBlock'
import { AgentPane } from '../components/panes/AgentPane'
import { ToggleSwitch } from '../components/shared/ToggleSwitch'
import { TopBar } from '../components/chrome/TopBar'
import { PaneFrame } from '../components/layout/PaneFrame'
import { ContextMenu } from '../components/shared/ContextMenu'
import { callRPC } from '../api/client'
import { useWorkbenchStore } from '../stores/workbenchStore'
import { DEFAULT_DODO_THEME, DEFAULT_MIST_NAVY_THEME, themeToCSSVars } from '../theme/applyTheme'
import { fuzzyMatch, highlightMatches } from '../utils/fuzzyMatch'

vi.mock('../api/client', () => ({
  callRPC: vi.fn().mockResolvedValue({ ok: true, files: [] }),
}))

vi.mock('../api/desktop', () => ({
  initDesktopBridge: vi.fn().mockResolvedValue({ isDesktop: false, platform: 'web', supportsLiquidGlass: true }),
  getDesktopConfig: vi.fn().mockReturnValue({ isDesktop: false, platform: 'web', supportsLiquidGlass: true }),
  openExternalURL: vi.fn().mockResolvedValue(undefined),
  revealInFinder: vi.fn().mockResolvedValue(undefined),
  setDesktopAppearance: vi.fn(),
  setDesktopDockBadge: vi.fn(),
}))

describe('UI Polish & Core Logic', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useWorkbenchStore.setState({
      activeProjectId: 'local',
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
                  { id: 1, ref: 'w1:t1:p1', uid: 'pn_draft', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Sheep', active: true },
                ],
              },
            ],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      } as never,
      commandPaletteOpen: false,
      quickOpenModalOpen: false,
      scriptsModalOpen: false,
      newWorkspaceModalOpen: false,
      newGroupModalOpen: false,
      permissionDrawerOpen: false,
      tasksDrawerOpen: false,
      contextMenu: null,
      confirmState: null,
      previewTheme: null,
      agentDrafts: {},
      agentSnapshots: {},
      toast: vi.fn(),
    })
  })

  it('fuzzyMatch ranks prefix/word-boundary matches ahead of scattered matches and highlights spans', () => {
    const exactPrefix = fuzzyMatch('tp', 'toggle-pane')
    const scattered = fuzzyMatch('tp', 'x_t_zzz_p_end')
    expect(exactPrefix).not.toBeNull()
    expect(scattered).not.toBeNull()
    expect(exactPrefix!.score).toBeGreaterThan(scattered!.score)

    const spans = highlightMatches('hello', [1, 2])
    expect(spans).toEqual([
      { text: 'h', hit: false },
      { text: 'el', hit: true },
      { text: 'lo', hit: false },
    ])
  })

  it('AgentComposer blocks Enter submission during IME composition and submits normally otherwise', () => {
    const onSubmit = vi.fn()
    render(
      <AgentComposer
        projectId="local"
        workspaceId={1}
        prompt="你好"
        setPrompt={vi.fn()}
        images={[]}
        setImages={vi.fn()}
        pastes={[]}
        setPastes={vi.fn()}
        queued={[]}
        turnActive={false}
        availableModels={[]}
        mode="auto"
        effort=""
        onChangeModel={vi.fn()}
        onChangeMode={vi.fn()}
        onChangeEffort={vi.fn()}
        onSubmit={onSubmit}
        onCancel={vi.fn()}
        onCompact={vi.fn()}
        slashCommands={[]}
        ctxPct={0}
        ctxUsed={0}
        ctxWindow={0}
        cachePct={0}
        stateLabel="ready"
        textareaRef={createRef<HTMLTextAreaElement>()}
      />,
    )

    const textarea = screen.getByRole('textbox')
    fireEvent.keyDown(textarea, { key: 'Enter', isComposing: true })
    fireEvent.keyDown(textarea, { key: 'Enter', keyCode: 229 })
    expect(onSubmit).not.toHaveBeenCalled()

    fireEvent.keyDown(textarea, { key: 'Enter' })
    expect(onSubmit).toHaveBeenCalledWith(false)
  })

  it('AgentPane persists unsent drafts per pane across unmount and remount', () => {
    useWorkbenchStore.setState({ refreshAgent: vi.fn().mockResolvedValue(undefined) })
    const pane = {
      id: 1,
      ref: 'w1:t1:p1',
      uid: 'pn_draft',
      workspaceId: 1,
      tabId: 1,
      kind: 'agent' as const,
      title: 'Sheep',
      active: true,
    }
    const { unmount } = render(<AgentPane pane={pane} />)
    const box = screen.getByRole('textbox')
    fireEvent.change(box, { target: { value: 'keep this draft' } })
    unmount()

    expect(useWorkbenchStore.getState().agentDrafts.pn_draft?.prompt).toBe('keep this draft')

    render(<AgentPane pane={pane} />)
    expect(screen.getByRole('textbox')).toHaveValue('keep this draft')
  })

  it('enforces primary modal mutual exclusion and closes topmost overlay one layer at a time', () => {
    const store = useWorkbenchStore.getState()
    act(() => {
      store.setCommandPaletteOpen(true)
      store.setQuickOpenModalOpen(true)
    })
    expect(useWorkbenchStore.getState().commandPaletteOpen).toBe(false)
    expect(useWorkbenchStore.getState().quickOpenModalOpen).toBe(true)

    act(() => {
      store.setTasksDrawerOpen(true)
      store.openContextMenu(10, 10, [{ id: 'a', label: 'A', onSelect: vi.fn() }])
      void store.requestConfirm({ title: 'Sure?' })
    })

    expect(useWorkbenchStore.getState().closeTopmostOverlay()).toBe(true)
    expect(useWorkbenchStore.getState().confirmState).toBeNull()
    expect(useWorkbenchStore.getState().contextMenu).not.toBeNull()

    expect(useWorkbenchStore.getState().closeTopmostOverlay()).toBe(true)
    expect(useWorkbenchStore.getState().contextMenu).toBeNull()
    expect(useWorkbenchStore.getState().quickOpenModalOpen).toBe(true)

    expect(useWorkbenchStore.getState().closeTopmostOverlay()).toBe(true)
    expect(useWorkbenchStore.getState().quickOpenModalOpen).toBe(false)
    expect(useWorkbenchStore.getState().tasksDrawerOpen).toBe(true)

    expect(useWorkbenchStore.getState().closeTopmostOverlay()).toBe(true)
    expect(useWorkbenchStore.getState().tasksDrawerOpen).toBe(false)
    expect(useWorkbenchStore.getState().closeTopmostOverlay()).toBe(false)
  })

  it('ToggleSwitch exposes checkbox semantics and supports disabled state', () => {
    const onChange = vi.fn()
    const { rerender } = render(
      <ToggleSwitch ariaLabel="Auto Compact" checked={false} onChange={onChange} />,
    )
    const cb = screen.getByRole('checkbox', { name: 'Auto Compact' })
    expect(cb).not.toBeChecked()
    fireEvent.click(cb)
    expect(onChange).toHaveBeenCalledWith(true)

    rerender(<ToggleSwitch ariaLabel="Auto Compact" checked={true} disabled onChange={onChange} />)
    expect(screen.getByRole('checkbox', { name: 'Auto Compact' })).toBeDisabled()
  })

  it('CodeBlock highlights supported languages with fallback CSS vars and renders plain code safely', () => {
    const { container, rerender } = render(
      <CodeBlock language="ts" code={'const x = "hi"\n// comment'} />,
    )
    const spans = Array.from(container.querySelectorAll('code span'))
    expect(spans.length).toBeGreaterThanOrEqual(2)
    expect(spans.some((s) => (s as HTMLElement).style.color.includes('--ansi-5, var(--accent)'))).toBe(true)

    rerender(<CodeBlock code="plain unhighlighted text" />)
    expect(screen.getByText('plain unhighlighted text')).toBeInTheDocument()
  })

  it('themeToCSSVars provides adaptive semantic contrast foreground tokens for light and dark themes', () => {
    const lightVars = themeToCSSVars(DEFAULT_MIST_NAVY_THEME)
    expect(lightVars['--on-success']).toBe('#ffffff')
    expect(lightVars['--on-warning']).toBe('#ffffff')
    expect(lightVars['--on-danger']).toBe('#ffffff')
    expect(lightVars['--on-info']).toBe('#ffffff')
    // No stark pure-white surface in updated tinted contrast default.
    expect(DEFAULT_MIST_NAVY_THEME.surface.toLowerCase()).not.toBe('#ffffff')

    const darkVars = themeToCSSVars(DEFAULT_DODO_THEME)
    expect(darkVars['--on-success']).toBe('#0b1410')
    expect(darkVars['--on-warning']).toBe('#1a1306')
  })

  it('supports slash /clear and /compact directly in AgentPane and renders ContextRing SVG', async () => {
    const agentOp = vi.fn().mockResolvedValue(undefined)
    useWorkbenchStore.setState({
      refreshAgent: vi.fn().mockResolvedValue(undefined),
      agentOp,
      agentSnapshots: {
        pn_draft: {
          workspaceId: 1,
          tabId: 1,
          paneId: 1,
          paneUid: 'pn_draft',
          paneRef: 'w1:t1:p1',
          revision: 1,
          agentId: 'dodo',
          agentName: 'Sheep',
          isNative: true,
          mode: 'auto',
          state: 'ready',
          turnActive: false,
          items: [],
          plan: [],
          permissions: [],
          queued: [],
          inputTokens: 0,
          outputTokens: 0,
          lastPrompt: 40000,
          contextWindow: 100000,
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
        pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_draft', workspaceId: 1, tabId: 1, kind: 'agent', title: 'Sheep', active: true }}
      />,
    )
    const ring = screen.getByTestId('ctx-ring')
    expect(ring).toHaveTextContent('40%')
    expect(ring.querySelector('svg circle')).toBeInTheDocument()

    const box = screen.getByRole('textbox')
    fireEvent.change(box, { target: { value: '/compact' } })
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(agentOp).toHaveBeenCalledWith('pn_draft', 'compact')

    fireEvent.change(box, { target: { value: '/clear' } })
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(agentOp).toHaveBeenCalledWith('pn_draft', 'clear')
  })

  it('supports Pointer Events drag reorder on TopBar tabs and dock on PaneFrame headers', () => {
    const mockRPC = vi.mocked(callRPC)
    useWorkbenchStore.setState({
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
              { id: 1, ref: 'w1:t1', index: 1, title: 'One', active: true, activePaneId: 1, panes: [] },
              { id: 2, ref: 'w1:t2', index: 2, title: 'Two', active: false, activePaneId: 2, panes: [] },
            ],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      } as never,
    })

    const { container } = render(
      <>
        <TopBar />
        <PaneFrame
          pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_a', workspaceId: 1, tabId: 1, kind: 'agent', title: 'A', active: true }}
          focused
          zoomed={false}
          onFocus={vi.fn()}
        >
          <div>A</div>
        </PaneFrame>
        <PaneFrame
          pane={{ id: 2, ref: 'w1:t1:p2', uid: 'pn_b', workspaceId: 1, tabId: 1, kind: 'terminal', title: 'B', active: false }}
          focused={false}
          zoomed={false}
          onFocus={vi.fn()}
        >
          <div>B</div>
        </PaneFrame>
      </>,
    )

    const tab1 = container.querySelector('[data-tab-drop-id="1"]') as HTMLElement
    const tab2 = container.querySelector('[data-tab-drop-id="2"]') as HTMLElement
    vi.spyOn(tab1, 'getBoundingClientRect').mockReturnValue({ left: 0, right: 100, top: 0, bottom: 30, width: 100, height: 30, x: 0, y: 0, toJSON: () => ({}) })
    vi.spyOn(tab2, 'getBoundingClientRect').mockReturnValue({ left: 110, right: 210, top: 0, bottom: 30, width: 100, height: 30, x: 110, y: 0, toJSON: () => ({}) })

    const dispatchPointer = (target: EventTarget, type: string, x: number, y: number) => {
      target.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, button: 0, clientX: x, clientY: y }))
    }

    dispatchPointer(tab1, 'pointerdown', 20, 15)
    dispatchPointer(window, 'pointermove', 195, 15)
    dispatchPointer(window, 'pointerup', 195, 15)
    expect(mockRPC).toHaveBeenCalledWith('local', 'gui.tab.move', { workspaceId: 1, tabId: 1, newIndex: 1 })

    const paneB = container.querySelector('[data-pane-uid="pn_b"]') as HTMLElement
    vi.spyOn(paneB, 'getBoundingClientRect').mockReturnValue({ left: 400, right: 800, top: 100, bottom: 500, width: 400, height: 400, x: 400, y: 100, toJSON: () => ({}) })
    const headerA = screen.getByTestId('pane-header-pn_a')
    dispatchPointer(headerA, 'pointerdown', 50, 120)
    dispatchPointer(window, 'pointermove', 780, 300)
    dispatchPointer(window, 'pointerup', 780, 300)
    expect(mockRPC).toHaveBeenCalledWith('local', 'gui.layout.dock', {
      workspaceId: 1,
      tabId: 1,
      sourcePaneUid: 'pn_a',
      targetPaneUid: 'pn_b',
      position: 'right',
    })
  })

  it('hides redundant Zoom button when PaneFrame is a single pane', () => {
    render(
      <PaneFrame
        pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_solo', workspaceId: 1, tabId: 1, kind: 'terminal', title: 'zsh', active: true }}
        focused
        zoomed={false}
        isSinglePane
        onFocus={vi.fn()}
      >
        <div>solo</div>
      </PaneFrame>,
    )
    expect(screen.queryByTitle('Zoom (Alt+Z)')).not.toBeInTheDocument()
  })

  it('drags pane to empty tab bar strip to break into new tab, and to another tab to move across tabs', () => {
    const mockRPC = vi.mocked(callRPC)
    useWorkbenchStore.setState({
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
                title: 'One',
                active: true,
                activePaneId: 1,
                panes: [
                  { id: 1, ref: 'w1:t1:p1', uid: 'pn_a', workspaceId: 1, tabId: 1, kind: 'agent', title: 'A', active: true },
                  { id: 2, ref: 'w1:t1:p2', uid: 'pn_b', workspaceId: 1, tabId: 1, kind: 'terminal', title: 'B', active: false },
                ],
              },
              {
                id: 2,
                ref: 'w1:t2',
                index: 2,
                title: 'Two',
                active: false,
                activePaneId: 3,
                panes: [
                  { id: 3, ref: 'w1:t2:p3', uid: 'pn_c', workspaceId: 1, tabId: 2, kind: 'terminal', title: 'C', active: true },
                ],
              },
            ],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [],
      } as never,
    })

    const { container } = render(
      <>
        <TopBar />
        <PaneFrame
          pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_a', workspaceId: 1, tabId: 1, kind: 'agent', title: 'A', active: true }}
          focused
          zoomed={false}
          onFocus={vi.fn()}
        >
          <div>A</div>
        </PaneFrame>
      </>,
    )

    const tabBar = container.querySelector('[data-tab-bar-drop="true"]') as HTMLElement
    const tab2 = container.querySelector('[data-tab-drop-id="2"]') as HTMLElement
    const header = container.querySelector('header') as HTMLElement
    vi.spyOn(tabBar, 'getBoundingClientRect').mockReturnValue({ left: 0, right: 600, top: 0, bottom: 44, width: 600, height: 44, x: 0, y: 0, toJSON: () => ({}) })
    vi.spyOn(tab2, 'getBoundingClientRect').mockReturnValue({ left: 120, right: 220, top: 6, bottom: 34, width: 100, height: 28, x: 120, y: 6, toJSON: () => ({}) })

    const dispatchPointer = (target: EventTarget, type: string, x: number, y: number) => {
      target.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, button: 0, clientX: x, clientY: y }))
    }

    const headerA = screen.getByTestId('pane-header-pn_a')

    // Drag into empty tab bar area -> breaks pane into new tab & disables Wails drag region
    act(() => {
      dispatchPointer(headerA, 'pointerdown', 50, 200)
      dispatchPointer(window, 'pointermove', 450, 20)
    })
    expect(header.className).toContain('dodo-no-drag')
    act(() => {
      dispatchPointer(window, 'pointerup', 450, 20)
    })
    expect(mockRPC).toHaveBeenCalledWith('local', 'mux.break_pane', { target: 'pn_a' })

    // Drag onto existing tab 2 -> moves pane across tabs
    act(() => {
      dispatchPointer(headerA, 'pointerdown', 50, 200)
      dispatchPointer(window, 'pointermove', 160, 20)
      dispatchPointer(window, 'pointerup', 160, 20)
    })
    expect(mockRPC).toHaveBeenCalledWith('local', 'gui.layout.move_pane_to_tab', {
      workspaceId: 1,
      sourcePaneUid: 'pn_a',
      targetTabId: 2,
    })
  })

  it('opens dropdown menus on click for TopBar + and PaneFrame Split Right / Split Down buttons', () => {
    const mockRPC = vi.mocked(callRPC)
    useWorkbenchStore.setState({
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
                title: 'One',
                active: true,
                activePaneId: 1,
                panes: [
                  { id: 1, ref: 'w1:t1:p1', uid: 'pn_a', workspaceId: 1, tabId: 1, kind: 'agent', title: 'A', active: true },
                ],
              },
            ],
          },
        ],
        groups: [],
        permissions: [],
        ports: [],
        launchTools: [{ id: 'claude', label: 'Claude', hooked: true }],
      } as never,
    })

    render(
      <>
        <TopBar />
        <PaneFrame
          pane={{ id: 1, ref: 'w1:t1:p1', uid: 'pn_a', workspaceId: 1, tabId: 1, kind: 'agent', title: 'A', active: true }}
          focused
          zoomed={false}
          onFocus={vi.fn()}
        >
          <div>A</div>
        </PaneFrame>
        <ContextMenu />
      </>,
    )

    // TopBar "+" button opens New Tab dropdown
    fireEvent.click(screen.getByRole('button', { name: 'New Tab' }))
    expect(screen.getByRole('menuitem', { name: 'Agent (Sheep)' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Terminal' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Claude · hooked' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('menuitem', { name: 'Claude · hooked' }))
    expect(mockRPC).toHaveBeenCalledWith('local', 'mux.new_tab', { kind: 'terminal', agent: 'claude' })

    // PaneFrame "Split Right" button opens dropdown
    fireEvent.click(screen.getByTitle('Split Right'))
    expect(screen.getByRole('menuitem', { name: 'Agent (Sheep)' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Terminal' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Claude · hooked' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('menuitem', { name: 'Terminal' }))
    expect(mockRPC).toHaveBeenCalledWith('local', 'mux.split', {
      axis: 'horizontal',
      kind: 'terminal',
      target: 'pn_a',
      agent: undefined,
      title: undefined,
    })

    // PaneFrame "Split Down" button opens dropdown
    fireEvent.click(screen.getByTitle('Split Down'))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Agent (Sheep)' }))
    expect(mockRPC).toHaveBeenCalledWith('local', 'mux.split', {
      axis: 'vertical',
      kind: 'agent',
      target: 'pn_a',
      agent: undefined,
      title: undefined,
    })
  })
})
