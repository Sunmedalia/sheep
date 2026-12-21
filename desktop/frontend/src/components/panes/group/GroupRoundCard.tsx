import React, { useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import {
  AlertTriangle,
  Columns2,
  Copy,
  FileCode2,
  Loader2,
  MessageSquare,
  Pin,
  Rows2,
  Scale,
  ShieldAlert,
  Sparkles,
  Square,
} from 'lucide-react'
import { openExternalURL } from '../../../api/desktop'
import type { GroupDispatchDTO, GroupMemberDTO, GroupMessageDTO } from '../../../api/types'
import type { ContextMenuItem } from '../../shared/ContextMenu'
import { CodeBlock } from '../agent/CodeBlock'
import {
  avatarColor,
  formatGroupRelTime,
  memberStatusColor,
  type GroupRound,
} from './groupUtils'

export const groupMarkdownComponents = {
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

interface GroupRoundCardProps {
  round: GroupRound
  globalLayout: 'stack' | 'matrix'
  membersByAlias: Map<string, GroupMemberDTO>
  onOpenFile: (path: string, line?: number) => void
  onReply: (code: string) => void
  onPinDecision: (text: string, roundCode?: string) => void
  onCritiqueRound: (roundCode: string) => void
  onSummarizeRound: (roundCode: string) => void
  onStopMember: (alias: string) => void
  onJumpMember: (member: GroupMemberDTO) => void
  onOpenApprovals: () => void
  onCopy: (text: string, label?: string) => void
  onContextMenu: (x: number, y: number, items: ContextMenuItem[]) => void
}

function intentStyle(intent?: string): { bg: string; color: string } {
  switch ((intent || '').toLowerCase()) {
    case 'decision':
      return { bg: 'color-mix(in srgb, var(--accent) 16%, transparent)', color: 'var(--accent)' }
    case 'council':
    case 'summary':
      return { bg: 'color-mix(in srgb, var(--info) 16%, transparent)', color: 'var(--info)' }
    case 'critique':
      return { bg: 'color-mix(in srgb, var(--warning) 16%, transparent)', color: 'var(--warning)' }
    default:
      return { bg: 'var(--raised)', color: 'var(--muted)' }
  }
}

export const GroupRoundCard: React.FC<GroupRoundCardProps> = ({
  round,
  globalLayout,
  membersByAlias,
  onOpenFile,
  onReply,
  onPinDecision,
  onCritiqueRound,
  onSummarizeRound,
  onStopMember,
  onJumpMember,
  onOpenApprovals,
  onCopy,
  onContextMenu,
}) => {
  const [localLayout, setLocalLayout] = useState<'inherit' | 'stack' | 'matrix'>('inherit')
  const effectiveLayout = localLayout === 'inherit' ? globalLayout : localLayout
  const agentResponseCount = round.responses.filter((m) => m.senderType === 'agent').length
  const canCompare = agentResponseCount + round.activeDispatches.length >= 2

  const copyRoundMarkdown = () => {
    const parts: string[] = [`## Round #${round.code}`]
    if (round.rootPrompt) {
      parts.push(`**@${round.rootPrompt.senderAlias}**:\n${round.rootPrompt.body}`)
    }
    for (const m of round.responses) {
      parts.push(`### @${m.senderAlias}${m.intent ? ` (${m.intent})` : ''}\n${m.body}`)
    }
    for (const d of round.decisions) {
      parts.push(`> **Decision #${d.code}**: ${d.body}`)
    }
    onCopy(parts.join('\n\n'), `Round #${round.code}`)
  }

  const openMsgMenu = (e: React.MouseEvent, m: GroupMessageDTO) => {
    e.preventDefault()
    e.stopPropagation()
    onContextMenu(e.clientX, e.clientY, [
      { type: 'header', label: `@${m.senderAlias} #${m.code}` },
      {
        id: 'gm-reply',
        label: 'Reply to Message',
        icon: <MessageSquare size={13} />,
        onSelect: () => onReply(m.code),
      },
      {
        id: 'gm-layout',
        label: effectiveLayout === 'matrix' ? 'View Round Stacked' : 'Compare Round Side-by-Side',
        icon: effectiveLayout === 'matrix' ? <Rows2 size={13} /> : <Columns2 size={13} />,
        onSelect: () => setLocalLayout(effectiveLayout === 'matrix' ? 'stack' : 'matrix'),
      },
      {
        id: 'gm-pin',
        label: 'Pin as Decision',
        icon: <Pin size={13} />,
        onSelect: () => onPinDecision(m.body.slice(0, 300), round.code),
      },
      { type: 'separator' },
      {
        id: 'gm-copy',
        label: 'Copy Markdown',
        icon: <Copy size={13} />,
        onSelect: () => onCopy(m.body, 'message'),
      },
    ])
  }

  const renderDispatchCard = (d: GroupDispatchDTO) => {
    const member = membersByAlias.get(d.memberAlias)
    const isPerm = d.status === 'permission'
    const isErr = d.status === 'failed' || d.status === 'timeout'
    const statusCol = memberStatusColor(d.status)
    return (
      <div
        key={d.id}
        data-testid={`dispatch-card-${d.memberAlias}`}
        className="rounded-[10px] p-2.5 flex flex-col gap-1.5 min-w-0"
        style={{
          background: isPerm
            ? 'color-mix(in srgb, var(--warning) 9%, var(--surface))'
            : isErr
              ? 'color-mix(in srgb, var(--danger) 8%, var(--surface))'
              : 'color-mix(in srgb, var(--raised) 55%, var(--surface))',
          border: `1px dashed color-mix(in srgb, ${statusCol} 58%, var(--border))`,
        }}
      >
        <div className="flex items-center justify-between gap-2 text-[11px]">
          <div className="flex items-center gap-1.5 min-w-0">
            {isPerm ? (
              <ShieldAlert size={12} style={{ color: 'var(--warning)' }} className="shrink-0 dodo-pulse" />
            ) : isErr ? (
              <AlertTriangle size={12} style={{ color: 'var(--danger)' }} className="shrink-0" />
            ) : (
              <Loader2 size={12} className="animate-spin shrink-0" style={{ color: statusCol }} />
            )}
            <span className="font-mono-code font-semibold truncate">@{d.memberAlias}</span>
            <span
              className="px-1.5 py-0.2 rounded-full text-[9.5px] uppercase font-semibold"
              style={{ background: `color-mix(in srgb, ${statusCol} 16%, transparent)`, color: statusCol }}
            >
              {d.status}
            </span>
          </div>
          <div className="flex items-center gap-1 shrink-0">
            {isPerm && (
              <button
                type="button"
                onClick={() => (member?.paneUid ? onJumpMember(member) : onOpenApprovals())}
                className="h-5 px-2 rounded-full text-[10px] font-semibold cursor-pointer"
                style={{ background: 'var(--warning)', color: 'var(--on-warning)' }}
              >
                Approve
              </button>
            )}
            <button
              type="button"
              onClick={() => onStopMember(d.memberAlias)}
              className="h-5 px-1.5 rounded text-[10px] font-medium inline-flex items-center gap-0.5 hover:bg-[color-mix(in_srgb,var(--danger)_14%,transparent)] cursor-pointer"
              style={{ color: 'var(--danger)' }}
              title={`Stop @${d.memberAlias}`}
            >
              <Square size={9} />
              <span>Stop</span>
            </button>
          </div>
        </div>
        {d.errorText && (
          <div className="text-[11px] font-mono-code break-words" style={{ color: 'var(--danger)' }}>
            {d.errorText}
          </div>
        )}
      </div>
    )
  }

  const renderMessageCard = (m: GroupMessageDTO, inMatrix: boolean) => {
    const member = membersByAlias.get(m.senderAlias)
    const isHuman = m.senderType === 'human'
    const isSystem = m.senderType === 'system'
    const iStyle = intentStyle(m.intent)

    if (isSystem) {
      return (
        <div
          key={m.seq}
          className="px-2.5 py-1.5 rounded-[8px] text-[11px] flex items-center gap-2"
          style={{ background: 'color-mix(in srgb, var(--raised) 70%, transparent)', color: 'var(--muted)' }}
        >
          <span className="font-mono-code text-[10px] opacity-75">#{m.code}</span>
          <span className="truncate flex-1">{m.body}</span>
        </div>
      )
    }

    return (
      <div
        key={m.seq}
        onContextMenu={(e) => openMsgMenu(e, m)}
        className="group/msg rounded-[10px] p-3 flex flex-col gap-1.5 min-w-0 transition-colors"
        style={{
          background: isHuman
            ? 'color-mix(in srgb, var(--selection) 68%, var(--bg))'
            : 'var(--surface)',
          border: `1px solid ${inMatrix ? 'color-mix(in srgb, var(--accent) 22%, var(--border))' : 'var(--border)'}`,
        }}
      >
        <div
          className={`flex items-center justify-between gap-2 text-[11px] ${inMatrix ? 'pb-1.5' : ''}`}
          style={inMatrix ? { borderBottom: '1px solid color-mix(in srgb, var(--border) 75%, transparent)' } : undefined}
        >
          <div className="flex items-center gap-1.5 min-w-0">
            <span
              className="w-5 h-5 rounded-[6px] text-[10px] font-bold flex items-center justify-center shrink-0 uppercase text-white"
              style={{ background: isHuman ? 'var(--accent)' : avatarColor(m.senderAlias || 'a') }}
            >
              {(m.senderAlias || '?').slice(0, 1)}
            </span>
            <span
              className="font-semibold font-mono-code truncate"
              style={{ color: isHuman ? 'var(--accent)' : 'var(--fg)' }}
            >
              @{m.senderAlias}
            </span>
            {member?.effectiveModel && (
              <span className="hidden sm:inline text-[10px] font-mono-code truncate max-w-[120px]" style={{ color: 'var(--disabled)' }}>
                {member.effectiveModel}
              </span>
            )}
            <span className="font-mono-code text-[10px] opacity-55">#{m.code}</span>
            {m.intent && (
              <span
                className="px-1.5 py-0.2 rounded-full text-[9.5px] uppercase font-semibold shrink-0"
                style={{ background: iStyle.bg, color: iStyle.color }}
              >
                {m.intent}
              </span>
            )}
            {m.replyToCode && (
              <span className="text-[10px] opacity-60 font-mono-code shrink-0">↳ #{m.replyToCode}</span>
            )}
          </div>
          <div className="opacity-0 group-hover/msg:opacity-100 focus-within:opacity-100 flex items-center gap-1 shrink-0 transition-opacity">
            <button
              type="button"
              onClick={() => onReply(m.code)}
              className="h-5 px-1.5 rounded text-[10px] hover:bg-[var(--raised)] cursor-pointer"
              style={{ color: 'var(--muted)' }}
            >
              Reply
            </button>
            <button
              type="button"
              onClick={() => onPinDecision(m.body.slice(0, 300), round.code)}
              title="Pin as Decision"
              className="h-5 w-5 flex items-center justify-center rounded hover:bg-[var(--raised)] cursor-pointer"
              style={{ color: 'var(--accent)' }}
            >
              <Pin size={10} />
            </button>
            <button
              type="button"
              onClick={() => onCopy(m.body, 'message')}
              title="Copy Markdown"
              className="h-5 w-5 flex items-center justify-center rounded hover:bg-[var(--raised)] cursor-pointer"
              style={{ color: 'var(--muted)' }}
            >
              <Copy size={10} />
            </button>
          </div>
        </div>

        {(m.attachments || []).length > 0 && (
          <div className="flex flex-wrap gap-1 pt-0.5">
            {(m.attachments || []).map((att, idx) => (
              <button
                key={idx}
                type="button"
                onClick={() => onOpenFile(att.path, att.startLine)}
                className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded font-mono-code text-[10.5px] hover:underline cursor-pointer"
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

        <div className={`dodo-md ${inMatrix ? 'overflow-x-auto' : ''}`}>
          <ReactMarkdown remarkPlugins={[remarkGfm]} components={groupMarkdownComponents}>
            {m.body}
          </ReactMarkdown>
        </div>
      </div>
    )
  }

  return (
    <article
      data-testid={`group-round-${round.code}`}
      className="group/round rounded-[12px] overflow-hidden flex flex-col"
      style={{
        background: 'color-mix(in srgb, var(--raised) 32%, var(--bg))',
        border: '1px solid var(--border)',
      }}
    >
      {/* Round Header */}
      <div
        className="px-3 py-1.5 flex items-center justify-between gap-2 text-[11px] select-none"
        style={{
          background: 'color-mix(in srgb, var(--raised) 70%, var(--surface))',
          borderBottom: '1px solid color-mix(in srgb, var(--border) 75%, transparent)',
        }}
      >
        <div className="flex items-center gap-2 min-w-0">
          <span
            className="font-mono-code font-semibold px-1.5 py-0.2 rounded text-[10.5px]"
            style={{ background: 'color-mix(in srgb, var(--accent) 14%, transparent)', color: 'var(--accent)' }}
          >
            Round #{round.code}
          </span>
          {round.createdAt && (
            <span className="text-[10.5px]" style={{ color: 'var(--muted)' }}>
              {formatGroupRelTime(round.createdAt)}
            </span>
          )}
          <span className="text-[10.5px] tabular-nums" style={{ color: 'var(--disabled)' }}>
            {round.responses.length} repl{round.responses.length === 1 ? 'y' : 'ies'}
            {round.activeDispatches.length > 0 ? ` · ${round.activeDispatches.length} active` : ''}
          </span>
        </div>

        <div className="flex items-center gap-1 shrink-0">
          {canCompare && (
            <div className="dodo-segmented mr-1">
              <button
                type="button"
                onClick={() => setLocalLayout('stack')}
                title="Stack view"
                className={`dodo-segmented-item cursor-pointer ${effectiveLayout === 'stack' ? 'dodo-segmented-active' : ''}`}
              >
                <Rows2 size={10} />
                <span>Stack</span>
              </button>
              <button
                type="button"
                onClick={() => setLocalLayout('matrix')}
                title="Side-by-side compare"
                className={`dodo-segmented-item cursor-pointer ${effectiveLayout === 'matrix' ? 'dodo-segmented-active' : ''}`}
              >
                <Columns2 size={10} />
                <span>Compare</span>
              </button>
            </div>
          )}
          <button
            type="button"
            onClick={() => onCritiqueRound(round.code)}
            title="Run anonymous critique on this round"
            className="h-5 px-1.5 rounded text-[10px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer opacity-75 hover:opacity-100"
            style={{ color: 'var(--warning)' }}
          >
            <Scale size={10} />
            <span className="hidden md:inline">Critique</span>
          </button>
          <button
            type="button"
            onClick={() => onSummarizeRound(round.code)}
            title="Summarize this round"
            className="h-5 px-1.5 rounded text-[10px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer opacity-75 hover:opacity-100"
            style={{ color: 'var(--info)' }}
          >
            <Sparkles size={10} />
            <span className="hidden md:inline">Summarize</span>
          </button>
          <button
            type="button"
            onClick={copyRoundMarkdown}
            title="Copy round as Markdown"
            className="h-5 w-5 flex items-center justify-center rounded hover:bg-[var(--selection)] cursor-pointer opacity-70 hover:opacity-100"
            style={{ color: 'var(--muted)' }}
          >
            <Copy size={10} />
          </button>
        </div>
      </div>

      {/* Round Content */}
      <div className="p-2.5 flex flex-col gap-2">
        {round.rootPrompt && (
          <div data-testid={`round-prompt-${round.code}`}>
            {renderMessageCard(round.rootPrompt, false)}
          </div>
        )}

        {(round.responses.length > 0 || round.activeDispatches.length > 0) && (
          effectiveLayout === 'matrix' && canCompare ? (
            <div className="flex flex-col gap-2">
              <div
                className="grid gap-2"
                style={{
                  gridTemplateColumns: `repeat(${Math.min(3, Math.max(2, agentResponseCount + round.activeDispatches.length))}, minmax(210px, 1fr))`,
                }}
              >
                {round.responses
                  .filter((m) => m.senderType === 'agent')
                  .map((m) => renderMessageCard(m, true))}
                {round.activeDispatches.map(renderDispatchCard)}
              </div>
              {round.responses
                .filter((m) => m.senderType !== 'agent')
                .map((m) => renderMessageCard(m, false))}
            </div>
          ) : (
            <div className="flex flex-col gap-2">
              {round.responses.map((m) => renderMessageCard(m, false))}
              {round.activeDispatches.map(renderDispatchCard)}
            </div>
          )
        )}

        {round.decisions.length > 0 && (
          <div
            className="rounded-[9px] px-2.5 py-2 flex flex-col gap-1"
            style={{
              background: 'color-mix(in srgb, var(--accent) 10%, var(--surface))',
              border: '1px solid color-mix(in srgb, var(--accent) 42%, var(--border))',
            }}
          >
            {round.decisions.map((d) => (
              <div key={d.seq} className="flex items-start justify-between gap-2 text-[11.5px]">
                <div className="flex items-start gap-1.5 min-w-0">
                  <Pin size={11} className="mt-0.5 shrink-0" style={{ color: 'var(--accent)' }} />
                  <span className="font-mono-code text-[10px] shrink-0 font-semibold" style={{ color: 'var(--accent)' }}>
                    #{d.code}
                  </span>
                  <span className="font-medium break-words">{d.body}</span>
                </div>
                <button
                  type="button"
                  onClick={() => onCopy(d.body, 'decision')}
                  className="p-0.5 rounded hover:bg-[var(--raised)] shrink-0 opacity-65 hover:opacity-100 cursor-pointer"
                  style={{ color: 'var(--muted)' }}
                >
                  <Copy size={10} />
                </button>
              </div>
            ))}
          </div>
        )}
      </div>
    </article>
  )
}
