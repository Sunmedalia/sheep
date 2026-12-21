import React from 'react'
import type { GUIDiffSpanDTO, GUISyntaxSpanDTO } from '../../api/types'

/**
 * Builds a lookup table mapping UTF-8 byte offsets (0..byteLength) to UTF-16
 * JS string code-unit indices so Go syntax.Span and review.ByteSpan offsets
 * slice CJK / emoji / multi-byte text with 100% precision.
 */
export function utf8ByteOffsetsToUTF16(text: string): number[] {
  const map: number[] = [0]
  let utf16 = 0
  for (let i = 0; i < text.length; ) {
    const cp = text.codePointAt(i)!
    const utf16Len = cp > 0xffff ? 2 : 1
    let utf8Len = 1
    if (cp >= 0x10000) utf8Len = 4
    else if (cp >= 0x800) utf8Len = 3
    else if (cp >= 0x80) utf8Len = 2

    for (let b = 1; b < utf8Len; b++) {
      map.push(utf16)
    }
    utf16 += utf16Len
    map.push(utf16)
    i += utf16Len
  }
  return map
}

export function sliceUTF8(text: string, map: number[], startByte: number, endByte: number): string {
  const s = map[Math.max(0, Math.min(startByte, map.length - 1))] ?? 0
  const e = map[Math.max(0, Math.min(endByte, map.length - 1))] ?? text.length
  return text.slice(s, Math.max(s, e))
}

const TOKEN_COLOR: Record<string, string> = {
  comment: 'var(--ansi-8, var(--muted))',
  keyword: 'var(--ansi-5, var(--accent))',
  string: 'var(--ansi-2, var(--success))',
  number: 'var(--ansi-3, var(--warning))',
  function: 'var(--ansi-4, var(--info))',
  type: 'var(--ansi-6, var(--info))',
  decorator: 'var(--ansi-11, var(--warning))',
  operator: 'var(--ansi-1, var(--danger))',
}

export const SyntaxLine: React.FC<{
  text: string
  spans?: GUISyntaxSpanDTO[]
}> = ({ text, spans }) => {
  if (!text) return <span>{' '}</span>
  if (!spans || spans.length === 0) return <span>{text}</span>

  const map = utf8ByteOffsetsToUTF16(text)
  const maxByte = map.length - 1
  const nodes: React.ReactNode[] = []
  let cursor = 0

  for (let i = 0; i < spans.length; i++) {
    const sp = spans[i]
    const start = Math.max(cursor, Math.min(sp.start, maxByte))
    const end = Math.max(start, Math.min(sp.end, maxByte))
    if (start > cursor) {
      nodes.push(sliceUTF8(text, map, cursor, start))
    }
    if (end > start) {
      const color = TOKEN_COLOR[sp.token]
      nodes.push(
        <span
          key={i}
          style={color ? { color, fontStyle: sp.token === 'comment' ? 'italic' : undefined } : undefined}
        >
          {sliceUTF8(text, map, start, end)}
        </span>,
      )
    }
    cursor = end
  }
  if (cursor < maxByte) {
    nodes.push(sliceUTF8(text, map, cursor, maxByte))
  }
  return <>{nodes}</>
}

export const WordDiffLine: React.FC<{
  text: string
  spans?: GUIDiffSpanDTO[]
  kind: 'add' | 'del' | 'ctx'
}> = ({ text, spans, kind }) => {
  if (!text) return <span>{' '}</span>
  if (!spans || spans.length === 0 || kind === 'ctx') return <span>{text}</span>

  const map = utf8ByteOffsetsToUTF16(text)
  const maxByte = map.length - 1
  const pillBg =
    kind === 'add'
      ? 'color-mix(in srgb, var(--diff-add-fg) 32%, transparent)'
      : 'color-mix(in srgb, var(--diff-del-fg) 32%, transparent)'
  const nodes: React.ReactNode[] = []
  let cursor = 0

  for (let i = 0; i < spans.length; i++) {
    const sp = spans[i]
    const start = Math.max(cursor, Math.min(sp.start, maxByte))
    const end = Math.max(start, Math.min(sp.end, maxByte))
    if (start > cursor) {
      nodes.push(sliceUTF8(text, map, cursor, start))
    }
    if (end > start) {
      nodes.push(
        <mark key={i} className="rounded-[2px] px-0 text-inherit" style={{ background: pillBg }}>
          {sliceUTF8(text, map, start, end)}
        </mark>,
      )
    }
    cursor = end
  }
  if (cursor < maxByte) {
    nodes.push(sliceUTF8(text, map, cursor, maxByte))
  }
  return <>{nodes}</>
}
