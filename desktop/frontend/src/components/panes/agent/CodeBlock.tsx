import React, { useMemo, useState } from 'react'
import { Check, Copy, Play } from 'lucide-react'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../../stores/workbenchStore'

const RUNNABLE_LANGS = new Set([
  'sh', 'bash', 'zsh', 'shell', 'console', 'terminal', 'fish', 'powershell', 'ps1', 'cmd',
])

type TokenKind = 'plain' | 'comment' | 'string' | 'number' | 'keyword' | 'type' | 'key' | 'tag'

interface Token {
  kind: TokenKind
  text: string
}

const KW_COMMON = new Set([
  'as', 'async', 'await', 'break', 'case', 'catch', 'chan', 'class', 'const', 'continue',
  'def', 'default', 'defer', 'delete', 'do', 'elif', 'else', 'enum', 'except', 'export',
  'extends', 'false', 'fallthrough', 'finally', 'fn', 'for', 'from', 'func', 'function',
  'go', 'goto', 'if', 'impl', 'import', 'in', 'interface', 'is', 'lambda', 'let', 'loop',
  'map', 'match', 'mod', 'mut', 'new', 'nil', 'none', 'null', 'package', 'pass', 'pub',
  'raise', 'range', 'return', 'select', 'self', 'static', 'struct', 'super', 'switch',
  'this', 'throw', 'true', 'try', 'type', 'typeof', 'undefined', 'use', 'var', 'void',
  'where', 'while', 'with', 'yield',
  'and', 'or', 'not', 'True', 'False', 'None',
  'SELECT', 'FROM', 'WHERE', 'INSERT', 'INTO', 'VALUES', 'UPDATE', 'SET', 'DELETE',
  'CREATE', 'TABLE', 'DROP', 'ALTER', 'JOIN', 'LEFT', 'RIGHT', 'INNER', 'ON', 'AS',
  'ORDER', 'BY', 'GROUP', 'LIMIT', 'OFFSET', 'AND', 'OR', 'NOT', 'NULL', 'PRIMARY', 'KEY',
  'echo', 'fi', 'then', 'done', 'esac', 'local', 'readonly', 'sudo', 'cd',
])

const TOKEN_COLORS: Record<TokenKind, string> = {
  plain: 'var(--fg)',
  comment: 'var(--muted)',
  string: 'var(--ansi-2, var(--success))',
  number: 'var(--ansi-3, var(--warning))',
  keyword: 'var(--ansi-5, var(--accent))',
  type: 'var(--ansi-4, var(--info))',
  key: 'var(--ansi-6, var(--info))',
  tag: 'var(--ansi-1, var(--danger))',
}

const SUPPORTED_HIGHLIGHT_LANGS = new Set([
  'ts', 'tsx', 'typescript', 'js', 'jsx', 'javascript', 'mjs', 'cjs',
  'go', 'golang', 'py', 'python', 'rs', 'rust',
  'json', 'jsonc', 'yaml', 'yml', 'toml',
  'sh', 'bash', 'zsh', 'shell', 'fish', 'console',
  'css', 'scss', 'less', 'sql', 'html', 'xml', 'svg',
])

function tokenizeCode(code: string, lang: string): Token[] {
  const tokens: Token[] = []
  const n = code.length
  const isHashComment = lang === 'py' || lang === 'python' || lang === 'sh' || lang === 'bash' || lang === 'zsh' || lang === 'shell' || lang === 'fish' || lang === 'yaml' || lang === 'yml' || lang === 'toml'
  const isDashComment = lang === 'sql'
  const isSlashComment = !isHashComment && !isDashComment && lang !== 'html' && lang !== 'xml' && lang !== 'svg'
  const isMarkup = lang === 'html' || lang === 'xml' || lang === 'svg'
  const isJsonLike = lang === 'json' || lang === 'jsonc'
  const isYaml = lang === 'yaml' || lang === 'yml'

  let i = 0
  const push = (kind: TokenKind, text: string) => {
    if (!text) return
    const prev = tokens[tokens.length - 1]
    if (prev && prev.kind === kind) prev.text += text
    else tokens.push({ kind, text })
  }

  while (i < n) {
    const ch = code[i]
    const next = code[i + 1]

    // Comments
    if (isSlashComment && ch === '/' && next === '/') {
      const end = code.indexOf('\n', i)
      const sliceEnd = end === -1 ? n : end
      push('comment', code.slice(i, sliceEnd))
      i = sliceEnd
      continue
    }
    if (isSlashComment && ch === '/' && next === '*') {
      const end = code.indexOf('*/', i + 2)
      const sliceEnd = end === -1 ? n : end + 2
      push('comment', code.slice(i, sliceEnd))
      i = sliceEnd
      continue
    }
    if (isHashComment && ch === '#') {
      const end = code.indexOf('\n', i)
      const sliceEnd = end === -1 ? n : end
      push('comment', code.slice(i, sliceEnd))
      i = sliceEnd
      continue
    }
    if (isDashComment && ch === '-' && next === '-') {
      const end = code.indexOf('\n', i)
      const sliceEnd = end === -1 ? n : end
      push('comment', code.slice(i, sliceEnd))
      i = sliceEnd
      continue
    }
    if (isMarkup && ch === '<' && code.startsWith('<!--', i)) {
      const end = code.indexOf('-->', i + 4)
      const sliceEnd = end === -1 ? n : end + 3
      push('comment', code.slice(i, sliceEnd))
      i = sliceEnd
      continue
    }

    // Strings
    if (ch === '"' || ch === "'" || ch === '`') {
      let j = i + 1
      while (j < n) {
        if (code[j] === '\\' && j + 1 < n) {
          j += 2
          continue
        }
        if (code[j] === ch) {
          j++
          break
        }
        if (ch !== '`' && code[j] === '\n') break
        j++
      }
      const raw = code.slice(i, j)
      if (isJsonLike && ch === '"') {
        let k = j
        while (k < n && (code[k] === ' ' || code[k] === '\t')) k++
        push(code[k] === ':' ? 'key' : 'string', raw)
      } else {
        push('string', raw)
      }
      i = j
      continue
    }

    // Markup tag names
    if (isMarkup && ch === '<' && next && (/[a-zA-Z/]/.test(next))) {
      let j = i + 1
      if (code[j] === '/') j++
      while (j < n && /[a-zA-Z0-9_:-]/.test(code[j])) j++
      push('plain', code[i] + (code[i + 1] === '/' ? '/' : ''))
      const tagStart = code[i + 1] === '/' ? i + 2 : i + 1
      push('tag', code.slice(tagStart, j))
      i = j
      continue
    }

    // Numbers
    if (/[0-9]/.test(ch) && (i === 0 || !/[a-zA-Z_]/.test(code[i - 1]))) {
      let j = i + 1
      while (j < n && /[0-9a-fA-FxXoObB._]/.test(code[j])) j++
      push('number', code.slice(i, j))
      i = j
      continue
    }

    // Identifiers / keywords / YAML keys
    if (/[a-zA-Z_$]/.test(ch)) {
      let j = i + 1
      while (j < n && /[a-zA-Z0-9_$-]/.test(code[j])) {
        if (code[j] === '-' && !isYaml && lang !== 'css' && lang !== 'scss' && lang !== 'less') break
        j++
      }
      const word = code.slice(i, j)
      if (isYaml) {
        let k = j
        while (k < n && (code[k] === ' ' || code[k] === '\t')) k++
        if (code[k] === ':') {
          push('key', word)
          i = j
          continue
        }
      }
      if (KW_COMMON.has(word) || KW_COMMON.has(word.toUpperCase() === word && lang === 'sql' ? word : '')) {
        push('keyword', word)
      } else if (/^[A-Z][a-zA-Z0-9_]*$/.test(word) && !isYaml && !isJsonLike) {
        push('type', word)
      } else {
        push('plain', word)
      }
      i = j
      continue
    }

    push('plain', ch)
    i++
  }

  return tokens
}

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

  const lineCount = useMemo(() => (code ? code.split('\n').length : 0), [code])
  const highlighted = useMemo(() => {
    if (!normLang || !SUPPORTED_HIGHLIGHT_LANGS.has(normLang) || code.length > 24000) {
      return null
    }
    return tokenizeCode(code, normLang)
  }, [code, normLang])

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
      className="my-2.5 rounded-[10px] overflow-hidden"
      style={{
        border: '1px solid var(--glass-border-strong)',
        background: 'color-mix(in srgb, var(--raised) 58%, var(--bg))',
      }}
    >
      <div
        className="h-7 px-3 flex items-center justify-between gap-2 select-none"
        style={{ background: 'color-mix(in srgb, var(--raised) 90%, transparent)', borderBottom: '1px solid var(--glass-border)' }}
      >
        <div className="flex items-center gap-2">
          <span
            className="px-1.5 py-0.2 rounded-[4px] text-[10px] font-mono-code uppercase tracking-wider font-semibold"
            style={{
              background: 'color-mix(in srgb, var(--fg) 6%, var(--surface))',
              color: 'var(--fg)',
              border: '1px solid var(--glass-border)',
            }}
          >
            {normLang || 'code'}
          </span>
          {lineCount > 1 && (
            <span className="text-[10px] tabular-nums" style={{ color: 'var(--muted)' }}>
              {lineCount} lines
            </span>
          )}
        </div>
        <div className="flex items-center gap-1">
          {isRunnable && (
            <button
              type="button"
              onClick={handleRun}
              title="Send command to terminal"
              className="h-5 px-2 rounded-[5px] text-[10px] font-medium inline-flex items-center gap-1 hover:brightness-95 transition cursor-pointer"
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
            className="h-5 px-2 rounded-[5px] text-[10px] font-medium inline-flex items-center gap-1 hover:bg-[var(--selection)] transition cursor-pointer"
            style={{ color: copied ? 'var(--success)' : 'var(--muted)' }}
          >
            {copied ? <Check size={10} /> : <Copy size={10} />}
            <span>{copied ? 'Copied' : 'Copy'}</span>
          </button>
        </div>
      </div>
      <pre className="m-0 overflow-x-auto">
        <code
          className="block p-3 font-mono-code text-[12px] leading-[1.54]"
          style={{ background: 'transparent', border: 'none', color: 'var(--fg)' }}
        >
          {highlighted
            ? highlighted.map((tok, i) =>
                tok.kind === 'plain' ? (
                  <React.Fragment key={i}>{tok.text}</React.Fragment>
                ) : (
                  <span
                    key={i}
                    style={{
                      color: TOKEN_COLORS[tok.kind],
                      fontStyle: tok.kind === 'comment' ? 'italic' : undefined,
                    }}
                  >
                    {tok.text}
                  </span>
                ),
              )
            : code}
        </code>
      </pre>
    </div>
  )
}
