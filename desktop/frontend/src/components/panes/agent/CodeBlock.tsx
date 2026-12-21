import React, { useState } from 'react'
import { Check, Copy, Play } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../../stores/workbenchStore'

const RUNNABLE_LANGS = new Set([
  'sh', 'bash', 'zsh', 'shell', 'console', 'terminal', 'fish', 'powershell', 'ps1', 'cmd',
])

interface CodeBlockProps {
  language?: string
  code: string
}

export const CodeBlock: React.FC<CodeBlockProps> = ({ language, code }) => {
  const { runCommandInTerminal, openContextMenu, toast } = useWorkbenchStore(useShallow((s) => ({
    runCommandInTerminal: s.runCommandInTerminal,
    openContextMenu: s.openContextMenu,
    toast: s.toast,
  })))
  const [copied, setCopied] = useState(false)

  const normLang = (language || '').toLowerCase().trim()
  const isRunnable =
    RUNNABLE_LANGS.has(normLang) ||
    (!normLang && /^(npm|pnpm|yarn|go |git |cargo|pytest|python|make |docker |curl |ls |cd )/.test(code.trim()))

  const handleCopy = () => {
    void navigator.clipboard?.writeText(code)
    setCopied(true)
    toast('Copied code block', 'success')
    window.setTimeout(() => setCopied(false), 1800)
  }

  const handleRun = () => {
    const clean = code
      .split('\n')
      .map((l) => l.replace(/^\$\s+/, ''))
      .filter((l) => l.trim().length > 0 && !l.trim().startsWith('#'))
      .join(' && ')
    if (clean) void runCommandInTerminal(clean)
  }

  return (
    <div
      data-testid="agent-code-block"
      onContextMenu={(e) => {
        e.preventDefault()
        e.stopPropagation()
        const items = [
          { id: 'cb-copy', label: 'Copy Code', icon: <Copy size={13} />, onSelect: handleCopy },
        ]
        if (isRunnable) {
          items.push({ id: 'cb-run', label: 'Run in Terminal', icon: <Play size={13} />, onSelect: handleRun })
        }
        openContextMenu(e.clientX, e.clientY, items)
      }}
      className="my-2 rounded-[10px] overflow-hidden"
      style={{
        border: '1px solid var(--border)',
        background: 'color-mix(in srgb, var(--raised) 65%, var(--bg))',
      }}
    >
      <div
        className="h-7 px-3 flex items-center justify-between gap-2 select-none"
        style={{ background: 'var(--raised)', borderBottom: '1px solid var(--border)' }}
      >
        <span className="text-[10.5px] font-mono-code uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
          {normLang || 'code'}
        </span>
        <div className="flex items-center gap-1">
          {isRunnable && (
            <button
              type="button"
              onClick={handleRun}
              title="Send command to terminal"
              className="h-5 px-2 rounded-[5px] text-[10px] font-medium inline-flex items-center gap-1 hover:brightness-95 transition"
              style={{
                background: 'color-mix(in srgb, var(--accent) 14%, transparent)',
                color: 'var(--accent)',
              }}
            >
              <Play size={9.5} />
              <span>Run</span>
            </button>
          )}
          <button
            type="button"
            onClick={handleCopy}
            title="Copy code"
            className="h-5 px-2 rounded-[5px] text-[10px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] transition"
            style={{ color: copied ? 'var(--success)' : 'var(--muted)' }}
          >
            {copied ? <Check size={10} /> : <Copy size={10} />}
            <span>{copied ? 'Copied' : 'Copy'}</span>
          </button>
        </div>
      </div>
      <pre className="m-0 overflow-x-auto">
        <code
          className="block p-3 font-mono-code text-[12px] leading-[1.52]"
          style={{ background: 'transparent', border: 'none', color: 'var(--fg)' }}
        >
          {code}
        </code>
      </pre>
    </div>
  )
}
