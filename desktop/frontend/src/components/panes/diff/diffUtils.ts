import type {
  GUIDiffFileDTO,
  GUIDiffHunkDTO,
  GUIDiffSnapshotResponse,
  GUIGitStatusFileDTO,
} from '../../../api/types'

export function normalizeHunks(hunks?: GUIDiffHunkDTO[]): GUIDiffHunkDTO[] {
  return (hunks || []).map((h, hi) => ({
    ...h,
    index: typeof h.index === 'number' ? h.index : hi,
    rows: (h.rows || []).map((r) => ({
      ...r,
      oldSpans: r.oldSpans || [],
      newSpans: r.newSpans || [],
    })),
  }))
}

export function normalizeDiffSnapshot(res: GUIDiffSnapshotResponse): GUIDiffSnapshotResponse {
  const files = res.files || []
  return {
    ...res,
    issues: res.issues || [],
    gitFiles: res.gitFiles || [],
    files: files.map((f) => ({
      ...f,
      hunks: normalizeHunks(f.hunks),
    })),
  }
}

export function splitFilePath(relPath: string): { dir: string; name: string } {
  const norm = relPath.replace(/\\/g, '/')
  const idx = norm.lastIndexOf('/')
  if (idx < 0) return { dir: '', name: norm }
  return { dir: norm.slice(0, idx), name: norm.slice(idx + 1) }
}

export interface DirectoryGroup<T> {
  dir: string
  items: Array<{ item: T; name: string; relPath: string }>
}

export function groupPathsByDirectory<T>(
  items: T[],
  getPath: (item: T) => string,
): DirectoryGroup<T>[] {
  const map = new Map<string, Array<{ item: T; name: string; relPath: string }>>()
  for (const item of items) {
    const relPath = getPath(item)
    const { dir, name } = splitFilePath(relPath)
    const arr = map.get(dir)
    if (arr) arr.push({ item, name, relPath })
    else map.set(dir, [{ item, name, relPath }])
  }
  return Array.from(map.entries())
    .sort((a, b) => a[0].localeCompare(b[0]))
    .map(([dir, list]) => ({
      dir,
      items: list.sort((a, b) => a.name.localeCompare(b.name)),
    }))
}

export interface DiffSidebarSections {
  pendingReview: GUIDiffFileDTO[]
  stagedFiles: GUIGitStatusFileDTO[]
  unstagedOnlyFiles: GUIGitStatusFileDTO[]
}

export function computeGitSections(
  reviewFiles: GUIDiffFileDTO[],
  gitFiles: GUIGitStatusFileDTO[],
): DiffSidebarSections {
  const reviewPathSet = new Set(reviewFiles.map((f) => f.relPath))
  const stagedFiles = gitFiles.filter((f) => f.staged)
  const unstagedOnlyFiles = gitFiles.filter(
    (f) => (f.unstaged || f.untracked || f.conflicted) && !reviewPathSet.has(f.path),
  )
  return {
    pendingReview: reviewFiles,
    stagedFiles,
    unstagedOnlyFiles,
  }
}

export function statusBadge(file: {
  baseExists?: boolean
  currExists?: boolean
  index?: string
  worktree?: string
  untracked?: boolean
  conflicted?: boolean
  status?: string
}): { letter: string; color: string } {
  if (file.conflicted) return { letter: '!', color: 'var(--danger)' }
  if (file.status) {
    const ch = file.status.slice(0, 1).toUpperCase()
    if (ch === 'A') return { letter: 'A', color: 'var(--success)' }
    if (ch === 'D') return { letter: 'D', color: 'var(--danger)' }
    if (ch === 'R' || ch === 'C') return { letter: ch, color: 'var(--info)' }
    return { letter: ch, color: 'var(--warning)' }
  }
  if (file.untracked || file.index === '?' || file.baseExists === false) {
    return { letter: 'A', color: 'var(--success)' }
  }
  if (file.worktree === 'D' || file.index === 'D' || file.currExists === false) {
    return { letter: 'D', color: 'var(--danger)' }
  }
  if (file.index === 'R') {
    return { letter: 'R', color: 'var(--info)' }
  }
  return { letter: 'M', color: 'var(--warning)' }
}
