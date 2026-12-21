import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Columns2,
  Loader2,
  PauseCircle,
  Pin,
  Play,
  Plus,
  Rows2,
  Search,
  Square,
  UserPlus,
  Users,
} from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { callRPC } from '../../api/client'
import type {
  GroupCandidateDTO,
  GroupDispatchDTO,
  GroupDTO,
  GroupMemberDTO,
  GroupMessageDTO,
  GroupPolicyDTO,
  GroupResponseDTO,
  GUIPaneInfo,
} from '../../api/types'
import { useWorkbenchStore, type GroupComposerMode } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { EmptyState } from '../shared/EmptyState'
import { PopoverSelect, type PopoverOption } from '../shared/PopoverSelect'
import { ResizableSplit } from '../shared/ResizableSplit'
import { GroupComposer } from './group/GroupComposer'
import { GroupInspector, type InspectorTab } from './group/GroupInspector'
import { GroupRoundCard } from './group/GroupRoundCard'
import {
  buildGroupRounds,
  parseSlashShortcut,
  prependMentionsIfNeeded,
} from './group/groupUtils'

export const GroupPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    groupList,
    groupRevision,
    refreshGroups,
    setNewGroupModalOpen,
    setPermissionDrawerOpen,
    openFileInPane,
    focusPane,
    pendingCitation,
    clearCitation,
    openContextMenu,
    requestConfirm,
    toast,
    setGroupDraft,
    clearGroupDraft,
  } = useWorkbenchStore(
    useShallow((s) => ({
      activeProjectId: s.activeProjectId,
      groupList: s.groupList,
      groupRevision: s.groupRevision,
      refreshGroups: s.refreshGroups,
      setNewGroupModalOpen: s.setNewGroupModalOpen,
      setPermissionDrawerOpen: s.setPermissionDrawerOpen,
      openFileInPane: s.openFileInPane,
      focusPane: s.focusPane,
      pendingCitation: s.pendingCitation,
      clearCitation: s.clearCitation,
      openContextMenu: s.openContextMenu,
      requestConfirm: s.requestConfirm,
      toast: s.toast,
      setGroupDraft: s.setGroupDraft,
      clearGroupDraft: s.clearGroupDraft,
    })),
  )

  const [selectedGroupId, setSelectedGroupId] = useState(pane.groupId || '')
  const [group, setGroup] = useState<GroupDTO | null>(null)
  const [members, setMembers] = useState<GroupMemberDTO[]>([])
  const [messages, setMessages] = useState<GroupMessageDTO[]>([])
  const [decisions, setDecisions] = useState<GroupMessageDTO[]>([])
  const [dispatches, setDispatches] = useState<GroupDispatchDTO[]>([])
  const [hasMore, setHasMore] = useState(false)
  const [candidates, setCandidates] = useState<GroupCandidateDTO[]>([])

  const [globalLayout, setGlobalLayout] = useState<'stack' | 'matrix'>('stack')
  const [inspectorOpen, setInspectorOpen] = useState(true)
  const [inspectorTab, setInspectorTab] = useState<InspectorTab>('members')

  const [editingTopic, setEditingTopic] = useState(false)
  const [topicDraft, setTopicDraft] = useState('')

  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [searchResults, setSearchResults] = useState<GroupMessageDTO[] | null>(null)

  const [hydratedGroupId, setHydratedGroupId] = useState<string>('')
  const [draft, setDraft] = useState('')
  const [replyToCode, setReplyToCode] = useState<string | null>(null)
  const [composerMode, setComposerMode] = useState<GroupComposerMode>('ask')
  const [selectedTargets, setSelectedTargets] = useState<string[]>([])
  const [sending, setSending] = useState(false)
  const loadSeqRef = useRef(0)
  const scrollRef = useRef<HTMLDivElement>(null)
  const textareaRef = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    if (!selectedGroupId) return
    const next = useWorkbenchStore.getState().groupDrafts[selectedGroupId]
    setDraft(next?.draft ?? '')
    setReplyToCode(next?.replyToCode ?? null)
    setComposerMode(next?.mode ?? 'ask')
    setSelectedTargets(next?.targets ?? [])
    setHydratedGroupId(selectedGroupId)
  }, [selectedGroupId])

  useEffect(() => {
    if (!selectedGroupId || hydratedGroupId !== selectedGroupId) return
    if (!draft && !replyToCode && composerMode === 'ask' && selectedTargets.length === 0) {
      clearGroupDraft(selectedGroupId)
    } else {
      setGroupDraft(selectedGroupId, {
        draft,
        replyToCode,
        mode: composerMode,
        targets: selectedTargets,
      })
    }
  }, [selectedGroupId, hydratedGroupId, draft, replyToCode, composerMode, selectedTargets, setGroupDraft, clearGroupDraft])

  useEffect(() => {
    if (pane.groupId) setSelectedGroupId(pane.groupId)
  }, [pane.groupId])

  useEffect(() => {
    void refreshGroups()
  }, [refreshGroups])

  useEffect(() => {
    if (!selectedGroupId && groupList.length > 0) {
      const firstActive = groupList.find((g) => !g.archived) || groupList[0]
      if (firstActive) setSelectedGroupId(firstActive.id)
    }
  }, [selectedGroupId, groupList])

  useEffect(() => {
    if (pendingCitation && pendingCitation.targetKind === 'group') {
      setDraft((prev) => (prev ? `${prev} ${pendingCitation.text} ` : `${pendingCitation.text} `))
      clearCitation()
      textareaRef.current?.focus()
    }
  }, [pendingCitation, clearCitation])

  const loadGroupState = useCallback(
    async (gId: string) => {
      if (!activeProjectId || !gId) return
      const seq = ++loadSeqRef.current
      try {
        const [showRes, histRes, decRes] = await Promise.all([
          callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.show', group: gId }),
          callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.history', group: gId, limit: 80 }),
          callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.decisions', group: gId, limit: 30 }),
        ])
        if (seq !== loadSeqRef.current) return
        setGroup(showRes.group || null)
        setMembers(showRes.members || [])
        setDispatches(showRes.dispatches || [])
        setMessages(histRes.messages || [])
        setHasMore(Boolean(histRes.hasMore))
        setDecisions(decRes.messages || [])
      } catch {
        // group may have been deleted
      }
    },
    [activeProjectId],
  )

  useEffect(() => {
    if (!selectedGroupId) return
    const timer = window.setTimeout(() => {
      void loadGroupState(selectedGroupId)
    }, 60)
    return () => window.clearTimeout(timer)
  }, [selectedGroupId, groupRevision, loadGroupState])

  useEffect(() => {
    if (!selectedGroupId || dispatches.length === 0) return
    const id = window.setInterval(() => {
      void loadGroupState(selectedGroupId)
    }, 2500)
    return () => window.clearInterval(id)
  }, [selectedGroupId, dispatches.length, loadGroupState])

  const loadCandidates = useCallback(async () => {
    if (!activeProjectId || !selectedGroupId) return
    try {
      const res = await callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
        op: 'group.candidates',
        group: selectedGroupId,
      })
      setCandidates((res.candidates || []).filter((c) => !c.unavailable && !c.alreadyInGroup))
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load candidates', 'danger')
    }
  }, [activeProjectId, selectedGroupId, toast])

  const scrollToBottom = () => {
    window.setTimeout(() => {
      if (scrollRef.current) scrollRef.current.scrollTop = scrollRef.current.scrollHeight
    }, 60)
  }

  const copyText = (text: string, label?: string) => {
    void navigator.clipboard?.writeText(text)
    toast(label ? `Copied ${label}` : 'Copied', 'success')
  }

  const loadOlder = async () => {
    if (!activeProjectId || !selectedGroupId || messages.length === 0) return
    const oldest = messages[0].groupSeq
    try {
      const res = await callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
        op: 'group.history',
        group: selectedGroupId,
        beforeSeq: oldest,
        limit: 80,
      })
      const older = res.messages || []
      setMessages((prev) => [...older, ...prev])
      setHasMore(Boolean(res.hasMore))
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load history', 'danger')
    }
  }

  const handleSearch = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeProjectId || !selectedGroupId || !searchQuery.trim()) {
      setSearchResults(null)
      return
    }
    try {
      const res = await callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
        op: 'group.search',
        group: selectedGroupId,
        query: searchQuery.trim(),
        limit: 50,
      })
      setSearchResults(res.messages || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Search failed', 'danger')
    }
  }

  const pinDecision = async (text: string, roundCode?: string): Promise<boolean> => {
    if (!activeProjectId || !selectedGroupId || !text.trim()) return false
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.decision',
        group: selectedGroupId,
        round: roundCode || undefined,
        body: text.trim(),
      })
      await loadGroupState(selectedGroupId)
      toast('Pinned decision', 'success')
      return true
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to pin decision', 'danger')
      return false
    }
  }

  const stopDispatches = async (alias?: string) => {
    if (!activeProjectId || !selectedGroupId) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.stop',
        group: selectedGroupId,
        alias: alias || undefined,
      })
      await loadGroupState(selectedGroupId)
      toast(alias ? `Stopped @${alias}` : 'Stopped active dispatches', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Stop failed', 'danger')
    }
  }

  const compactMembers = async (alias?: string) => {
    if (!activeProjectId || !selectedGroupId) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.compact',
        group: selectedGroupId,
        alias: alias || undefined,
      })
      toast(alias ? `Compacted @${alias}` : 'Compacted member sessions', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Compact failed', 'danger')
    }
  }

  const runComposerSubmit = async (opts: {
    mode: GroupComposerMode
    body: string
    targets: string[]
    chair?: string
    anonymous?: boolean
    summarizer?: string
  }) => {
    if (!activeProjectId || !selectedGroupId) return
    setSending(true)
    try {
      if (opts.mode === 'ask' && opts.body.trim().startsWith('/')) {
        const parsed = parseSlashShortcut(opts.body)
        if (parsed.op === 'invalid') {
          toast(parsed.error || 'Invalid command syntax', 'warning')
          return
        }
        if (parsed.op === 'decision' && parsed.body) {
          const ok = await pinDecision(parsed.body)
          if (!ok) return
        } else if (parsed.op === 'stop') {
          await stopDispatches(parsed.alias)
        } else if (parsed.op === 'clear') {
          const cleared = await handleClearHistory()
          if (!cleared) return
        } else if (parsed.op === 'compact') {
          await compactMembers(parsed.alias)
        } else if (parsed.op === 'discuss' && parsed.body) {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.send',
            group: selectedGroupId,
            body: parsed.body,
            discuss: true,
            replyTo: replyToCode || undefined,
          })
        } else if (parsed.op === 'critique') {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.critique',
            group: selectedGroupId,
            targets: parsed.targets,
          })
        } else if (parsed.op === 'council' && parsed.body) {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.council',
            group: selectedGroupId,
            reviewers: parsed.reviewers,
            chair: parsed.chair,
            body: parsed.body,
          })
        } else if (parsed.op === 'summarize') {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.summarize',
            group: selectedGroupId,
            alias: parsed.alias,
          })
        } else if (parsed.body) {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.send',
            group: selectedGroupId,
            body: parsed.body,
            replyTo: replyToCode || undefined,
          })
        }
      } else if (opts.mode === 'discuss') {
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.send',
          group: selectedGroupId,
          body: opts.body.trim(),
          discuss: true,
          replyTo: replyToCode || undefined,
        })
      } else if (opts.mode === 'council') {
        const reviewers = opts.targets.filter((t) => t !== 'all')
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.council',
          group: selectedGroupId,
          reviewers: reviewers.length > 0 ? reviewers : undefined,
          chair: opts.chair || undefined,
          anonymous: opts.anonymous ?? true,
          body: opts.body.trim(),
        })
      } else if (opts.mode === 'critique') {
        const targets = opts.targets.filter((t) => t !== 'all')
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.critique',
          group: selectedGroupId,
          targets: targets.length > 0 ? targets : undefined,
          anonymous: opts.anonymous ?? true,
        })
      } else if (opts.mode === 'summarize') {
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.summarize',
          group: selectedGroupId,
          alias: opts.summarizer || undefined,
        })
      } else {
        const finalBody = prependMentionsIfNeeded(opts.body, opts.targets)
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.send',
          group: selectedGroupId,
          body: finalBody,
          replyTo: replyToCode || undefined,
        })
      }

      setDraft('')
      setReplyToCode(null)
      clearGroupDraft(selectedGroupId)
      await loadGroupState(selectedGroupId)
      scrollToBottom()
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Group command failed', 'danger')
    } finally {
      setSending(false)
    }
  }

  const handleSaveTopic = async () => {
    setEditingTopic(false)
    if (!activeProjectId || !selectedGroupId) return
    const next = topicDraft.trim()
    if (next === (group?.topic || '')) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.topic',
        group: selectedGroupId,
        topic: next,
      })
      await Promise.all([refreshGroups(), loadGroupState(selectedGroupId)])
      toast('Updated topic', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to update topic', 'danger')
    }
  }

  const handleUpdatePolicy = async (patch: Partial<GroupPolicyDTO>) => {
    if (!activeProjectId || !selectedGroupId) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.policy',
        group: selectedGroupId,
        policyPatch: patch,
      })
      await Promise.all([refreshGroups(), loadGroupState(selectedGroupId)])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Policy update failed', 'danger')
    }
  }

  const handleClearHistory = async (): Promise<boolean> => {
    if (!activeProjectId || !selectedGroupId) return false
    const ok = await requestConfirm({
      title: `Clear history in #${group?.name || 'group'}?`,
      description: 'All messages will be cleared and member sessions will be reset.',
      confirmLabel: 'Clear History',
      tone: 'warning',
    })
    if (!ok) return false
    try {
      await callRPC(activeProjectId, 'mux.group', { op: 'group.clear', group: selectedGroupId })
      await loadGroupState(selectedGroupId)
      toast('Cleared group history & reset panes', 'info')
      return true
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to clear history', 'danger')
      return false
    }
  }

  const handleExportMarkdown = async () => {
    if (!activeProjectId || !selectedGroupId) return
    try {
      const res = await callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
        op: 'group.export',
        group: selectedGroupId,
      })
      const md = res.markdown || ''
      if (!md) {
        toast('Nothing to export', 'info')
        return
      }
      if (!navigator.clipboard?.writeText) {
        toast('Clipboard API unavailable', 'warning')
        return
      }
      await navigator.clipboard.writeText(md)
      toast('Exported group transcript to clipboard', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Export failed', 'danger')
    }
  }

  const handleToggleArchive = async () => {
    if (!activeProjectId || !selectedGroupId || !group) return
    const op = group.archived ? 'group.unarchive' : 'group.archive'
    try {
      await callRPC(activeProjectId, 'mux.group', { op, group: selectedGroupId })
      await Promise.all([refreshGroups(), loadGroupState(selectedGroupId)])
      toast(group.archived ? 'Unarchived group' : 'Archived group', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Archive toggle failed', 'danger')
    }
  }

  const handleDeleteGroup = async () => {
    if (!activeProjectId || !selectedGroupId || !group) return
    const ok = await requestConfirm({
      title: `Delete group #${group.name}?`,
      description: 'This permanently deletes the room history and stops active dispatches.',
      confirmLabel: 'Delete Group',
      tone: 'danger',
    })
    if (!ok) return
    try {
      const deletedId = selectedGroupId
      await callRPC(activeProjectId, 'mux.group', { op: 'group.delete', group: deletedId })
      clearGroupDraft(deletedId)
      void callRPC(activeProjectId, 'gui.group.set_pane', { target: pane.uid, groupId: '' }).catch(() => {})
      await refreshGroups()
      setSelectedGroupId('')
      setGroup(null)
      setMembers([])
      setMessages([])
      setDecisions([])
      setDispatches([])
      toast(`Deleted #${group.name}`, 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Delete failed', 'danger')
    }
  }

  const handleContinueLoop = async () => {
    if (!activeProjectId || !selectedGroupId) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.continue',
        group: selectedGroupId,
        extraHops: 3,
      })
      await loadGroupState(selectedGroupId)
      toast('Continued round (+3 hops)', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Continue failed', 'danger')
    }
  }

  const switchGroup = (nextId: string) => {
    setSelectedGroupId(nextId)
    setSearchResults(null)
    setSearchQuery('')
    if (activeProjectId && nextId) {
      void callRPC(activeProjectId, 'gui.group.set_pane', {
        target: pane.uid,
        groupId: nextId,
      }).catch(() => {})
    }
  }

  const toggleTargetChip = (alias: string) => {
    setSelectedTargets((prev) => {
      if (prev.includes(alias)) return prev.filter((t) => t !== alias)
      return [...prev.filter((t) => t !== 'all'), alias]
    })
  }

  const visibleMessages = searchResults ?? messages
  const rounds = useMemo(() => buildGroupRounds(visibleMessages, dispatches), [visibleMessages, dispatches])
  const membersByAlias = useMemo(() => {
    const map = new Map<string, GroupMemberDTO>()
    for (const m of members) map.set(m.alias, m)
    return map
  }, [members])

  const groupOptions: PopoverOption[] = useMemo(
    () =>
      groupList.map((g) => ({
        value: g.id,
        label: `#${g.name}`,
        description: g.topic || g.policy?.dispatchMode || undefined,
        badge: g.archived ? 'archived' : g.memberCount ? `${g.memberCount}` : undefined,
      })),
    [groupList],
  )

  if (groupList.length === 0 && !selectedGroupId) {
    return (
      <div className="w-full h-full flex items-center justify-center p-6" style={{ background: 'var(--surface)' }}>
        <EmptyState
          icon={<Users size={24} />}
          title="Multi-Agent Groups & Council"
          description="Orchestrate native Sheep, Claude Code, Codex, and Gemini CLI in parallel rounds, peer critiques, or blind council reviews."
          actions={[
            {
              label: 'Create Group',
              icon: <Plus size={14} />,
              onClick: () => setNewGroupModalOpen(true),
            },
          ]}
        />
      </div>
    )
  }

  const loopGuard = group?.loopGuard

  const centerEl = (
    <div className="flex-1 min-w-0 flex flex-col min-h-0 h-full" style={{ background: 'var(--surface)' }}>
      {/* LoopGuard Paused Banner */}
      {loopGuard?.paused && (
        <div
          data-testid="loop-guard-banner"
          className="px-3 py-2 flex flex-wrap items-center justify-between gap-2 shrink-0 text-[11.5px]"
          style={{
            background: 'color-mix(in srgb, var(--warning) 14%, var(--surface))',
            borderBottom: '1px solid color-mix(in srgb, var(--warning) 45%, var(--border))',
            color: 'var(--warning)',
          }}
        >
          <div className="flex items-center gap-2 min-w-0">
            <PauseCircle size={14} className="shrink-0" />
            <span className="font-semibold">Loop Guard Paused</span>
            <span className="truncate opacity-90" style={{ color: 'var(--fg)' }}>
              {loopGuard.pauseReason || `Reached ${loopGuard.consecutiveHops} consecutive agent hops`}
              {loopGuard.pending?.length
                ? ` · Pending: ${loopGuard.pending.flatMap((p) => p.targetAliases || []).map((a) => `@${a}`).join(', ')}`
                : ''}
            </span>
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            <button
              type="button"
              onClick={() => void handleContinueLoop()}
              className="h-6 px-2.5 rounded-full text-[10.5px] font-semibold inline-flex items-center gap-1 cursor-pointer"
              style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
            >
              <Play size={10} />
              <span>Continue (+3 hops)</span>
            </button>
            <button
              type="button"
              onClick={() => void stopDispatches()}
              className="h-6 px-2 rounded-full text-[10.5px] font-semibold cursor-pointer"
              style={{ background: 'var(--bg)', color: 'var(--danger)', border: '1px solid var(--border)' }}
            >
              Stop
            </button>
          </div>
        </div>
      )}

      {/* Search bar */}
      {searchOpen && (
        <form
          onSubmit={handleSearch}
          className="px-3 py-1.5 flex items-center gap-1.5 shrink-0"
          style={{ background: 'var(--raised)', borderBottom: '1px solid var(--border)' }}
        >
          <Search size={12} style={{ color: 'var(--muted)' }} />
          <input
            autoFocus
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder="Search messages in this group..."
            className="flex-1 bg-transparent outline-none text-[12px]"
            style={{ color: 'var(--fg)' }}
          />
          <button
            type="submit"
            className="h-6 px-2.5 rounded-[6px] text-[11px] font-medium cursor-pointer"
            style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
          >
            Find
          </button>
          {searchResults !== null && (
            <button
              type="button"
              onClick={() => {
                setSearchResults(null)
                setSearchQuery('')
              }}
              className="text-[11px] px-1 cursor-pointer"
              style={{ color: 'var(--muted)' }}
            >
              Clear
            </button>
          )}
        </form>
      )}

      {/* Rounds Stream */}
      <div ref={scrollRef} className="flex-1 min-h-0 overflow-y-auto px-3.5 py-3 flex flex-col gap-3">
        {hasMore && !searchResults && (
          <button
            type="button"
            onClick={() => void loadOlder()}
            className="mx-auto px-3 py-1 rounded-full text-[11px] hover:bg-[var(--raised)] cursor-pointer"
            style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
          >
            Load earlier messages
          </button>
        )}

        {rounds.length === 0 ? (
          <div className="m-auto w-full max-w-md">
            <EmptyState
              icon={members.length === 0 ? <UserPlus size={20} /> : <Users size={20} />}
              title={searchResults !== null ? 'No matching messages' : members.length === 0 ? 'Add agents to start collaborating' : `Ready in #${group?.name || 'group'}`}
              description={
                searchResults !== null
                  ? 'Try another search term or clear the filter.'
                  : members.length === 0
                    ? 'Add native Sheep or running CLI panes from the Members inspector on the right.'
                    : 'Choose Ask, Discuss, or Council below and pick member target chips to kick off Round 1.'
              }
              actions={
                searchResults !== null
                  ? [{ label: 'Clear Search', variant: 'secondary', onClick: () => { setSearchResults(null); setSearchQuery('') } }]
                  : members.length === 0
                    ? [{ label: 'Open Members', icon: <UserPlus size={13} />, onClick: () => { setInspectorOpen(true); setInspectorTab('members') } }]
                    : [
                        { label: 'Start Blind Council', onClick: () => { setComposerMode('council'); textareaRef.current?.focus() } },
                        { label: 'Open Discussion', variant: 'secondary', onClick: () => { setComposerMode('discuss'); textareaRef.current?.focus() } },
                      ]
              }
            />
          </div>
        ) : (
          rounds.map((round) => (
            <GroupRoundCard
              key={round.roundSeq}
              round={round}
              globalLayout={globalLayout}
              membersByAlias={membersByAlias}
              onOpenFile={(path, line) => void openFileInPane(path, line)}
              onReply={(code) => {
                setReplyToCode(code)
                textareaRef.current?.focus()
              }}
              onPinDecision={(text, roundCode) => void pinDecision(text, roundCode)}
              onCritiqueRound={(roundCode) => {
                if (!activeProjectId || !selectedGroupId) return
                void callRPC(activeProjectId, 'mux.group', {
                  op: 'group.critique',
                  group: selectedGroupId,
                  round: roundCode,
                  anonymous: true,
                })
                  .then(() => loadGroupState(selectedGroupId))
                  .catch((err) => toast(err instanceof Error ? err.message : 'Critique failed', 'danger'))
              }}
              onSummarizeRound={(roundCode) => {
                if (!activeProjectId || !selectedGroupId) return
                void callRPC(activeProjectId, 'mux.group', {
                  op: 'group.summarize',
                  group: selectedGroupId,
                  round: roundCode,
                })
                  .then(() => loadGroupState(selectedGroupId))
                  .catch((err) => toast(err instanceof Error ? err.message : 'Summarize failed', 'danger'))
              }}
              onStopMember={(alias) => void stopDispatches(alias)}
              onJumpMember={(member) => {
                if (member.paneUid) void focusPane(member.paneUid)
              }}
              onOpenApprovals={() => setPermissionDrawerOpen(true)}
              onCopy={copyText}
              onContextMenu={openContextMenu}
            />
          ))
        )}
      </div>

      {/* Visual Intent Composer */}
      <GroupComposer
        projectId={activeProjectId}
        workspaceId={pane.workspaceId}
        members={members}
        requireMention={Boolean(group?.policy?.requireMention)}
        mode={composerMode}
        onChangeMode={setComposerMode}
        selectedTargets={selectedTargets}
        onChangeTargets={setSelectedTargets}
        draft={draft}
        setDraft={setDraft}
        replyToCode={replyToCode}
        onClearReply={() => setReplyToCode(null)}
        sending={sending}
        textareaRef={textareaRef}
        onSubmit={runComposerSubmit}
      />
    </div>
  )

  const inspectorEl = (
    <GroupInspector
      group={group}
      tab={inspectorTab}
      onChangeTab={setInspectorTab}
      members={members}
      decisions={decisions}
      candidates={candidates}
      selectedTargets={selectedTargets}
      onToggleTarget={toggleTargetChip}
      onLoadCandidates={loadCandidates}
      onAddMember={async ({ cand, alias, role, worktreeMode, privilegeMode }) => {
        if (!activeProjectId || !selectedGroupId) return false
        try {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.add_member',
            group: selectedGroupId,
            agentId: cand.kind === 'running_pane' ? undefined : cand.agentId,
            pane: cand.kind === 'running_pane' ? cand.paneUid : undefined,
            alias,
            role: role || undefined,
            worktreeMode: cand.kind === 'running_pane' ? undefined : worktreeMode,
            privilegeMode: cand.agentId === 'codex' && cand.kind !== 'running_pane' ? privilegeMode : undefined,
            autoSuffixAlias: true,
          })
          await loadGroupState(selectedGroupId)
          toast(`Added @${alias}`, 'success')
          return true
        } catch (err) {
          toast(err instanceof Error ? err.message : 'Failed to add member', 'danger')
          return false
        }
      }}
      onUpdateMember={async (req) => {
        if (!activeProjectId || !selectedGroupId) return false
        try {
          await callRPC(activeProjectId, 'mux.group', {
            op: 'group.update_member',
            group: selectedGroupId,
            ...req,
          })
          await loadGroupState(selectedGroupId)
          toast(`Updated @${req.newAlias || req.alias}`, 'success')
          return true
        } catch (err) {
          toast(err instanceof Error ? err.message : 'Failed to update member', 'danger')
          return false
        }
      }}
      onRemoveMember={(alias) => {
        void requestConfirm({
          title: `Remove @${alias} from group?`,
          confirmLabel: 'Remove',
          tone: 'danger',
        }).then((ok) => {
          if (!ok || !activeProjectId || !selectedGroupId) return
          void callRPC(activeProjectId, 'mux.group', {
            op: 'group.remove_member',
            group: selectedGroupId,
            alias,
          })
            .then(() => loadGroupState(selectedGroupId))
            .catch((err) => toast(err instanceof Error ? err.message : 'Remove failed', 'danger'))
        })
      }}
      onReopenMember={(alias) => {
        if (!activeProjectId || !selectedGroupId) return
        void callRPC(activeProjectId, 'mux.group', {
          op: 'group.reopen_member',
          group: selectedGroupId,
          alias,
        })
          .then(() => loadGroupState(selectedGroupId))
          .catch((err) => toast(err instanceof Error ? err.message : 'Reopen failed', 'danger'))
      }}
      onJumpMember={(member) => {
        if (member.paneUid) void focusPane(member.paneUid)
      }}
      onStopMember={(alias) => void stopDispatches(alias)}
      onCompactMember={(alias) => void compactMembers(alias)}
      onPinDecision={(body) => pinDecision(body)}
      onUpdatePolicy={handleUpdatePolicy}
      onExportMarkdown={handleExportMarkdown}
      onClearHistory={async () => {
        await handleClearHistory()
      }}
      onToggleArchive={handleToggleArchive}
      onDeleteGroup={handleDeleteGroup}
      onCopy={copyText}
      onContextMenu={openContextMenu}
    />
  )

  return (
    <div className="flex flex-col w-full h-full min-w-0 min-h-0" style={{ background: 'transparent' }}>
      {/* Studio Room Header */}
      <div
        className="h-10 px-2.5 flex items-center justify-between gap-2 shrink-0 select-none"
        style={{ background: 'var(--raised)', borderBottom: '1px solid var(--border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0 flex-1">
          <PopoverSelect
            value={selectedGroupId}
            options={groupOptions}
            onChange={switchGroup}
            compact
            maxWidth={180}
            ariaLabel="Switch group"
            placeholder="Select group"
            icon={<Users size={11.5} style={{ color: 'var(--accent)' }} />}
          />

          <button
            type="button"
            onClick={() => setNewGroupModalOpen(true)}
            title="New Group"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--selection)] shrink-0 cursor-pointer"
            style={{ color: 'var(--muted)' }}
          >
            <Plus size={13} />
          </button>

          {group && (
            editingTopic ? (
              <input
                autoFocus
                value={topicDraft}
                onChange={(e) => setTopicDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (isIMEComposing(e)) return
                  if (e.key === 'Enter') void handleSaveTopic()
                  else if (e.key === 'Escape') {
                    e.preventDefault()
                    e.stopPropagation()
                    setEditingTopic(false)
                  }
                }}
                onBlur={() => void handleSaveTopic()}
                placeholder="Room topic..."
                className="h-6 flex-1 min-w-[80px] max-w-[260px] px-2 rounded text-[11.5px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--accent)' }}
              />
            ) : (
              <button
                type="button"
                onClick={() => {
                  setTopicDraft(group.topic || '')
                  setEditingTopic(true)
                }}
                title="Click to edit room topic"
                className="hidden md:inline-flex items-center px-1.5 h-6 rounded text-[11.5px] truncate max-w-[240px] hover:bg-[var(--selection)] cursor-pointer"
                style={{ color: group.topic ? 'var(--muted)' : 'var(--disabled)' }}
              >
                {group.topic || 'Add topic…'}
              </button>
            )
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {dispatches.length > 0 && (
            <button
              type="button"
              onClick={() => void stopDispatches()}
              className="h-6 px-2 rounded-full text-[10.5px] font-semibold inline-flex items-center gap-1 cursor-pointer"
              style={{ background: 'color-mix(in srgb, var(--danger) 16%, transparent)', color: 'var(--danger)' }}
            >
              <Loader2 size={10} className="animate-spin" />
              <Square size={8.5} />
              <span>Stop ({dispatches.length})</span>
            </button>
          )}

          <div className="dodo-segmented">
            <button
              type="button"
              onClick={() => setGlobalLayout('stack')}
              className={`dodo-segmented-item cursor-pointer ${globalLayout === 'stack' ? 'dodo-segmented-active' : ''}`}
              title="Stack rounds vertically"
            >
              <Rows2 size={10.5} />
              <span className="hidden sm:inline">Stack</span>
            </button>
            <button
              type="button"
              onClick={() => setGlobalLayout('matrix')}
              className={`dodo-segmented-item cursor-pointer ${globalLayout === 'matrix' ? 'dodo-segmented-active' : ''}`}
              title="Compare all rounds side-by-side"
            >
              <Columns2 size={10.5} />
              <span className="hidden sm:inline">Compare</span>
            </button>
          </div>

          {decisions.length > 0 && (
            <button
              type="button"
              onClick={() => {
                setInspectorOpen(true)
                setInspectorTab('decisions')
              }}
              title="Open Pinned Decisions"
              className="h-6 px-2 rounded-full text-[10.5px] font-semibold inline-flex items-center gap-1 cursor-pointer"
              style={{
                background: 'color-mix(in srgb, var(--accent) 14%, transparent)',
                color: 'var(--accent)',
              }}
            >
              <Pin size={10} />
              <span className="tabular-nums">{decisions.length}</span>
            </button>
          )}

          <button
            type="button"
            onClick={() => {
              setSearchOpen((v) => !v)
              if (searchOpen) setSearchResults(null)
            }}
            title="Search Group"
            className="h-6 w-6 flex items-center justify-center rounded-[6px] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: searchOpen ? 'var(--accent)' : 'var(--muted)' }}
          >
            <Search size={12} />
          </button>

          <button
            type="button"
            onClick={() => setInspectorOpen((v) => !v)}
            title="Toggle Room Inspector"
            className="h-6 px-1.5 rounded-[6px] inline-flex items-center gap-1 text-[10.5px] hover:bg-[var(--selection)] cursor-pointer"
            style={{ color: inspectorOpen ? 'var(--accent)' : 'var(--muted)' }}
          >
            <Users size={12} />
            <span className="tabular-nums">{members.length}</span>
          </button>
        </div>
      </div>

      {/* Main Content + Inspector */}
      <div className="flex-1 min-h-0 flex overflow-hidden">
        {inspectorOpen ? (
          <ResizableSplit
            storageKey="dodo-group-inspector-w"
            defaultWidth={270}
            minWidth={210}
            maxWidth={400}
            side="right"
            primary={inspectorEl}
            secondary={centerEl}
          />
        ) : (
          centerEl
        )}
      </div>
    </div>
  )
}
