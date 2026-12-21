import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createRef } from 'react'
import { AgentComposer } from '../components/panes/agent/AgentComposer'
import { CodeBlock } from '../components/panes/agent/CodeBlock'
import { AgentPane } from '../components/panes/AgentPane'
import { ToggleSwitch } from '../components/shared/ToggleSwitch'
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

    const darkVars = themeToCSSVars(DEFAULT_DODO_THEME)
    expect(darkVars['--on-success']).toBe('#0b1410')
    expect(darkVars['--on-warning']).toBe('#1a1306')
  })
})
