import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  Archive,
  ChevronDown,
  Columns2,
  Copy,
  ExternalLink,
  FileCode2,
  Loader2,
  MessageSquare,
  Pin,
  Plus,
  RotateCcw,
  Search,
  Send,
  Square,
  Trash2,
  UserPlus,
  Users,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import { openExternalURL } from '../../api/desktop'
import type {
  GroupCandidateDTO,
  GroupDispatchDTO,
  GroupDTO,
  GroupMemberDTO,
  GroupMessageDTO,
  GroupResponseDTO,
  GUIPaneInfo,
} from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { isIMEComposing } from '../../utils/ime'
import { ResizableSplit } from '../shared/ResizableSplit'
import { CodeBlock } from './agent/CodeBlock'

function avatarColor(alias: string): string {
  const palette = ['#3b82f6', '#8b5cf6', '#ec4899', '#14b8a6', '#f59e0b', '#10b981', '#6366f1', '#f97316']
  let hash = 0
  for (let i = 0; i < alias.length; i++) hash = (hash * 31 + alias.charCodeAt(i)) | 0
  return palette[Math.abs(hash) % palette.length]
}

type GroupView = 'timeline' | 'compare'

function memberStatusColor(status?: string): string {
  switch (status) {
    case 'working': return 'var(--success)'
    case 'permission': return 'var(--warning)'
    case 'error': return 'var(--danger)'
    case 'offline': return 'var(--disabled)'
    case 'queued': return 'var(--info)'
    default: return 'var(--accent)'
  }
}

const markdownLinkComponents = {
  a({ href, children, ...rest }: React.AnchorHTMLAttributes<HTMLAnchorElement>) {
    return (
      <a
        {...rest}
        href={href}
        onClick={(e) => {
          e.preventDefault()
          if (href && /^https?:\/\//i.test(href)) {
            void openExternalURL(href)
          }
        }}
      >
        {children}
      </a>
    )
  },
  pre({ children }: { children?: React.ReactNode }) {
    const arr = React.Children.toArray(children)
    const child = React.isValidElement<{ className?: string; children?: React.ReactNode }>(arr[0])
      ? arr[0]
      : null
    if (!child) {
      return <CodeBlock code={String(children ?? '').replace(/\n$/, '')} />
    }
    const className = child.props?.className || ''
    const langMatch = /language-([^\s]+)/.exec(className)
    const rawCode = String(child.props?.children || '').replace(/\n$/, '')
    return <CodeBlock language={langMatch?.[1]} code={rawCode} />
  },
}

export const GroupPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    groupList,
    groupRevision,
    refreshGroups,
    setNewGroupModalOpen,
    openFileInPane,
    focusPane,
    pendingCitation,
    clearCitation,
    openContextMenu,
    requestConfirm,
    toast,
    setGroupDraft,
    clearGroupDraft,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    groupList: s.groupList,
    groupRevision: s.groupRevision,
    refreshGroups: s.refreshGroups,
    setNewGroupModalOpen: s.setNewGroupModalOpen,
    openFileInPane: s.openFileInPane,
    focusPane: s.focusPane,
    pendingCitation: s.pendingCitation,
    clearCitation: s.clearCitation,
    openContextMenu: s.openContextMenu,
    requestConfirm: s.requestConfirm,
    toast: s.toast,
    setGroupDraft: s.setGroupDraft,
    clearGroupDraft: s.clearGroupDraft,
  })))

  const [selectedGroupId, setSelectedGroupId] = useState(pane.groupId || '')
  const [group, setGroup] = useState<GroupDTO | null>(null)
  const [members, setMembers] = useState<GroupMemberDTO[]>([])
  const [messages, setMessages] = useState<GroupMessageDTO[]>([])
  const [decisions, setDecisions] = useState<GroupMessageDTO[]>([])
  const [dispatches, setDispatches] = useState<GroupDispatchDTO[]>([])
  const [hasMore, setHasMore] = useState(false)

  const [view, setView] = useState<GroupView>('timeline')
  const [selectedRound, setSelectedRound] = useState<number>(0)
  const [membersOpen, setMembersOpen] = useState(true)
  const [decisionsOpen, setDecisionsOpen] = useState(true)
  const [decisionInput, setDecisionInput] = useState('')
  const [showDecisionInput, setShowDecisionInput] = useState(false)

  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [searchResults, setSearchResults] = useState<GroupMessageDTO[] | null>(null)

  const [addingMember, setAddingMember] = useState(false)
  const [candidates, setCandidates] = useState<GroupCandidateDTO[]>([])
  const [candIdx, setCandIdx] = useState(0)
  const [memberAlias, setMemberAlias] = useState('')
  const [memberRole, setMemberRole] = useState('')
  const [memberWT, setMemberWT] = useState<'shared' | 'worktree'>('shared')
  const [memberPriv, setMemberPriv] = useState('full')

  const storedDraft = useWorkbenchStore((s) => (selectedGroupId ? s.groupDrafts[selectedGroupId] : undefined))
  const [draft, setDraft] = useState('')
  const [replyToCode, setReplyToCode] = useState<string | null>(null)
  const [mentionQuery, setMentionQuery] = useState<string | null>(null)
  const [sending, setSending] = useState(false)
  const loadedDraftGroupRef = useRef<string>('')

  useEffect(() => {
    if (!selectedGroupId) return
    if (loadedDraftGroupRef.current === selectedGroupId) return
    loadedDraftGroupRef.current = selectedGroupId
    const next = useWorkbenchStore.getState().groupDrafts[selectedGroupId]
    setDraft(next?.draft ?? '')
    setReplyToCode(next?.replyToCode ?? null)
  }, [selectedGroupId, storedDraft])

  useEffect(() => {
    if (!selectedGroupId || loadedDraftGroupRef.current !== selectedGroupId) return
    if (!draft && !replyToCode) {
      clearGroupDraft(selectedGroupId)
    } else {
      setGroupDraft(selectedGroupId, { draft, replyToCode })
    }
  }, [selectedGroupId, draft, replyToCode, setGroupDraft, clearGroupDraft])

  const scrollRef = useRef<HTMLDivElement>(null)
  const textareaRef = useRef<HTMLTextAreaElement>(null)

  // Keep synced when pane.groupId is updated externally (e.g. clicking sidebar group).
  useEffect(() => {
    if (pane.groupId) {
      setSelectedGroupId(pane.groupId)
    }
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

  // Consume @path:L1-L2 citations routed from FilesPane.
  useEffect(() => {
    if (pendingCitation && pendingCitation.targetKind === 'group') {
      setDraft((prev) => (prev ? `${prev} ${pendingCitation.text} ` : `${pendingCitation.text} `))
      clearCitation()
      textareaRef.current?.focus()
    }
  }, [pendingCitation, clearCitation])

  const loadGroupState = useCallback(async (gId: string) => {
    if (!activeProjectId || !gId) return
    try {
      const [showRes, histRes, decRes] = await Promise.all([
        callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.show', group: gId }),
        callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.history', group: gId, limit: 80 }),
        callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', { op: 'group.decisions', group: gId, limit: 30 }),
      ])
      setGroup(showRes.group || null)
      setMembers(showRes.members || [])
      setDispatches(showRes.dispatches || [])
      setMessages(histRes.messages || [])
      setHasMore(!!histRes.hasMore)
      setDecisions(decRes.messages || [])
    } catch {
      // group may have been deleted
    }
  }, [activeProjectId])

  useEffect(() => {
    if (!selectedGroupId) return
    const timer = window.setTimeout(() => {
      void loadGroupState(selectedGroupId)
    }, 60)
    return () => window.clearTimeout(timer)
  }, [selectedGroupId, groupRevision, loadGroupState])

  // Poll gently while dispatches are running so statuses feel live.
  useEffect(() => {
    if (!selectedGroupId || dispatches.length === 0) return
    const id = window.setInterval(() => {
      void loadGroupState(selectedGroupId)
    }, 2500)
    return () => window.clearInterval(id)
  }, [selectedGroupId, dispatches.length, loadGroupState])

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
      setHasMore(!!res.hasMore)
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load history', 'danger')
    }
  }

  const openAddMember = async () => {
    if (!activeProjectId || !selectedGroupId) return
    setAddingMember(true)
    try {
      const res = await callRPC<GroupResponseDTO>(activeProjectId, 'mux.group', {
        op: 'group.candidates',
        group: selectedGroupId,
      })
      const list = (res.candidates || []).filter((c) => !c.unavailable && !c.alreadyInGroup)
      setCandidates(list)
      setCandIdx(0)
      setMemberAlias(list[0]?.suggestedAlias || '')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load candidates', 'danger')
    }
  }

  const submitAddMember = async () => {
    const cand = candidates[candIdx]
    if (!activeProjectId || !selectedGroupId || !cand) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.add_member',
        group: selectedGroupId,
        agentId: cand.kind === 'running_pane' ? undefined : cand.agentId,
        pane: cand.kind === 'running_pane' ? cand.paneUid : undefined,
        alias: memberAlias.trim() || cand.suggestedAlias,
        role: memberRole.trim() || undefined,
        worktreeMode: cand.kind === 'running_pane' ? undefined : memberWT,
        privilegeMode: cand.agentId === 'codex' && cand.kind !== 'running_pane' ? memberPriv : undefined,
        autoSuffixAlias: true,
      })
      setAddingMember(false)
      setMemberRole('')
      await loadGroupState(selectedGroupId)
      toast(`Added @${memberAlias.trim() || cand.suggestedAlias}`, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to add member', 'danger')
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

  const pinDecision = async (text: string) => {
    if (!activeProjectId || !selectedGroupId || !text.trim()) return
    try {
      await callRPC(activeProjectId, 'mux.group', {
        op: 'group.decision',
        group: selectedGroupId,
        body: text.trim(),
      })
      setDecisionInput('')
      setShowDecisionInput(false)
      await loadGroupState(selectedGroupId)
      toast('Pinned decision', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to pin decision', 'danger')
    }
  }

  const runSlashOrSend = async (raw: string) => {
    const text = raw.trim()
    if (!activeProjectId || !selectedGroupId || !text) return
    setSending(true)
    try {
      if (text.startsWith('/decision ')) {
        await pinDecision(text.slice('/decision '.length))
      } else if (text === '/stop' || text.startsWith('/stop ')) {
        const alias = text.slice('/stop'.length).trim().replace(/^@/, '')
        await callRPC(activeProjectId, 'mux.group', { op: 'group.stop', group: selectedGroupId, alias: alias || undefined })
        toast('Stopped active dispatches', 'info')
      } else if (text === '/clear') {
        await callRPC(activeProjectId, 'mux.group', { op: 'group.clear', group: selectedGroupId })
        toast('Cleared group history & reset panes', 'info')
      } else if (text === '/compact' || text.startsWith('/compact ')) {
        const alias = text.slice('/compact'.length).trim().replace(/^@/, '')
        await callRPC(activeProjectId, 'mux.group', { op: 'group.compact', group: selectedGroupId, alias: alias || undefined })
        toast('Compacted member sessions', 'info')
      } else if (text.startsWith('/discuss ')) {
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.send',
          group: selectedGroupId,
          body: text.slice('/discuss '.length).trim(),
          discuss: true,
          replyTo: replyToCode || undefined,
        })
      } else if (text === '/critique' || text.startsWith('/critique ')) {
        const rest = text.slice('/critique'.length).trim()
        const targets = rest
          .split(/\s+/)
          .filter((t) => t.startsWith('@'))
          .map((t) => t.slice(1))
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.critique',
          group: selectedGroupId,
          targets: targets.length > 0 ? targets : undefined,
        })
      } else if (text.startsWith('/council ')) {
        const rest = text.slice('/council '.length).trim()
        const chairMatch = rest.match(/--chair\s+@?(\S+)/)
        const chair = chairMatch ? chairMatch[1] : ''
        const cleaned = rest.replace(/--chair\s+@?\S+/, '').trim()
        const tokens = cleaned.split(/\s+/)
        const reviewers: string[] = []
        let promptIdx = 0
        for (let i = 0; i < tokens.length; i++) {
          if (tokens[i].startsWith('@')) {
            reviewers.push(tokens[i].slice(1))
            promptIdx = i + 1
          } else {
            break
          }
        }
        const body = tokens.slice(promptIdx).join(' ').trim() || cleaned
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.council',
          group: selectedGroupId,
          reviewers: reviewers.length > 0 ? reviewers : undefined,
          chair: chair || undefined,
          body,
        })
      } else if (text.startsWith('/summarize ')) {
        const alias = text.slice('/summarize '.length).trim().split(/\s+/)[0]?.replace(/^@/, '')
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.summarize',
          group: selectedGroupId,
          alias: alias || undefined,
        })
      } else {
        await callRPC(activeProjectId, 'mux.group', {
          op: 'group.send',
          group: selectedGroupId,
          body: text,
          replyTo: replyToCode || undefined,
        })
      }
      setDraft('')
      setReplyToCode(null)
      clearGroupDraft(selectedGroupId)
      setMentionQuery(null)
      await loadGroupState(selectedGroupId)
      window.setTimeout(() => {
        if (scrollRef.current) scrollRef.current.scrollTop = scrollRef.current.scrollHeight
      }, 60)
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Group command failed', 'danger')
    } finally {
      setSending(false)
    }
  }

  const rounds = useMemo(() => {
    const map = new Map<number, GroupMessageDTO[]>()
    for (const m of messages) {
      const r = m.roundSeq || m.groupSeq
      if (!map.has(r)) map.set(r, [])
      map.get(r)!.push(m)
    }
    return Array.from(map.entries()).sort((a, b) => b[0] - a[0])
  }, [messages])

  useEffect(() => {
    if (selectedRound === 0 && rounds.length > 0) {
      setSelectedRound(rounds[0][0])
    }
  }, [rounds, selectedRound])

  const activeRoundMsgs = useMemo(() => {
    const found = rounds.find(([seq]) => seq === selectedRound)
    return found ? found[1] : rounds[0]?.[1] || []
  }, [rounds, selectedRound])

  const mentionOptions = useMemo(() => {
    if (mentionQuery === null) return []
    const q = mentionQuery.toLowerCase()
    const list = ['all', ...members.map((m) => m.alias)]
    return list.filter((a) => a.toLowerCase().includes(q))
  }, [mentionQuery, members])

  const visibleMessages = searchResults ?? messages

  if (groupList.length === 0 && !selectedGroupId) {
    return (
      <div className="w-full h-full flex items-center justify-center p-6" style={{ background: 'var(--bg)' }}>
        <div
          className="max-w-md w-full rounded-[var(--radius)] p-6 text-center flex flex-col items-center gap-3"
          style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
        >
          <Users size={26} style={{ color: 'var(--accent)' }} />
          <div className="text-[16px] font-semibold">Multi-Agent Groups & Council</div>
          <p className="text-[12.5px]" style={{ color: 'var(--muted)' }}>
            Collaborate with native Sheep, Claude Code, Codex, and Gemini CLI in parallel, sequential, or blind /council reviews.
          </p>
          <button
            type="button"
            onClick={() => setNewGroupModalOpen(true)}
            className="h-8 px-4 rounded-[var(--radius-sm)] text-[12.5px] font-semibold inline-flex items-center gap-1.5"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            <Plus size={14} />
            <span>Create Group</span>
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="flex flex-col w-full h-full min-w-0 min-h-0" style={{ background: 'transparent' }}>
      {/* Minimal sub-toolbar */}
      <div
        className="h-8 px-2.5 flex items-center justify-between gap-2 shrink-0 select-none overflow-x-auto"
        style={{ background: 'transparent', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="flex items-center gap-1.5 min-w-0">
          <div className="relative inline-flex items-center">
            <select
              value={selectedGroupId}
              onChange={(e) => {
                const nextId = e.target.value
                setSelectedGroupId(nextId)
                setSelectedRound(0)
                setSearchResults(null)
                if (activeProjectId && nextId) {
                  void callRPC(activeProjectId, 'gui.group.set_pane', {
                    target: pane.uid,
                    groupId: nextId,
                  }).catch(() => { /* ignore */ })
                }
              }}
              className="appearance-none h-6 pl-2 pr-6 rounded-[7px] text-[11.5px] font-semibold font-mono-code outline-none max-w-[175px] cursor-pointer"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            >
              {groupList.map((g) => (
                <option key={g.id} value={g.id}>
                  #{g.name}{g.archived ? ' (archived)' : ''}
                </option>
              ))}
            </select>
            <ChevronDown
              size={11}
              className="pointer-events-none absolute right-1.5 opacity-65"
              style={{ color: 'var(--muted)' }}
            />
          </div>

          <button
            type="button"
            onClick={() => setNewGroupModalOpen(true)}
            title="New Group"
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: 'var(--muted)' }}
          >
            <Plus size={13} />
          </button>

          {group && (
            <select
              value={group.policy?.dispatchMode || 'parallel'}
              onChange={(e) => {
                void callRPC(activeProjectId, 'mux.group', {
                  op: 'group.policy',
                  group: selectedGroupId,
                  policyPatch: { dispatchMode: e.target.value },
                })
                  .then(() => loadGroupState(selectedGroupId))
                  .catch((err) => toast(err instanceof Error ? err.message : 'Policy update failed', 'danger'))
              }}
              className="h-6 px-1.5 rounded text-[10.5px] font-medium outline-none"
              style={{ background: 'var(--bg)', color: 'var(--accent)', border: '1px solid var(--border)' }}
              title="Default Dispatch Mode"
            >
              <option value="parallel">parallel</option>
              <option value="sequential">sequential</option>
              <option value="independent">independent</option>
            </select>
          )}
        </div>

        <div className="flex items-center gap-1 shrink-0">
          <div className="dodo-segmented">
            <button
              type="button"
              onClick={() => setView('timeline')}
              className={`dodo-segmented-item cursor-pointer ${view === 'timeline' ? 'dodo-segmented-active' : ''}`}
            >
              <MessageSquare size={10} />
              <span>Timeline</span>
            </button>
            <button
              type="button"
              onClick={() => setView('compare')}
              className={`dodo-segmented-item cursor-pointer ${view === 'compare' ? 'dodo-segmented-active' : ''}`}
            >
              <Columns2 size={10} />
              <span>Compare Round</span>
            </button>
          </div>

          {dispatches.length > 0 && (
            <button
              type="button"
              onClick={() => void runSlashOrSend('/stop')}
              className="h-6 px-2 rounded text-[10.5px] font-semibold inline-flex items-center gap-1"
              style={{ background: 'color-mix(in srgb, var(--danger) 20%, transparent)', color: 'var(--danger)' }}
            >
              <Square size={9} />
              <span>Stop ({dispatches.length})</span>
            </button>
          )}

          <button
            type="button"
            onClick={() => {
              setSearchOpen((v) => !v)
              if (searchOpen) setSearchResults(null)
            }}
            title="Search Group"
            className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
            style={{ color: searchOpen ? 'var(--accent)' : 'var(--muted)' }}
          >
            <Search size={12} />
          </button>

          {group && (
            <button
              type="button"
              onClick={() => {
                const op = group.archived ? 'group.unarchive' : 'group.archive'
                void callRPC(activeProjectId, 'mux.group', { op, group: selectedGroupId })
                  .then(() => Promise.all([refreshGroups(), loadGroupState(selectedGroupId)]))
                  .catch((err) => toast(err instanceof Error ? err.message : 'Archive toggle failed', 'danger'))
              }}
              title={group.archived ? 'Unarchive Group' : 'Archive Group'}
              className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
              style={{ color: 'var(--muted)' }}
            >
              <Archive size={12} />
            </button>
          )}

          <button
            type="button"
            onClick={() => setMembersOpen((v) => !v)}
            title="Toggle Members Rail"
            className="h-6 px-1.5 rounded inline-flex items-center gap-1 text-[10.5px] hover:bg-[var(--raised)]"
            style={{ color: membersOpen ? 'var(--accent)' : 'var(--muted)' }}
          >
            <Users size={12} />
            <span>{members.length}</span>
          </button>
        </div>
      </div>

      {/* Search bar */}
      {searchOpen && (
        <form
          onSubmit={handleSearch}
          className="px-2.5 py-1.5 flex items-center gap-1.5 shrink-0"
          style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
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
          <button type="submit" className="h-6 px-2 rounded text-[11px]" style={{ background: 'var(--raised)' }}>
            Find
          </button>
          {searchResults !== null && (
            <button
              type="button"
              onClick={() => { setSearchResults(null); setSearchQuery('') }}
              className="text-[11px]"
              style={{ color: 'var(--muted)' }}
            >
              Clear
            </button>
          )}
        </form>
      )}

      {/* Lightweight Pinned Decisions Strip */}
      <div
        className="px-3 py-1 shrink-0"
        style={{
          background: 'transparent',
          borderBottom: '1px solid var(--glass-border)',
        }}
      >
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={() => setDecisionsOpen((v) => !v)}
            className="inline-flex items-center gap-1.5 text-[11px] font-semibold"
            style={{ color: 'var(--accent)' }}
          >
            <Pin size={11} />
            <span>Pinned Decisions ({decisions.length})</span>
          </button>
          <button
            type="button"
            onClick={() => setShowDecisionInput((v) => !v)}
            className="text-[10.5px] hover:underline"
            style={{ color: 'var(--muted)' }}
          >
            + Pin
          </button>
        </div>
        {decisionsOpen && decisions.length > 0 && (
          <div className="mt-1 flex flex-col gap-0.5 max-h-24 overflow-y-auto">
            {decisions.map((d) => (
              <div key={d.seq} className="text-[11.5px] flex items-start gap-1.5">
                <span className="font-mono-code text-[10px] opacity-70" style={{ color: 'var(--accent)' }}>
                  #{d.code}
                </span>
                <span className="truncate">{d.body}</span>
              </div>
            ))}
          </div>
        )}
        {showDecisionInput && (
          <form
            onSubmit={(e) => {
              e.preventDefault()
              void pinDecision(decisionInput)
            }}
            className="mt-1.5 flex gap-1.5"
          >
            <input
              autoFocus
              value={decisionInput}
              onChange={(e) => setDecisionInput(e.target.value)}
              placeholder="Authoritative human decision..."
              className="flex-1 h-7 px-2 rounded text-[11.5px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
            <button
              type="submit"
              className="h-7 px-2.5 rounded text-[11px] font-semibold"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              Pin
            </button>
          </form>
        )}
      </div>

      {/* Active dispatches banner */}
      {dispatches.length > 0 && (
        <div
          className="px-3 py-1 flex items-center gap-2 text-[11px] overflow-x-auto shrink-0"
          style={{ background: 'var(--bg)', borderBottom: '1px solid var(--border)', color: 'var(--muted)' }}
        >
          <Loader2 size={11} className="animate-spin shrink-0" style={{ color: 'var(--success)' }} />
          {dispatches.map((d) => (
            <span
              key={d.id}
              className="px-1.5 py-0.5 rounded font-mono-code shrink-0"
              style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
            >
              @{d.memberAlias} · {d.status}
            </span>
          ))}
        </div>
      )}

      {/* Center + Right Members Rail */}
      <div className="flex-1 min-h-0 flex overflow-hidden">
        {(() => {
          const centerEl = (
            <div className="flex-1 min-w-0 flex flex-col min-h-0 h-full" style={{ background: 'var(--surface)' }}>
          {view === 'timeline' ? (
            <div ref={scrollRef} className="flex-1 min-h-0 overflow-y-auto px-3.5 py-3 flex flex-col gap-2.5">
              {hasMore && !searchResults && (
                <button
                  type="button"
                  onClick={() => void loadOlder()}
                  className="mx-auto px-3 py-1 rounded-full text-[11px] hover:bg-[var(--raised)]"
                  style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                >
                  Load earlier messages
                </button>
              )}
              {visibleMessages.length === 0 ? (
                <div className="m-auto text-center text-[12.5px] max-w-sm" style={{ color: 'var(--muted)' }}>
                  No messages yet. Mention <code className="font-mono-code">@alias</code> or try <code className="font-mono-code">/council</code> to start a multi-agent discussion.
                </div>
              ) : (
                visibleMessages.map((m) => {
                  const isHuman = m.senderType === 'human'
                  const isDecision = m.intent === 'decision'
                  return (
                    <div
                      key={m.seq}
                      onContextMenu={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        openContextMenu(e.clientX, e.clientY, [
                          { type: 'header', label: `@${m.senderAlias} #${m.code}` },
                          {
                            id: 'gm-reply',
                            label: 'Reply to Message',
                            icon: <MessageSquare size={13} />,
                            onSelect: () => {
                              setReplyToCode(m.code)
                              textareaRef.current?.focus()
                            },
                          },
                          {
                            id: 'gm-compare',
                            label: 'Compare Round',
                            icon: <Columns2 size={13} />,
                            onSelect: () => {
                              setSelectedRound(m.roundSeq || m.groupSeq)
                              setView('compare')
                            },
                          },
                          {
                            id: 'gm-pin',
                            label: 'Pin as Decision',
                            icon: <Pin size={13} />,
                            onSelect: () => void pinDecision(m.body.slice(0, 300)),
                          },
                          { type: 'separator' },
                          {
                            id: 'gm-copy',
                            label: 'Copy Markdown',
                            icon: <Copy size={13} />,
                            onSelect: () => {
                              void navigator.clipboard?.writeText(m.body)
                              toast('Copied message', 'success')
                            },
                          },
                        ])
                      }}
                      className="group rounded-[var(--radius)] p-2.5 flex flex-col gap-1"
                      style={{
                        background: isDecision
                          ? 'color-mix(in srgb, var(--accent) 12%, var(--surface))'
                          : isHuman
                            ? 'color-mix(in srgb, var(--selection) 65%, var(--bg))'
                            : 'var(--surface)',
                        border: `1px solid ${isDecision ? 'var(--accent)' : 'var(--border)'}`,
                      }}
                    >
                      <div className="flex items-center justify-between gap-2 text-[11px]">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span
                            className="w-5 h-5 rounded-[6px] text-[10px] font-bold flex items-center justify-center shrink-0 uppercase text-white"
                            style={{ background: isHuman ? 'var(--accent)' : avatarColor(m.senderAlias || 'a') }}
                          >
                            {(m.senderAlias || '?').slice(0, 1)}
                          </span>
                          <span
                            className="font-semibold font-mono-code"
                            style={{ color: isHuman ? 'var(--accent)' : isDecision ? 'var(--warning)' : 'var(--fg)' }}
                          >
                            @{m.senderAlias}
                          </span>
                          <span className="font-mono-code opacity-60">#{m.code}</span>
                          {m.intent && (
                            <span
                              className="px-1.5 rounded text-[9.5px] uppercase font-semibold"
                              style={{ background: 'var(--raised)', color: 'var(--info)' }}
                            >
                              {m.intent}
                            </span>
                          )}
                          {m.replyToCode && (
                            <span className="opacity-65 font-mono-code">↳ #{m.replyToCode}</span>
                          )}
                        </div>
                        <div className="opacity-0 group-hover:opacity-100 flex items-center gap-1">
                          <button
                            type="button"
                            onClick={() => {
                              setReplyToCode(m.code)
                              textareaRef.current?.focus()
                            }}
                            className="px-1.5 py-0.5 rounded text-[10px] hover:bg-[var(--raised)]"
                            style={{ color: 'var(--muted)' }}
                          >
                            Reply
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setSelectedRound(m.roundSeq || m.groupSeq)
                              setView('compare')
                            }}
                            className="px-1.5 py-0.5 rounded text-[10px] hover:bg-[var(--raised)]"
                            style={{ color: 'var(--accent)' }}
                          >
                            Compare
                          </button>
                        </div>
                      </div>

                      {(m.attachments || []).length > 0 && (
                        <div className="flex flex-wrap gap-1 pt-0.5">
                          {(m.attachments || []).map((att, idx) => (
                            <button
                              key={idx}
                              type="button"
                              onClick={() => void openFileInPane(att.path, att.startLine)}
                              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded font-mono-code text-[10.5px] hover:underline"
                              style={{ background: 'var(--bg)', color: 'var(--info)', border: '1px solid var(--border)' }}
                            >
                              <FileCode2 size={10} />
                              <span>
                                @{att.path}
                                {att.startLine ? `:L${att.startLine}${att.endLine && att.endLine > att.startLine ? `-L${att.endLine}` : ''}` : ''}
                              </span>
                            </button>
                          ))}
                        </div>
                      )}

                      <div className="dodo-md">
                        <ReactMarkdown remarkPlugins={[remarkGfm]} components={markdownLinkComponents}>{m.body}</ReactMarkdown>
                      </div>
                    </div>
                  )
                })
              )}
            </div>
          ) : (
            /* Compare Round (Side-by-Side Council / Critique View) */
            <div className="flex-1 min-h-0 flex flex-col overflow-hidden">
              <div
                className="px-3 py-1.5 flex items-center gap-2 shrink-0"
                style={{ background: 'var(--bg)', borderBottom: '1px solid var(--border)' }}
              >
                <span className="text-[11px] font-medium" style={{ color: 'var(--muted)' }}>Round:</span>
                <select
                  value={selectedRound}
                  onChange={(e) => setSelectedRound(Number(e.target.value))}
                  className="h-6 px-2 rounded text-[11px] font-mono-code outline-none"
                  style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  {rounds.map(([seq, msgs]) => (
                    <option key={seq} value={seq}>
                      Round #{msgs[0]?.code || seq} ({msgs.length} msgs)
                    </option>
                  ))}
                </select>
              </div>
              <div className="flex-1 min-h-0 overflow-auto p-3 flex flex-col gap-3">
                {activeRoundMsgs.length === 0 ? (
                  <div className="text-[12.5px] p-4" style={{ color: 'var(--muted)' }}>No rounds yet.</div>
                ) : (
                  <>
                    {/* Root prompt */}
                    {activeRoundMsgs.filter((m) => m.senderType === 'human').map((m) => (
                      <div
                        key={m.seq}
                        className="p-3 rounded-[var(--radius)]"
                        style={{ background: 'var(--selection)', border: '1px solid var(--accent)' }}
                      >
                        <div className="text-[10.5px] font-mono-code font-semibold mb-1" style={{ color: 'var(--accent)' }}>
                          Prompt · @{m.senderAlias} #{m.code}
                        </div>
                        <div className="dodo-md"><ReactMarkdown remarkPlugins={[remarkGfm]} components={markdownLinkComponents}>{m.body}</ReactMarkdown></div>
                      </div>
                    ))}
                    {/* Side-by-side agent responses */}
                    <div
                      className="grid gap-2.5"
                      style={{
                        gridTemplateColumns: `repeat(${Math.min(3, Math.max(1, activeRoundMsgs.filter((m) => m.senderType === 'agent').length))}, minmax(220px, 1fr))`,
                      }}
                    >
                      {activeRoundMsgs
                        .filter((m) => m.senderType === 'agent')
                        .map((m) => (
                          <div
                            key={m.seq}
                            className="p-3 rounded-[var(--radius)] flex flex-col gap-1.5 min-w-0"
                            style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                          >
                            <div className="flex items-center justify-between gap-2 pb-1.5" style={{ borderBottom: '1px solid var(--border)' }}>
                              <span className="font-mono-code font-semibold text-[12px]" style={{ color: 'var(--success)' }}>
                                @{m.senderAlias}
                              </span>
                              <span className="text-[10px] font-mono-code" style={{ color: 'var(--muted)' }}>
                                #{m.code}{m.intent ? ` · ${m.intent}` : ''}
                              </span>
                            </div>
                            <div className="dodo-md overflow-x-auto">
                              <ReactMarkdown remarkPlugins={[remarkGfm]} components={markdownLinkComponents}>{m.body}</ReactMarkdown>
                            </div>
                          </div>
                        ))}
                    </div>
                  </>
                )}
              </div>
            </div>
          )}

          {/* Composer */}
          <div
            className="px-3 py-2 shrink-0 relative"
            style={{ background: 'transparent' }}
          >
            {replyToCode && (
              <div className="flex items-center justify-end pb-1 text-[10.5px] font-mono-code">
                <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full" style={{ background: 'var(--selection)', color: 'var(--accent)' }}>
                  Replying #{replyToCode}
                  <button type="button" onClick={() => setReplyToCode(null)} className="cursor-pointer"><X size={10} /></button>
                </span>
              </div>
            )}

            {/* Slash command autocomplete (replaces cluttered command pill bar) */}
            {/^\/([a-zA-Z]*)$/.test(draft) && (
              <div
                data-testid="group-slash-autocomplete"
                className="dodo-context-menu absolute bottom-full left-3 right-3 mb-1 max-w-sm p-1 z-30"
              >
                {[
                  { cmd: '/discuss ', desc: 'Open multi-agent discussion' },
                  { cmd: '/council ', desc: 'Blind multi-reviewer council' },
                  { cmd: '/critique', desc: 'Cross-critique latest responses' },
                  { cmd: '/summarize ', desc: 'Summarize a member output' },
                  { cmd: '/decision ', desc: 'Pin authoritative decision' },
                  { cmd: '/compact', desc: 'Compact member sessions' },
                  { cmd: '/clear', desc: 'Clear group history' },
                ]
                  .filter((c) => c.cmd.toLowerCase().includes(draft.trim().toLowerCase()))
                  .map((c) => (
                    <button
                      key={c.cmd}
                      type="button"
                      onClick={() => {
                        setDraft(c.cmd)
                        textareaRef.current?.focus()
                      }}
                      className="w-full px-2.5 py-1.5 rounded-[6px] flex items-center justify-between gap-2 text-left text-[11.5px] hover:bg-[var(--selection)] cursor-pointer"
                    >
                      <span className="font-mono-code font-semibold" style={{ color: 'var(--accent)' }}>
                        {c.cmd.trim()}
                      </span>
                      <span className="text-[10.5px] truncate" style={{ color: 'var(--muted)' }}>
                        {c.desc}
                      </span>
                    </button>
                  ))}
              </div>
            )}

            {/* @mention autocomplete */}
            {mentionOptions.length > 0 && (
              <div
                className="absolute bottom-full left-3 mb-1 w-48 rounded-[var(--radius-sm)] shadow-2xl p-1 z-30"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                {mentionOptions.map((alias) => (
                  <button
                    key={alias}
                    type="button"
                    onClick={() => {
                      setDraft((prev) => prev.replace(/@[a-zA-Z0-9_-]*$/, `@${alias} `))
                      setMentionQuery(null)
                      textareaRef.current?.focus()
                    }}
                    className="w-full text-left px-2 py-1 rounded text-[11.5px] font-mono-code hover:bg-[var(--selection)]"
                  >
                    @{alias}
                  </button>
                ))}
              </div>
            )}

            <div className="dodo-glass-composer p-2 flex items-end gap-2">
              <textarea
                ref={textareaRef}
                value={draft}
                onChange={(e) => {
                  const val = e.target.value
                  setDraft(val)
                  const m = val.match(/@([a-zA-Z0-9_-]*)$/)
                  setMentionQuery(m ? m[1] : null)
                }}
                onKeyDown={(e) => {
                  if (isIMEComposing(e)) return
                  if (e.key === 'Enter' && !e.shiftKey) {
                    e.preventDefault()
                    void runSlashOrSend(draft)
                  } else if (e.key === 'Escape') {
                    e.stopPropagation()
                    setMentionQuery(null)
                  }
                }}
                rows={2}
                placeholder="Message group (@alias, @file:L1-L2, or /council @a @b --chair @c ...)"
                className="flex-1 bg-transparent outline-none resize-none text-[var(--ui-fs)]"
                style={{ color: 'var(--fg)' }}
              />
              <button
                type="button"
                disabled={sending || !draft.trim()}
                onClick={() => void runSlashOrSend(draft)}
                className="h-7 px-3 rounded-full text-[12px] font-semibold inline-flex items-center gap-1 shrink-0 disabled:opacity-45 disabled:cursor-not-allowed cursor-pointer"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                <Send size={12} />
                <span>Send</span>
              </button>
            </div>
          </div>
        </div>
          )
          const railEl = (
            <aside
              className="h-full flex flex-col min-h-0 p-2 gap-1.5 overflow-y-auto"
              style={{ background: 'color-mix(in srgb, var(--raised) 55%, var(--surface))' }}
            >
            <div className="flex items-center justify-between px-1">
              <span className="text-[10.5px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                Members ({members.length})
              </span>
              <button
                type="button"
                onClick={() => void openAddMember()}
                className="h-6 px-1.5 rounded text-[10.5px] inline-flex items-center gap-1 hover:bg-[var(--raised)]"
                style={{ color: 'var(--accent)' }}
              >
                <UserPlus size={11} />
                <span>Add</span>
              </button>
            </div>

            {addingMember && (
              <div
                className="p-2 rounded-[var(--radius-sm)] flex flex-col gap-1.5 text-[11px]"
                style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
              >
                {candidates.length === 0 ? (
                  <div style={{ color: 'var(--muted)' }}>No available candidates.</div>
                ) : (
                  <>
                    <select
                      value={candIdx}
                      onChange={(e) => {
                        const i = Number(e.target.value)
                        setCandIdx(i)
                        setMemberAlias(candidates[i]?.suggestedAlias || '')
                      }}
                      className="h-6 px-1 rounded outline-none"
                      style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    >
                      {candidates.map((c, i) => (
                        <option key={i} value={i}>
                          {c.displayName} ({c.kind === 'running_pane' ? 'pane' : c.kind})
                        </option>
                      ))}
                    </select>
                    <input
                      value={memberAlias}
                      onChange={(e) => setMemberAlias(e.target.value)}
                      placeholder="alias"
                      className="h-6 px-1.5 rounded font-mono-code outline-none"
                      style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    />
                    <input
                      value={memberRole}
                      onChange={(e) => setMemberRole(e.target.value)}
                      placeholder="role (optional)"
                      className="h-6 px-1.5 rounded outline-none"
                      style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    />
                    {candidates[candIdx]?.kind !== 'running_pane' && (
                      <select
                        value={memberWT}
                        onChange={(e) => setMemberWT(e.target.value as 'shared' | 'worktree')}
                        className="h-6 px-1 rounded outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      >
                        <option value="shared">shared checkout</option>
                        <option value="worktree">isolated worktree</option>
                      </select>
                    )}
                    {candidates[candIdx]?.agentId === 'codex' && candidates[candIdx]?.kind !== 'running_pane' && (
                      <select
                        value={memberPriv}
                        onChange={(e) => setMemberPriv(e.target.value)}
                        className="h-6 px-1 rounded outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      >
                        <option value="full">codex: full</option>
                        <option value="workspace-write">codex: workspace-write</option>
                        <option value="read-only">codex: read-only</option>
                        <option value="default">codex: default</option>
                      </select>
                    )}
                  </>
                )}
                <div className="flex gap-1 pt-0.5">
                  <button
                    type="button"
                    onClick={() => void submitAddMember()}
                    disabled={candidates.length === 0}
                    className="flex-1 h-6 rounded font-semibold"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    Add
                  </button>
                  <button
                    type="button"
                    onClick={() => setAddingMember(false)}
                    className="h-6 px-2 rounded"
                    style={{ background: 'var(--raised)' }}
                  >
                    Cancel
                  </button>
                </div>
              </div>
            )}

            {members.map((m) => (
              <div
                key={m.id}
                onContextMenu={(e) => {
                  e.preventDefault()
                  e.stopPropagation()
                  openContextMenu(e.clientX, e.clientY, [
                    { type: 'header', label: `@${m.alias}` },
                    {
                      id: 'gmb-mention',
                      label: `Mention @${m.alias}`,
                      icon: <MessageSquare size={13} />,
                      onSelect: () => {
                        setDraft((prev) => (prev ? `${prev} @${m.alias} ` : `@${m.alias} `))
                        textareaRef.current?.focus()
                      },
                    },
                    ...(m.paneUid && m.status !== 'offline'
                      ? [{ id: 'gmb-focus', label: 'Focus Member Pane', icon: <ExternalLink size={13} />, onSelect: () => void focusPane(m.paneUid!) }]
                      : []),
                    {
                      id: 'gmb-stop',
                      label: 'Stop Dispatch',
                      icon: <Square size={12} />,
                      onSelect: () => void runSlashOrSend(`/stop @${m.alias}`),
                    },
                    {
                      id: 'gmb-compact',
                      label: 'Compact Session',
                      icon: <RotateCcw size={13} />,
                      onSelect: () => void runSlashOrSend(`/compact @${m.alias}`),
                    },
                    { type: 'separator' },
                    {
                      id: 'gmb-rem',
                      label: `Remove @${m.alias}`,
                      icon: <Trash2 size={13} />,
                      danger: true,
                      onSelect: async () => {
                        const ok = await requestConfirm({
                          title: `Remove @${m.alias} from group?`,
                          confirmLabel: 'Remove',
                          tone: 'danger',
                        })
                        if (!ok) return
                        void callRPC(activeProjectId, 'mux.group', {
                          op: 'group.remove_member',
                          group: selectedGroupId,
                          alias: m.alias,
                        })
                          .then(() => loadGroupState(selectedGroupId))
                          .catch((err) => toast(err instanceof Error ? err.message : 'Remove failed', 'danger'))
                      },
                    },
                  ])
                }}
                className="p-2 rounded-[var(--radius-sm)] flex flex-col gap-1"
                style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
              >
                <div className="flex items-center justify-between gap-1">
                  <div className="flex items-center gap-1.5 min-w-0">
                    <span
                      className={`w-2 h-2 rounded-full shrink-0 ${m.status === 'working' ? 'dodo-pulse' : ''}`}
                      style={{ background: memberStatusColor(m.status) }}
                    />
                    <span className="font-mono-code font-semibold text-[11.5px] truncate">@{m.alias}</span>
                  </div>
                  <div className="flex items-center gap-0.5 shrink-0">
                    {m.paneUid && m.status !== 'offline' && (
                      <button
                        type="button"
                        title="Focus Member Pane"
                        onClick={() => void focusPane(m.paneUid!)}
                        className="p-0.5 rounded hover:bg-[var(--raised)]"
                        style={{ color: 'var(--muted)' }}
                      >
                        <ExternalLink size={10} />
                      </button>
                    )}
                    {m.status === 'offline' && (
                      <button
                        type="button"
                        title="Reopen Member Pane"
                        onClick={() => {
                          void callRPC(activeProjectId, 'mux.group', {
                            op: 'group.reopen_member',
                            group: selectedGroupId,
                            alias: m.alias,
                          })
                            .then(() => loadGroupState(selectedGroupId))
                            .catch((err) => toast(err instanceof Error ? err.message : 'Reopen failed', 'danger'))
                        }}
                        className="p-0.5 rounded hover:bg-[var(--raised)]"
                        style={{ color: 'var(--accent)' }}
                      >
                        <RotateCcw size={10} />
                      </button>
                    )}
                    <button
                      type="button"
                      title="Remove Member"
                      onClick={async () => {
                        const ok = await requestConfirm({
                          title: `Remove @${m.alias} from group?`,
                          confirmLabel: 'Remove',
                          tone: 'danger',
                        })
                        if (!ok) return
                        void callRPC(activeProjectId, 'mux.group', {
                          op: 'group.remove_member',
                          group: selectedGroupId,
                          alias: m.alias,
                        })
                          .then(() => loadGroupState(selectedGroupId))
                          .catch((err) => toast(err instanceof Error ? err.message : 'Remove failed', 'danger'))
                      }}
                      className="p-0.5 rounded hover:bg-[var(--raised)]"
                      style={{ color: 'var(--danger)' }}
                    >
                      <Trash2 size={10} />
                    </button>
                  </div>
                </div>
                <div className="text-[10px] truncate" style={{ color: 'var(--muted)' }}>
                  {m.displayName}{m.effectiveModel ? ` · ${m.effectiveModel}` : ''}{m.privilegeMode ? ` · ${m.privilegeMode}` : ''}
                </div>
                {m.role && (
                  <div className="text-[10px] truncate italic" style={{ color: 'var(--disabled)' }}>{m.role}</div>
                )}
              </div>
            ))}
          </aside>
          )
          if (!membersOpen) return centerEl
          return (
            <ResizableSplit
              storageKey="dodo-group-members-w"
              defaultWidth={230}
              minWidth={170}
              maxWidth={360}
              side="right"
              primary={railEl}
              secondary={centerEl}
            />
          )
        })()}
      </div>
    </div>
  )
}
