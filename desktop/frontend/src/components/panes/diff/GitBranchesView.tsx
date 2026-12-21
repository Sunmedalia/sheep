import React, { useMemo, useState } from 'react'
import {
  AlertTriangle,
  ArrowDownToLine,
  ArrowUpFromLine,
  ChevronDown,
  ChevronRight,
  Copy,
  GitBranch,
  GitMerge,
  Loader2,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react'
import type { GUIGitBranchDTO } from '../../../api/types'
import { isIMEComposing } from '../../../utils/ime'
import { PopoverSelect } from '../../shared/PopoverSelect'
import { ToggleSwitch } from '../../shared/ToggleSwitch'

interface GitBranchesViewProps {
  branches: GUIGitBranchDTO[]
  ahead?: number
  behind?: number
  mergeInProgress?: boolean
  syncingOp: string | null
  onSwitch: (branch: string) => Promise<void>
  onCreate: (opts: { name: string; from?: string; switchTo: boolean }) => Promise<boolean>
  onDelete: (branch: string) => Promise<void>
  onMerge: (ref: string) => Promise<void>
  onAbortMerge: () => Promise<void>
  onRemoteOp: (op: 'fetch' | 'pull' | 'push') => Promise<void>
  onCopy: (text: string, label?: string) => void
}

export const GitBranchesView: React.FC<GitBranchesViewProps> = ({
  branches,
  ahead,
  behind,
  mergeInProgress,
  syncingOp,
  onSwitch,
  onCreate,
  onDelete,
  onMerge,
  onAbortMerge,
  onRemoteOp,
  onCopy,
}) => {
  const [filter, setFilter] = useState('')
  const [creating, setCreating] = useState(false)
  const [newName, setNewName] = useState('')
  const [baseRef, setBaseRef] = useState('')
  const [switchTo, setSwitchTo] = useState(true)
  const [showRemote, setShowRemote] = useState(true)

  const filtered = useMemo(() => {
    const q = filter.trim().toLowerCase()
    if (!q) return branches
    return branches.filter((b) => b.name.toLowerCase().includes(q) || (b.subject || '').toLowerCase().includes(q))
  }, [branches, filter])

  const currentBranch = filtered.find((b) => b.current)
  const localBranches = filtered.filter((b) => !b.current && !b.remote)
  const remoteBranches = filtered.filter((b) => b.remote)

  const baseOptions = useMemo(
    () =>
      branches.map((b) => ({
        value: b.ref,
        label: b.name,
        group: b.remote ? 'Remote' : 'Local',
        badge: b.current ? 'current' : undefined,
      })),
    [branches],
  )

  const handleCreateSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!newName.trim()) return
    const ok = await onCreate({
      name: newName.trim(),
      from: baseRef || undefined,
      switchTo,
    })
    if (ok) {
      setNewName('')
      setBaseRef('')
      setCreating(false)
    }
  }

  const renderBranchCard = (b: GUIGitBranchDTO) => (
    <div
      key={b.ref || b.name}
      className="px-3 py-2 rounded-[9px] flex items-center justify-between gap-2"
      style={{
        background: b.current ? 'var(--selection)' : 'var(--surface)',
        border: `1px solid ${b.current ? 'var(--accent)' : 'var(--border)'}`,
      }}
    >
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5 flex-wrap">
          <GitBranch size={12} style={{ color: b.current ? 'var(--accent)' : 'var(--muted)' }} className="shrink-0" />
          <span className="font-mono-code font-semibold text-[12px] truncate">{b.name}</span>
          {b.current && (
            <span className="px-1.5 py-0.2 rounded-full text-[9px] uppercase font-semibold" style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}>
              current
            </span>
          )}
          {b.upstream && (
            <span className="text-[10px] font-mono-code" style={{ color: 'var(--info)' }}>
              → {b.upstream}
            </span>
          )}
          {b.worktree && (
            <span className="px-1.5 rounded text-[9px] font-semibold" style={{ background: 'color-mix(in srgb, var(--info) 16%, transparent)', color: 'var(--info)' }}>
              wt
            </span>
          )}
        </div>
        <div className="text-[11px] truncate mt-0.5" style={{ color: 'var(--muted)' }}>
          {b.hash && <span className="font-mono-code mr-1.5 opacity-80">{b.hash}</span>}
          {b.subject}
        </div>
      </div>

      <div className="flex items-center gap-1 shrink-0">
        <button
          type="button"
          onClick={() => onCopy(b.name, b.name)}
          title="Copy branch name"
          className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)] cursor-pointer"
          style={{ color: 'var(--muted)' }}
        >
          <Copy size={11} />
        </button>
        {!b.current && !b.remote && (
          <button
            type="button"
            onClick={() => void onSwitch(b.name)}
            className="h-6 px-2 rounded text-[11px] font-medium hover:bg-[var(--selection)] cursor-pointer"
            style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          >
            Switch
          </button>
        )}
        {!b.current && (
          <button
            type="button"
            onClick={() => void onMerge(b.ref)}
            title={`Merge ${b.name} into current branch`}
            className="h-6 px-2 rounded text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
            style={{ background: 'var(--raised)', color: 'var(--info)', border: '1px solid var(--border)' }}
          >
            <GitMerge size={11} />
            <span className="hidden sm:inline">Merge</span>
          </button>
        )}
        <button
          type="button"
          onClick={() => {
            setBaseRef(b.ref)
            setCreating(true)
          }}
          title={`Branch from ${b.name}`}
          className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)] cursor-pointer"
          style={{ color: 'var(--accent)' }}
        >
          <Plus size={12} />
        </button>
        {!b.current && !b.remote && (
          <button
            type="button"
            onClick={() => void onDelete(b.name)}
            title={`Delete ${b.name}`}
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[color-mix(in_srgb,var(--danger)_14%,transparent)] cursor-pointer"
            style={{ color: 'var(--danger)' }}
          >
            <Trash2 size={11} />
          </button>
        )}
      </div>
    </div>
  )

  return (
    <div className="flex-1 min-h-0 flex flex-col p-3 gap-2.5 overflow-hidden">
      {/* Merge-in-progress Alert */}
      {mergeInProgress && (
        <div
          className="px-3 py-2 rounded-[9px] flex items-center justify-between gap-2 text-[11.5px] shrink-0"
          style={{
            background: 'color-mix(in srgb, var(--warning) 14%, var(--surface))',
            border: '1px solid color-mix(in srgb, var(--warning) 48%, var(--border))',
            color: 'var(--warning)',
          }}
        >
          <div className="flex items-center gap-2 font-semibold">
            <AlertTriangle size={14} />
            <span>Merge in progress — resolve conflicts or abort.</span>
          </div>
          <button
            type="button"
            onClick={() => void onAbortMerge()}
            className="h-6 px-2.5 rounded text-[11px] font-semibold cursor-pointer"
            style={{ background: 'var(--danger)', color: 'var(--on-danger)' }}
          >
            Abort Merge
          </button>
        </div>
      )}

      {/* Top Actions Bar */}
      <div className="flex flex-wrap items-center gap-2 shrink-0">
        <input
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="Filter branches..."
          className="flex-1 min-w-[160px] h-8 px-2.5 rounded-[var(--radius-sm)] text-[12px] outline-none font-mono-code"
          style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
        />

        <button
          type="button"
          onClick={() => setCreating((v) => !v)}
          className="h-8 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-semibold inline-flex items-center gap-1 cursor-pointer"
          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
        >
          <Plus size={12} />
          <span>New Branch</span>
        </button>

        <div className="flex items-center gap-1">
          <button
            type="button"
            disabled={syncingOp !== null}
            onClick={() => void onRemoteOp('fetch')}
            className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] disabled:opacity-50 cursor-pointer"
            style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
          >
            {syncingOp === 'fetch' ? <Loader2 size={11} className="animate-spin" /> : <RefreshCw size={11} />}
            <span>Fetch</span>
          </button>
          <button
            type="button"
            disabled={syncingOp !== null}
            onClick={() => void onRemoteOp('pull')}
            className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] disabled:opacity-50 cursor-pointer"
            style={{ background: 'var(--surface)', color: behind ? 'var(--warning)' : 'var(--fg)', border: '1px solid var(--border)' }}
          >
            {syncingOp === 'pull' ? <Loader2 size={11} className="animate-spin" /> : <ArrowDownToLine size={11} />}
            <span>Pull{behind ? ` ↓${behind}` : ''}</span>
          </button>
          <button
            type="button"
            disabled={syncingOp !== null}
            onClick={() => void onRemoteOp('push')}
            className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] disabled:opacity-50 cursor-pointer"
            style={{ background: 'var(--surface)', color: ahead ? 'var(--success)' : 'var(--fg)', border: '1px solid var(--border)' }}
          >
            {syncingOp === 'push' ? <Loader2 size={11} className="animate-spin" /> : <ArrowUpFromLine size={11} />}
            <span>Push{ahead ? ` ↑${ahead}` : ''}</span>
          </button>
        </div>
      </div>

      {/* Inline Create Branch Card */}
      {creating && (
        <form
          onSubmit={(e) => void handleCreateSubmit(e)}
          className="p-3 rounded-[10px] flex flex-col gap-2 shrink-0"
          style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
        >
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            <input
              autoFocus
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && isIMEComposing(e)) e.preventDefault()
              }}
              placeholder="feat/new-branch"
              className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[12px] font-mono-code outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
            <PopoverSelect
              value={baseRef}
              options={[{ value: '', label: 'From HEAD (default)' }, ...baseOptions]}
              onChange={setBaseRef}
              variant="field"
              searchable
              ariaLabel="Base branch"
              placeholder="Base branch (HEAD)"
            />
          </div>
          <div className="flex items-center justify-between gap-2">
            <label className="inline-flex items-center gap-1.5 text-[11.5px] cursor-pointer" style={{ color: 'var(--muted)' }}>
              <ToggleSwitch ariaLabel="Switch to new branch" checked={switchTo} onChange={setSwitchTo} />
              <span>Switch immediately</span>
            </label>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => setCreating(false)}
                className="h-7 px-2.5 rounded-[6px] text-[11.5px] cursor-pointer"
                style={{ background: 'var(--raised)', color: 'var(--muted)' }}
              >
                Cancel
              </button>
              <button
                type="submit"
                disabled={!newName.trim()}
                className="h-7 px-3 rounded-[6px] text-[11.5px] font-semibold disabled:opacity-45 cursor-pointer"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                Create Branch
              </button>
            </div>
          </div>
        </form>
      )}

      {/* Grouped Branches */}
      <div className="flex-1 overflow-y-auto flex flex-col gap-3">
        {currentBranch && (
          <div className="flex flex-col gap-1.5">
            <span className="text-[10px] uppercase tracking-wider font-semibold px-1" style={{ color: 'var(--muted)' }}>
              Current
            </span>
            {renderBranchCard(currentBranch)}
          </div>
        )}

        {localBranches.length > 0 && (
          <div className="flex flex-col gap-1.5">
            <span className="text-[10px] uppercase tracking-wider font-semibold px-1" style={{ color: 'var(--muted)' }}>
              Local ({localBranches.length})
            </span>
            {localBranches.map(renderBranchCard)}
          </div>
        )}

        {remoteBranches.length > 0 && (
          <div className="flex flex-col gap-1.5">
            <button
              type="button"
              onClick={() => setShowRemote((v) => !v)}
              className="inline-flex items-center gap-1 text-[10px] uppercase tracking-wider font-semibold px-1 self-start cursor-pointer"
              style={{ color: 'var(--muted)' }}
            >
              {showRemote ? <ChevronDown size={11} /> : <ChevronRight size={11} />}
              <span>Remote ({remoteBranches.length})</span>
            </button>
            {showRemote && remoteBranches.map(renderBranchCard)}
          </div>
        )}
      </div>
    </div>
  )
}
