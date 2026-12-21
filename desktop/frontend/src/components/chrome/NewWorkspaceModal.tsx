import React, { useState } from 'react'
import { Check, FolderGit2, FolderPlus, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'

export const NewWorkspaceModal: React.FC = () => {
  const { newWorkspaceModalOpen, setNewWorkspaceModalOpen, newWorkspace } = useWorkbenchStore(
    useShallow((s) => ({
      newWorkspaceModalOpen: s.newWorkspaceModalOpen,
      setNewWorkspaceModalOpen: s.setNewWorkspaceModalOpen,
      newWorkspace: s.newWorkspace,
    })),
  )
  const [title, setTitle] = useState('')
  const [mode, setMode] = useState<'worktree' | 'shared'>('worktree')
  const [kind, setKind] = useState<'agent' | 'terminal'>('agent')
  const [submitting, setSubmitting] = useState(false)

  if (!newWorkspaceModalOpen) return null

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    setSubmitting(true)
    try {
      await newWorkspace({
        title: title.trim() || (mode === 'worktree' ? 'feature-task' : 'workspace'),
        worktree: mode === 'worktree',
        branch: mode === 'worktree' ? title.trim() || undefined : undefined,
        kind,
      })
      setTitle('')
      setNewWorkspaceModalOpen(false)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[4px]" onClick={() => setNewWorkspaceModalOpen(false)} />
      <form
        onSubmit={handleSubmit}
        className="dodo-glass-sheet relative w-full max-w-md p-5 flex flex-col gap-3.5"
      >
        <div className="flex items-center justify-between">
          <h2 className="font-semibold text-[15px]">New Workspace</h2>
          <button
            type="button"
            onClick={() => setNewWorkspaceModalOpen(false)}
            className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <X size={15} />
          </button>
        </div>

        <div className="grid grid-cols-2 gap-2">
          <button
            type="button"
            onClick={() => setMode('worktree')}
            className="p-2.5 rounded-[var(--radius-sm)] text-left transition-colors"
            style={{
              background: mode === 'worktree' ? 'var(--selection)' : 'var(--bg)',
              border: `1px solid ${mode === 'worktree' ? 'var(--accent)' : 'var(--border)'}`,
            }}
          >
            <div className="flex items-center justify-between gap-1.5 font-medium text-[12.5px]">
              <span className="flex items-center gap-1.5">
                <FolderGit2 size={14} style={{ color: 'var(--accent)' }} />
                <span>Git Worktree</span>
              </span>
              {mode === 'worktree' && <Check size={13} style={{ color: 'var(--accent)' }} />}
            </div>
            <div className="text-[11px] mt-1" style={{ color: 'var(--muted)' }}>
              Isolated branch & directory for parallel agents
            </div>
          </button>
          <button
            type="button"
            onClick={() => setMode('shared')}
            className="p-2.5 rounded-[var(--radius-sm)] text-left transition-colors"
            style={{
              background: mode === 'shared' ? 'var(--selection)' : 'var(--bg)',
              border: `1px solid ${mode === 'shared' ? 'var(--accent)' : 'var(--border)'}`,
            }}
          >
            <div className="flex items-center justify-between gap-1.5 font-medium text-[12.5px]">
              <span className="flex items-center gap-1.5">
                <FolderPlus size={14} style={{ color: 'var(--info)' }} />
                <span>Shared Checkout</span>
              </span>
              {mode === 'shared' && <Check size={13} style={{ color: 'var(--accent)' }} />}
            </div>
            <div className="text-[11px] mt-1" style={{ color: 'var(--muted)' }}>
              Same directory, fresh tabs & terminals
            </div>
          </button>
        </div>

        <div>
          <label className="block text-[11.5px] font-medium mb-1" style={{ color: 'var(--muted)' }}>
            {mode === 'worktree' ? 'Worktree slug / branch name' : 'Workspace name'}
          </label>
          <input
            autoFocus
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && isIMEComposing(e)) e.preventDefault()
            }}
            placeholder={mode === 'worktree' ? 'fix-auth-flow' : 'api-debug'}
            className="w-full h-9 px-3 rounded-[var(--radius-sm)] text-[13px] outline-none font-mono-code"
            style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          />
        </div>

        <div className="flex items-center justify-between gap-2">
          <span className="text-[12px]" style={{ color: 'var(--muted)' }}>Initial pane</span>
          <div className="flex gap-1.5">
            {(['agent', 'terminal'] as const).map((k) => (
              <button
                key={k}
                type="button"
                onClick={() => setKind(k)}
                className="h-7 px-3 rounded-[var(--radius-sm)] text-[12px] capitalize font-medium"
                style={{
                  background: kind === k ? 'var(--accent)' : 'var(--raised)',
                  color: kind === k ? 'var(--on-accent)' : 'var(--fg)',
                }}
              >
                {k}
              </button>
            ))}
          </div>
        </div>

        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onClick={() => setNewWorkspaceModalOpen(false)}
            className="h-8 px-3 rounded-[var(--radius-sm)] text-[12.5px] hover:bg-[var(--raised)]"
            style={{ border: '1px solid var(--border)' }}
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submitting}
            className="h-8 px-4 rounded-[var(--radius-sm)] text-[12.5px] font-semibold"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)', opacity: submitting ? 0.65 : 1 }}
          >
            {submitting ? 'Creating...' : 'Create Workspace'}
          </button>
        </div>
      </form>
    </div>
  )
}
