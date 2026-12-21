import React, { useEffect } from 'react'
import {
  AlertTriangle,
  CheckCircle2,
  FolderGit2,
  FolderOpen,
  Info,
  Loader2,
  Lock,
  Plus,
  X,
  XCircle,
} from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { CommandPalette } from './components/chrome/CommandPalette'
import { FileViewerWindow } from './components/chrome/FileViewerWindow'
import { FloatingTerminal } from './components/chrome/FloatingTerminal'
import { NewGroupModal } from './components/chrome/NewGroupModal'
import { NewWorkspaceModal } from './components/chrome/NewWorkspaceModal'
import { PermissionDrawer } from './components/chrome/PermissionDrawer'
import { QuickOpenModal } from './components/chrome/QuickOpenModal'
import { ScriptsModal } from './components/chrome/ScriptsModal'
import { Sidebar } from './components/chrome/Sidebar'
import { StatusBar } from './components/chrome/StatusBar'
import { TasksDrawer } from './components/chrome/TasksDrawer'
import { TopBar } from './components/chrome/TopBar'
import { BspCanvas } from './components/layout/BspCanvas'
import { PaneDragOverlay } from './components/layout/PaneDragOverlay'
import { ConfirmDialog } from './components/shared/ConfirmDialog'
import { ContextMenu } from './components/shared/ContextMenu'
import { EmptyState } from './components/shared/EmptyState'
import { useWorkbenchStore } from './stores/workbenchStore'

const ReconnectScreen: React.FC = () => {
  return (
    <div
      className="dodo-canvas w-full h-full flex items-center justify-center p-6"
      style={{ color: 'var(--fg)' }}
    >
      <div
        className="max-w-md w-full rounded-[var(--radius-modal)] p-6 flex flex-col gap-3 shadow-2xl"
        style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
      >
        <div className="flex items-center gap-2 font-semibold text-[16px]">
          <Lock size={17} style={{ color: 'var(--accent)' }} />
          <span>Desktop engine session disconnected</span>
        </div>
        <p className="text-[12.5px]" style={{ color: 'var(--muted)' }}>
          The connection to the local Sheep desktop engine was interrupted. Reload the window to reconnect.
        </p>
        <button
          type="button"
          onClick={() => window.location.reload()}
          className="h-9 rounded-[var(--radius-sm)] font-semibold text-[13px]"
          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
        >
          Reload
        </button>
      </div>
    </div>
  )
}

class AppErrorBoundary extends React.Component<
  { children: React.ReactNode },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null }
  static getDerivedStateFromError(error: Error) {
    return { error }
  }
  render() {
    if (this.state.error) {
      return (
        <div
          className="w-full h-full flex items-center justify-center p-6"
          style={{ background: 'var(--bg)', color: 'var(--fg)' }}
        >
          <div
            className="max-w-lg w-full rounded-[var(--radius)] p-5 flex flex-col gap-3 shadow-2xl"
            style={{ background: 'var(--surface)', border: '1px solid var(--danger)' }}
          >
            <div className="font-semibold text-[15px]" style={{ color: 'var(--danger)' }}>
              Sheep GUI encountered a rendering error
            </div>
            <pre
              className="text-[11.5px] font-mono-code p-2.5 rounded-[var(--radius-sm)] overflow-auto max-h-40 whitespace-pre-wrap"
              style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
            >
              {this.state.error.message}
            </pre>
            <button
              type="button"
              onClick={() => window.location.reload()}
              className="self-start h-8 px-4 rounded-[var(--radius-sm)] text-[12.5px] font-semibold"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              Reload
            </button>
          </div>
        </div>
      )
    }
    return this.props.children
  }
}

export const App: React.FC = () => {
  return (
    <AppErrorBoundary>
      <WorkbenchApp />
    </AppErrorBoundary>
  )
}

const WorkbenchApp: React.FC = () => {
  const {
    loading,
    authRequired,
    snapshot,
    zenMode,
    toasts,
    dismissToast,
    bootstrap,
    toggleSidebar,
    setCommandPaletteOpen,
    setPermissionDrawerOpen,
    setNewWorkspaceModalOpen,
    setQuickOpenModalOpen,
    setTasksDrawerOpen,
    setScriptsModalOpen,
    closeTopmostOverlay,
    toggleFloatingTerminal,
    togglePaneKind,
    toggleSidebarMode,
    focusOrOpenPaneKind,
    splitPane,
    zoomPane,
    switchWorkspace,
    hidePane,
    openProjectFolderDialog,
    saveSession,
    restoreSession,
    setGlassMaterial,
    toggleZenMode,
  } = useWorkbenchStore(
    useShallow((s) => ({
      loading: s.loading,
      authRequired: s.authRequired,
      snapshot: s.snapshot,
      zenMode: s.zenMode,
      toasts: s.toasts,
      dismissToast: s.dismissToast,
      bootstrap: s.bootstrap,
      toggleSidebar: s.toggleSidebar,
      setCommandPaletteOpen: s.setCommandPaletteOpen,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      setNewWorkspaceModalOpen: s.setNewWorkspaceModalOpen,
      setQuickOpenModalOpen: s.setQuickOpenModalOpen,
      setTasksDrawerOpen: s.setTasksDrawerOpen,
      setScriptsModalOpen: s.setScriptsModalOpen,
      closeTopmostOverlay: s.closeTopmostOverlay,
      toggleFloatingTerminal: s.toggleFloatingTerminal,
      togglePaneKind: s.togglePaneKind,
      toggleSidebarMode: s.toggleSidebarMode,
      focusOrOpenPaneKind: s.focusOrOpenPaneKind,
      splitPane: s.splitPane,
      zoomPane: s.zoomPane,
      switchWorkspace: s.switchWorkspace,
      hidePane: s.hidePane,
      openProjectFolderDialog: s.openProjectFolderDialog,
      saveSession: s.saveSession,
      restoreSession: s.restoreSession,
      setGlassMaterial: s.setGlassMaterial,
      toggleZenMode: s.toggleZenMode,
    })),
  )

  useEffect(() => {
    void bootstrap()
  }, [bootstrap])

  // Native macOS desktop menu action bridge (Wails v3 -> WebView)
  useEffect(() => {
    const onDesktopAction = (ev: Event) => {
      const action = (ev as CustomEvent<string>).detail
      if (!action) return
      switch (action) {
        case 'open-folder': void openProjectFolderDialog(); break
        case 'new-workspace': setNewWorkspaceModalOpen(true); break
        case 'save-session': void saveSession(); break
        case 'restore-session': void restoreSession(false); break
        case 'open-settings': void focusOrOpenPaneKind('config'); break
        case 'command-palette': setCommandPaletteOpen(!useWorkbenchStore.getState().commandPaletteOpen); break
        case 'quick-open': setQuickOpenModalOpen(true); break
        case 'toggle-sidebar': toggleSidebar(); break
        case 'open-scripts': setScriptsModalOpen(!useWorkbenchStore.getState().scriptsModalOpen); break
        case 'open-tasks': setTasksDrawerOpen(!useWorkbenchStore.getState().tasksDrawerOpen); break
        case 'toggle-floating': void toggleFloatingTerminal(); break
        case 'toggle-zen': toggleZenMode(); break
        case 'material:liquid-glass': setGlassMaterial('liquid-glass'); break
        case 'material:frosted': setGlassMaterial('frosted'); break
        case 'material:solid': setGlassMaterial('solid'); break
      }
    }
    window.addEventListener('dodo-desktop-action', onDesktopAction)
    return () => window.removeEventListener('dodo-desktop-action', onDesktopAction)
  }, [
    openProjectFolderDialog,
    setNewWorkspaceModalOpen,
    saveSession,
    restoreSession,
    focusOrOpenPaneKind,
    setCommandPaletteOpen,
    setQuickOpenModalOpen,
    toggleSidebar,
    setScriptsModalOpen,
    setTasksDrawerOpen,
    toggleFloatingTerminal,
    toggleZenMode,
    setGlassMaterial,
  ])

  // Global Sheep keyboard shortcuts (match physical e.code for Alt chords on macOS)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (useWorkbenchStore.getState().passthroughLock) return
      if (e.key === 'Escape' && !e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey && !e.defaultPrevented) {
        if (closeTopmostOverlay()) {
          e.preventDefault()
        }
        return
      }
      const k = e.key.toLowerCase()
      if ((e.metaKey || e.ctrlKey) && e.code === 'Comma') {
        e.preventDefault()
        void focusOrOpenPaneKind('config')
        return
      }
      if ((e.metaKey || e.ctrlKey) && k === 'k') {
        e.preventDefault()
        setCommandPaletteOpen(!useWorkbenchStore.getState().commandPaletteOpen)
        return
      }
      if ((e.metaKey || e.ctrlKey) && k === 'b') {
        e.preventDefault()
        toggleSidebar()
        return
      }
      if ((e.metaKey || e.ctrlKey) && k === 'p') {
        e.preventDefault()
        setQuickOpenModalOpen(true)
        return
      }
      if (e.altKey && !e.ctrlKey && !e.metaKey) {
        const snap = useWorkbenchStore.getState().snapshot
        if (/^Digit[1-9]$/.test(e.code) && snap) {
          const idx = Number(e.code.slice(5)) - 1
          const ws = snap.workspaces[idx]
          if (ws) {
            e.preventDefault()
            void switchWorkspace(ws.id)
          }
          return
        }
        if (e.code === 'KeyV') { e.preventDefault(); void splitPane('horizontal', 'terminal'); return }
        if (e.code === 'KeyS') { e.preventDefault(); void splitPane('vertical', 'agent'); return }
        if (e.code === 'KeyD') { e.preventDefault(); void togglePaneKind('diff'); return }
        if (e.code === 'KeyF') { e.preventDefault(); toggleSidebarMode('files'); return }
        if (e.code === 'KeyG') { e.preventDefault(); void togglePaneKind('group'); return }
        if (e.code === 'KeyI') { e.preventDefault(); void togglePaneKind('inbox'); return }
        if (e.code === 'KeyT') { e.preventDefault(); setTasksDrawerOpen(!useWorkbenchStore.getState().tasksDrawerOpen); return }
        if (e.code === 'KeyR') { e.preventDefault(); setScriptsModalOpen(!useWorkbenchStore.getState().scriptsModalOpen); return }
        if (e.code === 'Comma') { e.preventDefault(); void focusOrOpenPaneKind('config'); return }
        if (e.code === 'Space') { e.preventDefault(); void toggleFloatingTerminal(); return }
        if (e.code === 'KeyZ') { e.preventDefault(); void zoomPane(); return }
        if (e.code === 'KeyP') { e.preventDefault(); setPermissionDrawerOpen(true); return }
        if (e.code === 'KeyN') { e.preventDefault(); setNewWorkspaceModalOpen(true); return }
        if (e.code === 'KeyW' && snap) {
          const ws = snap.workspaces.find((w) => w.active)
          const tab = ws?.tabs.find((t) => t.active)
          const p = tab?.panes.find((x) => x.id === tab.activePaneId)
          if (p) {
            e.preventDefault()
            void hidePane(p.uid)
          }
        }
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [
    toggleSidebar,
    setCommandPaletteOpen,
    setPermissionDrawerOpen,
    setNewWorkspaceModalOpen,
    setQuickOpenModalOpen,
    setTasksDrawerOpen,
    setScriptsModalOpen,
    closeTopmostOverlay,
    toggleFloatingTerminal,
    togglePaneKind,
    toggleSidebarMode,
    focusOrOpenPaneKind,
    splitPane,
    zoomPane,
    switchWorkspace,
    hidePane,
  ])

  if (authRequired) return <ReconnectScreen />

  const activeWS = snapshot?.workspaces.find((w) => w.active) || snapshot?.workspaces[0]
  const activeTab = activeWS?.tabs.find((t) => t.active) || activeWS?.tabs[0]

  const handleRootContextMenu = (e: React.MouseEvent) => {
    const target = e.target as HTMLElement | null
    if (
      target &&
      target.closest('input, textarea, [contenteditable="true"], .xterm, [data-native-menu="true"]')
    ) {
      return
    }
    e.preventDefault()
  }

  return (
    <div
      onContextMenu={handleRootContextMenu}
      className="w-full h-full flex flex-col overflow-hidden"
      style={{ background: 'transparent', color: 'var(--fg)' }}
    >
      <TopBar />
      <div className="flex-1 min-h-0 flex overflow-hidden">
        <Sidebar />
        <main className="flex-1 min-w-0 min-h-0 relative overflow-hidden">
          {loading && !snapshot ? (
            <div className="dodo-canvas w-full h-full flex items-center justify-center gap-2 text-[13px]" style={{ color: 'var(--muted)' }}>
              <Loader2 size={16} className="animate-spin" style={{ color: 'var(--accent)' }} />
              <span>Connecting to Sheep...</span>
            </div>
          ) : activeWS && activeTab ? (
            <BspCanvas workspaceId={activeWS.id} tab={activeTab} />
          ) : (
            <div className="dodo-canvas w-full h-full flex items-center justify-center">
              <EmptyState
                icon={<FolderGit2 size={22} />}
                title="No active workspace"
                description="Create a new workspace or open an existing project folder to get started."
                actions={[
                  {
                    label: 'New Workspace',
                    icon: <Plus size={14} />,
                    onClick: () => setNewWorkspaceModalOpen(true),
                  },
                  {
                    label: 'Open Folder',
                    variant: 'secondary',
                    icon: <FolderOpen size={14} />,
                    onClick: () => void openProjectFolderDialog(),
                  },
                ]}
              />
            </div>
          )}
        </main>
      </div>
      {!zenMode && <StatusBar />}

      <PermissionDrawer />
      <TasksDrawer />
      <FloatingTerminal />
      <FileViewerWindow />
      <PaneDragOverlay />
      <CommandPalette />
      <QuickOpenModal />
      <ScriptsModal />
      <NewWorkspaceModal />
      <NewGroupModal />
      <ContextMenu />
      <ConfirmDialog />

      {/* Toast stack */}
      {toasts.length > 0 && (
        <div className="fixed bottom-9 right-4 z-[60] flex flex-col gap-2 max-w-sm">
          {toasts.map((t) => {
            const accent =
              t.tone === 'danger' ? 'var(--danger)' : t.tone === 'warning' ? 'var(--warning)' : t.tone === 'success' ? 'var(--success)' : 'var(--accent)'
            const ToastIcon =
              t.tone === 'danger' ? XCircle : t.tone === 'warning' ? AlertTriangle : t.tone === 'success' ? CheckCircle2 : Info
            return (
              <div
                key={t.id}
                role="status"
                className="dodo-glass-sheet pl-3 pr-2 py-2.5 text-[12px] flex items-center gap-2.5"
                style={{
                  borderRadius: 11,
                  color: 'var(--fg)',
                  borderLeft: `3px solid ${accent}`,
                }}
              >
                <ToastIcon size={15} className="shrink-0" style={{ color: accent }} />
                <span className="flex-1 min-w-0 leading-snug">{t.message}</span>
                <button
                  type="button"
                  aria-label="Dismiss notification"
                  onClick={() => dismissToast(t.id)}
                  className="h-5 w-5 rounded-[5px] flex items-center justify-center shrink-0 opacity-60 hover:opacity-100 hover:bg-[var(--raised)] cursor-pointer"
                  style={{ color: 'var(--muted)' }}
                >
                  <X size={12} />
                </button>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
