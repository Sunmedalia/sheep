import React from 'react'
import { Bot, Bug, Columns2, FileDiff, FolderSearch, GitBranch, Terminal } from 'lucide-react'
import type { GUILaunchTool } from '../../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../../stores/workbenchStore'

interface AgentWelcomeProps {
  workspaceTitle?: string
  branch?: string
  launchTools: GUILaunchTool[]
  onPickPrompt: (text: string) => void
  onLaunchTool: (toolId: string) => void
  onLaunchTerminal: () => void
}

const STARTER_PROMPTS = [
  {
    label: 'Review current git diff',
    icon: FileDiff,
    prompt: 'Review the current uncommitted git diff, highlight potential bugs or edge cases, and suggest improvements.',
  },
  {
    label: 'Explain project architecture',
    icon: FolderSearch,
    prompt: 'Give me a concise overview of this repository architecture, key modules, and data flow.',
  },
  {
    label: 'Find & fix failing tests',
    icon: Bug,
    prompt: 'Run the relevant test suite, diagnose any failures, and propose minimal targeted fixes.',
  },
  {
    label: 'Inspect recent changes',
    icon: GitBranch,
    prompt: 'Summarize the latest commits on this branch and flag any follow-up work or TODOs.',
  },
]

export const AgentWelcome: React.FC<AgentWelcomeProps> = ({
  workspaceTitle,
  branch,
  launchTools,
  onPickPrompt,
  onLaunchTool,
  onLaunchTerminal,
}) => {
  const { splitPane, openContextMenu } = useWorkbenchStore(useShallow((s) => ({
    splitPane: s.splitPane,
    openContextMenu: s.openContextMenu,
  })))

  return (
    <div className="my-auto max-w-2xl w-full mx-auto flex flex-col items-center gap-6 py-8 px-2">
      <div className="flex flex-col items-center text-center gap-2">
        <div
          className="relative p-1.5 rounded-[18px]"
          style={{
            background: 'radial-gradient(circle, color-mix(in srgb, var(--accent) 20%, transparent), transparent 72%)',
          }}
        >
          <img
            src="/icon.png"
            alt="Sheep"
            className="w-12 h-12 rounded-[13px] shadow-md select-none"
          />
        </div>
        <h2 className="text-[20px] font-semibold tracking-tight mt-0.5">Start with Sheep</h2>
        <div className="flex items-center gap-2 flex-wrap justify-center text-[11.5px]" style={{ color: 'var(--muted)' }}>
          {workspaceTitle && (
            <span
              className="px-2 py-0.5 rounded-full font-medium"
              style={{ background: 'var(--raised)', border: '1px solid var(--border)', color: 'var(--fg)' }}
            >
              {workspaceTitle}
            </span>
          )}
          {branch && (
            <span
              className="px-2 py-0.5 rounded-full font-mono-code inline-flex items-center gap-1"
              style={{ background: 'var(--raised)', border: '1px solid var(--border)' }}
            >
              <GitBranch size={11} style={{ color: 'var(--accent)' }} />
              {branch}
            </span>
          )}
        </div>
      </div>

      {/* Quick Starter Prompt Chips */}
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2 w-full">
        {STARTER_PROMPTS.map((sp) => {
          const Icon = sp.icon
          return (
            <button
              key={sp.label}
              type="button"
              onClick={() => onPickPrompt(sp.prompt)}
              className="px-3.5 py-2.5 rounded-[11px] text-left flex items-center gap-2.5 transition-all hover:scale-[1.01] hover:border-[var(--accent)]"
              style={{
                background: 'var(--surface)',
                border: '1px solid var(--border)',
                color: 'var(--fg)',
              }}
            >
              <span
                className="w-7 h-7 rounded-[8px] flex items-center justify-center shrink-0"
                style={{ background: 'color-mix(in srgb, var(--accent) 12%, transparent)', color: 'var(--accent)' }}
              >
                <Icon size={14} />
              </span>
              <span className="text-[12.5px] font-medium truncate">{sp.label}</span>
            </button>
          )
        })}
      </div>

      {/* External CLI Agents & Terminal Launchpad */}
      <div className="w-full">
        <div className="text-[10px] uppercase tracking-wider font-semibold text-center mb-2.5" style={{ color: 'var(--muted)' }}>
          Or Launch a CLI Session
        </div>
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
          {launchTools.map((tool) => (
            <button
              key={tool.id}
              type="button"
              onClick={() => onLaunchTool(tool.id)}
              onContextMenu={(e) => {
                e.preventDefault()
                e.stopPropagation()
                openContextMenu(e.clientX, e.clientY, [
                  { id: 'lt-tab', label: `Open ${tool.label} in New Tab`, icon: <Bot size={13} />, onSelect: () => onLaunchTool(tool.id) },
                  { id: 'lt-split', label: `Split ${tool.label} Right`, icon: <Columns2 size={13} />, onSelect: () => void splitPane('horizontal', 'terminal', { agent: tool.id }) },
                ])
              }}
              className="p-2.5 rounded-[10px] text-left transition-all hover:bg-[var(--raised)] flex flex-col gap-0.5"
              style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
            >
              <div className="flex items-center justify-between gap-1">
                <span className="font-semibold text-[12px] truncate">{tool.label}</span>
                <Bot size={12} style={{ color: 'var(--accent)' }} className="shrink-0" />
              </div>
              <span className="text-[10px]" style={{ color: tool.hooked ? 'var(--success)' : 'var(--muted)' }}>
                {tool.hooked ? 'hooked CLI' : 'installed CLI'}
              </span>
            </button>
          ))}
          <button
            type="button"
            onClick={onLaunchTerminal}
            onContextMenu={(e) => {
              e.preventDefault()
              e.stopPropagation()
              openContextMenu(e.clientX, e.clientY, [
                { id: 'term-tab', label: 'Open Terminal in New Tab', icon: <Terminal size={13} />, onSelect: onLaunchTerminal },
                { id: 'term-split', label: 'Split Terminal Right', icon: <Columns2 size={13} />, onSelect: () => void splitPane('horizontal', 'terminal') },
              ])
            }}
            className="p-2.5 rounded-[10px] text-left transition-all hover:bg-[var(--raised)] flex flex-col gap-0.5"
            style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
          >
            <div className="flex items-center justify-between gap-1">
              <span className="font-semibold text-[12px]">Terminal</span>
              <Terminal size={12} style={{ color: 'var(--success)' }} className="shrink-0" />
            </div>
            <span className="text-[10px]" style={{ color: 'var(--muted)' }}>real PTY shell</span>
          </button>
        </div>
      </div>
    </div>
  )
}
