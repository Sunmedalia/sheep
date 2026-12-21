import React, { useEffect, useState } from 'react'
import { Check, Sparkles, Users, X } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type { GroupPresetDTO, GroupResponseDTO } from '../../api/types'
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
  const [name, setName] = useState('')
  const [topic, setTopic] = useState('')
  const [mode, setMode] = useState<'parallel' | 'sequential' | 'independent'>('parallel')
  const [preset, setPreset] = useState('')
  const [submitting, setSubmitting] = useState(false)

  useEffect(() => {
    if (!newGroupModalOpen || !activeProjectId) return
    void callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.presets' })
      .then((res) => setPresets(res.presets || []))
      .catch(() => setPresets([]))
  }, [newGroupModalOpen, activeProjectId])

  if (!newGroupModalOpen) return null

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
      await refreshGroups()
      if (res.group?.id) {
        await openGroupInPane(res.group.id)
      }
      setName('')
      setTopic('')
      setPreset('')
      setNewGroupModalOpen(false)
      toast(`Created group #${res.group?.name || name}`, 'success')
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
        className="dodo-glass-sheet relative w-full max-w-lg p-5 flex flex-col gap-3"
      >
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 font-semibold text-[15px]">
            <Users size={16} style={{ color: 'var(--accent)' }} />
            <span>New Agent Group</span>
          </div>
          <button
            type="button"
            onClick={() => setNewGroupModalOpen(false)}
            className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <X size={15} />
          </button>
        </div>

        {presets.length > 0 && (
          <div>
            <div className="text-[11px] font-medium mb-1.5" style={{ color: 'var(--muted)' }}>
              Preset (optional)
            </div>
            <div className="grid grid-cols-2 gap-1.5 max-h-36 overflow-y-auto">
              <button
                type="button"
                onClick={() => setPreset('')}
                className="p-2 rounded-[var(--radius-sm)] text-left text-[11.5px]"
                style={{
                  background: preset === '' ? 'var(--selection)' : 'var(--bg)',
                  border: `1px solid ${preset === '' ? 'var(--accent)' : 'var(--border)'}`,
                }}
              >
                <div className="font-semibold flex items-center justify-between gap-1">
                  <span>Blank Group</span>
                  {preset === '' && <Check size={12} style={{ color: 'var(--accent)' }} />}
                </div>
                <div className="text-[10.5px]" style={{ color: 'var(--muted)' }}>Add members manually</div>
              </button>
              {presets.map((pr) => (
                <button
                  key={pr.id}
                  type="button"
                  onClick={() => {
                    setPreset(pr.id)
                    if (!name) setName(pr.id)
                  }}
                  className="p-2 rounded-[var(--radius-sm)] text-left text-[11.5px]"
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
                </button>
              ))}
            </div>
          </div>
        )}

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
            className="w-full h-9 px-3 rounded-[var(--radius-sm)] font-mono-code text-[13px] outline-none"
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

        {!preset && (
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12px]" style={{ color: 'var(--muted)' }}>Default Dispatch Mode</span>
            <div className="flex gap-1">
              {(['parallel', 'sequential', 'independent'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => setMode(m)}
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11.5px] capitalize font-medium"
                  style={{
                    background: mode === m ? 'var(--accent)' : 'var(--raised)',
                    color: mode === m ? 'var(--on-accent)' : 'var(--fg)',
                  }}
                >
                  {m}
                </button>
              ))}
            </div>
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onClick={() => setNewGroupModalOpen(false)}
            className="h-8 px-3 rounded-[var(--radius-sm)] text-[12px] hover:bg-[var(--raised)]"
            style={{ border: '1px solid var(--border)' }}
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submitting}
            className="h-8 px-4 rounded-[var(--radius-sm)] text-[12px] font-semibold"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)', opacity: submitting ? 0.65 : 1 }}
          >
            {submitting ? 'Creating...' : 'Create Group'}
          </button>
        </div>
      </form>
    </div>
  )
}
