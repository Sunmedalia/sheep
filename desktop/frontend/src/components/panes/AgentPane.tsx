import React, { useEffect, useMemo, useRef, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  ArrowDown,
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  History,
  Loader2,
  Quote,
  RotateCcw,
  Search,
  ShieldAlert,
  Sparkles,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import { openExternalURL } from '../../api/desktop'
import type {
  GUIAgentRewindsResponse,
  GUIAgentSessionDTO,
  GUIAgentSessionsResponse,
  GUIImageAttachment,
  GUIPaneInfo,
  GUIPermissionEntry,
  GUIRewindPointDTO,
  GUISlashCommandDTO,
} from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { AgentComposer, type LongPaste } from './agent/AgentComposer'
import { AgentWelcome } from './agent/AgentWelcome'
import { CodeBlock } from './agent/CodeBlock'
import { ThinkingBlock } from './agent/ThinkingBlock'
import { groupTranscriptItems, ToolActivityGroup, ToolCard } from './agent/ToolTimeline'

export const PermissionCard: React.FC<{
  perm: GUIPermissionEntry
  onDecision: (decision: 'allow' | 'always' | 'deny') => void
}> = ({ perm, onDecision }) => {
  const toast = useWorkbenchStore((s) => s.toast)
  const [showFull, setShowFull] = useState(false)
  const riskColor =
    perm.risk === 'high' ? 'var(--danger)' : perm.risk === 'medium' ? 'var(--warning)' : 'var(--info)'

  return (
    <div
      data-testid={`perm-card-${perm.id}`}
      className="rounded-[12px] p-3.5 flex flex-col gap-2 shadow-sm"
      style={{
        background: `color-mix(in srgb, ${riskColor} 7%, var(--surface))`,
        border: `1px solid color-mix(in srgb, ${riskColor} 48%, var(--border))`,
      }}
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <ShieldAlert size={15} style={{ color: riskColor }} className="shrink-0" />
          <span className="font-semibold text-[12.5px] truncate">Permission Required</span>
          {perm.risk && (
            <span
              className="px-1.5 py-0.5 rounded-full text-[9.5px] uppercase font-semibold"
              style={{ background: `color-mix(in srgb, ${riskColor} 18%, transparent)`, color: riskColor }}
            >
              {perm.risk} risk
            </span>
          )}
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          {perm.toolName && (
            <span className="text-[10.5px] font-mono-code" style={{ color: 'var(--muted)' }}>
              {perm.toolName}
            </span>
          )}
          {perm.detail && (
            <button
              type="button"
              title="Copy detail"
              onClick={() => {
                void navigator.clipboard?.writeText(perm.detail!)
                toast('Copied command detail', 'success')
              }}
              className="h-5 w-5 flex items-center justify-center rounded hover:bg-[var(--raised)]"
              style={{ color: 'var(--muted)' }}
            >
              <Copy size={11} />
            </button>
          )}
        </div>
      </div>

      <div className="text-[12.5px] font-medium break-words">{perm.title}</div>
      {perm.detail && perm.detail !== perm.title && (
        <div
          className="px-2.5 py-1.5 rounded-[8px] text-[11.5px] font-mono-code break-all whitespace-pre-wrap"
          style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
        >
          {perm.detail}
        </div>
      )}

      {perm.fullDetail && (
        <div>
          <button
            type="button"
            onClick={() => setShowFull((v) => !v)}
            className="inline-flex items-center gap-1 text-[11px]"
            style={{ color: 'var(--muted)' }}
          >
            {showFull ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
            <span>{showFull ? 'Hide full payload' : 'View full payload'}</span>
          </button>
          {showFull && (
            <pre
              className="mt-1 p-2 rounded-[8px] text-[11px] font-mono-code max-h-48 overflow-auto whitespace-pre-wrap break-all"
              style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}
            >
              {perm.fullDetail}
            </pre>
          )}
        </div>
      )}

      <div className="flex items-center gap-2 pt-0.5">
        <button
          type="button"
          onClick={() => onDecision('allow')}
          className="h-7 px-3.5 rounded-[7px] text-[11.5px] font-semibold"
          style={{ background: 'var(--success)', color: 'var(--on-success)' }}
        >
          Allow Once
        </button>
        {perm.canAlways && (
          <button
            type="button"
            onClick={() => onDecision('always')}
            className="h-7 px-3.5 rounded-[7px] text-[11.5px] font-semibold"
            style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
          >
            Allow Always
          </button>
        )}
        <button
          type="button"
          onClick={() => onDecision('deny')}
          className="h-7 px-3.5 rounded-[7px] text-[11.5px] font-semibold"
          style={{ background: 'var(--raised)', color: 'var(--danger)', border: '1px solid var(--border)' }}
        >
          Deny
        </button>
      </div>
    </div>
  )
}

export const AgentPane: React.FC<{ pane: GUIPaneInfo }> = ({ pane }) => {
  const {
    activeProjectId,
    snapshot,
    agentSnapshots,
    refreshAgent,
    sendAgentPrompt,
    agentOp,
    approvePermission,
    newTab,
    pendingCitation,
    clearCitation,
    openContextMenu,
    toast,
    setAgentDraft,
    clearAgentDraft,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    snapshot: s.snapshot,
    agentSnapshots: s.agentSnapshots,
    refreshAgent: s.refreshAgent,
    sendAgentPrompt: s.sendAgentPrompt,
    agentOp: s.agentOp,
    approvePermission: s.approvePermission,
    newTab: s.newTab,
    pendingCitation: s.pendingCitation,
    clearCitation: s.clearCitation,
    openContextMenu: s.openContextMenu,
    toast: s.toast,
    setAgentDraft: s.setAgentDraft,
    clearAgentDraft: s.clearAgentDraft,
  })))

  const storedDraft = useWorkbenchStore((s) => s.agentDrafts[pane.uid])
  const ag = agentSnapshots[pane.uid]
  const [prompt, setPrompt] = useState(() => storedDraft?.prompt ?? '')
  const [images, setImages] = useState<GUIImageAttachment[]>(() => storedDraft?.images ?? [])
  const [pastes, setPastes] = useState<LongPaste[]>(() => storedDraft?.pastes ?? [])
  const [effort, setEffort] = useState(() => storedDraft?.effort ?? '')
  const [planOpen, setPlanOpen] = useState(true)
  const [showJumpBottom, setShowJumpBottom] = useState(false)

  // Floating overlays: Session History, Checkpoint Rewind & Agent Switcher (opened via slash commands)
  const [historyOpen, setHistoryOpen] = useState(false)
  const [historyQuery, setHistoryQuery] = useState('')
  const [sessions, setSessions] = useState<GUIAgentSessionDTO[]>([])
  const [rewindOpen, setRewindOpen] = useState(false)
  const [rewindPoints, setRewindPoints] = useState<GUIRewindPointDTO[]>([])
  const [restoreFiles, setRestoreFiles] = useState(true)
  const [agentSwitcherOpen, setAgentSwitcherOpen] = useState(false)

  const scrollRef = useRef<HTMLDivElement>(null)
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const stickBottomRef = useRef(true)
  const prevEffortSyncRef = useRef<{ key: string; effort: string } | null>(null)
  const historyReqSeqRef = useRef(0)
  const historyTimerRef = useRef<number | null>(null)
  const historyWrapRef = useRef<HTMLDivElement>(null)
  const rewindWrapRef = useRef<HTMLDivElement>(null)
  const agentSwitcherWrapRef = useRef<HTMLDivElement>(null)
  const didMountDraftRef = useRef(false)

  useEffect(() => {
    if (!didMountDraftRef.current) {
      didMountDraftRef.current = true
      return
    }
    if (!prompt && pastes.length === 0 && images.length === 0 && !effort) {
      clearAgentDraft(pane.uid)
    } else {
      setAgentDraft(pane.uid, { prompt, pastes, images, effort })
    }
  }, [pane.uid, prompt, pastes, images, effort, setAgentDraft, clearAgentDraft])

  useEffect(() => {
    if (!historyOpen && !rewindOpen && !agentSwitcherOpen) return
    const onDocDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (historyOpen && historyWrapRef.current && !historyWrapRef.current.contains(target)) {
        setHistoryOpen(false)
      }
      if (rewindOpen && rewindWrapRef.current && !rewindWrapRef.current.contains(target)) {
        setRewindOpen(false)
      }
      if (agentSwitcherOpen && agentSwitcherWrapRef.current && !agentSwitcherWrapRef.current.contains(target)) {
        setAgentSwitcherOpen(false)
      }
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        setHistoryOpen(false)
        setRewindOpen(false)
        setAgentSwitcherOpen(false)
      }
    }
    document.addEventListener('mousedown', onDocDown)
    window.addEventListener('keydown', onKey, true)
    return () => {
      document.removeEventListener('mousedown', onDocDown)
      window.removeEventListener('keydown', onKey, true)
    }
  }, [historyOpen, rewindOpen, agentSwitcherOpen])

  useEffect(() => {
    void refreshAgent(pane.uid)
  }, [pane.uid, refreshAgent])

  useEffect(() => {
    return () => {
      if (historyTimerRef.current !== null) {
        window.clearTimeout(historyTimerRef.current)
      }
    }
  }, [])

  useEffect(() => {
    if (pendingCitation && pendingCitation.targetKind === 'agent' && pane.active) {
      setPrompt((prev) => (prev ? `${prev} ${pendingCitation.text} ` : `${pendingCitation.text} `))
      clearCitation()
      textareaRef.current?.focus()
    }
  }, [pendingCitation, pane.active, clearCitation])

  useEffect(() => {
    if (!ag) return
    const syncKey = `${pane.uid}:${ag.agentId || ''}:${ag.sessionId || ''}`
    const serverEffort = ag.reasoningEffort || ''
    const prev = prevEffortSyncRef.current
    if (!prev || prev.key !== syncKey || prev.effort !== serverEffort) {
      prevEffortSyncRef.current = { key: syncKey, effort: serverEffort }
      setEffort(serverEffort)
    }
  }, [pane.uid, ag?.agentId, ag?.sessionId, ag?.reasoningEffort, ag])

  const items = ag?.items || []
  const perms = ag?.permissions || []
  const plan = ag?.plan || []
  const queued = ag?.queued || []
  const availableModels = ag?.availableModels || []
  const availableAgents = ag?.availableAgents || []
  const slashCommands = useMemo<GUISlashCommandDTO[]>(() => {
    const guiCommands: GUISlashCommandDTO[] = [
      { name: '/history', description: 'Browse and resume saved sessions' },
      { name: '/resume', description: 'Resume a previous session' },
      { name: '/rewind', description: 'Open checkpoint rewind picker (or /rewind <id>)' },
      { name: '/compact', description: 'Compact conversation context to save tokens' },
      { name: '/clear', description: 'Clear conversation transcript' },
    ]
    if (availableAgents.length > 0) {
      guiCommands.push({ name: '/agent', description: 'Switch agent runtime (Native / ACP)' })
    }
    const seen = new Set<string>()
    const merged: GUISlashCommandDTO[] = []
    for (const c of [...guiCommands, ...(ag?.slashCommands || [])]) {
      const key = c.name.toLowerCase()
      if (seen.has(key)) continue
      seen.add(key)
      merged.push(c)
    }
    return merged
  }, [ag?.slashCommands, availableAgents.length])
  const launchTools = snapshot?.launchTools || []
  const activeWS = snapshot?.workspaces?.find((w) => w.id === pane.workspaceId) || snapshot?.workspaces?.find((w) => w.active)

  const groupedEntries = useMemo(() => groupTranscriptItems(items), [items])

  const loadSessions = async (q = '') => {
    if (!activeProjectId) return
    const seq = ++historyReqSeqRef.current
    try {
      const res = await callRPC<GUIAgentSessionsResponse>(activeProjectId, 'gui.agent.sessions', {
        target: pane.uid,
        query: q,
        limit: 40,
      })
      if (seq === historyReqSeqRef.current) {
        setSessions(res.sessions || [])
      }
    } catch (err) {
      if (seq === historyReqSeqRef.current) {
        toast(err instanceof Error ? err.message : 'Failed to load sessions', 'danger')
      }
    }
  }

  const loadRewinds = async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIAgentRewindsResponse>(activeProjectId, 'gui.agent.rewinds', {
        target: pane.uid,
      })
      setRewindPoints(res.points || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load checkpoints', 'danger')
    }
  }

  const handleRewind = async (pt: GUIRewindPointDTO) => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<{ ok: boolean; message?: string }>(activeProjectId, 'gui.agent.rewind', {
        target: pane.uid,
        checkpointId: pt.checkpointId,
        beforeNodeId: pt.beforeNodeId,
        restoreFiles,
      })
      setRewindOpen(false)
      await refreshAgent(pane.uid)
      toast(res.message || 'Rewound session', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Rewind failed', 'danger')
    }
  }

  const lastItemTextLen = items.length > 0 ? (items[items.length - 1].text || '').length : 0

  useEffect(() => {
    if (stickBottomRef.current && scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight
    }
  }, [items.length, perms.length, ag?.turnActive, ag?.revision, lastItemTextLen])

  const handleScroll = () => {
    const el = scrollRef.current
    if (!el) return
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight
    stickBottomRef.current = dist < 90
    setShowJumpBottom(dist > 160)
  }

  const jumpToBottom = () => {
    stickBottomRef.current = true
    setShowJumpBottom(false)
    if (scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight
    }
  }

  const handleSubmit = async (queue = false) => {
    const parts = [...pastes.map((p) => p.text), prompt.trim()].filter(Boolean)
    const finalPrompt = parts.join('\n\n')
    if (!finalPrompt && images.length === 0) return

    // Intercept GUI-native slash commands cleanly before dispatching to LLM.
    if (!queue && pastes.length === 0 && images.length === 0 && finalPrompt.startsWith('/')) {
      const match = /^(\/\S+)(?:\s+([\s\S]*))?$/.exec(finalPrompt)
      const cmd = match?.[1].toLowerCase() || ''
      const arg = (match?.[2] || '').trim()
      if (cmd === '/history' || cmd === '/resume') {
        setPrompt('')
        clearAgentDraft(pane.uid)
        setRewindOpen(false)
        setAgentSwitcherOpen(false)
        setHistoryQuery(arg)
        setHistoryOpen(true)
        void loadSessions(arg)
        return
      }
      if (cmd === '/rewind' && !arg) {
        setPrompt('')
        clearAgentDraft(pane.uid)
        setHistoryOpen(false)
        setAgentSwitcherOpen(false)
        setRewindOpen(true)
        void loadRewinds()
        return
      }
      if (cmd === '/clear' && !arg) {
        setPrompt('')
        clearAgentDraft(pane.uid)
        await agentOp(pane.uid, 'clear')
        return
      }
      if (cmd === '/compact' && !arg) {
        setPrompt('')
        clearAgentDraft(pane.uid)
        await agentOp(pane.uid, 'compact')
        return
      }
      if (cmd === '/agent') {
        setPrompt('')
        clearAgentDraft(pane.uid)
        if (arg) {
          const hit = availableAgents.find(
            (a) => a.id.toLowerCase() === arg.toLowerCase() || a.label.toLowerCase() === arg.toLowerCase(),
          )
          if (hit) {
            await agentOp(pane.uid, 'switch', { value: hit.id })
            return
          }
        }
        setHistoryOpen(false)
        setRewindOpen(false)
        setAgentSwitcherOpen(true)
        return
      }
    }

    setPrompt('')
    setPastes([])
    const attach = images
    setImages([])
    clearAgentDraft(pane.uid)
    stickBottomRef.current = true
    await sendAgentPrompt(pane.uid, finalPrompt, {
      images: attach.length > 0 ? attach : undefined,
      queue,
      followUp: queue,
      effort: effort || undefined,
    })
  }

  const ctxWindow = ag?.contextWindow || ag?.fallbackWindow || 0
  const ctxPct = ctxWindow > 0 ? Math.min(100, Math.round(((ag?.lastPrompt || 0) / ctxWindow) * 100)) : 0
  const cachePct = ag && ag.lastPrompt > 0 ? Math.min(100, Math.round((ag.lastCacheRead / ag.lastPrompt) * 100)) : 0

  const planDone = plan.filter((p) => p.status === 'completed').length
  const planPct = plan.length > 0 ? Math.round((planDone / plan.length) * 100) : 0

  const quoteIntoPrompt = (text: string) => {
    const quoted = text.split('\n').slice(0, 6).map((l) => `> ${l}`).join('\n')
    setPrompt((prev) => (prev ? `${prev}\n\n${quoted}\n` : `${quoted}\n`))
    textareaRef.current?.focus()
  }

  const displayAgentName = !ag?.agentName || ag.agentName.toLowerCase() === 'dodo' ? 'Sheep' : ag.agentName

  return (
    <div className="relative flex flex-col w-full h-full min-w-0 min-h-0" style={{ background: 'transparent' }}>
      {/* Floating History Overlay (/history, /resume) */}
      {historyOpen && (
        <div
          ref={historyWrapRef}
          data-testid="agent-history-panel"
          className="dodo-glass-sheet absolute top-3 left-1/2 -translate-x-1/2 z-40 w-[380px] max-w-[calc(100%-24px)] p-3 flex flex-col gap-2 max-h-80"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12px] font-semibold inline-flex items-center gap-1.5">
              <History size={13} style={{ color: 'var(--accent)' }} />
              <span>Session History</span>
              <kbd className="dodo-kbd text-[9.5px] h-[16px] px-1">/history</kbd>
            </span>
            <button type="button" onClick={() => setHistoryOpen(false)} style={{ color: 'var(--muted)' }} className="cursor-pointer">
              <X size={14} />
            </button>
          </div>
          <div className="relative">
            <Search size={11} className="absolute left-2.5 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
            <input
              autoFocus
              value={historyQuery}
              onChange={(e) => {
                const nextQ = e.target.value
                setHistoryQuery(nextQ)
                if (historyTimerRef.current !== null) {
                  window.clearTimeout(historyTimerRef.current)
                }
                historyTimerRef.current = window.setTimeout(() => {
                  void loadSessions(nextQ)
                }, 200)
              }}
              placeholder="Search saved sessions..."
              className="w-full h-7 pl-7 pr-2 rounded-[7px] text-[11.5px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
          </div>
          <div className="flex-1 overflow-y-auto flex flex-col gap-1">
            {sessions.length === 0 ? (
              <div className="text-[11.5px] py-3 text-center" style={{ color: 'var(--muted)' }}>
                No saved sessions found.
              </div>
            ) : (
              sessions.map((s) => (
                <div
                  key={s.sessionId}
                  className="px-2.5 py-2 rounded-[8px] flex items-center justify-between gap-2"
                  style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="text-[12px] font-medium truncate">{s.title || s.sessionId}</div>
                    <div className="text-[10px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {s.model || ''}{s.turnCount ? ` · ${s.turnCount} turns` : ''}{s.totalCostUsd ? ` · $${s.totalCostUsd.toFixed(4)}` : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      void agentOp(pane.uid, 'resume', { value: s.sessionId })
                      setHistoryOpen(false)
                    }}
                    className="h-6 px-2.5 rounded-full text-[10.5px] font-semibold shrink-0 cursor-pointer"
                    style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                  >
                    Resume
                  </button>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {/* Floating Rewind Overlay (/rewind) */}
      {rewindOpen && (
        <div
          ref={rewindWrapRef}
          data-testid="agent-rewind-panel"
          className="dodo-glass-sheet absolute top-3 left-1/2 -translate-x-1/2 z-40 w-[380px] max-w-[calc(100%-24px)] p-3 flex flex-col gap-2 max-h-80"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12px] font-semibold inline-flex items-center gap-1.5">
              <RotateCcw size={13} style={{ color: 'var(--warning)' }} />
              <span>Rewind Checkpoints</span>
              <kbd className="dodo-kbd text-[9.5px] h-[16px] px-1">/rewind</kbd>
            </span>
            <div className="flex items-center gap-2.5">
              <label className="inline-flex items-center gap-1 text-[10.5px]" style={{ color: 'var(--muted)' }}>
                <input type="checkbox" checked={restoreFiles} onChange={(e) => setRestoreFiles(e.target.checked)} />
                Restore files
              </label>
              <button type="button" onClick={() => setRewindOpen(false)} style={{ color: 'var(--muted)' }} className="cursor-pointer">
                <X size={14} />
              </button>
            </div>
          </div>
          <div className="flex-1 overflow-y-auto flex flex-col gap-1">
            {rewindPoints.length === 0 ? (
              <div className="text-[11.5px] py-3 text-center" style={{ color: 'var(--muted)' }}>
                No rewind points in this session yet.
              </div>
            ) : (
              rewindPoints.map((pt, idx) => (
                <div
                  key={`${pt.checkpointId}-${pt.beforeNodeId}-${idx}`}
                  className="px-2.5 py-2 rounded-[8px] flex items-center justify-between gap-2"
                  style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="text-[12px] font-medium truncate">{pt.prompt || '(turn)'}</div>
                    <div className="text-[10px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {pt.filesCount} file(s){pt.files?.length ? `: ${pt.files.slice(0, 3).join(', ')}` : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => void handleRewind(pt)}
                    className="h-6 px-2.5 rounded-full text-[10.5px] font-semibold shrink-0 cursor-pointer"
                    style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
                  >
                    Rewind
                  </button>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {/* Floating Agent Switcher Overlay (/agent) */}
      {agentSwitcherOpen && (
        <div
          ref={agentSwitcherWrapRef}
          data-testid="agent-switcher-panel"
          className="dodo-glass-sheet absolute top-3 left-1/2 -translate-x-1/2 z-40 w-[300px] max-w-[calc(100%-24px)] p-3 flex flex-col gap-2"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="text-[12px] font-semibold inline-flex items-center gap-1.5">
              <Sparkles size={13} style={{ color: 'var(--accent)' }} />
              <span>Switch Agent</span>
              <kbd className="dodo-kbd text-[9.5px] h-[16px] px-1">/agent</kbd>
            </span>
            <button type="button" onClick={() => setAgentSwitcherOpen(false)} style={{ color: 'var(--muted)' }} className="cursor-pointer">
              <X size={14} />
            </button>
          </div>
          <div className="flex flex-col gap-1">
            {availableAgents.map((a) => {
              const active = a.id === (ag?.agentId || 'dodo')
              return (
                <button
                  key={a.id}
                  type="button"
                  onClick={() => {
                    void agentOp(pane.uid, 'switch', { value: a.id })
                    setAgentSwitcherOpen(false)
                  }}
                  className="px-2.5 py-2 rounded-[8px] flex items-center justify-between gap-2 text-left text-[12px] hover:bg-[var(--raised)] cursor-pointer"
                  style={{ background: active ? 'var(--selection)' : 'transparent' }}
                >
                  <span className="inline-flex items-center gap-2 min-w-0">
                    <span className="font-medium truncate">{a.label}</span>
                    <span
                      className="px-1.5 py-0.2 rounded text-[9px] uppercase font-semibold shrink-0"
                      style={{ background: 'var(--raised)', color: 'var(--muted)' }}
                    >
                      {a.isNative ? 'native' : 'acp'}
                    </span>
                  </span>
                  {active && <Check size={13} style={{ color: 'var(--accent)' }} className="shrink-0" />}
                </button>
              )
            })}
          </div>
        </div>
      )}

      {/* Sticky Plan Progress Banner */}
      {plan.length > 0 && (
        <div
          className="px-3.5 py-2 text-[11.5px] shrink-0"
          style={{ background: 'color-mix(in srgb, var(--accent) 5%, var(--surface))', borderBottom: '1px solid var(--border)' }}
        >
          <button
            type="button"
            onClick={() => setPlanOpen((v) => !v)}
            className="w-full flex items-center justify-between gap-2 font-semibold"
            style={{ color: 'var(--accent)' }}
          >
            <span className="inline-flex items-center gap-1.5">
              {planOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
              <span>Plan Progress ({planDone}/{plan.length})</span>
            </span>
            <span className="w-24 h-1.5 rounded-full overflow-hidden" style={{ background: 'var(--raised)' }}>
              <span className="block h-full rounded-full transition-all" style={{ width: `${planPct}%`, background: 'var(--success)' }} />
            </span>
          </button>
          {planOpen && (
            <ul className="mt-1.5 pl-4 flex flex-col gap-0.5">
              {plan.map((pe, i) => (
                <li
                  key={i}
                  className="flex items-center gap-1.5 text-[11.5px]"
                  style={{ color: pe.status === 'completed' ? 'var(--muted)' : 'var(--fg)' }}
                >
                  <span style={{ color: pe.status === 'completed' ? 'var(--success)' : pe.status === 'in_progress' ? 'var(--accent)' : 'var(--disabled)' }}>
                    {pe.status === 'completed' ? '✓' : pe.status === 'in_progress' ? '◉' : '○'}
                  </span>
                  <span className={pe.status === 'completed' ? 'line-through opacity-75' : ''}>{pe.content}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {/* Transcript Stream */}
      <div className="relative flex-1 min-h-0">
        <div ref={scrollRef} onScroll={handleScroll} className="w-full h-full overflow-y-auto px-4 py-4">
          <div className="max-w-[960px] w-full mx-auto flex flex-col min-h-full" style={{ gap: 'var(--msg-gap)' }}>
            {items.length === 0 && perms.length === 0 ? (
              <AgentWelcome
                workspaceTitle={activeWS?.title}
                branch={activeWS?.branch}
                launchTools={launchTools}
                onPickPrompt={(text) => {
                  setPrompt(text)
                  textareaRef.current?.focus()
                }}
                onLaunchTool={(id) => void newTab('terminal', id)}
                onLaunchTerminal={() => void newTab('terminal')}
              />
            ) : (
              <>
                {groupedEntries.map((entry) => {
                  if (entry.type === 'tool-group') {
                    return <ToolActivityGroup key={entry.id} items={entry.items} />
                  }
                  const item = entry.item
                  if (item.kind === 'user') {
                    return (
                      <div
                        key={item.id}
                        onContextMenu={(e) => {
                          e.preventDefault()
                          e.stopPropagation()
                          openContextMenu(e.clientX, e.clientY, [
                            { type: 'header', label: 'Your message' },
                            {
                              id: 'um-copy',
                              label: 'Copy Text',
                              icon: <Copy size={13} />,
                              onSelect: () => {
                                void navigator.clipboard?.writeText(item.text)
                                toast('Copied prompt', 'success')
                              },
                            },
                            {
                              id: 'um-edit',
                              label: 'Copy to Composer',
                              icon: <Quote size={13} />,
                              onSelect: () => {
                                setPrompt(item.text)
                                textareaRef.current?.focus()
                              },
                            },
                          ])
                        }}
                        className="group relative rounded-[14px] max-w-[86%] self-end shadow-sm"
                        style={{
                          padding: 'var(--msg-pad)',
                          background: 'var(--selection)',
                          border: '1px solid color-mix(in srgb, var(--accent) 30%, var(--border))',
                        }}
                      >
                        <div className="flex items-center justify-between gap-2 mb-1">
                          <span className="text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--accent)' }}>
                            You
                          </span>
                          <button
                            type="button"
                            onClick={() => {
                              setPrompt(item.text)
                              textareaRef.current?.focus()
                            }}
                            title="Edit & resend"
                            className="opacity-0 group-hover:opacity-100 text-[10px] px-1.5 py-0.5 rounded hover:bg-[var(--raised)]"
                            style={{ color: 'var(--muted)' }}
                          >
                            Reuse
                          </button>
                        </div>
                        <div className="whitespace-pre-wrap break-words text-[var(--ui-fs)]">{item.text}</div>
                      </div>
                    )
                  }
                  if (item.kind === 'thinking') {
                    return <ThinkingBlock key={item.id} item={item} />
                  }
                  if (item.kind === 'tool') {
                    return <ToolCard key={item.id} item={item} />
                  }
                  if (item.kind === 'error') {
                    return (
                      <div
                        key={item.id}
                        className="rounded-[10px] px-3.5 py-2.5 text-[12px] whitespace-pre-wrap"
                        style={{
                          background: 'color-mix(in srgb, var(--danger) 10%, var(--surface))',
                          border: '1px solid color-mix(in srgb, var(--danger) 48%, transparent)',
                          color: 'var(--danger)',
                        }}
                      >
                        {item.text}
                      </div>
                    )
                  }
                  if (item.kind === 'system') {
                    return (
                      <div
                        key={item.id}
                        className="text-[11px] px-3 py-1 rounded-full text-center mx-auto"
                        style={{ background: 'var(--raised)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                      >
                        {item.text}
                      </div>
                    )
                  }
                  return (
                    <div
                      key={item.id}
                      onContextMenu={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        openContextMenu(e.clientX, e.clientY, [
                          { type: 'header', label: displayAgentName },
                          {
                            id: 'am-copy',
                            label: 'Copy Markdown',
                            icon: <Copy size={13} />,
                            onSelect: () => {
                              void navigator.clipboard?.writeText(item.text)
                              toast('Copied Markdown', 'success')
                            },
                          },
                          {
                            id: 'am-quote',
                            label: 'Quote in Composer',
                            icon: <Quote size={13} />,
                            onSelect: () => quoteIntoPrompt(item.text),
                          },
                        ])
                      }}
                      className="group relative max-w-full"
                    >
                      <div className="flex items-center justify-between gap-2 mb-1.5">
                        <div className="flex items-center gap-1.5">
                          <span
                            className="w-5 h-5 rounded-[6px] flex items-center justify-center"
                            style={{ background: 'color-mix(in srgb, var(--accent) 14%, transparent)', color: 'var(--accent)' }}
                          >
                            <Bot size={12} />
                          </span>
                          <span className="text-[11.5px] font-semibold" style={{ color: 'var(--fg)' }}>
                            {displayAgentName}
                          </span>
                        </div>
                        <div className="opacity-0 group-hover:opacity-100 flex items-center gap-1 transition-opacity">
                          <button
                            type="button"
                            onClick={() => quoteIntoPrompt(item.text)}
                            className="h-6 px-1.5 rounded-[6px] inline-flex items-center gap-1 text-[10px] hover:bg-[var(--raised)]"
                            style={{ color: 'var(--muted)' }}
                          >
                            <Quote size={10} />
                            <span>Quote</span>
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              void navigator.clipboard?.writeText(item.text)
                              toast('Copied message', 'success')
                            }}
                            className="h-6 px-1.5 rounded-[6px] inline-flex items-center gap-1 text-[10px] hover:bg-[var(--raised)]"
                            style={{ color: 'var(--muted)' }}
                          >
                            <Copy size={10} />
                            <span>Copy</span>
                          </button>
                        </div>
                      </div>

                      <div className="dodo-md pl-6">
                        <ReactMarkdown
                          remarkPlugins={[remarkGfm]}
                          components={{
                            a({ href, children, ...rest }) {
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
                            pre({ children }) {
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
                          }}
                        >
                          {item.text}
                        </ReactMarkdown>
                      </div>
                    </div>
                  )
                })}

                {/* Inline Permission Approval Cards */}
                {perms.map((perm) => (
                  <PermissionCard
                    key={perm.id}
                    perm={perm}
                    onDecision={(dec) => void approvePermission(pane.uid, perm.id, dec)}
                  />
                ))}

                {ag?.turnActive && perms.length === 0 && (
                  <div className="pl-6 inline-flex items-center gap-2 text-[12px]" style={{ color: 'var(--muted)' }}>
                    <Loader2 size={13} className="animate-spin" style={{ color: 'var(--accent)' }} />
                    <span>Generating response...</span>
                  </div>
                )}
              </>
            )}
          </div>
        </div>

        {/* Floating Jump-to-Latest Button */}
        {showJumpBottom && (
          <button
            type="button"
            onClick={jumpToBottom}
            className="dodo-context-menu absolute bottom-3 left-1/2 -translate-x-1/2 h-7 px-3 rounded-full text-[11px] font-medium inline-flex items-center gap-1.5 hover:brightness-95 transition"
            style={{ color: 'var(--fg)' }}
          >
            <ArrowDown size={12} style={{ color: 'var(--accent)' }} />
            <span>Jump to latest</span>
          </button>
        )}
      </div>

      {/* Redesigned Composer Capsule */}
      <AgentComposer
        projectId={activeProjectId}
        workspaceId={pane.workspaceId}
        prompt={prompt}
        setPrompt={setPrompt}
        images={images}
        setImages={setImages}
        pastes={pastes}
        setPastes={setPastes}
        queued={queued}
        turnActive={!!ag?.turnActive}
        availableModels={availableModels}
        providerId={ag?.providerId}
        model={ag?.model}
        mode={ag?.mode || 'auto'}
        effort={effort}
        onChangeModel={(pid, mod) => void agentOp(pane.uid, 'model', { providerId: pid, value: mod })}
        onChangeMode={(m) => void agentOp(pane.uid, 'mode', { value: m })}
        onChangeEffort={setEffort}
        onSubmit={(q) => void handleSubmit(q)}
        onCancel={() => void agentOp(pane.uid, 'cancel')}
        onCompact={() => void agentOp(pane.uid, 'compact')}
        slashCommands={slashCommands}
        ctxPct={ctxPct}
        ctxUsed={ag?.lastPrompt || 0}
        ctxWindow={ctxWindow}
        cachePct={cachePct}
        costUsd={ag?.costUsd}
        hasPricing={ag?.hasPricing}
        speedTps={ag?.outputTokensPerSecond}
        stateLabel={ag?.state || 'ready'}
        textareaRef={textareaRef}
      />
    </div>
  )
}
