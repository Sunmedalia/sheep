import React, { useEffect, useState } from 'react'
import { Check, Sparkles, UserPlus, Users, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type { GroupCandidateDTO, GroupPresetDTO, GroupResponseDTO } from '../../api/types'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'

export const NewGroupModal: React.FC = () => {
  const {
    newGroupModalOpen,
    setNewGroupModalOpen,
    activeProjectId,
    refreshGroups,
    openGroupInPane,
    toast,
  } = useWorkbenchStore(
    useShallow((s) => ({
      newGroupModalOpen: s.newGroupModalOpen,
      setNewGroupModalOpen: s.setNewGroupModalOpen,
      activeProjectId: s.activeProjectId,
      refreshGroups: s.refreshGroups,
      openGroupInPane: s.openGroupInPane,
      toast: s.toast,
    })),
  )

  const [presets, setPresets] = useState<GroupPresetDTO[]>([])
  const [candidates, setCandidates] = useState<GroupCandidateDTO[]>([])
  const [selectedCandKeys, setSelectedCandKeys] = useState<Set<string>>(new Set())
  const [name, setName] = useState('')
  const [topic, setTopic] = useState('')
  const [mode, setMode] = useState<'parallel' | 'sequential' | 'independent'>('parallel')
  const [preset, setPreset] = useState('')
  const [submitting, setSubmitting] = useState(false)

  useEffect(() => {
    if (!newGroupModalOpen || !activeProjectId) return
    setSelectedCandKeys(new Set())
    void Promise.all([
      callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.presets' })
        .then((res) => setPresets(res.presets || []))
        .catch(() => setPresets([])),
      callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.candidates' })
        .then((res) =>
          setCandidates((res.candidates || []).filter((c) => !c.unavailable)),
        )
        .catch(() => setCandidates([])),
    ])
  }, [newGroupModalOpen, activeProjectId])

  if (!newGroupModalOpen) return null

  const candKey = (c: GroupCandidateDTO) => `${c.kind}:${c.paneUid || c.agentId}:${c.suggestedAlias}`

  const toggleCand = (c: GroupCandidateDTO) => {
    const k = candKey(c)
    setSelectedCandKeys((prev) => {
      const next = new Set(prev)
      if (next.has(k)) next.delete(k)
      else next.add(k)
      return next
    })
  }

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeProjectId) return
    setSubmitting(true)
    try {
      const res = await callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
        op: 'group.create',
        name: name.trim() || (preset ? preset : 'review-room'),
        topic: topic.trim() || undefined,
        preset: preset || undefined,
        policyPatch: preset ? undefined : { dispatchMode: mode },
      })
      const createdId = res.group?.id
      const failedMembers: string[] = []
      if (createdId && !preset && selectedCandKeys.size > 0) {
        const chosen = candidates.filter((c) => selectedCandKeys.has(candKey(c)))
        for (const cand of chosen) {
          try {
            await callRPC(activeProjectId, 'mux.group', {
              op: 'group.add_member',
              group: createdId,
              agentId: cand.kind === 'running_pane' ? undefined : cand.agentId,
              pane: cand.kind === 'running_pane' ? cand.paneUid : undefined,
              alias: cand.suggestedAlias,
              worktreeMode: cand.kind === 'running_pane' ? undefined : 'shared',
              autoSuffixAlias: true,
            })
          } catch {
            failedMembers.push(`@${cand.suggestedAlias}`)
          }
        }
      }
      await refreshGroups()
      if (createdId) {
        await openGroupInPane(createdId)
      }
      setName('')
      setTopic('')
      setPreset('')
      setSelectedCandKeys(new Set())
      setNewGroupModalOpen(false)
      if (failedMembers.length > 0) {
        toast(`Created #${res.group?.name || name}, failed to add: ${failedMembers.join(', ')}`, 'warning')
      } else {
        toast(`Created group #${res.group?.name || name}`, 'success')
      }
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to create group', 'danger')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[4px]" onClick={() => setNewGroupModalOpen(false)} />
      <form
        onSubmit={handleCreate}
        className="dodo-glass-sheet relative w-full max-w-xl p-5 flex flex-col gap-3.5 max-h-[88vh] overflow-y-auto"
      >
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 font-semibold text-[15px]">
            <Users size={16} style={{ color: 'var(--accent)' }} />
            <span>New Agent Group</span>
          </div>
          <button
            type="button"
            onClick={() => setNewGroupModalOpen(false)}
            className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)] cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <X size={15} />
          </button>
        </div>

        {presets.length > 0 && (
          <div>
            <div className="text-[11px] font-medium mb-1.5" style={{ color: 'var(--muted)' }}>
              Template
            </div>
            <div className="grid grid-cols-2 gap-1.5 max-h-40 overflow-y-auto">
              <button
                type="button"
                onClick={() => setPreset('')}
                className="p-2.5 rounded-[var(--radius-sm)] text-left text-[11.5px] cursor-pointer"
                style={{
                  background: preset === '' ? 'var(--selection)' : 'var(--bg)',
                  border: `1px solid ${preset === '' ? 'var(--accent)' : 'var(--border)'}`,
                }}
              >
                <div className="font-semibold flex items-center justify-between gap-1">
                  <span>Custom Room</span>
                  {preset === '' && <Check size={12} style={{ color: 'var(--accent)' }} />}
                </div>
                <div className="text-[10.5px] mt-0.5" style={{ color: 'var(--muted)' }}>Pick members & dispatch mode</div>
              </button>
              {presets.map((pr) => (
                <button
                  key={pr.id}
                  type="button"
                  onClick={() => {
                    setPreset(pr.id)
                    if (!name) setName(pr.id)
                  }}
                  className="p-2.5 rounded-[var(--radius-sm)] text-left text-[11.5px] cursor-pointer flex flex-col gap-1"
                  style={{
                    background: preset === pr.id ? 'var(--selection)' : 'var(--bg)',
                    border: `1px solid ${preset === pr.id ? 'var(--accent)' : 'var(--border)'}`,
                  }}
                >
                  <div className="font-semibold flex items-center justify-between gap-1">
                    <span className="flex items-center gap-1 truncate">
                      <Sparkles size={11} style={{ color: 'var(--accent)' }} className="shrink-0" />
                      <span className="truncate">{pr.label || pr.name || pr.id}</span>
                    </span>
                    {preset === pr.id && <Check size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />}
                  </div>
                  <div className="text-[10.5px] truncate" style={{ color: 'var(--muted)' }}>
                    {pr.description || pr.topic || pr.mode || pr.dispatchMode || 'preset'}
                  </div>
                  {(pr.members || []).length > 0 && (
                    <div className="flex flex-wrap gap-1 pt-0.5">
                      {(pr.members || []).slice(0, 4).map((m, idx) => (
                        <span
                          key={idx}
                          className="px-1.5 py-0.2 rounded-full text-[9.5px] font-mono-code"
                          style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                        >
                          @{m.alias || m.agentId || m.agent}
                        </span>
                      ))}
                    </div>
                  )}
                </button>
              ))}
            </div>
          </div>
        )}

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div>
            <label className="block text-[11.5px] font-medium mb-1" style={{ color: 'var(--muted)' }}>Group Name</label>
            <input
              autoFocus
              value={name}
              onChange={(e) => setName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && isIMEComposing(e)) e.preventDefault()
              }}
              placeholder="arch-review"
              className="w-full h-9 px-3 rounded-[var(--radius-sm)] font-mono-code text-[12.5px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
          </div>

          <div>
            <label className="block text-[11.5px] font-medium mb-1" style={{ color: 'var(--muted)' }}>Topic (optional)</label>
            <input
              value={topic}
              onChange={(e) => setTopic(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && isIMEComposing(e)) e.preventDefault()
              }}
              placeholder="Review auth refactor & edge cases"
              className="w-full h-9 px-3 rounded-[var(--radius-sm)] text-[12.5px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
          </div>
        </div>

        {!preset && (
          <>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[12px]" style={{ color: 'var(--muted)' }}>Default Dispatch Mode</span>
              <div className="dodo-segmented">
                {(['parallel', 'sequential', 'independent'] as const).map((m) => (
                  <button
                    key={m}
                    type="button"
                    onClick={() => setMode(m)}
                    className={`dodo-segmented-item capitalize cursor-pointer ${mode === m ? 'dodo-segmented-active' : ''}`}
                  >
                    {m}
                  </button>
                ))}
              </div>
            </div>

            {candidates.length > 0 && (
              <div>
                <div className="flex items-center justify-between mb-1.5">
                  <span className="text-[11px] font-medium inline-flex items-center gap-1" style={{ color: 'var(--muted)' }}>
                    <UserPlus size={11} />
                    <span>Initial Members ({selectedCandKeys.size} selected)</span>
                  </span>
                </div>
                <div className="grid grid-cols-2 gap-1.5 max-h-36 overflow-y-auto pr-0.5">
                  {candidates.map((cand) => {
                    const k = candKey(cand)
                    const active = selectedCandKeys.has(k)
                    return (
                      <button
                        key={k}
                        type="button"
                        onClick={() => toggleCand(cand)}
                        className="px-2.5 py-1.5 rounded-[var(--radius-sm)] text-left flex items-center justify-between gap-2 text-[11px] cursor-pointer"
                        style={{
                          background: active ? 'var(--selection)' : 'var(--bg)',
                          border: `1px solid ${active ? 'var(--accent)' : 'var(--border)'}`,
                        }}
                      >
                        <div className="min-w-0">
                          <div className="font-medium truncate">{cand.displayName}</div>
                          <div className="text-[10px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                            @{cand.suggestedAlias} · {cand.kind === 'running_pane' ? 'pane' : cand.kind}
                          </div>
                        </div>
                        {active && <Check size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />}
                      </button>
                    )
                  })}
                </div>
              </div>
            )}
          </>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onClick={() => setNewGroupModalOpen(false)}
            className="h-8 px-3 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)] cursor-pointer"
            style={{ border: '1px solid var(--border)' }}
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submitting}
            className="h-8 px-4 rounded-[var(--radius-sm)] text-[12px] font-semibold cursor-pointer"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)', opacity: submitting ? 0.65 : 1 }}
          >
            {submitting
              ? 'Creating...'
              : !preset && selectedCandKeys.size > 0
                ? `Create Group (${selectedCandKeys.size})`
                : 'Create Group'}
          </button>
        </div>
      </form>
    </div>
  )
}
