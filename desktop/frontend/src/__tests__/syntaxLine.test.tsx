import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { SyntaxLine, utf8ByteOffsetsToUTF16, sliceUTF8 } from '../components/shared/SyntaxLine'

describe('SyntaxLine UTF-8 byte safety', () => {
  it('slices Chinese and emoji strings by UTF-8 byte offsets accurately', () => {
    const line = 'const x = "中文🚀" // 注释'
    const enc = new TextEncoder().encode(line)
    const map = utf8ByteOffsetsToUTF16(line)
    const commentStart = new TextDecoder().decode(enc.subarray(0, enc.indexOf(0x2f))).length
    const byteStart = enc.indexOf(0x2f)
    expect(sliceUTF8(line, map, byteStart, enc.length)).toBe('// 注释')
    expect(commentStart).toBeGreaterThan(0)

    const { container } = render(
      <SyntaxLine
        text={line}
        spans={[
          { start: 0, end: 5, token: 'keyword' },
          { start: byteStart, end: enc.length, token: 'comment' },
        ]}
      />,
    )
    expect(container.textContent).toBe(line)
  })
})
