import React, { useEffect, useMemo, useState } from 'react'
import {
  Archive,
  Check,
  Copy,
  Download,
  ExternalLink,
  Pencil,
  Pin,
  RotateCcw,
  SlidersHorizontal,
  Square,
  Trash2,
  UserPlus,
  Users,
  X,
} from 'lucide-react'
import type {
  GroupCandidateDTO,
  GroupDTO,
  GroupMemberDTO,
  GroupMessageDTO,
  GroupPolicyDTO,
} from '../../../api/types'
import type { ContextMenuItem } from '../../shared/ContextMenu'
import { PopoverSelect } from '../../shared/PopoverSelect'
import { ToggleSwitch } from '../../shared/ToggleSwitch'
import { avatarColor, formatTokens, memberStatusColor } from './groupUtils'

export type InspectorTab = 'members' | 'decisions' | 'policy'

interface GroupInspectorProps {
  group: GroupDTO | null
  tab: InspectorTab
  onChangeTab: (tab: InspectorTab) => void
  members: GroupMemberDTO[]
  decisions: GroupMessageDTO[]
  candidates: GroupCandidateDTO[]
  selectedTargets: string[]
  onToggleTarget: (alias: string) => void
  onLoadCandidates: () => Promise<void>
  onAddMember: (req: {
    cand: GroupCandidateDTO
    alias: string
    role: string
    worktreeMode: 'shared' | 'worktree'
    privilegeMode: string
  }) => Promise<boolean>
  onUpdateMember: (req: {
    alias: string
    newAlias?: string
    role?: string
    clearRole?: boolean
    privilegeMode?: string
    worktreeMode?: string
    restart?: boolean
  }) => Promise<boolean>
  onRemoveMember: (alias: string) => void
  onReopenMember: (alias: string) => void
  onJumpMember: (member: GroupMemberDTO) => void
  onStopMember: (alias: string) => void
  onCompactMember: (alias?: string) => void
  onPinDecision: (body: string) => Promise<boolean>
  onUpdatePolicy: (patch: Partial<GroupPolicyDTO>) => Promise<void>
  onExportMarkdown: () => Promise<void>
  onClearHistory: () => Promise<void>
  onToggleArchive: () => Promise<void>
  onDeleteGroup: () => Promise<void>
  onCopy: (text: string, label?: string) => void
  onContextMenu: (x: number, y: number, items: ContextMenuItem[]) => void
}

export const GroupInspector: React.FC<GroupInspectorProps> = ({
  group,
  tab,
  onChangeTab,
  members,
  decisions,
  candidates,
  selectedTargets,
  onToggleTarget,
  onLoadCandidates,
  onAddMember,
  onUpdateMember,
  onRemoveMember,
  onReopenMember,
  onJumpMember,
  onStopMember,
  onCompactMember,
  onPinDecision,
  onUpdatePolicy,
  onExportMarkdown,
  onClearHistory,
  onToggleArchive,
  onDeleteGroup,
  onCopy,
  onContextMenu,
}) => {
  const [adding, setAdding] = useState(false)
  const [selectedCandIdx, setSelectedCandIdx] = useState(0)
  const [memberAlias, setMemberAlias] = useState('')
  const [memberRole, setMemberRole] = useState('')
  const [memberWT, setMemberWT] = useState<'shared' | 'worktree'>('shared')
  const [memberPriv, setMemberPriv] = useState('full')

  const [editingAlias, setEditingAlias] = useState<string | null>(null)
  const [editAliasVal, setEditAliasVal] = useState('')
  const [editRoleVal, setEditRoleVal] = useState('')
  const [editPrivVal, setEditPrivVal] = useState('full')

  const [decisionInput, setDecisionInput] = useState('')
  const [hopsDraft, setHopsDraft] = useState(String(group?.policy?.maxAgentHops ?? 3))
  const [parallelDraft, setParallelDraft] = useState(String(group?.policy?.maxParallelAgents ?? 3))
  const [timeoutDraft, setTimeoutDraft] = useState(String(group?.policy?.replyTimeoutSec ?? 300))

  useEffect(() => {
    setHopsDraft(String(group?.policy?.maxAgentHops ?? 3))
    setParallelDraft(String(group?.policy?.maxParallelAgents ?? 3))
    setTimeoutDraft(String(group?.policy?.replyTimeoutSec ?? 300))
  }, [group?.id, group?.policy?.maxAgentHops, group?.policy?.maxParallelAgents, group?.policy?.replyTimeoutSec])

  const commitPolicyNumber = (field: 'maxAgentHops' | 'maxParallelAgents' | 'replyTimeoutSec', raw: string, min: number, max: number, fallback: number) => {
    const parsed = Number(raw)
    const val = Number.isFinite(parsed) && raw.trim() !== '' ? Math.max(min, Math.min(max, Math.round(parsed))) : fallback
    if (field === 'maxAgentHops') setHopsDraft(String(val))
    else if (field === 'maxParallelAgents') setParallelDraft(String(val))
    else setTimeoutDraft(String(val))
    if (group?.policy && group.policy[field] !== val) {
      void onUpdatePolicy({ [field]: val })
    }
  }

  const groupedCandidates = useMemo(() => {
    const groups: Array<{ label: string; items: Array<{ cand: GroupCandidateDTO; idx: number }> }> = [
      { label: 'Running Panes', items: [] },
      { label: 'Native Sheep', items: [] },
      { label: 'Installed CLIs', items: [] },
    ]
    candidates.forEach((cand, idx) => {
      if (cand.kind === 'running_pane') groups[0].items.push({ cand, idx })
      else if (cand.kind === 'native') groups[1].items.push({ cand, idx })
      else groups[2].items.push({ cand, idx })
    })
    return groups.filter((g) => g.items.length > 0)
  }, [candidates])

  const openAdd = async () => {
    setAdding(true)
    await onLoadCandidates()
  }

  const activeCand = candidates[selectedCandIdx] || candidates[0]

  const startEdit = (m: GroupMemberDTO) => {
    setEditingAlias(m.alias)
    setEditAliasVal(m.alias)
    setEditRoleVal(m.role || '')
    setEditPrivVal(m.privilegeMode || 'full')
  }

  const policy = group?.policy

  return (
    <aside
      data-testid="group-inspector"
      className="h-full flex flex-col min-h-0"
      style={{ background: 'color-mix(in srgb, var(--raised) 52%, var(--surface))' }}
    >
      {/* Inspector Tab Header */}
      <div className="p-2 shrink-0" style={{ borderBottom: '1px solid var(--border)' }}>
        <div className="dodo-segmented w-full grid grid-cols-3">
          {(
            [
              { id: 'members', label: `Members (${members.length})`, icon: <Users size={10.5} /> },
              { id: 'decisions', label: `Decisions (${decisions.length})`, icon: <Pin size={10.5} /> },
              { id: 'policy', label: 'Policy', icon: <SlidersHorizontal size={10.5} /> },
            ] as Array<{ id: InspectorTab; label: string; icon: React.ReactNode }>
          ).map((t) => (
            <button
              key={t.id}
              type="button"
              onClick={() => onChangeTab(t.id)}
              className={`dodo-segmented-item cursor-pointer text-[10.5px] ${tab === t.id ? 'dodo-segmented-active' : ''}`}
            >
              {t.icon}
              <span className="truncate">{t.id === 'policy' ? 'Policy' : t.id === 'members' ? `Members ${members.length}` : `Pins ${decisions.length}`}</span>
            </button>
          ))}
        </div>
      </div>

      {/* Body */}
      <div className="flex-1 min-h-0 overflow-y-auto p-2.5 flex flex-col gap-2">
        {tab === 'members' && (
          <>
            <div className="flex items-center justify-between px-0.5">
              <span className="text-[10.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                Room Roster
              </span>
              <button
                type="button"
                onClick={() => void (adding ? setAdding(false) : openAdd())}
                className="h-6 px-2 rounded-full text-[10.5px] font-semibold inline-flex items-center gap-1 cursor-pointer"
                style={{
                  background: adding ? 'var(--raised)' : 'color-mix(in srgb, var(--accent) 14%, transparent)',
                  color: adding ? 'var(--muted)' : 'var(--accent)',
                }}
              >
                {adding ? <X size={11} /> : <UserPlus size={11} />}
                <span>{adding ? 'Close' : 'Add'}</span>
              </button>
            </div>

            {adding && (
              <div
                className="p-2.5 rounded-[10px] flex flex-col gap-2 text-[11px]"
                style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
              >
                {candidates.length === 0 ? (
                  <div className="py-2 text-center" style={{ color: 'var(--muted)' }}>
                    No available agents or panes.
                  </div>
                ) : (
                  <>
                    <div className="max-h-40 overflow-y-auto flex flex-col gap-1.5 pr-0.5">
                      {groupedCandidates.map((grp) => (
                        <div key={grp.label} className="flex flex-col gap-1">
                          <div className="text-[9.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                            {grp.label}
                          </div>
                          {grp.items.map(({ cand, idx }) => {
                            const sel = activeCand === cand
                            return (
                              <button
                                key={`${cand.kind}-${cand.paneUid || cand.agentId}-${idx}`}
                                type="button"
                                onClick={() => {
                                  setSelectedCandIdx(idx)
                                  setMemberAlias(cand.suggestedAlias || '')
                                }}
                                className="w-full px-2 py-1.5 rounded-[7px] text-left flex items-center justify-between gap-2 cursor-pointer"
                                style={{
                                  background: sel ? 'var(--selection)' : 'var(--bg)',
                                  border: `1px solid ${sel ? 'var(--accent)' : 'var(--border)'}`,
                                }}
                              >
                                <div className="min-w-0">
                                  <div className="font-medium truncate">{cand.displayName}</div>
                                  <div className="text-[10px] truncate font-mono-code" style={{ color: 'var(--muted)' }}>
                                    @{cand.suggestedAlias}{cand.workspaceTitle ? ` · ${cand.workspaceTitle}` : ''}
                                  </div>
                                </div>
                                <div className="flex items-center gap-1 shrink-0">
                                  {cand.hooked && (
                                    <span className="px-1 rounded text-[9px] font-semibold" style={{ background: 'color-mix(in srgb, var(--success) 18%, transparent)', color: 'var(--success)' }}>
                                      hook
                                    </span>
                                  )}
                                  {sel && <Check size={12} style={{ color: 'var(--accent)' }} />}
                                </div>
                              </button>
                            )
                          })}
                        </div>
                      ))}
                    </div>

                    <div className="flex flex-col gap-1.5 pt-1" style={{ borderTop: '1px solid var(--border)' }}>
                      <input
                        value={memberAlias}
                        onChange={(e) => setMemberAlias(e.target.value)}
                        placeholder={activeCand?.suggestedAlias || 'alias'}
                        className="h-7 px-2 rounded-[6px] font-mono-code text-[11.5px] outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <input
                        value={memberRole}
                        onChange={(e) => setMemberRole(e.target.value)}
                        placeholder="Role (e.g. Security reviewer)"
                        className="h-7 px-2 rounded-[6px] text-[11.5px] outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      {activeCand && activeCand.kind !== 'running_pane' && (
                        <PopoverSelect
                          value={memberWT}
                          variant="field"
                          ariaLabel="Worktree mode"
                          onChange={(v) => setMemberWT(v as 'shared' | 'worktree')}
                          options={[
                            { value: 'shared', label: 'Shared checkout' },
                            { value: 'worktree', label: 'Isolated worktree' },
                          ]}
                        />
                      )}
                      {activeCand?.agentId === 'codex' && activeCand.kind !== 'running_pane' && (
                        <PopoverSelect
                          value={memberPriv}
                          variant="field"
                          ariaLabel="Codex privilege mode"
                          onChange={setMemberPriv}
                          options={[
                            { value: 'full', label: 'codex: full' },
                            { value: 'workspace-write', label: 'codex: workspace-write' },
                            { value: 'read-only', label: 'codex: read-only' },
                            { value: 'default', label: 'codex: default' },
                          ]}
                        />
                      )}
                    </div>

                    <button
                      type="button"
                      disabled={!activeCand}
                      onClick={() => {
                        if (!activeCand) return
                        void onAddMember({
                          cand: activeCand,
                          alias: memberAlias.trim() || activeCand.suggestedAlias,
                          role: memberRole.trim(),
                          worktreeMode: memberWT,
                          privilegeMode: memberPriv,
                        }).then((ok) => {
                          if (!ok) return
                          setAdding(false)
                          setMemberRole('')
                          setMemberAlias('')
                        })
                      }}
                      className="h-7 rounded-[7px] font-semibold cursor-pointer"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      Add to Group
                    </button>
                  </>
                )}
              </div>
            )}

            {members.map((m) => {
              const isTargeted = selectedTargets.includes(m.alias)
              const isEditing = editingAlias === m.alias
              const tokStr = formatTokens((m.inputTokens || 0) + (m.outputTokens || 0))

              return (
                <div
                  key={m.id}
                  onContextMenu={(e) => {
                    e.preventDefault()
                    e.stopPropagation()
                    onContextMenu(e.clientX, e.clientY, [
                      { type: 'header', label: `@${m.alias}` },
                      { id: 'gmb-target', label: isTargeted ? 'Remove from Targets' : `Target @${m.alias}`, icon: <Users size={13} />, onSelect: () => onToggleTarget(m.alias) },
                      { id: 'gmb-edit', label: 'Edit Member', icon: <Pencil size={13} />, onSelect: () => startEdit(m) },
                      ...(m.paneUid && m.status !== 'offline'
                        ? [{ id: 'gmb-focus', label: 'Focus Member Pane', icon: <ExternalLink size={13} />, onSelect: () => onJumpMember(m) }]
                        : []),
                      { id: 'gmb-stop', label: 'Stop Dispatch', icon: <Square size={12} />, onSelect: () => onStopMember(m.alias) },
                      { id: 'gmb-compact', label: 'Compact Session', icon: <RotateCcw size={13} />, onSelect: () => onCompactMember(m.alias) },
                      { type: 'separator' },
                      { id: 'gmb-rem', label: `Remove @${m.alias}`, icon: <Trash2 size={13} />, danger: true, onSelect: () => onRemoveMember(m.alias) },
                    ])
                  }}
                  className="p-2.5 rounded-[10px] flex flex-col gap-1.5 transition-colors"
                  style={{
                    background: 'var(--surface)',
                    border: `1px solid ${isTargeted ? 'var(--accent)' : 'var(--border)'}`,
                  }}
                >
                  <div className="flex items-center justify-between gap-1.5">
                    <button
                      type="button"
                      onClick={() => onToggleTarget(m.alias)}
                      title="Click to toggle as Composer target"
                      className="flex items-center gap-2 min-w-0 text-left cursor-pointer"
                    >
                      <span
                        className="relative w-5 h-5 rounded-[6px] text-[10px] font-bold flex items-center justify-center shrink-0 uppercase text-white"
                        style={{ background: avatarColor(m.alias) }}
                      >
                        {m.alias.slice(0, 1)}
                        <span
                          className={`absolute -bottom-0.5 -right-0.5 w-2 h-2 rounded-full border border-[var(--surface)] ${m.status === 'working' ? 'dodo-pulse' : ''}`}
                          style={{ background: memberStatusColor(m.status) }}
                        />
                      </span>
                      <span className="font-mono-code font-semibold text-[11.5px] truncate" style={{ color: isTargeted ? 'var(--accent)' : 'var(--fg)' }}>
                        @{m.alias}
                      </span>
                    </button>
                    <div className="flex items-center gap-0.5 shrink-0">
                      <button
                        type="button"
                        title="Edit Member"
                        onClick={() => (isEditing ? setEditingAlias(null) : startEdit(m))}
                        className="p-1 rounded hover:bg-[var(--raised)] cursor-pointer"
                        style={{ color: isEditing ? 'var(--accent)' : 'var(--muted)' }}
                      >
                        <Pencil size={10.5} />
                      </button>
                      {m.paneUid && m.status !== 'offline' && (
                        <button
                          type="button"
                          title="Focus Member Pane"
                          onClick={() => onJumpMember(m)}
                          className="p-1 rounded hover:bg-[var(--raised)] cursor-pointer"
                          style={{ color: 'var(--muted)' }}
                        >
                          <ExternalLink size={10.5} />
                        </button>
                      )}
                      {m.status === 'offline' && (
                        <button
                          type="button"
                          title="Reopen Member Pane"
                          onClick={() => onReopenMember(m.alias)}
                          className="p-1 rounded hover:bg-[var(--raised)] cursor-pointer"
                          style={{ color: 'var(--accent)' }}
                        >
                          <RotateCcw size={10.5} />
                        </button>
                      )}
                      <button
                        type="button"
                        title="Remove Member"
                        onClick={() => onRemoveMember(m.alias)}
                        className="p-1 rounded hover:bg-[var(--raised)] cursor-pointer"
                        style={{ color: 'var(--danger)' }}
                      >
                        <Trash2 size={10.5} />
                      </button>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center gap-1 text-[10px]" style={{ color: 'var(--muted)' }}>
                    <span>{m.displayName}</span>
                    {m.effectiveModel && <span className="font-mono-code opacity-80">· {m.effectiveModel}</span>}
                    {m.worktreeMode === 'worktree' && (
                      <span className="px-1 rounded text-[9px] font-semibold" style={{ background: 'color-mix(in srgb, var(--info) 16%, transparent)', color: 'var(--info)' }}>
                        wt
                      </span>
                    )}
                    {tokStr && (
                      <span className="ml-auto font-mono-code opacity-70">{tokStr} tok</span>
                    )}
                  </div>
                  {m.role && !isEditing && (
                    <div className="text-[10.5px] italic truncate" style={{ color: 'var(--disabled)' }}>
                      {m.role}
                    </div>
                  )}

                  {isEditing && (
                    <div className="mt-1 pt-2 flex flex-col gap-1.5 text-[11px]" style={{ borderTop: '1px solid var(--border)' }}>
                      <input
                        value={editAliasVal}
                        onChange={(e) => setEditAliasVal(e.target.value)}
                        placeholder="alias"
                        className="h-6 px-2 rounded font-mono-code outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <input
                        value={editRoleVal}
                        onChange={(e) => setEditRoleVal(e.target.value)}
                        placeholder="role"
                        className="h-6 px-2 rounded outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      {m.agentId === 'codex' && (
                        <PopoverSelect
                          value={editPrivVal}
                          variant="field"
                          compact
                          ariaLabel="Edit privilege mode"
                          onChange={setEditPrivVal}
                          options={[
                            { value: 'full', label: 'codex: full' },
                            { value: 'workspace-write', label: 'codex: workspace-write' },
                            { value: 'read-only', label: 'codex: read-only' },
                            { value: 'default', label: 'codex: default' },
                          ]}
                        />
                      )}
                      <div className="flex gap-1">
                        <button
                          type="button"
                          onClick={() => {
                            void onUpdateMember({
                              alias: m.alias,
                              newAlias: editAliasVal.trim() !== m.alias ? editAliasVal.trim() : undefined,
                              role: editRoleVal.trim() || undefined,
                              clearRole: !editRoleVal.trim() && Boolean(m.role),
                              privilegeMode: m.agentId === 'codex' ? editPrivVal : undefined,
                            }).then((ok) => {
                              if (ok) setEditingAlias(null)
                            })
                          }}
                          className="flex-1 h-6 rounded font-semibold cursor-pointer"
                          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                        >
                          Save
                        </button>
                        <button
                          type="button"
                          onClick={() => setEditingAlias(null)}
                          className="h-6 px-2 rounded cursor-pointer"
                          style={{ background: 'var(--raised)', color: 'var(--muted)' }}
                        >
                          Cancel
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              )
            })}
          </>
        )}

        {tab === 'decisions' && (
          <div className="flex flex-col gap-2">
            <form
              onSubmit={(e) => {
                e.preventDefault()
                if (!decisionInput.trim()) return
                void onPinDecision(decisionInput.trim()).then((ok) => {
                  if (ok) setDecisionInput('')
                })
              }}
              className="flex flex-col gap-1.5"
            >
              <textarea
                value={decisionInput}
                onChange={(e) => setDecisionInput(e.target.value)}
                rows={2}
                placeholder="Pin an authoritative human decision..."
                className="p-2 rounded-[8px] text-[11.5px] outline-none resize-none"
                style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
              <button
                type="submit"
                disabled={!decisionInput.trim()}
                className="h-7 rounded-[7px] text-[11px] font-semibold inline-flex items-center justify-center gap-1 disabled:opacity-45 cursor-pointer"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                <Pin size={11} />
                <span>Pin Decision</span>
              </button>
            </form>

            {decisions.length === 0 ? (
              <div className="p-3 text-center text-[11.5px]" style={{ color: 'var(--muted)' }}>
                No pinned decisions yet. Pin key conclusions from any round or above.
              </div>
            ) : (
              decisions.map((d) => (
                <div
                  key={d.seq}
                  className="p-2.5 rounded-[9px] flex flex-col gap-1"
                  style={{
                    background: 'color-mix(in srgb, var(--accent) 8%, var(--surface))',
                    border: '1px solid color-mix(in srgb, var(--accent) 32%, var(--border))',
                  }}
                >
                  <div className="flex items-center justify-between text-[10px] font-mono-code">
                    <span style={{ color: 'var(--accent)', fontWeight: 600 }}>#{d.code}</span>
                    <button
                      type="button"
                      onClick={() => onCopy(d.body, 'decision')}
                      className="p-0.5 rounded hover:bg-[var(--raised)] cursor-pointer"
                      style={{ color: 'var(--muted)' }}
                    >
                      <Copy size={10} />
                    </button>
                  </div>
                  <div className="text-[11.5px] leading-snug break-words">{d.body}</div>
                </div>
              ))
            )}
          </div>
        )}

        {tab === 'policy' && policy && (
          <div className="flex flex-col gap-3 text-[11.5px]">
            <div className="flex flex-col gap-1.5">
              <span className="text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                Dispatch Mode
              </span>
              <PopoverSelect
                value={policy.dispatchMode || 'parallel'}
                variant="field"
                ariaLabel="Dispatch mode"
                onChange={(v) => void onUpdatePolicy({ dispatchMode: v })}
                options={[
                  { value: 'parallel', label: 'Parallel', description: 'Run targeted members concurrently' },
                  { value: 'sequential', label: 'Sequential', description: 'Chain members one by one' },
                  { value: 'independent', label: 'Independent', description: 'Blind isolated responses' },
                ]}
              />
            </div>

            <div className="flex flex-col gap-2 p-2.5 rounded-[9px]" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
              <div className="flex items-center justify-between gap-2">
                <span>Require @mention</span>
                <ToggleSwitch
                  ariaLabel="Require mention"
                  checked={policy.requireMention}
                  onChange={(v) => void onUpdatePolicy({ requireMention: v })}
                />
              </div>
              <div className="flex items-center justify-between gap-2">
                <span>Allow agent mentions</span>
                <ToggleSwitch
                  ariaLabel="Allow agent mentions"
                  checked={policy.allowAgentMentions}
                  onChange={(v) => void onUpdatePolicy({ allowAgentMentions: v })}
                />
              </div>
              <div className="flex items-center justify-between gap-2">
                <span>Auto agent mentions</span>
                <ToggleSwitch
                  ariaLabel="Auto agent mentions"
                  checked={Boolean(policy.autoAgentMentions)}
                  onChange={(v) => void onUpdatePolicy({ autoAgentMentions: v })}
                />
              </div>
              <div className="flex items-center justify-between gap-2">
                <span>Agent @all broadcast</span>
                <ToggleSwitch
                  ariaLabel="Allow agent broadcast"
                  checked={Boolean(policy.allowAgentBroadcast)}
                  onChange={(v) => void onUpdatePolicy({ allowAgentBroadcast: v })}
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-2">
              <label className="flex flex-col gap-1">
                <span className="text-[10px]" style={{ color: 'var(--muted)' }}>Max Agent Hops</span>
                <input
                  type="number"
                  min={0}
                  max={10}
                  value={hopsDraft}
                  onChange={(e) => setHopsDraft(e.target.value)}
                  onBlur={() => commitPolicyNumber('maxAgentHops', hopsDraft, 0, 10, policy.maxAgentHops)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') (e.currentTarget as HTMLInputElement).blur()
                  }}
                  className="h-7 px-2 rounded-[6px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
              </label>
              <label className="flex flex-col gap-1">
                <span className="text-[10px]" style={{ color: 'var(--muted)' }}>Max Parallel</span>
                <input
                  type="number"
                  min={1}
                  max={16}
                  value={parallelDraft}
                  onChange={(e) => setParallelDraft(e.target.value)}
                  onBlur={() => commitPolicyNumber('maxParallelAgents', parallelDraft, 1, 16, policy.maxParallelAgents ?? 3)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') (e.currentTarget as HTMLInputElement).blur()
                  }}
                  className="h-7 px-2 rounded-[6px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
              </label>
              <label className="flex flex-col gap-1 col-span-2">
                <span className="text-[10px]" style={{ color: 'var(--muted)' }}>Reply Timeout (seconds)</span>
                <input
                  type="number"
                  min={10}
                  max={3600}
                  value={timeoutDraft}
                  onChange={(e) => setTimeoutDraft(e.target.value)}
                  onBlur={() => commitPolicyNumber('replyTimeoutSec', timeoutDraft, 10, 3600, policy.replyTimeoutSec)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') (e.currentTarget as HTMLInputElement).blur()
                  }}
                  className="h-7 px-2 rounded-[6px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
              </label>
            </div>

            <div className="pt-2 flex flex-col gap-1.5" style={{ borderTop: '1px solid var(--border)' }}>
              <span className="text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                Room Actions
              </span>
              <button
                type="button"
                onClick={() => void onExportMarkdown()}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium flex items-center gap-1.5 hover:bg-[var(--selection)] cursor-pointer"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                <Download size={12} />
                <span>Export Markdown</span>
              </button>
              <button
                type="button"
                onClick={() => onCompactMember()}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium flex items-center gap-1.5 hover:bg-[var(--selection)] cursor-pointer"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                <RotateCcw size={12} />
                <span>Compact All Sessions</span>
              </button>
              <button
                type="button"
                onClick={() => void onToggleArchive()}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium flex items-center gap-1.5 hover:bg-[var(--selection)] cursor-pointer"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                <Archive size={12} />
                <span>{group?.archived ? 'Unarchive Group' : 'Archive Group'}</span>
              </button>
              <button
                type="button"
                onClick={() => void onClearHistory()}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium flex items-center gap-1.5 hover:bg-[color-mix(in_srgb,var(--warning)_14%,transparent)] cursor-pointer"
                style={{ background: 'var(--surface)', color: 'var(--warning)', border: '1px solid var(--border)' }}
              >
                <RotateCcw size={12} />
                <span>Clear History</span>
              </button>
              <button
                type="button"
                onClick={() => void onDeleteGroup()}
                className="h-7 px-2.5 rounded-[7px] text-[11px] font-medium flex items-center gap-1.5 hover:bg-[color-mix(in_srgb,var(--danger)_14%,transparent)] cursor-pointer"
                style={{ background: 'var(--surface)', color: 'var(--danger)', border: '1px solid color-mix(in srgb, var(--danger) 35%, var(--border))' }}
              >
                <Trash2 size={12} />
                <span>Delete Group</span>
              </button>
            </div>
          </div>
        )}
      </div>
    </aside>
  )
}
