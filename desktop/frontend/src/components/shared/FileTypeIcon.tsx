import React from 'react'
import {
  Braces,
  Database,
  File,
  FileCode2,
  FileImage,
  FileText,
  Settings2,
  Terminal,
} from 'lucide-react'

interface FileTypeIconProps {
  name: string
  size?: number
  className?: string
}

function fileMeta(name: string): { icon: React.ElementType; color: string } {
  const base = name.split('/').pop() || name
  const lower = base.toLowerCase()
  const ext = lower.includes('.') ? lower.split('.').pop() || '' : ''

  if (lower === 'dockerfile' || lower === 'makefile' || lower === 'justfile') {
    return { icon: Terminal, color: '#0ea5e9' }
  }
  if (lower === 'package.json' || lower === 'tsconfig.json' || ext === 'json') {
    return { icon: Braces, color: '#d97706' }
  }
  if (ext === 'ts' || ext === 'tsx') {
    return { icon: FileCode2, color: '#3b82f6' }
  }
  if (ext === 'js' || ext === 'jsx' || ext === 'mjs' || ext === 'cjs') {
    return { icon: FileCode2, color: '#eab308' }
  }
  if (ext === 'go') {
    return { icon: FileCode2, color: '#06b6d4' }
  }
  if (ext === 'py') {
    return { icon: FileCode2, color: '#22c55e' }
  }
  if (ext === 'rs') {
    return { icon: FileCode2, color: '#f97316' }
  }
  if (ext === 'css' || ext === 'scss' || ext === 'sass' || ext === 'less') {
    return { icon: FileCode2, color: '#a855f7' }
  }
  if (ext === 'html' || ext === 'xml' || ext === 'svg') {
    return { icon: FileCode2, color: '#ec4899' }
  }
  if (ext === 'sh' || ext === 'bash' || ext === 'zsh' || ext === 'fish') {
    return { icon: Terminal, color: '#10b981' }
  }
  if (ext === 'yaml' || ext === 'yml' || ext === 'toml' || ext === 'ini' || ext === 'env') {
    return { icon: Settings2, color: '#8b5cf6' }
  }
  if (ext === 'sql' || ext === 'db' || ext === 'sqlite') {
    return { icon: Database, color: '#14b8a6' }
  }
  if (ext === 'md' || ext === 'mdx' || ext === 'txt' || ext === 'rst') {
    return { icon: FileText, color: 'var(--muted)' }
  }
  if (ext === 'png' || ext === 'jpg' || ext === 'jpeg' || ext === 'gif' || ext === 'webp' || ext === 'ico') {
    return { icon: FileImage, color: '#f43f5e' }
  }
  return { icon: File, color: 'var(--muted)' }
}

export const FileTypeIcon: React.FC<FileTypeIconProps> = ({
  name,
  size = 13,
  className = '',
}) => {
  const { icon: Icon, color } = fileMeta(name)
  return <Icon size={size} className={`shrink-0 ${className}`} style={{ color }} />
}
