import React, { useCallback, useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  CheckCircle2,
  ExternalLink,
  GitBranch,
  GitMerge,
  KanbanSquare,
  Layers,
  ListChecks,
  Network,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Square,
  Workflow,
  X,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import type {
  GUIWorkflowActionResponse,
  GUIWorkflowScheduleDTO,
  MuxPSResponseDTO,
  MuxWorkspacePSInfoDTO,
  OrchEventDTO,
  OrchGateDTO,
  OrchResponseDTO,
  OrchRunDTO,
  OrchTaskDTO,
} from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'

type TasksViewMode = 'kanban' | 'dag' | 'diff' | 'ps' | 'workflows'

const EXAMPLE_WORKFLOW_YAML = `name: example-review
max_parallel: 2
tasks:
  inspect:
    agent: sheep
    worktree: current
    prompt: Inspect recent changes and summarize potential risks.
  verify:
    agent: sheep
    worktree: current
    depends_on: [inspect]
    prompt: Run unit tests and confirm everything passes.
`

type KanbanColID = 'pending' | 'running' | 'blocked' | 'done' | 'failed'

function taskColumn(task: OrchTaskDTO): KanbanColID {
  const hasOpenGate = (task.gates || []).some((g) => !g.resolution)
  if (hasOpenGate || task.status === 'blocked' || task.status === 'unknown') return 'blocked'
  if (task.status === 'running' || task.status === 'dispatching') return 'running'
  if (task.status === 'succeeded') return 'done'
  if (task.status === 'failed' || task.status === 'cancelled') return 'failed'
  return 'pending'
}

function statusColor(status: string): string {
  switch (status) {
    case 'running':
    case 'dispatching':
      return 'var(--accent)'
    case 'succeeded':
      return 'var(--success)'
    case 'blocked':
    case 'unknown':
      return 'var(--warning)'
    case 'failed':
    case 'cancelled':
      return 'var(--danger)'
    default:
      return 'var(--muted)'
  }
}

function computeDAGLayers(tasks: OrchTaskDTO[]): {
  layers: OrchTaskDTO[][]
  nodePos: Map<string, { col: number; row: number }>
} {
  const byId = new Map<string, OrchTaskDTO>()
  for (const t of tasks) byId.set(t.taskId, t)

  const memo = new Map<string, number>()
  const visiting = new Set<string>()
  const depthOf = (id: string): number => {
    if (memo.has(id)) return memo.get(id)!
    if (visiting.has(id)) return 0
    visiting.add(id)
    const t = byId.get(id)
    let maxD = 0
    for (const dep of t?.dependsOn || []) {
      if (byId.has(dep)) maxD = Math.max(maxD, depthOf(dep) + 1)
    }
    visiting.delete(id)
    memo.set(id, maxD)
    return maxD
  }

  const buckets: OrchTaskDTO[][] = []
  for (const t of tasks) {
    const col = depthOf(t.taskId)
    while (buckets.length <= col) buckets.push([])
    buckets[col].push(t)
  }
  const nodePos = new Map<string, { col: number; row: number }>()
  buckets.forEach((colTasks, col) => {
    colTasks.forEach((t, row) => nodePos.set(t.taskId, { col, row }))
  })
  return { layers: buckets, nodePos }
}

export const TasksDrawer: React.FC = () => {
  const {
    activeProjectId,
    tasksDrawerOpen,
    orchestrationRevision,
    setTasksDrawerOpen,
    switchWorkspace,
    focusPane,
    toast,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    tasksDrawerOpen: s.tasksDrawerOpen,
    orchestrationRevision: s.orchestrationRevision,
    setTasksDrawerOpen: s.setTasksDrawerOpen,
    switchWorkspace: s.switchWorkspace,
    focusPane: s.focusPane,
    toast: s.toast,
  })))

  const [runs, setRuns] = useState<OrchRunDTO[]>([])
  const [selectedRunId, setSelectedRunId] = useState<string>('')
  const [selectedTaskId, setSelectedTaskId] = useState<string>('')
  const [view, setView] = useState<TasksViewMode>('kanban')
  const [loading, setLoading] = useState(false)

  const [diffOutput, setDiffOutput] = useState('')
  const [events, setEvents] = useState<OrchEventDTO[]>([])
  const [gateCustomInput, setGateCustomInput] = useState<Record<string, string>>({})

  const [createMode, setCreateMode] = useState<null | 'run' | 'task'>(null)
  const [runTitle, setRunTitle] = useState('')
  const [runLimit, setRunLimit] = useState(3)

  const [taskTitle, setTaskTitle] = useState('')
  const [taskSpec, setTaskSpec] = useState('')
  const [taskAgent, setTaskAgent] = useState('dodo')
  const [taskWorktree, setTaskWorktree] = useState('new')
  const [taskDepends, setTaskDepends] = useState<string[]>([])

  const [psWorkspaces, setPsWorkspaces] = useState<MuxWorkspacePSInfoDTO[]>([])
  const [wfYaml, setWfYaml] = useState(EXAMPLE_WORKFLOW_YAML)
  const [wfEveryMin, setWfEveryMin] = useState(30)
  const [wfSchedules, setWfSchedules] = useState<GUIWorkflowScheduleDTO[]>([])

  useEffect(() => {
    setDiffOutput('')
    setEvents([])
    setSelectedTaskId('')
  }, [selectedRunId])

  const loadPS = useCallback(async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<MuxPSResponseDTO>(activeProjectId, 'mux.ps', { noCache: true })
      setPsWorkspaces(res.workspaces || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load worktree status', 'danger')
    }
  }, [activeProjectId, toast])

  const loadWorkflows = useCallback(async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIWorkflowActionResponse>(activeProjectId, 'gui.workflow.action', { op: 'list' })
      setWfSchedules(res.schedules || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load schedules', 'danger')
    }
  }, [activeProjectId, toast])

  useEffect(() => {
    if (!tasksDrawerOpen) return
    if (view === 'ps') void loadPS()
    if (view === 'workflows') void loadWorkflows()
  }, [tasksDrawerOpen, view, loadPS, loadWorkflows])

  const loadRuns = useCallback(async () => {
    if (!activeProjectId) return
    setLoading(true)
    try {
      const res = await callRPC<OrchResponseDTO>(activeProjectId, 'mux.orchestration', {
        op: 'run.list',
      })
      const list = res.runs || []
      setRuns(list)
      setSelectedRunId((prev) => {
        if (prev && list.some((r) => r.runId === prev)) return prev
        return list[0]?.runId || ''
      })
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load runs', 'danger')
    } finally {
      setLoading(false)
    }
  }, [activeProjectId, toast])

  useEffect(() => {
    if (!tasksDrawerOpen) return
    void loadRuns()
  }, [tasksDrawerOpen, orchestrationRevision, loadRuns])

  const activeRun = useMemo(
    () => runs.find((r) => r.runId === selectedRunId) || runs[0] || null,
    [runs, selectedRunId],
  )
  const tasks = useMemo(() => activeRun?.tasks || [], [activeRun])

  const selectedTask = useMemo(
    () => tasks.find((t) => t.taskId === selectedTaskId) || null,
    [tasks, selectedTaskId],
  )

  const grouped = useMemo(() => {
    const map: Record<KanbanColID, OrchTaskDTO[]> = {
      pending: [],
      running: [],
      blocked: [],
      done: [],
      failed: [],
    }
    for (const t of tasks) map[taskColumn(t)].push(t)
    return map
  }, [tasks])

  const dag = useMemo(() => computeDAGLayers(tasks), [tasks])

  const handleResolveGate = async (gate: OrchGateDTO, choice: string) => {
    if (!activeProjectId || !choice.trim()) return
    try {
      await callRPC(activeProjectId, 'mux.orchestration', {
        op: 'gate.resolve',
        id: gate.gateId,
        choice: choice.trim(),
      })
      setGateCustomInput((prev) => ({ ...prev, [gate.gateId]: '' }))
      await loadRuns()
      toast('Decision gate resolved', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to resolve gate', 'danger')
    }
  }

  const handleStopWorker = async (workerId?: string) => {
    if (!activeProjectId || !workerId) return
    try {
      await callRPC(activeProjectId, 'mux.orchestration', { op: 'worker.stop', id: workerId })
      await loadRuns()
      toast('Worker stopped', 'info')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to stop worker', 'danger')
    }
  }

  const handleRetryTask = async (task: OrchTaskDTO) => {
    if (!activeProjectId || !activeRun) return
    try {
      await callRPC(activeProjectId, 'mux.orchestration', {
        op: 'task.retry',
        run: activeRun.runId,
        id: task.taskId,
      })
      await loadRuns()
      toast(`Retrying ${task.title}`, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to retry task', 'danger')
    }
  }

  const handleCreateRun = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeProjectId || !runTitle.trim()) return
    try {
      const res = await callRPC<OrchResponseDTO>(activeProjectId, 'mux.orchestration', {
        op: 'run.create',
        title: runTitle.trim(),
        limit: Math.max(1, Math.min(64, runLimit || 3)),
      })
      setRunTitle('')
      setCreateMode(null)
      await loadRuns()
      if (res.runId) setSelectedRunId(res.runId)
      toast('Created orchestration run', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to create run', 'danger')
    }
  }

  const handleCreateTask = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!activeProjectId || !taskTitle.trim() || !taskSpec.trim()) return
    try {
      const payload = activeRun
        ? {
            op: 'task.create',
            run: activeRun.runId,
            title: taskTitle.trim(),
            spec: taskSpec.trim(),
            agent: taskAgent,
            worktree: taskWorktree,
            depends: taskDepends,
          }
        : {
            op: 'worker.start',
            title: taskTitle.trim(),
            spec: taskSpec.trim(),
            agent: taskAgent,
            worktree: taskWorktree,
          }
      const res = await callRPC<OrchResponseDTO>(activeProjectId, 'mux.orchestration', payload)
      setTaskTitle('')
      setTaskSpec('')
      setTaskDepends([])
      setCreateMode(null)
      await loadRuns()
      if (res.runId) setSelectedRunId(res.runId)
      toast(activeRun ? 'Task added to run' : 'Worker launched', 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to create task', 'danger')
    }
  }

  const handleRunGitOp = async (op: 'run.diff' | 'run.integrate' | 'run.verify' | 'run.events') => {
    if (!activeProjectId || !activeRun) return
    try {
      const res = await callRPC<OrchResponseDTO>(
        activeProjectId,
        'mux.orchestration',
        op === 'run.events' ? { op, run: activeRun.runId } : { op, id: activeRun.runId },
      )
      if (op === 'run.events') {
        setEvents(res.events || [])
      } else {
        setDiffOutput(res.output || '(no output)')
        if (op === 'run.integrate') {
          toast('Integration complete', 'success')
          await loadRuns()
        } else if (op === 'run.verify') {
          toast('Verification passed', 'success')
        }
      }
    } catch (err) {
      setDiffOutput(err instanceof Error ? err.message : String(err))
      toast(err instanceof Error ? err.message : `${op} failed`, 'danger')
    }
  }

  if (!tasksDrawerOpen) return null

  const renderGateCard = (gate: OrchGateDTO) => (
    <div
      key={gate.gateId}
      className="mt-2 p-2 rounded-[var(--radius-sm)] flex flex-col gap-1.5"
      style={{
        background: 'color-mix(in srgb, var(--warning) 12%, var(--bg))',
        border: '1px solid color-mix(in srgb, var(--warning) 55%, transparent)',
      }}
    >
      <div className="flex items-center gap-1 text-[10.5px] font-semibold" style={{ color: 'var(--warning)' }}>
        <AlertTriangle size={11} />
        <span>Decision Gate</span>
      </div>
      <div className="text-[11.5px] leading-snug">{gate.question}</div>
      {(gate.options || []).length > 0 && (
        <div className="flex flex-wrap gap-1">
          {(gate.options || []).map((opt) => (
            <button
              key={opt}
              type="button"
              onClick={() => void handleResolveGate(gate, opt)}
              className="h-6 px-2 rounded text-[10.5px] font-medium hover:opacity-90"
              style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
            >
              {opt}
            </button>
          ))}
        </div>
      )}
      <div className="flex gap-1">
        <input
          value={gateCustomInput[gate.gateId] || ''}
          onChange={(e) => setGateCustomInput((prev) => ({ ...prev, [gate.gateId]: e.target.value }))}
          placeholder="Custom answer..."
          className="h-6 flex-1 min-w-0 px-1.5 rounded text-[11px] outline-none"
          style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
        />
        <button
          type="button"
          onClick={() => void handleResolveGate(gate, gateCustomInput[gate.gateId] || '')}
          className="h-6 px-2 rounded text-[10.5px] font-medium"
          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
        >
          Resolve
        </button>
      </div>
    </div>
  )

  const renderTaskCard = (task: OrchTaskDTO) => {
    const cur = (task.attempts || [])[Math.max(0, (task.attempts || []).length - 1)]
    const openGates = (task.gates || []).filter((g) => !g.resolution)
    return (
      <div
        key={task.taskId}
        onClick={() => setSelectedTaskId(task.taskId)}
        className="p-2.5 rounded-[var(--radius-sm)] flex flex-col gap-1.5 cursor-pointer"
        style={{
          background: 'var(--surface)',
          borderStyle: 'solid',
          borderTopWidth: 1,
          borderRightWidth: 1,
          borderBottomWidth: 1,
          borderLeftWidth: 3,
          borderTopColor: selectedTaskId === task.taskId ? 'var(--accent)' : 'var(--border)',
          borderRightColor: selectedTaskId === task.taskId ? 'var(--accent)' : 'var(--border)',
          borderBottomColor: selectedTaskId === task.taskId ? 'var(--accent)' : 'var(--border)',
          borderLeftColor: statusColor(openGates.length > 0 ? 'blocked' : task.status),
        }}
      >
        <div className="flex items-start justify-between gap-1.5">
          <span className="text-[12px] font-semibold leading-snug">{task.title}</span>
          <span className="text-[9.5px] uppercase font-semibold shrink-0" style={{ color: statusColor(task.status) }}>
            {task.status}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-1 text-[10px] font-mono-code" style={{ color: 'var(--muted)' }}>
          <span className="px-1 rounded" style={{ background: 'var(--raised)', color: 'var(--fg)' }}>
            {task.agent}
          </span>
          <span className="px-1 rounded" style={{ background: 'var(--bg)' }}>
            {task.worktree}
          </span>
          {(task.attempts || []).length > 0 && <span>#{(task.attempts || []).length}</span>}
        </div>
        {task.reason && (
          <div className="text-[10.5px] truncate" style={{ color: 'var(--warning)' }}>
            {task.reason}
          </div>
        )}
        {openGates.map(renderGateCard)}
        <div className="flex items-center gap-1 pt-0.5">
          {cur?.paneUid && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                void focusPane(cur.paneUid!)
                setTasksDrawerOpen(false)
              }}
              className="h-6 px-1.5 rounded text-[10px] flex items-center gap-1 hover:bg-[var(--selection)]"
              style={{ background: 'var(--raised)', color: 'var(--accent)' }}
            >
              <ExternalLink size={10} />
              <span>Pane</span>
            </button>
          )}
          {(task.status === 'running' || task.status === 'dispatching') && cur?.workerId && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                void handleStopWorker(cur.workerId)
              }}
              className="h-6 px-1.5 rounded text-[10px] flex items-center gap-1 hover:bg-[var(--selection)]"
              style={{ background: 'var(--raised)', color: 'var(--danger)' }}
            >
              <Square size={9} />
              <span>Stop</span>
            </button>
          )}
          {(task.status === 'failed' || task.status === 'cancelled' || task.status === 'unknown') && openGates.length === 0 && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation()
                void handleRetryTask(task)
              }}
              className="h-6 px-1.5 rounded text-[10px] flex items-center gap-1 hover:bg-[var(--selection)]"
              style={{ background: 'var(--raised)', color: 'var(--fg)' }}
            >
              <RotateCcw size={10} />
              <span>Retry</span>
            </button>
          )}
        </div>
      </div>
    )
  }

  // DAG SVG layout metrics
  const CARD_W = 210
  const CARD_H = 74
  const GAP_X = 64
  const GAP_Y = 24
  const PAD = 24
  const svgW = Math.max(480, dag.layers.length * (CARD_W + GAP_X) + PAD * 2)
  const maxRows = Math.max(1, ...dag.layers.map((l) => l.length))
  const svgH = Math.max(260, maxRows * (CARD_H + GAP_Y) + PAD * 2)

  return (
    <div className="fixed inset-0 z-50 flex justify-end" data-testid="tasks-drawer">
      <div className="absolute inset-0 bg-black/35 backdrop-blur-[3px]" onClick={() => setTasksDrawerOpen(false)} />
      <div
        className="dodo-glass-sheet dodo-slide-right relative m-2 w-[92vw] max-w-5xl h-[calc(100%-16px)] flex flex-col overflow-hidden"
        style={{ color: 'var(--fg)' }}
      >
        {/* Header */}
        <div
          className="px-4 py-2.5 flex flex-wrap items-center justify-between gap-2 shrink-0"
          style={{ background: 'var(--glass-pane-header)', borderBottom: '1px solid var(--glass-border)' }}
        >
          <div className="flex items-center gap-2 min-w-0">
            <ListChecks size={16} style={{ color: 'var(--accent)' }} />
            <span className="font-semibold text-[14px]">Tasks & Orchestration</span>
            {runs.length > 0 && (
              <select
                value={activeRun?.runId || ''}
                onChange={(e) => setSelectedRunId(e.target.value)}
                className="h-7 px-2 rounded-[var(--radius-sm)] text-[12px] outline-none max-w-[240px]"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              >
                {runs.map((r) => (
                  <option key={r.runId} value={r.runId}>
                    {r.title || r.runId} ({r.status})
                  </option>
                ))}
              </select>
            )}
          </div>

          <div className="flex items-center gap-1.5">
            <div className="dodo-segmented">
              {(
                [
                  { id: 'kanban', label: 'Kanban', icon: KanbanSquare },
                  { id: 'dag', label: 'DAG', icon: Network },
                  { id: 'diff', label: 'Diff & Events', icon: GitMerge },
                  { id: 'ps', label: 'Worktrees (PS)', icon: Layers },
                  { id: 'workflows', label: 'Workflows', icon: Workflow },
                ] as Array<{ id: TasksViewMode; label: string; icon: React.ComponentType<{ size?: number }> }>
              ).map((t) => {
                const Icon = t.icon
                const active = view === t.id
                return (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => setView(t.id)}
                    className={`dodo-segmented-item cursor-pointer ${active ? 'dodo-segmented-active' : ''}`}
                  >
                    <Icon size={12} />
                    <span>{t.label}</span>
                  </button>
                )
              })}
            </div>

            <button
              type="button"
              onClick={() => setCreateMode(createMode === 'task' ? null : 'task')}
              className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              <Play size={11} />
              <span>New Task</span>
            </button>
            <button
              type="button"
              onClick={() => setCreateMode(createMode === 'run' ? null : 'run')}
              className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
              style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            >
              <Plus size={12} />
              <span>New Run</span>
            </button>
            <button
              type="button"
              onClick={() => void loadRuns()}
              className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
              style={{ color: 'var(--muted)' }}
              title="Refresh"
            >
              <RefreshCw size={13} className={loading ? 'animate-spin' : ''} />
            </button>
            <button
              type="button"
              onClick={() => setTasksDrawerOpen(false)}
              className="h-7 w-7 flex items-center justify-center rounded-[var(--radius-sm)] hover:bg-[var(--raised)]"
              style={{ color: 'var(--muted)' }}
            >
              <X size={15} />
            </button>
          </div>
        </div>

        {/* Inline Create Run / Task Forms */}
        {createMode === 'run' && (
          <form
            onSubmit={(e) => void handleCreateRun(e)}
            className="px-4 py-3 flex items-center gap-2 shrink-0"
            style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
          >
            <input
              value={runTitle}
              onChange={(e) => setRunTitle(e.target.value)}
              placeholder="Run title (e.g. Auth Refactor)"
              autoFocus
              className="h-8 flex-1 px-2.5 rounded-[var(--radius-sm)] text-[12px] outline-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
            <label className="text-[11px] flex items-center gap-1.5" style={{ color: 'var(--muted)' }}>
              Max Parallel
              <input
                type="number"
                min={1}
                max={64}
                value={runLimit}
                onChange={(e) => setRunLimit(Number(e.target.value) || 3)}
                className="h-8 w-16 px-2 rounded-[var(--radius-sm)] text-[12px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
            </label>
            <button
              type="submit"
              className="h-8 px-3 rounded-[var(--radius-sm)] text-[12px] font-medium"
              style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
            >
              Create Run
            </button>
          </form>
        )}

        {createMode === 'task' && (
          <form
            onSubmit={(e) => void handleCreateTask(e)}
            className="px-4 py-3 flex flex-col gap-2 shrink-0"
            style={{ background: 'var(--surface)', borderBottom: '1px solid var(--border)' }}
          >
            <div className="flex items-center gap-2 flex-wrap">
              <input
                value={taskTitle}
                onChange={(e) => setTaskTitle(e.target.value)}
                placeholder="Task title"
                autoFocus
                className="h-8 flex-1 min-w-[180px] px-2.5 rounded-[var(--radius-sm)] text-[12px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
              <select
                value={taskAgent}
                onChange={(e) => setTaskAgent(e.target.value)}
                className="h-8 px-2 rounded-[var(--radius-sm)] text-[12px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              >
                <option value="dodo">Sheep (native)</option>
                <option value="claude">claude</option>
                <option value="codex">codex</option>
                <option value="gemini">gemini</option>
              </select>
              <select
                value={taskWorktree}
                onChange={(e) => setTaskWorktree(e.target.value)}
                className="h-8 px-2 rounded-[var(--radius-sm)] text-[12px] outline-none"
                style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              >
                <option value="new">worktree: new</option>
                <option value="new-child">worktree: new-child</option>
                <option value="current">worktree: current</option>
              </select>
            </div>
            <textarea
              value={taskSpec}
              onChange={(e) => setTaskSpec(e.target.value)}
              placeholder="Task specification / instructions for the worker..."
              rows={2}
              className="p-2 rounded-[var(--radius-sm)] text-[12px] outline-none resize-none"
              style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
            />
            {tasks.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                <span style={{ color: 'var(--muted)' }}>Depends on:</span>
                {tasks.map((t) => {
                  const checked = taskDepends.includes(t.taskId)
                  return (
                    <button
                      key={t.taskId}
                      type="button"
                      onClick={() =>
                        setTaskDepends((prev) =>
                          checked ? prev.filter((id) => id !== t.taskId) : [...prev, t.taskId],
                        )
                      }
                      className="px-2 py-0.5 rounded text-[10.5px]"
                      style={{
                        background: checked ? 'var(--accent)' : 'var(--raised)',
                        color: checked ? 'var(--on-accent)' : 'var(--fg)',
                      }}
                    >
                      {t.title}
                    </button>
                  )
                })}
              </div>
            )}
            <div className="flex justify-end gap-1.5">
              <button
                type="button"
                onClick={() => setCreateMode(null)}
                className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11.5px]"
                style={{ background: 'var(--raised)', color: 'var(--muted)' }}
              >
                Cancel
              </button>
              <button
                type="submit"
                className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                {activeRun ? 'Add Task' : 'Launch Worker'}
              </button>
            </div>
          </form>
        )}

        {/* Body */}
        <div className="flex-1 min-h-0 overflow-auto p-4">
          {view === 'ps' ? (
            <div className="flex flex-col gap-2.5">
              <div className="flex items-center justify-between">
                <div className="text-[13px] font-semibold">Worktrees & Processes Overview ({psWorkspaces.length})</div>
                <button
                  type="button"
                  onClick={() => void loadPS()}
                  className="h-7 px-2.5 rounded text-[11px] flex items-center gap-1"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  <RefreshCw size={11} />
                  <span>Refresh</span>
                </button>
              </div>
              {psWorkspaces.map((w) => (
                <div
                  key={w.uid || w.ref}
                  className="p-3 rounded-[var(--radius)] flex items-center justify-between gap-3"
                  style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 flex-wrap">
                      <span className="font-semibold text-[13px]">{w.title}</span>
                      {w.branch && (
                        <span className="inline-flex items-center gap-1 text-[11px] font-mono-code" style={{ color: 'var(--accent)' }}>
                          <GitBranch size={11} />
                          {w.branch}
                        </span>
                      )}
                      <span
                        className="px-1.5 py-0.5 rounded text-[9.5px] uppercase font-semibold"
                        style={{ background: 'var(--raised)', color: statusColor(w.agentState) }}
                      >
                        {w.agentState}
                      </span>
                      {w.dirty && <span className="text-[10.5px]" style={{ color: 'var(--info)' }}>Δ{w.dirtyFiles || 1}</span>}
                      {w.mergeConflicts && <span className="text-[10.5px] font-semibold" style={{ color: 'var(--danger)' }}>CONFLICT</span>}
                      {(w.pendingReviews || 0) > 0 && <span className="text-[10.5px]" style={{ color: 'var(--warning)' }}>{w.pendingReviews} review(s)</span>}
                    </div>
                    <div className="mt-0.5 text-[10.5px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {w.root} · {w.tabCount} tab(s) · {w.paneCount} pane(s)
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    {w.blockedPaneRef && (
                      <button
                        type="button"
                        onClick={() => {
                          void focusPane(w.blockedPaneRef!)
                          setTasksDrawerOpen(false)
                        }}
                        className="h-7 px-2 rounded text-[11px] font-semibold"
                        style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
                      >
                        Resolve Block
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => {
                        void switchWorkspace(w.id)
                        setTasksDrawerOpen(false)
                      }}
                      className="h-7 px-2.5 rounded text-[11px] font-medium"
                      style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                    >
                      Switch
                    </button>
                  </div>
                </div>
              ))}
            </div>
          ) : view === 'workflows' ? (
            <div className="flex flex-col gap-3">
              <div className="flex items-center justify-between flex-wrap gap-2">
                <div>
                  <div className="text-[13px] font-semibold">YAML Workflows & Schedules</div>
                  <div className="text-[11px]" style={{ color: 'var(--muted)' }}>
                    Requires trusted workspace (Settings → Safety & Web).
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setWfYaml(EXAMPLE_WORKFLOW_YAML)}
                  className="h-7 px-2.5 rounded text-[11px]"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  Insert Example
                </button>
              </div>
              <textarea
                value={wfYaml}
                onChange={(e) => setWfYaml(e.target.value)}
                rows={10}
                className="p-2.5 rounded-[var(--radius)] text-[11.5px] font-mono-code outline-none resize-y"
                style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
              <div className="flex items-center gap-2 flex-wrap">
                <button
                  type="button"
                  onClick={async () => {
                    if (!activeProjectId) return
                    try {
                      const res = await callRPC<GUIWorkflowActionResponse>(activeProjectId, 'gui.workflow.action', { op: 'run', yaml: wfYaml })
                      toast(res.message || 'Workflow started', 'success')
                      await loadRuns()
                      if (res.runId) {
                        setSelectedRunId(res.runId)
                        setView('kanban')
                      }
                    } catch (err) {
                      toast(err instanceof Error ? err.message : 'Workflow failed', 'danger')
                    }
                  }}
                  className="h-7 px-3 rounded text-[11.5px] font-semibold flex items-center gap-1"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  <Play size={11} />
                  <span>Run Workflow</span>
                </button>
                <div className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--muted)' }}>
                  <span>Every</span>
                  <input
                    type="number"
                    min={1}
                    max={10080}
                    value={wfEveryMin}
                    onChange={(e) => setWfEveryMin(Number(e.target.value) || 1)}
                    className="h-7 w-16 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <span>min</span>
                </div>
                <button
                  type="button"
                  onClick={async () => {
                    if (!activeProjectId) return
                    try {
                      const res = await callRPC<GUIWorkflowActionResponse>(activeProjectId, 'gui.workflow.action', {
                        op: 'schedule',
                        yaml: wfYaml,
                        everyMinutes: wfEveryMin,
                      })
                      setWfSchedules(res.schedules || [])
                      toast(res.message || 'Workflow scheduled', 'success')
                    } catch (err) {
                      toast(err instanceof Error ? err.message : 'Schedule failed', 'danger')
                    }
                  }}
                  className="h-7 px-3 rounded text-[11.5px] font-medium"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  Schedule
                </button>
              </div>
              <div className="pt-2 flex flex-col gap-1.5" style={{ borderTop: '1px solid var(--border)' }}>
                <div className="text-[12px] font-semibold">Active Schedules ({wfSchedules.length})</div>
                {wfSchedules.length === 0 ? (
                  <div className="text-[11.5px]" style={{ color: 'var(--muted)' }}>No scheduled workflows.</div>
                ) : (
                  wfSchedules.map((sc) => (
                    <div
                      key={sc.id}
                      className="px-3 py-2 rounded flex items-center justify-between gap-2 text-[11.5px]"
                      style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                    >
                      <div>
                        <span className="font-semibold">{sc.name}</span>
                        <span className="ml-2 font-mono-code text-[10.5px]" style={{ color: 'var(--muted)' }}>
                          every {Math.round(sc.everySec / 60)}m · {sc.taskCount} task(s)
                        </span>
                      </div>
                      <button
                        type="button"
                        onClick={async () => {
                          if (!activeProjectId) return
                          try {
                            const res = await callRPC<GUIWorkflowActionResponse>(activeProjectId, 'gui.workflow.action', {
                              op: 'unschedule',
                              scheduleId: sc.id,
                            })
                            setWfSchedules(res.schedules || [])
                            toast('Schedule removed', 'info')
                          } catch (err) {
                            toast(err instanceof Error ? err.message : 'Failed to unschedule', 'danger')
                          }
                        }}
                        className="h-6 px-2 rounded text-[10.5px]"
                        style={{ background: 'var(--raised)', color: 'var(--danger)' }}
                      >
                        Unschedule
                      </button>
                    </div>
                  ))
                )}
              </div>
            </div>
          ) : !activeRun ? (
            <div className="h-full flex flex-col items-center justify-center gap-2 text-[13px]" style={{ color: 'var(--muted)' }}>
              <ListChecks size={28} />
              <span>No orchestration runs yet. Create a run or launch a supervised worker.</span>
            </div>
          ) : view === 'kanban' ? (
            <div className="grid grid-cols-5 gap-3 min-w-[820px] h-full">
              {(
                [
                  { id: 'pending', label: 'Pending', color: 'var(--muted)' },
                  { id: 'running', label: 'Running', color: 'var(--accent)' },
                  { id: 'blocked', label: 'Blocked / Gate', color: 'var(--warning)' },
                  { id: 'done', label: 'Done', color: 'var(--success)' },
                  { id: 'failed', label: 'Failed', color: 'var(--danger)' },
                ] as Array<{ id: KanbanColID; label: string; color: string }>
              ).map((col) => (
                <div
                  key={col.id}
                  className="flex flex-col gap-2 rounded-[var(--radius)] p-2.5 min-h-[200px]"
                  style={{
                    background: `color-mix(in srgb, ${col.color} 4%, var(--bg))`,
                    border: '1px solid var(--glass-border)',
                  }}
                >
                  <div className="flex items-center justify-between px-1 text-[10.5px] font-semibold uppercase tracking-wider" style={{ color: 'var(--muted)' }}>
                    <span className="inline-flex items-center gap-1.5">
                      <span className="w-2 h-2 rounded-full" style={{ background: col.color }} />
                      <span>{col.label}</span>
                    </span>
                    <span
                      className="px-1.5 py-0.2 rounded-full text-[10px] tabular-nums"
                      style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--glass-border)' }}
                    >
                      {grouped[col.id].length}
                    </span>
                  </div>
                  <div className="flex flex-col gap-2 overflow-y-auto">
                    {grouped[col.id].map(renderTaskCard)}
                  </div>
                </div>
              ))}
            </div>
          ) : view === 'dag' ? (
            <div className="flex flex-col gap-3 h-full">
              <div className="flex-1 overflow-auto rounded-[var(--radius)]" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                <svg width={svgW} height={svgH} className="block" data-testid="tasks-dag-svg">
                  <defs>
                    <marker id="dodo-dag-arrow" markerWidth="8" markerHeight="6" refX="7" refY="3" orient="auto">
                      <polygon points="0 0, 8 3, 0 6" fill="var(--muted)" />
                    </marker>
                  </defs>
                  {/* Edges */}
                  {tasks.flatMap((t) => {
                    const to = dag.nodePos.get(t.taskId)
                    if (!to) return []
                    const x2 = PAD + to.col * (CARD_W + GAP_X)
                    const y2 = PAD + to.row * (CARD_H + GAP_Y) + CARD_H / 2
                    return (t.dependsOn || []).map((depId) => {
                      const from = dag.nodePos.get(depId)
                      if (!from) return null
                      const x1 = PAD + from.col * (CARD_W + GAP_X) + CARD_W
                      const y1 = PAD + from.row * (CARD_H + GAP_Y) + CARD_H / 2
                      const mx = (x1 + x2) / 2
                      return (
                        <path
                          key={`${depId}->${t.taskId}`}
                          d={`M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}`}
                          fill="none"
                          stroke="var(--muted)"
                          strokeWidth="1.5"
                          markerEnd="url(#dodo-dag-arrow)"
                        />
                      )
                    })
                  })}
                  {/* Nodes */}
                  {tasks.map((t) => {
                    const pos = dag.nodePos.get(t.taskId)
                    if (!pos) return null
                    const x = PAD + pos.col * (CARD_W + GAP_X)
                    const y = PAD + pos.row * (CARD_H + GAP_Y)
                    const hasGate = (t.gates || []).some((g) => !g.resolution)
                    const stroke = hasGate ? 'var(--warning)' : selectedTaskId === t.taskId ? 'var(--accent)' : 'var(--border)'
                    return (
                      <g key={t.taskId} transform={`translate(${x}, ${y})`} className="cursor-pointer" onClick={() => setSelectedTaskId(t.taskId)}>
                        <rect width={CARD_W} height={CARD_H} rx={6} fill="var(--bg)" stroke={stroke} strokeWidth={selectedTaskId === t.taskId ? 2 : 1} />
                        <circle cx={14} cy={22} r={4} fill={statusColor(hasGate ? 'blocked' : t.status)} />
                        <text x={24} y={26} fill="var(--fg)" fontSize="12" fontWeight="600">
                          {t.title.length > 22 ? `${t.title.slice(0, 21)}…` : t.title}
                        </text>
                        <text x={14} y={46} fill="var(--muted)" fontSize="10" fontFamily="monospace">
                          {t.agent} · {t.worktree} · {t.status}
                        </text>
                        <text x={14} y={62} fill="var(--muted)" fontSize="9.5" fontFamily="monospace">
                          {t.taskId.slice(0, 18)}
                        </text>
                      </g>
                    )
                  })}
                </svg>
              </div>
              {selectedTask && (
                <div className="p-3 rounded-[var(--radius)]" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                  <div className="font-semibold text-[13px]">{selectedTask.title}</div>
                  <div className="text-[11.5px] mt-1 whitespace-pre-wrap" style={{ color: 'var(--muted)' }}>
                    {selectedTask.spec}
                  </div>
                  {(selectedTask.gates || []).filter((g) => !g.resolution).map(renderGateCard)}
                </div>
              )}
            </div>
          ) : (
            <div className="flex flex-col gap-3 h-full">
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => void handleRunGitOp('run.diff')}
                  className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  Load Run Diff
                </button>
                <button
                  type="button"
                  onClick={() => void handleRunGitOp('run.integrate')}
                  className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  <GitMerge size={12} />
                  <span>Integrate</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleRunGitOp('run.verify')}
                  className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
                  style={{ background: 'var(--raised)', color: 'var(--success)', border: '1px solid var(--border)' }}
                >
                  <ShieldCheck size={12} />
                  <span>Verify</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleRunGitOp('run.events')}
                  className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  Load Events
                </button>
              </div>
              {activeRun.integration && (
                <div className="px-3 py-2 rounded-[var(--radius-sm)] text-[11.5px] flex items-center gap-1.5 font-mono-code" style={{ background: 'color-mix(in srgb, var(--success) 12%, transparent)', color: 'var(--success)' }}>
                  <CheckCircle2 size={13} />
                  <span>Integration: {activeRun.integration}</span>
                </div>
              )}
              {activeRun.integrationBlocked && (
                <div className="px-3 py-2 rounded-[var(--radius-sm)] text-[11.5px]" style={{ background: 'color-mix(in srgb, var(--danger) 12%, transparent)', color: 'var(--danger)' }}>
                  Conflict: {activeRun.integrationBlocked}
                </div>
              )}
              {diffOutput && (
                <pre
                  className="p-3 rounded-[var(--radius)] text-[11px] font-mono-code overflow-auto max-h-64 whitespace-pre-wrap"
                  style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                >
                  {diffOutput}
                </pre>
              )}
              {events.length > 0 && (
                <div className="flex flex-col gap-1">
                  {events.map((ev) => (
                    <div
                      key={ev.seq}
                      className="px-2.5 py-1.5 rounded-[var(--radius-sm)] text-[11px] flex items-center justify-between gap-2 font-mono-code"
                      style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                    >
                      <span>
                        <span style={{ color: 'var(--accent)' }}>{ev.type}</span> · {ev.detail}
                      </span>
                      <span style={{ color: 'var(--muted)' }}>#{ev.seq}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
