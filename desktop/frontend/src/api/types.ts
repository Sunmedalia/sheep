export interface GUILayoutNode {
  paneId?: number
  axis?: 'horizontal' | 'vertical'
  ratio?: number
  left?: GUILayoutNode
  right?: GUILayoutNode
}

export interface GUITerminalTabInfo {
  id: number
  title: string
  customTitle?: boolean
  dir?: string
  active: boolean
  exited?: boolean
  exitCode?: number
  unreadAlert?: boolean
}

export interface GUIPaneInfo {
  id: number
  ref: string
  uid: string
  workspaceId: number
  tabId: number
  kind: string
  title: string
  customTitle?: boolean
  groupId?: string
  active: boolean
  hidden?: boolean
  zoomed?: boolean
  cwd?: string
  branch?: string
  state?: string
  activity?: string
  running?: boolean
  agentId?: string
  agentName?: string
  tool?: string
  model?: string
  providerId?: string
  mode?: string
  pendingPermissions?: number
  externalAgent?: string
  externalAgentState?: string
  externalAgentMessage?: string
  blocked?: boolean
  blockSource?: string
  blockKind?: string
  blockSummary?: string
  activeTermTabId?: number
  terminalTabs?: GUITerminalTabInfo[]
}

export interface GUIWorkspaceTabInfo {
  id: number
  ref: string
  index: number
  title: string
  customTitle?: boolean
  active: boolean
  activePaneId: number
  zoomedPaneId?: number
  syncInput?: boolean
  layout?: GUILayoutNode
  hiddenIds?: number[]
  panes: GUIPaneInfo[]
  runningCount?: number
  permCount?: number
  hasError?: boolean
}

export interface GUIFloatingPaneInfo {
  visible: boolean
  title: string
  paneId: number
  paneUid: string
  widthPct: number
  heightPct: number
  cwd?: string
  exited?: boolean
  exitCode?: number
  activeTermTabId?: number
}

export interface GUIWorkspaceInfo {
  id: number
  ref: string
  uid?: string
  title: string
  root: string
  branch?: string
  ahead?: number
  behind?: number
  dirtyFiles?: number
  isWorktree?: boolean
  active: boolean
  activeTabId: number
  reviewFiles?: number
  runningCount?: number
  permCount?: number
  hasError?: boolean
  floating?: GUIFloatingPaneInfo
  tabs: GUIWorkspaceTabInfo[]
}

export interface GUIGroupSummary {
  id: string
  name: string
  topic?: string
  mode?: string
  memberCount: number
  archived?: boolean
}

export interface GUIPermissionOption {
  id: string
  label: string
  kind: string
}

export interface GUIPermissionEntry {
  id: string
  workspaceId: number
  tabId: number
  paneId: number
  paneRef: string
  paneUid: string
  source: 'native' | 'hook' | 'screen' | string
  kind?: string
  agentName: string
  toolName?: string
  title: string
  detail?: string
  fullDetail?: string
  risk?: string
  canAlways?: boolean
  options?: GUIPermissionOption[]
  createdAtMs?: number
}

export interface GUILaunchTool {
  id: string
  label: string
  path?: string
  hooked?: boolean
}

export interface MuxPortInfo {
  workspaceRef?: string
  workspaceId: number
  workspaceTitle?: string
  paneRef?: string
  paneUid?: string
  paneId: number
  paneTitle?: string
  proto: string
  address: string
  port: number
  pid: number
  process?: string
  url?: string
}

export interface GUISnapshotResponse {
  daemonId?: string
  root: string
  version?: string
  eventSeq: number
  activeWorkspaceId: number
  activeTabId: number
  activePaneId: number
  activeTheme?: string
  terminalScrollback?: number
  workspaces: GUIWorkspaceInfo[]
  groups: GUIGroupSummary[]
  permissions: GUIPermissionEntry[]
  ports: MuxPortInfo[]
  launchTools: GUILaunchTool[]
  unreadInbox?: number
}

export interface GUITranscriptItem {
  id: string
  stepId?: string
  kind: 'user' | 'assistant' | 'thinking' | 'tool' | 'system' | 'error'
  text: string
  title?: string
  toolName?: string
  toolStatus?: 'running' | 'done' | 'failed' | string
  summary?: string
  args?: string
  isDiff?: boolean
  detail?: string
  durationMs?: number
  collapsed?: boolean
  finished?: boolean
  createdAtMs?: number
}

export interface GUIPlanEntry {
  content: string
  priority?: string
  status: string
}

export interface GUIAvailableModel {
  providerId: string
  model: string
  label: string
}

export interface GUIAgentSnapshotResponse {
  workspaceId: number
  tabId: number
  paneId: number
  paneUid: string
  paneRef: string
  revision: number
  agentId: string
  agentName: string
  sessionId?: string
  isNative: boolean
  providerId?: string
  model?: string
  mode: string
  reasoningEffort?: string
  thinkingDisplay?: string
  state: string
  turnActive: boolean
  turnStartedAtMs?: number
  items: GUITranscriptItem[]
  plan: GUIPlanEntry[]
  permissions: GUIPermissionEntry[]
  queued: string[]
  draft?: string
  inputTokens: number
  outputTokens: number
  lastPrompt: number
  contextWindow: number
  fallbackWindow?: number
  promptEstimated?: boolean
  lastCacheRead: number
  cacheReadTokens: number
  cacheWriteTokens: number
  costUsd: number
  hasPricing?: boolean
  outputTokensPerSecond: number
  speedEstimated?: boolean
  verification?: string
  lastError?: string
  availableModels: GUIAvailableModel[]
  availableAgents?: GUIAvailableAgentDTO[]
  slashCommands?: GUISlashCommandDTO[]
  rewindCount?: number
}

export interface GUIImageAttachment {
  path?: string
  label?: string
  mimeType: string
  data: string
}

export interface GUIThemeDTO {
  name: string
  label: string
  description?: string
  category?: 'contrast' | 'mono' | string
  tagline?: string
  tone: 'dark' | 'light' | 'terminal' | string
  custom?: boolean
  isLight: boolean
  background: string
  foreground: string
  surface: string
  raised: string
  chromeBg: string
  muted: string
  disabled: string
  accent: string
  accentSecondary?: string
  onAccent: string
  border: string
  borderFocus: string
  selection: string
  success: string
  warning: string
  danger: string
  info: string
  diffAddBg: string
  diffAddFg: string
  diffDelBg: string
  diffDelFg: string
  ansi: string[]
  canvasBg?: string
  sidebarBg?: string
  sidebarSurface?: string
  sidebarFg?: string
  sidebarMuted?: string
  sidebarBorder?: string
  sidebarActiveBg?: string
  sidebarAccent?: string
  sidebarIsLight?: boolean
  railBg?: string
  railFg?: string
  railActiveBg?: string
  topbarBg?: string
  topbarFg?: string
  topbarMuted?: string
  topbarBorder?: string
  topbarActiveBg?: string
  swatches?: string[]
}

export interface GUIThemesResponse {
  activeName: string
  mode?: string
  themes: GUIThemeDTO[]
}

export interface ProjectSummary {
  id: string
  root: string
  name: string
  running: boolean
  unavailable?: boolean
  recent?: boolean
  missing?: boolean
  direct?: boolean
  activeAgents: number
  pendingPermissions: number
  agentErrors: number
  unreadDone: number
  terminals: number
  pendingReviews: number
}

export interface HealthResponse {
  ok: boolean
  version: string
  daemonMode: boolean
  defaultProjectId: string
}

export type DensityMode = 'compact' | 'balanced' | 'comfortable'
export type GlassMaterial = 'liquid-glass' | 'frosted' | 'solid'
export type SidebarMode = 'spaces' | 'agents' | 'files' | 'changes' | 'groups'

export interface MuxEvent {
  seq: number
  type: string
  timestampMs: number
  workspaceRef?: string
  tabRef?: string
  paneRef?: string
  paneUid?: string
  workspaceId?: number
  tabId?: number
  paneId?: number
  groupId?: string
  detail?: string
  text?: string
}

// --- Diff Review & Git Workbench ---

export interface GUIDiffSummaryDTO {
  pendingFiles: number
  pendingHunks: number
  added: number
  removed: number
}

export interface GUIDiffIssueDTO {
  path: string
  reason: string
}

export interface GUIDiffSpanDTO {
  start: number
  end: number
}

export interface GUIDiffRowDTO {
  oldLine: string
  newLine: string
  oldNum: number
  newNum: number
  removed?: boolean
  added?: boolean
  oldSpans: GUIDiffSpanDTO[]
  newSpans: GUIDiffSpanDTO[]
}

export interface GUIDiffHunkDTO {
  id: string
  index: number
  baseStartLine: number
  baseLineCount: number
  currStartLine: number
  currLineCount: number
  added: number
  removed: number
  rows: GUIDiffRowDTO[]
}

export interface GUIDiffFileDTO {
  absPath: string
  relPath: string
  rev: number
  source: string
  agentName?: string
  baseExists: boolean
  currExists: boolean
  binary?: boolean
  tooLarge?: boolean
  externalConflict?: boolean
  added: number
  removed: number
  canUndo?: boolean
  gitStaged?: boolean
  gitUnstaged?: boolean
  gitUntracked?: boolean
  gitConflicted?: boolean
  gitIndex?: string
  gitWorktree?: string
  hunks: GUIDiffHunkDTO[]
}

export interface GUIGitStatusFileDTO {
  path: string
  oldPath?: string
  index?: string
  worktree?: string
  staged?: boolean
  unstaged?: boolean
  untracked?: boolean
  conflicted?: boolean
}

export interface GUIGitCommitFileDTO {
  path: string
  oldPath?: string
  status: string
}

export interface GUIGitCommitDiffDTO {
  hash?: string
  path: string
  oldPath?: string
  status?: string
  oldLabel?: string
  newLabel?: string
  binary?: boolean
  tooLarge?: boolean
  added: number
  removed: number
  hunks: GUIDiffHunkDTO[]
}

export interface GUIDiffSnapshotResponse {
  workspaceId: number
  root: string
  branch?: string
  upstream?: string
  ahead?: number
  behind?: number
  detached?: boolean
  reloading?: boolean
  mergeInProgress?: boolean
  summary: GUIDiffSummaryDTO
  issues: GUIDiffIssueDTO[]
  files: GUIDiffFileDTO[]
  gitFiles: GUIGitStatusFileDTO[]
}

export interface GUIGitBranchDTO {
  name: string
  ref: string
  upstream?: string
  hash?: string
  subject?: string
  worktree?: string
  current?: boolean
  remote?: boolean
}

export interface GUIGitCommitDTO {
  hash: string
  short: string
  author?: string
  age?: string
  date?: string
  refs?: string
  subject: string
  files?: GUIGitCommitFileDTO[]
}

export interface GUIGitResponse {
  ok: boolean
  branch?: string
  upstream?: string
  ahead?: number
  behind?: number
  mergeInProgress?: boolean
  output?: string
  branches: GUIGitBranchDTO[]
  commits: GUIGitCommitDTO[]
  gitFiles?: GUIGitStatusFileDTO[]
  commitDiff?: GUIGitCommitDiffDTO
}

// --- Files Viewer & Quick Open ---

export interface GUIFilesTreeRowDTO {
  path: string
  relPath: string
  name: string
  depth: number
  dir: boolean
  expanded?: boolean
}

export interface GUIFilesTreeResponse {
  root: string
  rev: number
  truncated?: boolean
  rows: GUIFilesTreeRowDTO[]
  allFilesCount: number
}

export interface GUISyntaxSpanDTO {
  start: number
  end: number
  token: string
}

export interface GUIFilesReadResponse {
  absPath: string
  relPath: string
  lines: string[]
  lineSpans: GUISyntaxSpanDTO[][]
  truncated?: boolean
  binary?: boolean
  loadErr?: string
}

export interface GUIFilesSearchResponse {
  root: string
  files: string[]
}

// --- Group Chat & Council ---

export interface GroupPolicyDTO {
  dispatchMode: string
  requireMention: boolean
  allowAgentMentions: boolean
  autoAgentMentions?: boolean
  allowAgentBroadcast?: boolean
  maxAgentHops: number
  maxDispatchesPerRound?: number
  replyTimeoutSec: number
  roundTimeoutSec?: number
  maxParallelAgents?: number
  contextWindowMsgs?: number
  contextMaxBytes?: number
}

export interface GroupPendingTriggerDTO {
  roundSeq: number
  reason: string
  hopDepth: number
  triggerMsgSeq: number
  triggerMsgCode: string
  senderAlias: string
  targetAliases?: string[]
}

export interface GroupLoopGuardDTO {
  consecutiveHops: number
  paused: boolean
  pauseReason?: string
  pending?: GroupPendingTriggerDTO[]
}

export interface GroupDTO {
  id: string
  name: string
  topic?: string
  workspaceId?: number
  policy: GroupPolicyDTO
  loopGuard?: GroupLoopGuardDTO
  archived?: boolean
  memberCount?: number
  msgCount?: number
  createdAt?: string
  updatedAt?: string
}

export interface GroupMemberDTO {
  id: string
  groupId: string
  alias: string
  agentId: string
  displayName: string
  role?: string
  source: string
  paneUid?: string
  paneRef?: string
  worktreeMode?: string
  managedHidden?: boolean
  hidden?: boolean
  providerOverride?: string
  modelOverride?: string
  privilegeMode?: string
  reasoningEffort?: string
  effectiveModel?: string
  effectiveEffort?: string
  status?: string
  tool?: string
  hooked?: boolean
  inputTokens?: number
  outputTokens?: number
  sessionResumed?: boolean
}

export interface GroupFileRefDTO {
  path: string
  startLine?: number
  endLine?: number
}

export interface GroupMessageDTO {
  roundSeq: number
  intent?: string
  seq: number
  groupSeq: number
  code: string
  groupId: string
  senderType: string
  senderAlias: string
  senderAgentId?: string
  replyToSeq?: number
  replyToCode?: string
  mentions?: string[]
  attachments?: GroupFileRefDTO[]
  body: string
  captureSource?: string
  createdAt: string
}

export interface GroupDispatchDTO {
  id: string
  groupId: string
  triggerMsgSeq: number
  triggerMsgCode: string
  memberAlias: string
  paneUid?: string
  status: string
  replyMsgSeq?: number
  errorText?: string
  createdAt?: string
  startedAt?: string
  finishedAt?: string
}

export interface GroupCandidateDTO {
  kind: string
  agentId: string
  displayName: string
  suggestedAlias: string
  paneUid?: string
  paneRef?: string
  workspaceTitle?: string
  branch?: string
  state?: string
  supportsHook?: boolean
  hooked?: boolean
  alreadyInGroup?: string
  unavailable?: string
}

export interface GroupPresetDTO {
  id: string
  name?: string
  label?: string
  topic?: string
  description?: string
  mode?: string
  dispatchMode?: string
  members?: Array<{ alias?: string; agentId?: string; agent?: string; role?: string }>
}

export interface GroupResponseDTO {
  ok: boolean
  group?: GroupDTO
  groups?: GroupDTO[]
  member?: GroupMemberDTO
  members?: GroupMemberDTO[]
  message?: GroupMessageDTO
  messages?: GroupMessageDTO[]
  dispatches?: GroupDispatchDTO[]
  candidates?: GroupCandidateDTO[]
  presets?: GroupPresetDTO[]
  hasMore?: boolean
  timedOut?: boolean
  loopPaused?: boolean
  unknownMentions?: string[]
  cancelled?: number
  resetMembers?: number
  compactedMembers?: number
  markdown?: string
  council?: unknown
}

// --- Inbox ---

export interface InboxMessageDTO {
  id: number
  code?: string
  timestamp: string
  workspaceId?: number
  workspace?: string
  paneId?: number
  paneRef?: string
  paneTag?: string
  replyTo?: number
  replyToCode?: string
  supersedes?: number
  supersedesCode?: string
  supersededBy?: number
  supersededByCode?: string
  from: string
  to?: string
  kind?: string
  event?: string
  title: string
  body?: string
  filePath?: string
  recipientName?: string
  recipientRef?: string
  expired?: boolean
  expiredReason?: string
  repliedBy?: Record<string, number | string> | string[]
  readBy?: Record<string, number | string>
}

export interface MuxInboxResponseDTO {
  ok: boolean
  path?: string
  message?: InboxMessageDTO
  messages?: InboxMessageDTO[]
  total?: number
  truncated?: boolean
  unread?: number
  affected?: number
  warning?: string
}

// --- Orchestration Tasks / Runs / DAG / Gates ---

export interface OrchResultDTO {
  status: string
  summary: string
  evidence?: string[]
  artifacts?: string[]
}

export interface OrchDispatchDTO {
  dispatchId: string
  workerId: string
  agent: string
  attempt: number
  requestId?: string
  paneUid?: string
  workspaceUid?: string
  root?: string
  base?: string
  branch?: string
  delivery?: string
  sessionId?: string
  started?: string
  finished?: string
  status: string
  result?: OrchResultDTO
}

export interface OrchGateDTO {
  gateId: string
  question: string
  options?: string[]
  resolution?: string
}

export interface OrchTaskDTO {
  taskId: string
  title: string
  spec: string
  agent: string
  worktree: string
  name?: string
  dependsOn?: string[]
  retries?: number
  status: string
  reason?: string
  attempts?: OrchDispatchDTO[]
  gates?: OrchGateDTO[]
  sourceGroupId?: string
}

export interface OrchRunDTO {
  runId: string
  title: string
  coordinator?: string
  maxParallel: number
  status: string
  integration?: string
  integrationBlocked?: string
  tasks?: OrchTaskDTO[]
}

export interface OrchEventDTO {
  seq: number
  runId: string
  type: string
  detail: string
  time: string
}

export interface OrchResponseDTO {
  runId?: string
  taskId?: string
  dispatchId?: string
  workerId?: string
  runs?: OrchRunDTO[]
  tasks?: OrchTaskDTO[]
  workers?: OrchDispatchDTO[]
  gates?: OrchGateDTO[]
  events?: OrchEventDTO[]
  output?: string
}

// --- Settings, Providers, Models & External Hooks ---

export interface GUIModelConfigDTO {
  id: string
  name?: string
  contextWindow?: number
  maxOutputTokens?: number
  disabled?: boolean
  supportsThinking?: boolean
  supportsTools?: boolean
}

export interface GUIProviderDTO {
  id: string
  kind: string
  name?: string
  baseUrl: string
  apiKeyEnv?: string
  hasApiKey: boolean
  apiKeySource?: string
  isLocal?: boolean
  allowInsecureHttp?: boolean
  timeoutSec?: number
  promptCacheTtl?: string
  disabled?: boolean
  headerCount?: number
  models: GUIModelConfigDTO[]
}

export interface GUINativeWebDTO {
  enabled: boolean
  searchProvider?: string
  requirePermission: boolean
  timeoutSeconds?: number
  maxResults?: number
}

export interface ExternalHarnessStatusDTO {
  id: string
  name: string
  detected: boolean
  binaryPath?: string
  configDirHit?: boolean
  supportsHook: boolean
  hooked: boolean
  needsRepair?: boolean
  hookEvents: string[]
  hookIssues: string[]
  settingsPath?: string
  scope?: string
  note?: string
}

export interface GUISettingsSnapshotResponse {
  configPath: string
  projectRoot: string
  folderTrusted: boolean
  defaultAgent: string
  shell: string
  terminalScrollback: number
  desktopNotifications: string
  defaultProvider: string
  defaultModel: string
  defaultMode: string
  reasoningEffort: string
  thinkingDisplay: string
  autoVerify: string
  autoCompact: boolean
  compactionThreshold: number
  enableRepoMap: boolean
  sandboxCommands: boolean
  sensitiveFilePolicy: string
  requireCommandPermission: boolean
  permissionTimeoutSec: number
  web: GUINativeWebDTO
  providers: GUIProviderDTO[]
  harnesses: ExternalHarnessStatusDTO[]
}

export interface GUIRemoteModelDTO {
  id: string
  displayName?: string
  contextWindow?: number
  maxOutputTokens?: number
}

export interface GUIProviderActionResponse {
  ok: boolean
  message?: string
  settings?: GUISettingsSnapshotResponse
  remoteModels: GUIRemoteModelDTO[]
}

export interface GUIHookTestResult {
  agentId: string
  ok: boolean
  installed: boolean
  needsRepair: boolean
  binary?: string
  binaryFound: boolean
  settingsPath?: string
  events: string[]
  missingEvents: string[]
  issues: string[]
  summary: string
}

export interface GUIHookActionResponse {
  ok: boolean
  scope: string
  message?: string
  harnesses: ExternalHarnessStatusDTO[]
  testResult?: GUIHookTestResult
}

// --- Scripts, Agent Sessions/Rewind/Slash, MCP, Skills, Native Hooks, PS & Workflows ---

export interface GUIAvailableAgentDTO {
  id: string
  label: string
  isNative?: boolean
  command?: string
}

export interface GUISlashCommandDTO {
  name: string
  description?: string
}

export interface GUIAgentSessionDTO {
  sessionId: string
  title: string
  model?: string
  provider?: string
  mode?: string
  turnCount?: number
  messageCount?: number
  totalCostUsd?: number
  preview?: string
  createdAtMs?: number
  updatedAtMs?: number
  matchCount?: number
}

export interface GUIAgentSessionsResponse {
  sessions: GUIAgentSessionDTO[]
}

export interface GUIRewindPointDTO {
  checkpointId: string
  beforeNodeId: string
  prompt: string
  createdAtMs?: number
  filesCount: number
  files: string[]
}

export interface GUIAgentRewindsResponse {
  points: GUIRewindPointDTO[]
}

export interface GUIMCPServerDTO {
  id: string
  source?: string
  transport: string
  command?: string
  args: string[]
  url?: string
  timeoutSec?: number
  disabled?: boolean
  state: string
  serverName?: string
  serverVersion?: string
  toolCount?: number
  resourceCount?: number
  promptCount?: number
  lastError?: string
  envKeys: string[]
  headerKeys: string[]
}

export interface GUIMCPActionResponse {
  ok: boolean
  message?: string
  servers: GUIMCPServerDTO[]
}

export interface GUISkillDTO {
  id: string
  name: string
  description?: string
  scope: string
  scopeTag: string
  sourceLabel?: string
  filePath?: string
  disabled?: boolean
  userInvocable?: boolean
}

export interface GUISkillsActionResponse {
  ok: boolean
  message?: string
  skills: GUISkillDTO[]
}

export interface GUINativeHookDTO {
  index: number
  event: string
  matchTool?: string
  command: string
  args: string[]
  timeoutSec?: number
  disabled?: boolean
}

export interface GUINativeHooksActionResponse {
  ok: boolean
  message?: string
  hooks: GUINativeHookDTO[]
}

export interface GUIWorkflowScheduleDTO {
  id: string
  name: string
  everySec: number
  nextMs: number
  taskCount: number
  maxParallel: number
}

export interface GUIWorkflowActionResponse {
  ok: boolean
  message?: string
  runId?: string
  schedules: GUIWorkflowScheduleDTO[]
}

export interface MuxScriptInfoDTO {
  name: string
  cmd: string
  cwd?: string
  mode: string
  title?: string
  description?: string
  source: string
  trusted: boolean
}

export interface MuxScriptsResponseDTO {
  workspaceRef?: string
  workspaceId: number
  workspaceRoot: string
  workspaceTrusted: boolean
  scripts: MuxScriptInfoDTO[]
}

export interface MuxWorkspacePSInfoDTO {
  daemonId?: string
  ref: string
  uid?: string
  id: number
  title: string
  active: boolean
  worktree?: boolean
  root: string
  branch?: string
  baseBranch?: string
  dirty?: boolean
  dirtyFiles?: number
  ahead?: number
  behind?: number
  mergeConflicts?: boolean
  pendingReviews?: number
  agentState: string
  activeAgents?: number
  runningAgents?: number
  pendingPermissions?: number
  blockedPaneRef?: string
  blockSource?: string
  blockSummary?: string
  setupState?: string
  tabCount: number
  paneCount: number
  ports?: MuxPortInfo[]
  lastActivityMs?: number
}

export interface MuxPSResponseDTO {
  daemonId?: string
  root: string
  workspaces: MuxWorkspacePSInfoDTO[]
}

export interface MuxSessionSnapshotResponseDTO {
  ok: boolean
  path?: string
  workspaces: number
  tabs: number
  panes: number
  hiddenPanes?: number
  resumedAgents?: number
  warnings?: string[]
}
