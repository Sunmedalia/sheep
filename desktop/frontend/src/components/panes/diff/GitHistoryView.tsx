import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Copy,
  GitCommitHorizontal,
  Loader2,
  MessageSquarePlus,
  Search,
} from 'lucide-react'
import { callRPC } from '../../../api/client'
import type {
  GUIGitCommitDiffDTO,
  GUIGitCommitDTO,
  GUIGitCommitFileDTO,
  GUIGitResponse,
} from '../../../api/types'
import { EmptyState } from '../../shared/EmptyState'
import { FileTypeIcon } from '../../shared/FileTypeIcon'
import { ResizableSplit } from '../../shared/ResizableSplit'
import { DiffHunkView } from './DiffHunkView'
import { normalizeHunks, splitFilePath, statusBadge } from './diffUtils'

interface GitHistoryViewProps {
  projectId: string
  workspaceId: number
  commits: GUIGitCommitDTO[]
  viewMode: 'unified' | 'split'
  wrapLines: boolean
  onComment: (cite: string, note: string, target: 'agent' | 'group') => void
  onToast: (msg: string, tone?: 'info' | 'success' | 'warning' | 'danger') => void
}

export const GitHistoryView: React.FC<GitHistoryViewProps> = ({
  projectId,
  workspaceId,
  commits,
  viewMode,
  wrapLines,
  onComment,
  onToast,
}) => {
  const [filter, setFilter] = useState('')
  const [selectedHash, setSelectedHash] = useState<string>('')
  const [selectedFile, setSelectedFile] = useState<GUIGitCommitFileDTO | null>(null)
  const [diffDTO, setDiffDTO] = useState<GUIGitCommitDiffDTO | null>(null)
  const [loadingDiff, setLoadingDiff] = useState(false)
  const cacheRef = useRef<Map<string, GUIGitCommitDiffDTO>>(new Map())
  const diffSeqRef = useRef(0)

  useEffect(() => {
    cacheRef.current.clear()
    setDiffDTO(null)
    setSelectedFile(null)
  }, [projectId, workspaceId])

  const filtered = useMemo(() => {
    const q = filter.trim().toLowerCase()
    if (!q) return commits
    return commits.filter(
      (c) =>
        c.subject.toLowerCase().includes(q) ||
        (c.author || '').toLowerCase().includes(q) ||
        c.short.toLowerCase().includes(q) ||
        (c.refs || '').toLowerCase().includes(q),
    )
  }, [commits, filter])

  const selectedCommit = useMemo(
    () => filtered.find((c) => c.hash === selectedHash) || filtered[0] || null,
    [filtered, selectedHash],
  )

  const loadCommitFileDiff = useCallback(
    async (commit: GUIGitCommitDTO, file: GUIGitCommitFileDTO) => {
      if (!projectId) return
      const key = `${commit.hash}:${file.path}:${file.oldPath || ''}:${file.status}`
      const cached = cacheRef.current.get(key)
      if (cached) {
        diffSeqRef.current++
        setLoadingDiff(false)
        setDiffDTO(cached)
        return
      }
      const seq = ++diffSeqRef.current
      setDiffDTO(null)
      setLoadingDiff(true)
      try {
        const res = await callRPC<GUIGitResponse>(projectId, 'gui.git', {
          workspaceId,
          op: 'commit_diff',
          hash: commit.hash,
          path: file.path,
          oldPath: file.oldPath || undefined,
          status: file.status,
        })
        if (seq !== diffSeqRef.current) return
        if (res.commitDiff) {
          const norm: GUIGitCommitDiffDTO = {
            ...res.commitDiff,
            hunks: normalizeHunks(res.commitDiff.hunks),
          }
          cacheRef.current.set(key, norm)
          setDiffDTO(norm)
        }
      } catch (err) {
        if (seq === diffSeqRef.current) {
          setDiffDTO(null)
          onToast(err instanceof Error ? err.message : 'Failed to load commit diff', 'danger')
        }
      } finally {
        if (seq === diffSeqRef.current) setLoadingDiff(false)
      }
    },
    [projectId, workspaceId, onToast],
  )

  useEffect(() => {
    if (!selectedCommit) {
      setSelectedFile(null)
      setDiffDTO(null)
      return
    }
    const files = selectedCommit.files || []
    const nextFile =
      selectedFile &&
      files.some(
        (f) =>
          f.path === selectedFile.path &&
          (f.oldPath || '') === (selectedFile.oldPath || '') &&
          f.status === selectedFile.status,
      )
        ? selectedFile
        : files[0] || null
    if (nextFile && (nextFile !== selectedFile || diffDTO?.hash !== selectedCommit.hash)) {
      setSelectedFile(nextFile)
      void loadCommitFileDiff(selectedCommit, nextFile)
    } else if (!nextFile) {
      setSelectedFile(null)
      setDiffDTO(null)
    }
  }, [selectedCommit?.hash, loadCommitFileDiff]) // eslint-disable-line react-hooks/exhaustive-deps

  if (commits.length === 0) {
    return (
      <div className="flex-1 flex items-center justify-center p-6">
        <EmptyState icon={<GitCommitHorizontal size={22} />} title="No commits yet" description="Commit history will appear here once commits exist." />
      </div>
    )
  }

  return (
    <div className="flex-1 min-h-0 overflow-hidden">
      <ResizableSplit
        storageKey="dodo-diff-history-w"
        defaultWidth={310}
        minWidth={220}
        maxWidth={460}
        primary={
          <div className="h-full flex flex-col min-h-0" style={{ background: 'color-mix(in srgb, var(--raised) 50%, var(--surface))' }}>
            <div className="p-2 shrink-0" style={{ borderBottom: '1px solid var(--border)' }}>
              <div className="relative">
                <Search size={11} className="absolute left-2 top-1/2 -translate-y-1/2" style={{ color: 'var(--muted)' }} />
                <input
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  placeholder="Filter commits..."
                  className="w-full h-7 pl-6 pr-2 rounded-[7px] text-[11.5px] outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
              </div>
            </div>

            <div className="flex-1 overflow-y-auto p-1.5 flex flex-col gap-1">
              {filtered.map((c) => {
                const active = selectedCommit?.hash === c.hash
                const fCount = c.files?.length || 0
                return (
                  <button
                    key={c.hash}
                    type="button"
                    onClick={() => {
                      setSelectedHash(c.hash)
                      const first = c.files?.[0] || null
                      setSelectedFile(first)
                      if (first) void loadCommitFileDiff(c, first)
                      else setDiffDTO(null)
                    }}
                    className="w-full text-left px-2.5 py-2 rounded-[8px] flex flex-col gap-1 hover:bg-[var(--raised)] cursor-pointer transition-colors"
                    style={{
                      background: active ? 'var(--selection)' : 'transparent',
                      border: `1px solid ${active ? 'var(--accent)' : 'transparent'}`,
                    }}
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <span className="font-mono-code text-[10.5px] font-semibold" style={{ color: 'var(--info)' }}>
                        {c.short}
                      </span>
                      <span className="text-[10px]" style={{ color: 'var(--muted)' }}>{c.age}</span>
                    </div>
                    <div className="text-[12px] font-medium truncate">{c.subject}</div>
                    <div className="flex items-center justify-between gap-1.5 text-[10px]" style={{ color: 'var(--muted)' }}>
                      <span className="truncate">{c.author}</span>
                      <div className="flex items-center gap-1 shrink-0">
                        {c.refs && (
                          <span
                            className="px-1.5 rounded text-[9px] font-mono-code truncate max-w-[100px]"
                            style={{ background: 'color-mix(in srgb, var(--accent) 16%, transparent)', color: 'var(--accent)' }}
                          >
                            {c.refs}
                          </span>
                        )}
                        {fCount > 0 && (
                          <span className="px-1 rounded font-mono-code" style={{ background: 'var(--bg)', border: '1px solid var(--border)' }}>
                            {fCount}f
                          </span>
                        )}
                      </div>
                    </div>
                  </button>
                )
              })}
            </div>
          </div>
        }
        secondary={
          <div className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden" style={{ background: 'var(--surface)' }}>
            {selectedCommit ? (
              <>
                {/* Commit Summary Header */}
                <div className="px-3.5 py-2.5 shrink-0 flex flex-col gap-2" style={{ background: 'color-mix(in srgb, var(--raised) 50%, var(--surface))', borderBottom: '1px solid var(--border)' }}>
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="text-[13.5px] font-semibold break-words">{selectedCommit.subject}</div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[11px]" style={{ color: 'var(--muted)' }}>
                        <span className="font-mono-code" style={{ color: 'var(--info)' }}>{selectedCommit.short}</span>
                        <span>{selectedCommit.author}</span>
                        <span>{selectedCommit.date || selectedCommit.age}</span>
                      </div>
                    </div>
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() => {
                          void navigator.clipboard?.writeText(selectedCommit.hash)
                          onToast(`Copied ${selectedCommit.short}`, 'success')
                        }}
                        className="h-6 px-2 rounded text-[10.5px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
                        style={{ background: 'var(--bg)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                      >
                        <Copy size={10.5} />
                        <span>Hash</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => onComment(`commit ${selectedCommit.short} (${selectedCommit.subject})`, '', 'agent')}
                        className="h-6 px-2 rounded text-[10.5px] inline-flex items-center gap-1 hover:bg-[var(--selection)] cursor-pointer"
                        style={{ background: 'var(--bg)', color: 'var(--accent)', border: '1px solid var(--border)' }}
                      >
                        <MessageSquarePlus size={10.5} />
                        <span>Ask Agent</span>
                      </button>
                    </div>
                  </div>

                  {/* Changed Files Strip */}
                  {(selectedCommit.files || []).length > 0 && (
                    <div className="flex flex-wrap gap-1 max-h-24 overflow-y-auto">
                      {(selectedCommit.files || []).map((cf) => {
                        const active =
                          selectedFile?.path === cf.path &&
                          (selectedFile?.oldPath || '') === (cf.oldPath || '') &&
                          selectedFile?.status === cf.status
                        const badge = statusBadge({ status: cf.status })
                        const { name } = splitFilePath(cf.path)
                        return (
                          <button
                            key={`${cf.status}:${cf.oldPath || ''}:${cf.path}`}
                            type="button"
                            onClick={() => {
                              setSelectedFile(cf)
                              void loadCommitFileDiff(selectedCommit, cf)
                            }}
                            title={cf.path}
                            className="h-6 px-2 rounded-[6px] text-[11px] font-mono-code inline-flex items-center gap-1.5 cursor-pointer"
                            style={{
                              background: active ? 'var(--selection)' : 'var(--bg)',
                              border: `1px solid ${active ? 'var(--accent)' : 'var(--border)'}`,
                            }}
                          >
                            <span className="font-bold text-[9.5px]" style={{ color: badge.color }}>{badge.letter}</span>
                            <FileTypeIcon name={name} size={11} />
                            <span className="truncate max-w-[160px]">{name}</span>
                          </button>
                        )
                      })}
                    </div>
                  )}
                </div>

                {/* Commit File Diff Viewport */}
                <div className="flex-1 min-h-0 overflow-auto">
                  {loadingDiff ? (
                    <div className="p-6 flex items-center gap-2 text-[12px]" style={{ color: 'var(--muted)' }}>
                      <Loader2 size={14} className="animate-spin" />
                      <span>Loading diff...</span>
                    </div>
                  ) : diffDTO ? (
                    <DiffHunkView
                      relPath={diffDTO.path}
                      added={diffDTO.added}
                      removed={diffDTO.removed}
                      binary={diffDTO.binary}
                      tooLarge={diffDTO.tooLarge}
                      labels={{ oldLabel: diffDTO.oldLabel, newLabel: diffDTO.newLabel }}
                      hunks={diffDTO.hunks}
                      viewMode={viewMode}
                      wrapLines={wrapLines}
                      readOnly
                      onComment={onComment}
                    />
                  ) : (
                    <div className="p-6 text-[12px]" style={{ color: 'var(--muted)' }}>
                      Select a changed file above to inspect its diff.
                    </div>
                  )}
                </div>
              </>
            ) : (
              <div className="flex-1 flex items-center justify-center p-6 text-[12.5px]" style={{ color: 'var(--muted)' }}>
                Select a commit to inspect details.
              </div>
            )}
          </div>
        }
      />
    </div>
  )
}
