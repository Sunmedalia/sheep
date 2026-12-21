export interface FuzzyMatchResult {
  score: number
  matches: number[]
}

function isWordBoundary(text: string, idx: number): boolean {
  if (idx === 0) return true
  const prev = text[idx - 1]
  const curr = text[idx]
  if (prev === '/' || prev === '\\' || prev === '-' || prev === '_' || prev === '.' || prev === ' ' || prev === ':') {
    return true
  }
  return prev === prev.toLowerCase() && curr === curr.toUpperCase() && curr !== curr.toLowerCase()
}

export function fuzzyMatch(query: string, text: string): FuzzyMatchResult | null {
  const q = query.trim().toLowerCase()
  if (!q) return { score: 0, matches: [] }
  const lower = text.toLowerCase()

  const matches: number[] = []
  let qi = 0
  let score = 0
  let prevMatch = -2

  for (let ti = 0; ti < lower.length && qi < q.length; ti++) {
    if (lower[ti] === q[qi]) {
      matches.push(ti)
      let bonus = 1
      if (ti === prevMatch + 1) bonus += 6
      if (isWordBoundary(text, ti)) bonus += 8
      if (ti === 0) bonus += 6
      score += bonus
      prevMatch = ti
      qi++
    }
  }

  if (qi !== q.length) return null

  if (lower === q) score += 40
  else if (lower.startsWith(q)) score += 20
  score -= Math.min(12, Math.max(0, (text.length - q.length) * 0.08))

  return { score, matches }
}

export function highlightMatches(
  text: string,
  matches: number[],
): Array<{ text: string; hit: boolean }> {
  if (!matches || matches.length === 0) {
    return [{ text, hit: false }]
  }
  const hitSet = new Set(matches)
  const parts: Array<{ text: string; hit: boolean }> = []
  let current = ''
  let currentHit = hitSet.has(0)

  for (let i = 0; i < text.length; i++) {
    const isHit = hitSet.has(i)
    if (i > 0 && isHit !== currentHit) {
      parts.push({ text: current, hit: currentHit })
      current = text[i]
      currentHit = isHit
    } else {
      current += text[i]
    }
  }
  if (current) {
    parts.push({ text: current, hit: currentHit })
  }
  return parts
}
