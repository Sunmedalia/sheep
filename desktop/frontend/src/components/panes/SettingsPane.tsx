import React, { useCallback, useEffect, useMemo, useState } from 'react'
import {
  CheckCircle2,
  Download,
  KeyRound,
  Palette,
  Plug,
  Plus,
  RefreshCw,
  Server,
  Shield,
  Sparkles,
  Trash2,
  Webhook,
  Wrench,
} from 'lucide-react'
import { callRPC } from '../../api/client'
import { getDesktopConfig } from '../../api/desktop'
import type {
  DensityMode,
  ExternalHarnessStatusDTO,
  GlassMaterial,
  GUIHookActionResponse,
  GUIHookTestResult,
  GUIMCPActionResponse,
  GUIMCPServerDTO,
  GUINativeHookDTO,
  GUINativeHooksActionResponse,
  GUIProviderActionResponse,
  GUIRemoteModelDTO,
  GUISettingsSnapshotResponse,
  GUISkillDTO,
  GUISkillsActionResponse,
} from '../../api/types'
import { useShallow } from 'zustand/react/shallow'
import { useWorkbenchStore } from '../../stores/workbenchStore'
import { ToggleSwitch } from '../shared/ToggleSwitch'

type SettingsSection = 'providers' | 'mcp' | 'nativeHooks' | 'themes' | 'hooks' | 'safety'

export const SettingsPane: React.FC = () => {
  const {
    activeProjectId,
    themes,
    activeTheme,
    density,
    glassMaterial,
    isDesktop,
    settingsRevision,
    setTheme,
    setPreviewTheme,
    setDensity,
    setGlassMaterial,
    setTerminalScrollback,
    toast,
  } = useWorkbenchStore(useShallow((s) => ({
    activeProjectId: s.activeProjectId,
    themes: s.themes,
    activeTheme: s.activeTheme,
    density: s.density,
    glassMaterial: s.glassMaterial,
    isDesktop: s.isDesktop,
    settingsRevision: s.settingsRevision,
    setTheme: s.setTheme,
    setPreviewTheme: s.setPreviewTheme,
    setDensity: s.setDensity,
    setGlassMaterial: s.setGlassMaterial,
    setTerminalScrollback: s.setTerminalScrollback,
    toast: s.toast,
  })))

  const [section, setSection] = useState<SettingsSection>('providers')
  const [snap, setSnap] = useState<GUISettingsSnapshotResponse | null>(null)
  const [loading, setLoading] = useState(false)

  // Provider forms
  const [addProviderOpen, setAddProviderOpen] = useState(false)
  const [pId, setPId] = useState('')
  const [pKind, setPKind] = useState('openai-chat')
  const [pBaseURL, setPBaseURL] = useState('')
  const [pEnv, setPEnv] = useState('')
  const [pKey, setPKey] = useState('')
  const [pInsecure, setPInsecure] = useState(false)
  const [keyDrafts, setKeyDrafts] = useState<Record<string, string>>({})
  const [remoteModels, setRemoteModels] = useState<Record<string, GUIRemoteModelDTO[]>>({})
  const [modelDrafts, setModelDrafts] = useState<Record<string, string>>({})

  // Themes filter
  const [themeTone, setThemeTone] = useState<'all' | 'contrast' | 'mono' | 'dark' | 'light'>('all')
  const [themeQuery, setThemeQuery] = useState('')

  // Hooks state
  const [hookScope, setHookScope] = useState<'user' | 'project'>('user')
  const [harnesses, setHarnesses] = useState<ExternalHarnessStatusDTO[]>([])
  const [hookTestResult, setHookTestResult] = useState<GUIHookTestResult | null>(null)

  const [mcpServers, setMcpServers] = useState<GUIMCPServerDTO[]>([])
  const [mcpAddOpen, setMcpAddOpen] = useState(false)
  const [mcpId, setMcpId] = useState('')
  const [mcpTransport, setMcpTransport] = useState<'stdio' | 'http'>('stdio')
  const [mcpCommand, setMcpCommand] = useState('')
  const [mcpArgs, setMcpArgs] = useState('')
  const [mcpUrl, setMcpUrl] = useState('')
  const [skills, setSkills] = useState<GUISkillDTO[]>([])
  const [nativeHooks, setNativeHooks] = useState<GUINativeHookDTO[]>([])
  const [nhEvent, setNhEvent] = useState('PostEdit')
  const [nhMatch, setNhMatch] = useState('')
  const [nhCmd, setNhCmd] = useState('')
  const [nhArgs, setNhArgs] = useState('')

  const loadMCPAndSkills = useCallback(async () => {
    if (!activeProjectId) return
    try {
      const [mRes, sRes] = await Promise.all([
        callRPC<GUIMCPActionResponse>(activeProjectId, 'gui.mcp.action', { op: 'list' }),
        callRPC<GUISkillsActionResponse>(activeProjectId, 'gui.skills.action', { op: 'list' }),
      ])
      setMcpServers(mRes.servers || [])
      setSkills(sRes.skills || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load MCP/Skills', 'danger')
    }
  }, [activeProjectId, toast])

  const loadNativeHooks = useCallback(async () => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUINativeHooksActionResponse>(activeProjectId, 'gui.native_hooks.action', { op: 'list' })
      setNativeHooks(res.hooks || [])
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load native hooks', 'danger')
    }
  }, [activeProjectId, toast])

  useEffect(() => {
    if (section === 'mcp') void loadMCPAndSkills()
    if (section === 'nativeHooks') void loadNativeHooks()
    if (section !== 'themes') setPreviewTheme(null)
  }, [section, loadMCPAndSkills, loadNativeHooks, settingsRevision, setPreviewTheme])

  useEffect(() => {
    return () => setPreviewTheme(null)
  }, [setPreviewTheme])

  const mcpAction = async (payload: Record<string, unknown>) => {
    if (!activeProjectId) return null
    try {
      const res = await callRPC<GUIMCPActionResponse>(activeProjectId, 'gui.mcp.action', payload)
      setMcpServers(res.servers || [])
      if (res.message) toast(res.message, 'success')
      return res
    } catch (err) {
      toast(err instanceof Error ? err.message : 'MCP action failed', 'danger')
      return null
    }
  }

  const skillToggle = async (skillId: string, disabled: boolean) => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUISkillsActionResponse>(activeProjectId, 'gui.skills.action', { op: 'toggle', skillId, disabled })
      setSkills(res.skills || [])
      if (res.message) toast(res.message, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Skill toggle failed', 'danger')
    }
  }

  const nativeHookAction = async (payload: Record<string, unknown>) => {
    if (!activeProjectId) return null
    try {
      const res = await callRPC<GUINativeHooksActionResponse>(activeProjectId, 'gui.native_hooks.action', payload)
      setNativeHooks(res.hooks || [])
      if (res.message) toast(res.message, 'success')
      return res
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Native hook action failed', 'danger')
      return null
    }
  }

  const loadSettings = useCallback(async (scope: 'user' | 'project' = hookScope) => {
    if (!activeProjectId) return
    setLoading(true)
    try {
      const res = await callRPC<GUISettingsSnapshotResponse>(activeProjectId, 'gui.settings.snapshot', { scope })
      setSnap(res)
      setHarnesses(res.harnesses || [])
      if (typeof res.terminalScrollback === 'number' && res.terminalScrollback > 0) {
        setTerminalScrollback(res.terminalScrollback)
      }
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Failed to load settings', 'danger')
    } finally {
      setLoading(false)
    }
  }, [activeProjectId, hookScope, setTerminalScrollback, toast])

  useEffect(() => {
    void loadSettings(hookScope)
  }, [loadSettings, hookScope, settingsRevision])

  const saveSettings = async (patch: Record<string, unknown>, okMsg = 'Saved settings') => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUISettingsSnapshotResponse>(activeProjectId, 'gui.settings.save', patch)
      setSnap(res)
      if (typeof res.terminalScrollback === 'number' && res.terminalScrollback > 0) {
        setTerminalScrollback(res.terminalScrollback)
      }
      toast(okMsg, 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Save failed', 'danger')
    }
  }

  const providerAction = async (payload: Record<string, unknown>) => {
    if (!activeProjectId) return null
    try {
      const res = await callRPC<GUIProviderActionResponse>(activeProjectId, 'gui.provider.action', payload)
      if (res.settings) setSnap(res.settings)
      if (res.message) toast(res.message, 'success')
      return res
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Provider action failed', 'danger')
      return null
    }
  }

  const hookAction = async (op: string, agentId?: string) => {
    if (!activeProjectId) return
    try {
      const res = await callRPC<GUIHookActionResponse>(activeProjectId, 'gui.hook.action', {
        op,
        scope: hookScope,
        agentId: agentId || undefined,
      })
      setHarnesses(res.harnesses || [])
      if (res.testResult) setHookTestResult(res.testResult)
      if (res.message) toast(res.message, res.testResult && !res.testResult.ok ? 'warning' : 'success')
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Hook action failed', 'danger')
    }
  }

  const handleCreateProvider = async (e: React.FormEvent) => {
    e.preventDefault()
    const res = await providerAction({
      op: 'upsert_provider',
      providerId: pId.trim(),
      kind: pKind,
      baseUrl: pBaseURL.trim(),
      apiKeyEnv: pEnv.trim(),
      apiKey: pKey.trim(),
      allowInsecureHttp: pInsecure,
    })
    if (res?.ok) {
      setPId('')
      setPBaseURL('')
      setPEnv('')
      setPKey('')
      setPInsecure(false)
      setAddProviderOpen(false)
    }
  }

  const filteredThemes = useMemo(() => {
    const q = themeQuery.trim().toLowerCase()
    return themes.filter((t) => {
      if (themeTone === 'contrast' && t.category !== 'contrast') return false
      if (themeTone === 'mono' && t.category === 'contrast') return false
      if (themeTone === 'dark' && t.isLight) return false
      if (themeTone === 'light' && !t.isLight) return false
      if (!q) return true
      return (
        t.label.toLowerCase().includes(q) ||
        t.name.toLowerCase().includes(q) ||
        (t.tagline || '').toLowerCase().includes(q)
      )
    })
  }, [themes, themeTone, themeQuery])

  const contrastFiltered = filteredThemes.filter((t) => t.category === 'contrast')
  const monoFiltered = filteredThemes.filter((t) => t.category !== 'contrast')

  const navItems: Array<{ id: SettingsSection; label: string; icon: React.ComponentType<{ size?: number }> }> = [
    { id: 'providers', label: 'Providers & Models', icon: KeyRound },
    { id: 'mcp', label: 'MCP & Skills', icon: Server },
    { id: 'nativeHooks', label: 'Native Hooks', icon: Webhook },
    { id: 'themes', label: 'Themes & Density', icon: Palette },
    { id: 'hooks', label: 'External Hooks', icon: Plug },
    { id: 'safety', label: 'Safety & Web', icon: Shield },
  ]

  return (
    <div className="w-full h-full flex min-h-0" style={{ background: 'transparent', color: 'var(--fg)' }} data-testid="pane-settings">
      {/* Left Category Rail */}
      <nav
        className="w-44 shrink-0 p-2 flex flex-col gap-0.5"
        style={{ background: 'var(--glass-pane-header)', borderRight: '1px solid var(--glass-border)' }}
      >
        <div className="px-2 py-1 text-[10px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
          Settings
        </div>
        {navItems.map((it) => {
          const Icon = it.icon
          const active = section === it.id
          return (
            <button
              key={it.id}
              type="button"
              onClick={() => setSection(it.id)}
              className="h-8 px-2 rounded-[var(--radius-sm)] flex items-center gap-2 text-[12px] font-medium text-left transition-colors"
              style={{
                background: active ? 'var(--selection)' : 'transparent',
                color: active ? 'var(--accent)' : 'var(--fg)',
              }}
            >
              <Icon size={13} />
              <span className="truncate">{it.label}</span>
            </button>
          )
        })}
        <button
          type="button"
          onClick={() => void loadSettings(hookScope)}
          className="mt-auto h-7 px-2 rounded-[var(--radius-sm)] flex items-center justify-center gap-1 text-[11px] hover:bg-[var(--raised)]"
          style={{ color: 'var(--muted)' }}
        >
          <RefreshCw size={11} className={loading ? 'animate-spin' : ''} />
          <span>Refresh</span>
        </button>
      </nav>

      {/* Main Content */}
      <div className="flex-1 min-w-0 overflow-y-auto p-5">
        <div className="max-w-4xl w-full flex flex-col gap-4">
        {section === 'providers' && (
          <>
            <div className="flex items-center justify-between gap-2">
              <div>
                <h2 className="text-[15px] font-semibold">Providers & Models</h2>
                <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                  Active default: <span className="font-mono-code" style={{ color: 'var(--accent)' }}>{snap?.defaultProvider || '(unset)'} / {snap?.defaultModel || '(unset)'}</span>
                </p>
              </div>
              <button
                type="button"
                onClick={() => setAddProviderOpen((v) => !v)}
                className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                <Plus size={12} />
                <span>Add Provider</span>
              </button>
            </div>

            {addProviderOpen && (
              <form
                onSubmit={(e) => void handleCreateProvider(e)}
                className="p-3 rounded-[var(--radius)] flex flex-col gap-2"
                style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
              >
                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={pId}
                    onChange={(e) => setPId(e.target.value)}
                    placeholder="Provider ID (e.g. openai)"
                    className="h-7 px-2 rounded text-[12px] outline-none font-mono-code"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <select
                    value={pKind}
                    onChange={(e) => setPKind(e.target.value)}
                    className="h-7 px-2 rounded text-[12px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="openai-chat">openai-chat</option>
                    <option value="openai-responses">openai-responses</option>
                    <option value="anthropic">anthropic</option>
                    <option value="gemini">gemini</option>
                  </select>
                </div>
                <input
                  value={pBaseURL}
                  onChange={(e) => setPBaseURL(e.target.value)}
                  placeholder="Base URL (https://api.openai.com/v1)"
                  className="h-7 px-2 rounded text-[12px] outline-none font-mono-code"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={pEnv}
                    onChange={(e) => setPEnv(e.target.value)}
                    placeholder="API Key Env (optional)"
                    className="h-7 px-2 rounded text-[12px] outline-none font-mono-code"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <input
                    type="password"
                    value={pKey}
                    onChange={(e) => setPKey(e.target.value)}
                    placeholder="API Key (stored in 0600 secrets)"
                    className="h-7 px-2 rounded text-[12px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </div>
                <label className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--muted)' }}>
                  <input type="checkbox" checked={pInsecure} onChange={(e) => setPInsecure(e.target.checked)} />
                  Allow insecure HTTP (LAN)
                </label>
                <div className="flex justify-end gap-1.5">
                  <button type="button" onClick={() => setAddProviderOpen(false)} className="h-7 px-2.5 rounded text-[11px]" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                    Cancel
                  </button>
                  <button type="submit" className="h-7 px-3 rounded text-[11px] font-medium" style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}>
                    Save Provider
                  </button>
                </div>
              </form>
            )}

            <div className="flex flex-col gap-3">
              {(snap?.providers || []).length === 0 ? (
                <div className="p-4 rounded-[var(--radius)] text-[12px]" style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}>
                  No LLM providers configured yet. Click Add Provider to configure Anthropic, OpenAI, Gemini, or a local endpoint.
                </div>
              ) : (
                (snap?.providers || []).map((prov) => (
                  <div
                    key={prov.id}
                    className="p-3 rounded-[var(--radius)] flex flex-col gap-2.5"
                    style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                  >
                    <div className="flex items-center justify-between gap-2 flex-wrap">
                      <div className="flex items-center gap-2 min-w-0">
                        <span className="font-semibold text-[13px]">{prov.name || prov.id}</span>
                        <span className="px-1.5 py-0.5 rounded text-[10px] font-mono-code" style={{ background: 'var(--raised)', color: 'var(--accent)' }}>
                          {prov.kind}
                        </span>
                        <span
                          className="px-1.5 py-0.5 rounded text-[10px] font-semibold"
                          style={{
                            background: prov.hasApiKey
                              ? 'color-mix(in srgb, var(--success) 18%, transparent)'
                              : prov.isLocal
                                ? 'color-mix(in srgb, var(--info) 18%, transparent)'
                                : 'color-mix(in srgb, var(--warning) 18%, transparent)',
                            color: prov.hasApiKey ? 'var(--success)' : prov.isLocal ? 'var(--info)' : 'var(--warning)',
                          }}
                        >
                          {prov.hasApiKey ? `Key Set (${prov.apiKeySource || 'secrets'})` : prov.isLocal ? 'Local' : 'No Key'}
                        </span>
                      </div>
                      <div className="flex items-center gap-1">
                        <button
                          type="button"
                          onClick={async () => {
                            const res = await providerAction({ op: 'fetch_models', providerId: prov.id })
                            if (res?.remoteModels) setRemoteModels((prev) => ({ ...prev, [prov.id]: res.remoteModels }))
                          }}
                          className="h-6 px-2 rounded text-[10.5px] flex items-center gap-1 hover:bg-[var(--selection)]"
                          style={{ background: 'var(--raised)', color: 'var(--fg)' }}
                        >
                          <Download size={10} />
                          <span>Fetch Models</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => void providerAction({ op: 'delete_provider', providerId: prov.id })}
                          className="h-6 w-6 flex items-center justify-center rounded hover:bg-[var(--raised)]"
                          style={{ color: 'var(--danger)' }}
                          title="Delete provider"
                        >
                          <Trash2 size={12} />
                        </button>
                      </div>
                    </div>
                    <div className="text-[11px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {prov.baseUrl}
                    </div>

                    {/* API Key setter (write-only, never displays saved value) */}
                    <div className="flex items-center gap-1.5">
                      <input
                        type="password"
                        value={keyDrafts[prov.id] || ''}
                        onChange={(e) => setKeyDrafts((prev) => ({ ...prev, [prov.id]: e.target.value }))}
                        placeholder="Set / replace API key (write-only)"
                        className="h-7 flex-1 px-2 rounded text-[11.5px] outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <button
                        type="button"
                        onClick={async () => {
                          const val = (keyDrafts[prov.id] || '').trim()
                          if (!val) return
                          await providerAction({ op: 'set_api_key', providerId: prov.id, apiKey: val })
                          setKeyDrafts((prev) => ({ ...prev, [prov.id]: '' }))
                        }}
                        className="h-7 px-2.5 rounded text-[11px] font-medium"
                        style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      >
                        Save Key
                      </button>
                      {prov.hasApiKey && (
                        <button
                          type="button"
                          onClick={() => void providerAction({ op: 'set_api_key', providerId: prov.id, clearApiKey: true })}
                          className="h-7 px-2 rounded text-[11px]"
                          style={{ background: 'var(--raised)', color: 'var(--danger)' }}
                        >
                          Clear
                        </button>
                      )}
                    </div>

                    {/* Models list */}
                    <div className="flex flex-wrap gap-1.5">
                      {(prov.models || []).map((m) => {
                        const isDef = snap?.defaultProvider === prov.id && snap?.defaultModel === m.id
                        return (
                          <div
                            key={m.id}
                            className="flex items-center gap-1 px-2 py-1 rounded-[var(--radius-sm)] text-[11px] font-mono-code"
                            style={{
                              background: isDef ? 'var(--selection)' : 'var(--bg)',
                              border: `1px solid ${isDef ? 'var(--accent)' : 'var(--border)'}`,
                            }}
                          >
                            <button
                              type="button"
                              onClick={() => void providerAction({ op: 'set_default_model', providerId: prov.id, modelId: m.id })}
                              className="hover:underline"
                              title="Set as default model"
                            >
                              {isDef ? '★ ' : ''}
                              {m.id}
                            </button>
                            <button
                              type="button"
                              onClick={() => void providerAction({ op: 'delete_model', providerId: prov.id, modelId: m.id })}
                              style={{ color: 'var(--muted)' }}
                              title="Remove model"
                            >
                              ×
                            </button>
                          </div>
                        )
                      })}
                    </div>

                    {/* Add manual model */}
                    <div className="flex items-center gap-1.5">
                      <input
                        value={modelDrafts[prov.id] || ''}
                        onChange={(e) => setModelDrafts((prev) => ({ ...prev, [prov.id]: e.target.value }))}
                        placeholder="Add model ID..."
                        className="h-6 flex-1 px-2 rounded text-[11px] font-mono-code outline-none"
                        style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      />
                      <button
                        type="button"
                        onClick={async () => {
                          const mid = (modelDrafts[prov.id] || '').trim()
                          if (!mid) return
                          await providerAction({ op: 'upsert_model', providerId: prov.id, modelId: mid })
                          setModelDrafts((prev) => ({ ...prev, [prov.id]: '' }))
                        }}
                        className="h-6 px-2 rounded text-[10.5px]"
                        style={{ background: 'var(--raised)', color: 'var(--fg)' }}
                      >
                        + Add Model
                      </button>
                    </div>

                    {/* Fetched remote models */}
                    {(remoteModels[prov.id] || []).length > 0 && (
                      <div className="pt-1 flex flex-wrap gap-1">
                        {(remoteModels[prov.id] || []).slice(0, 20).map((rm) => (
                          <button
                            key={rm.id}
                            type="button"
                            onClick={() =>
                              void providerAction({
                                op: 'upsert_model',
                                providerId: prov.id,
                                modelId: rm.id,
                                modelName: rm.displayName,
                                contextWindow: rm.contextWindow,
                                maxOutputTokens: rm.maxOutputTokens,
                              })
                            }
                            className="px-1.5 py-0.5 rounded text-[10px] font-mono-code hover:underline"
                            style={{ background: 'color-mix(in srgb, var(--accent) 14%, transparent)', color: 'var(--accent)' }}
                          >
                            + {rm.id}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>
          </>
        )}

        {section === 'themes' && (
          <>
            <div>
              <h2 className="text-[15px] font-semibold">Themes, Material & Density</h2>
              <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                Tune native Liquid Glass translucency, spacing density, and hover a theme card to live-preview.
              </p>
            </div>

            {/* Glass Material selector cards */}
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
              {(
                [
                  ...(isDesktop && !getDesktopConfig().supportsLiquidGlass
                    ? []
                    : [
                        {
                          id: 'liquid-glass' as GlassMaterial,
                          title: 'Liquid Glass',
                          desc: 'Translucent Apple Glass backdrop with specular hairlines',
                          previewBg: 'linear-gradient(135deg, color-mix(in srgb, var(--accent) 26%, transparent), color-mix(in srgb, var(--surface) 38%, transparent))',
                        },
                      ]),
                  {
                    id: 'frosted' as GlassMaterial,
                    title: 'Frosted',
                    desc: 'Balanced smoky blur for maximum text legibility',
                    previewBg: 'linear-gradient(135deg, color-mix(in srgb, var(--accent) 12%, var(--surface)), color-mix(in srgb, var(--surface) 82%, transparent))',
                  },
                  {
                    id: 'solid' as GlassMaterial,
                    title: 'Solid',
                    desc: 'Crisp opaque studio surfaces with zero backdrop blur',
                    previewBg: 'var(--surface)',
                  },
                ]
              ).map((mat) => {
                const isActive = glassMaterial === mat.id
                return (
                  <button
                    key={mat.id}
                    type="button"
                    data-testid={`material-card-${mat.id}`}
                    onClick={() => setGlassMaterial(mat.id)}
                    className="p-3 rounded-[14px] text-left flex flex-col gap-1.5 transition-all hover:scale-[1.01]"
                    style={{
                      background: mat.previewBg,
                      border: `1.5px solid ${isActive ? 'var(--accent)' : 'var(--glass-border)'}`,
                      boxShadow: isActive ? 'var(--pane-focus-shadow), var(--glass-specular)' : 'var(--glass-specular)',
                    }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[12.5px] font-semibold">{mat.title}</span>
                      {isActive && <CheckCircle2 size={14} style={{ color: 'var(--accent)' }} />}
                    </div>
                    <span className="text-[11px] leading-snug" style={{ color: 'var(--muted)' }}>
                      {mat.desc}
                    </span>
                  </button>
                )
              })}
            </div>

            <div className="flex items-center gap-2 flex-wrap">
              <div className="flex rounded-[var(--radius-sm)] p-0.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                {(['compact', 'balanced', 'comfortable'] as DensityMode[]).map((d) => (
                  <button
                    key={d}
                    type="button"
                    onClick={() => setDensity(d)}
                    className="h-7 px-3 rounded text-[11.5px] capitalize font-medium"
                    style={{
                      background: density === d ? 'var(--accent)' : 'transparent',
                      color: density === d ? 'var(--on-accent)' : 'var(--fg)',
                    }}
                  >
                    {d}
                  </button>
                ))}
              </div>
              <div className="flex rounded-[var(--radius-sm)] p-0.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                {(['all', 'contrast', 'mono', 'dark', 'light'] as const).map((tone) => (
                  <button
                    key={tone}
                    type="button"
                    onClick={() => setThemeTone(tone)}
                    className="h-7 px-2.5 rounded text-[11.5px] capitalize"
                    style={{
                      background: themeTone === tone ? 'var(--raised)' : 'transparent',
                      color: themeTone === tone ? 'var(--fg)' : 'var(--muted)',
                    }}
                  >
                    {tone}
                  </button>
                ))}
              </div>
              <input
                value={themeQuery}
                onChange={(e) => setThemeQuery(e.target.value)}
                placeholder="Filter themes..."
                className="h-8 px-2.5 rounded-[var(--radius-sm)] text-[12px] outline-none"
                style={{ background: 'var(--surface)', color: 'var(--fg)', border: '1px solid var(--border)' }}
              />
            </div>

            <div onMouseLeave={() => setPreviewTheme(null)} className="flex flex-col gap-5">
              {contrastFiltered.length > 0 && (
                <div className="flex flex-col gap-2">
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                      Contrast Studios ({contrastFiltered.length})
                    </span>
                    <span className="text-[10.5px]" style={{ color: 'var(--disabled)' }}>
                      Dual-tone frame & canvas pairings
                    </span>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                    {contrastFiltered.map((t) => {
                      const isActive = t.name.toLowerCase() === activeTheme.name.toLowerCase()
                      const rail = t.railBg || t.sidebarBg || t.chromeBg
                      const side = t.sidebarBg || t.chromeBg
                      const top = t.topbarBg || t.chromeBg
                      const canvas = t.canvasBg || t.background
                      const acc2 = t.accentSecondary || t.info
                      return (
                        <button
                          key={t.name}
                          type="button"
                          onMouseEnter={() => setPreviewTheme(t)}
                          onClick={() => void setTheme(t.name)}
                          className="p-2.5 rounded-[12px] text-left flex flex-col gap-2.5 transition-all hover:scale-[1.01]"
                          style={{
                            background: 'var(--surface)',
                            color: 'var(--fg)',
                            border: `1.5px solid ${isActive ? t.accent : 'var(--border)'}`,
                            boxShadow: isActive ? `0 0 0 2px color-mix(in srgb, ${t.accent} 22%, transparent)` : undefined,
                          }}
                        >
                          {/* Mini workbench preview */}
                          <div
                            className="h-20 rounded-[8px] overflow-hidden flex flex-col border"
                            style={{ borderColor: 'color-mix(in srgb, var(--fg) 12%, transparent)', background: canvas }}
                          >
                            <div className="h-3.5 px-1.5 flex items-center justify-between shrink-0" style={{ background: top }}>
                              <div className="flex items-center gap-0.5">
                                <span className="w-1.5 h-1.5 rounded-full" style={{ background: t.danger }} />
                                <span className="w-1.5 h-1.5 rounded-full" style={{ background: t.warning }} />
                                <span className="w-1.5 h-1.5 rounded-full" style={{ background: t.success }} />
                              </div>
                              <span className="w-8 h-1 rounded-full opacity-55" style={{ background: t.sidebarAccent || t.accent }} />
                            </div>
                            <div className="flex-1 flex min-h-0">
                              <div className="w-3 shrink-0 flex flex-col items-center gap-1 py-1" style={{ background: rail }}>
                                <span className="w-1.5 h-1.5 rounded-[2px]" style={{ background: t.sidebarAccent || t.accent }} />
                                <span className="w-1.5 h-1.5 rounded-[2px] opacity-35" style={{ background: t.sidebarFg || '#fff' }} />
                              </div>
                              <div className="w-[26%] shrink-0 p-1.5 flex flex-col gap-1" style={{ background: side }}>
                                <span className="h-1.5 w-3/4 rounded-full" style={{ background: t.sidebarFg || '#fff', opacity: 0.7 }} />
                                <span className="h-1 w-1/2 rounded-full" style={{ background: t.sidebarMuted || '#aaa', opacity: 0.6 }} />
                                <span className="h-1.5 w-4/5 rounded-full mt-auto" style={{ background: t.sidebarAccent || t.accent, opacity: 0.85 }} />
                              </div>
                              <div className="flex-1 p-1.5 grid grid-cols-2 gap-1.5">
                                <div className="rounded-[4px] p-1 flex flex-col gap-1" style={{ background: t.surface, borderTop: `2px solid ${t.accent}` }}>
                                  <span className="h-1 w-2/3 rounded-full" style={{ background: t.foreground, opacity: 0.55 }} />
                                  <span className="h-1 w-1/2 rounded-full" style={{ background: t.muted, opacity: 0.45 }} />
                                </div>
                                <div className="rounded-[4px] p-1 flex flex-col gap-1" style={{ background: t.surface }}>
                                  <span className="h-1 w-3/4 rounded-full" style={{ background: acc2, opacity: 0.8 }} />
                                  <span className="h-1 w-1/2 rounded-full" style={{ background: t.muted, opacity: 0.4 }} />
                                </div>
                              </div>
                            </div>
                          </div>

                          <div className="flex items-start justify-between gap-2">
                            <div className="min-w-0">
                              <div className="text-[12.5px] font-semibold truncate flex items-center gap-1.5">
                                <span>{t.label}</span>
                                <span
                                  className="px-1.5 py-0.2 rounded text-[9px] uppercase font-semibold shrink-0"
                                  style={{
                                    background: t.isLight
                                      ? 'color-mix(in srgb, var(--fg) 8%, var(--raised))'
                                      : 'color-mix(in srgb, var(--accent) 16%, transparent)',
                                    color: t.isLight ? 'var(--muted)' : 'var(--accent)',
                                  }}
                                >
                                  {t.isLight ? 'Tinted' : 'Dark'}
                                </span>
                                {isActive && <Sparkles size={11} style={{ color: t.accent }} />}
                              </div>
                              <div className="text-[10.5px] truncate mt-0.5" style={{ color: 'var(--muted)' }}>
                                {t.tagline || t.description}
                              </div>
                            </div>
                            <div className="flex items-center -space-x-1 shrink-0 pt-0.5">
                              {[side, canvas, t.accent, acc2].map((c, idx) => (
                                <span
                                  key={idx}
                                  className="w-3 h-3 rounded-full border"
                                  style={{ background: c, borderColor: 'var(--surface)' }}
                                />
                              ))}
                            </div>
                          </div>
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}

              {monoFiltered.length > 0 && (
                <div className="flex flex-col gap-2">
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] uppercase tracking-wider font-semibold" style={{ color: 'var(--muted)' }}>
                      Classic Monochrome ({monoFiltered.length})
                    </span>
                    <span className="text-[10.5px]" style={{ color: 'var(--disabled)' }}>
                      Minimal single-family palettes
                    </span>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
                    {monoFiltered.map((t) => {
                      const isActive = t.name.toLowerCase() === activeTheme.name.toLowerCase()
                      return (
                        <button
                          key={t.name}
                          type="button"
                          onMouseEnter={() => setPreviewTheme(t)}
                          onClick={() => void setTheme(t.name)}
                          className="p-2.5 rounded-[12px] text-left flex flex-col gap-2 transition-all hover:scale-[1.01]"
                          style={{
                            background: t.surface,
                            color: t.foreground,
                            border: `1.5px solid ${isActive ? t.accent : t.border}`,
                          }}
                        >
                          <div className="flex items-center justify-between gap-1">
                            <span className="text-[12px] font-semibold truncate">{t.label}</span>
                            {isActive && <Sparkles size={12} style={{ color: t.accent }} />}
                          </div>
                          <div className="text-[10px] truncate opacity-75">{t.tagline || t.description}</div>
                          <div className="flex items-center gap-1">
                            {[t.background, t.accent, t.success, t.warning, t.danger].map((c, idx) => (
                              <span key={idx} className="h-3 flex-1 rounded-[3px]" style={{ background: c }} />
                            ))}
                          </div>
                        </button>
                      )
                    })}
                  </div>
                </div>
              )}
            </div>
          </>
        )}

        {section === 'hooks' && (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <h2 className="text-[15px] font-semibold">External CLI Hooks</h2>
                <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                  Bridge Claude, Codex, Gemini, Cursor, OpenCode, Pi, and AGY lifecycle events into Sheep.
                </p>
              </div>
              <div className="flex items-center gap-1.5">
                <div className="flex rounded-[var(--radius-sm)] p-0.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                  {(['user', 'project'] as const).map((sc) => (
                    <button
                      key={sc}
                      type="button"
                      onClick={() => setHookScope(sc)}
                      className="h-7 px-2.5 rounded text-[11px] capitalize font-medium"
                      style={{
                        background: hookScope === sc ? 'var(--accent)' : 'transparent',
                        color: hookScope === sc ? 'var(--on-accent)' : 'var(--fg)',
                      }}
                    >
                      {sc}
                    </button>
                  ))}
                </div>
                <button
                  type="button"
                  onClick={() => void hookAction('install_all')}
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium"
                  style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  Install All
                </button>
                <button
                  type="button"
                  onClick={() => void hookAction('repair_all')}
                  className="h-7 px-2.5 rounded-[var(--radius-sm)] text-[11px] font-medium flex items-center gap-1"
                  style={{ background: 'var(--raised)', color: 'var(--warning)', border: '1px solid var(--border)' }}
                >
                  <Wrench size={11} />
                  <span>Repair All</span>
                </button>
              </div>
            </div>

            {hookTestResult && (
              <div
                className="p-3 rounded-[var(--radius)] text-[11.5px] flex flex-col gap-1"
                style={{
                  background: 'var(--surface)',
                  border: `1px solid ${hookTestResult.ok ? 'var(--success)' : 'var(--warning)'}`,
                }}
              >
                <div className="font-semibold flex items-center gap-1.5">
                  <CheckCircle2 size={13} style={{ color: hookTestResult.ok ? 'var(--success)' : 'var(--warning)' }} />
                  <span>
                    Test {hookTestResult.agentId}: {hookTestResult.summary}
                  </span>
                </div>
                <div className="font-mono-code text-[10.5px]" style={{ color: 'var(--muted)' }}>
                  Binary: {hookTestResult.binary || '(none)'} ({hookTestResult.binaryFound ? 'found' : 'missing'}) · Events: {(hookTestResult.events || []).length}
                </div>
                {(hookTestResult.issues || []).length > 0 && (
                  <div style={{ color: 'var(--warning)' }}>Issues: {(hookTestResult.issues || []).join('; ')}</div>
                )}
              </div>
            )}

            <div className="flex flex-col gap-2">
              {harnesses.map((h) => (
                <div
                  key={h.id}
                  className="p-3 rounded-[var(--radius)] flex items-center justify-between gap-3"
                  style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-[12.5px]">{h.name}</span>
                      <span
                        className="px-1.5 py-0.5 rounded text-[10px] font-semibold"
                        style={{
                          background: h.hooked
                            ? h.needsRepair
                              ? 'color-mix(in srgb, var(--warning) 20%, transparent)'
                              : 'color-mix(in srgb, var(--success) 18%, transparent)'
                            : 'var(--raised)',
                          color: h.hooked ? (h.needsRepair ? 'var(--warning)' : 'var(--success)') : 'var(--muted)',
                        }}
                      >
                        {h.hooked ? (h.needsRepair ? 'Needs Repair' : 'Hooked') : h.detected ? 'Detected' : 'Not Found'}
                      </span>
                    </div>
                    <div className="mt-0.5 text-[10.5px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                      {h.settingsPath || h.binaryPath || h.note || ''}
                    </div>
                    {(h.hookIssues || []).length > 0 && (
                      <div className="mt-0.5 text-[10.5px]" style={{ color: 'var(--warning)' }}>
                        {(h.hookIssues || [])[0]}
                      </div>
                    )}
                  </div>
                  {h.supportsHook && (
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() => void hookAction('test', h.id)}
                        className="h-7 px-2 rounded text-[11px] hover:bg-[var(--selection)]"
                        style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                      >
                        Test
                      </button>
                      {h.hooked && !h.needsRepair ? (
                        <button
                          type="button"
                          onClick={() => void hookAction('uninstall', h.id)}
                          className="h-7 px-2 rounded text-[11px]"
                          style={{ background: 'var(--raised)', color: 'var(--danger)' }}
                        >
                          Uninstall
                        </button>
                      ) : (
                        <button
                          type="button"
                          onClick={() => void hookAction(h.needsRepair ? 'repair' : 'install', h.id)}
                          className="h-7 px-2.5 rounded text-[11px] font-medium"
                          style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                        >
                          {h.needsRepair ? 'Repair' : 'Install'}
                        </button>
                      )}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </>
        )}

        {section === 'safety' && snap && (
          <>
            <div>
              <h2 className="text-[15px] font-semibold">Safety & Native Web Tools</h2>
              <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                Config file: <span className="font-mono-code">{snap.configPath}</span>
              </p>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div className="p-3 rounded-[var(--radius)] flex flex-col gap-2.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                <div className="text-[12px] font-semibold">Workspace & Agent Safety</div>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Trust Current Folder</span>
                  <ToggleSwitch
                    ariaLabel="Trust Current Folder"
                    checked={snap.folderTrusted}
                    onChange={(checked) => void saveSettings({ trustCurrentFolder: checked })}
                  />
                </div>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Default Agent Mode</span>
                  <select
                    value={snap.defaultMode}
                    onChange={(e) => void saveSettings({ defaultMode: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="auto">auto</option>
                    <option value="plan">plan</option>
                    <option value="ask">ask</option>
                    <option value="bypass">bypass</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Sensitive File Policy</span>
                  <select
                    value={snap.sensitiveFilePolicy}
                    onChange={(e) => void saveSettings({ sensitiveFilePolicy: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="confirm">confirm</option>
                    <option value="block">block</option>
                    <option value="allow">allow</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Auto-Verify</span>
                  <select
                    value={snap.autoVerify}
                    onChange={(e) => void saveSettings({ autoVerify: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="on_failure">on_failure</option>
                    <option value="always">always</option>
                    <option value="off">off</option>
                  </select>
                </label>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Require Command Permission</span>
                  <ToggleSwitch
                    ariaLabel="Require Command Permission"
                    checked={snap.requireCommandPermission}
                    onChange={(checked) => void saveSettings({ requireCommandPermission: checked })}
                  />
                </div>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Sandbox Commands</span>
                  <ToggleSwitch
                    ariaLabel="Sandbox Commands"
                    checked={snap.sandboxCommands}
                    onChange={(checked) => void saveSettings({ sandboxCommands: checked })}
                  />
                </div>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Auto-Compact</span>
                  <ToggleSwitch
                    ariaLabel="Auto-Compact"
                    checked={snap.autoCompact}
                    onChange={(checked) => void saveSettings({ autoCompact: checked })}
                  />
                </div>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Enable Repo Map</span>
                  <ToggleSwitch
                    ariaLabel="Enable Repo Map"
                    checked={snap.enableRepoMap}
                    onChange={(checked) => void saveSettings({ enableRepoMap: checked })}
                  />
                </div>
              </div>

              <div className="p-3 rounded-[var(--radius)] flex flex-col gap-2.5" style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}>
                <div className="text-[12px] font-semibold">Native Web Tools</div>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Web Tools Enabled</span>
                  <ToggleSwitch
                    ariaLabel="Web Tools Enabled"
                    checked={snap.web.enabled}
                    onChange={(checked) => void saveSettings({ webEnabled: checked })}
                  />
                </div>
                <div className="flex items-center justify-between text-[12px]">
                  <span>Require Web Permission</span>
                  <ToggleSwitch
                    ariaLabel="Require Web Permission"
                    checked={snap.web.requirePermission}
                    onChange={(checked) => void saveSettings({ webRequirePermission: checked })}
                  />
                </div>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Max Results (0–10)</span>
                  <input
                    type="number"
                    min={0}
                    max={10}
                    value={snap.web.maxResults || 0}
                    onBlur={(e) => void saveSettings({ webMaxResults: Number(e.target.value) })}
                    onChange={(e) =>
                      setSnap((prev) =>
                        prev ? { ...prev, web: { ...prev.web, maxResults: Number(e.target.value) } } : prev,
                      )
                    }
                    className="h-7 w-20 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Timeout (s)</span>
                  <input
                    type="number"
                    min={0}
                    max={120}
                    value={snap.web.timeoutSeconds || 0}
                    onBlur={(e) => void saveSettings({ webTimeoutSeconds: Number(e.target.value) })}
                    onChange={(e) =>
                      setSnap((prev) =>
                        prev ? { ...prev, web: { ...prev.web, timeoutSeconds: Number(e.target.value) } } : prev,
                      )
                    }
                    className="h-7 w-20 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </label>
                <div className="text-[12px] font-semibold pt-2" style={{ borderTop: '1px solid var(--border)' }}>
                  Terminal & UI
                </div>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Thinking Display</span>
                  <select
                    value={snap.thinkingDisplay}
                    onChange={(e) => void saveSettings({ thinkingDisplay: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="stream_collapse">stream_collapse</option>
                    <option value="collapsed">collapsed</option>
                    <option value="expanded">expanded</option>
                    <option value="hidden">hidden</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Desktop Notifications</span>
                  <select
                    value={snap.desktopNotifications}
                    onChange={(e) => void saveSettings({ desktopNotifications: e.target.value })}
                    className="h-7 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="auto">auto</option>
                    <option value="always">always</option>
                    <option value="off">off</option>
                  </select>
                </label>
                <label className="flex items-center justify-between text-[12px]">
                  <span>Terminal Scrollback</span>
                  <input
                    type="number"
                    min={500}
                    max={100000}
                    step={500}
                    value={snap.terminalScrollback}
                    onBlur={(e) => void saveSettings({ terminalScrollback: Number(e.target.value) })}
                    onChange={(e) => setSnap((prev) => (prev ? { ...prev, terminalScrollback: Number(e.target.value) } : prev))}
                    className="h-7 w-24 px-2 rounded text-[11.5px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                </label>
              </div>
            </div>
          </>
        )}

        {section === 'mcp' && (
          <>
            <div className="flex items-center justify-between gap-2">
              <div>
                <h2 className="text-[15px] font-semibold">MCP Servers & Skills</h2>
                <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                  Manage Model Context Protocol servers (env/header values remain masked) and discovered skills.
                </p>
              </div>
              <button
                type="button"
                onClick={() => setMcpAddOpen((v) => !v)}
                className="h-7 px-3 rounded-[var(--radius-sm)] text-[11.5px] font-medium flex items-center gap-1"
                style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
              >
                <Plus size={12} />
                <span>Add MCP Server</span>
              </button>
            </div>

            {mcpAddOpen && (
              <form
                onSubmit={async (e) => {
                  e.preventDefault()
                  const res = await mcpAction({
                    op: 'upsert',
                    serverId: mcpId.trim(),
                    transport: mcpTransport,
                    command: mcpTransport === 'stdio' ? mcpCommand.trim() : '',
                    args: mcpTransport === 'stdio' && mcpArgs.trim() ? mcpArgs.trim().split(/\s+/) : [],
                    url: mcpTransport === 'http' ? mcpUrl.trim() : '',
                  })
                  if (res?.ok) {
                    setMcpId('')
                    setMcpCommand('')
                    setMcpArgs('')
                    setMcpUrl('')
                    setMcpAddOpen(false)
                  }
                }}
                className="p-3 rounded-[var(--radius)] flex flex-col gap-2"
                style={{ background: 'var(--surface)', border: '1px solid var(--accent)' }}
              >
                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={mcpId}
                    onChange={(e) => setMcpId(e.target.value)}
                    placeholder="Server ID (e.g. filesystem)"
                    className="h-7 px-2 rounded text-[12px] font-mono-code outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                  <select
                    value={mcpTransport}
                    onChange={(e) => setMcpTransport(e.target.value as 'stdio' | 'http')}
                    className="h-7 px-2 rounded text-[12px] outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  >
                    <option value="stdio">stdio</option>
                    <option value="http">http</option>
                  </select>
                </div>
                {mcpTransport === 'stdio' ? (
                  <div className="grid grid-cols-2 gap-2">
                    <input
                      value={mcpCommand}
                      onChange={(e) => setMcpCommand(e.target.value)}
                      placeholder="Command (e.g. npx)"
                      className="h-7 px-2 rounded text-[12px] font-mono-code outline-none"
                      style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    />
                    <input
                      value={mcpArgs}
                      onChange={(e) => setMcpArgs(e.target.value)}
                      placeholder="Args (space-separated)"
                      className="h-7 px-2 rounded text-[12px] font-mono-code outline-none"
                      style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    />
                  </div>
                ) : (
                  <input
                    value={mcpUrl}
                    onChange={(e) => setMcpUrl(e.target.value)}
                    placeholder="https://example.com/mcp"
                    className="h-7 px-2 rounded text-[12px] font-mono-code outline-none"
                    style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                  />
                )}
                <div className="flex justify-end gap-1.5">
                  <button type="button" onClick={() => setMcpAddOpen(false)} className="h-7 px-2.5 rounded text-[11px]" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                    Cancel
                  </button>
                  <button type="submit" className="h-7 px-3 rounded text-[11px] font-medium" style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}>
                    Save MCP
                  </button>
                </div>
              </form>
            )}

            <div className="flex flex-col gap-2">
              {mcpServers.length === 0 ? (
                <div className="p-3 rounded-[var(--radius)] text-[12px]" style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}>
                  No MCP servers configured.
                </div>
              ) : (
                mcpServers.map((s) => {
                  const stColor = s.state === 'connected' ? 'var(--success)' : s.state === 'error' ? 'var(--danger)' : s.disabled ? 'var(--disabled)' : 'var(--warning)'
                  return (
                    <div
                      key={s.id}
                      className="p-3 rounded-[var(--radius)] flex items-center justify-between gap-3"
                      style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                    >
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="w-2 h-2 rounded-full" style={{ background: stColor }} />
                          <span className="font-semibold text-[12.5px] font-mono-code">{s.id}</span>
                          <span className="px-1.5 py-0.5 rounded text-[10px]" style={{ background: 'var(--raised)', color: 'var(--muted)' }}>
                            {s.transport} · {s.state}
                          </span>
                          <span className="text-[10.5px]" style={{ color: 'var(--muted)' }}>
                            {s.toolCount || 0} tools · {s.resourceCount || 0} res · {s.promptCount || 0} prompts
                          </span>
                        </div>
                        <div className="mt-0.5 text-[10.5px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                          {s.transport === 'http' ? s.url : `${s.command || ''} ${(s.args || []).join(' ')}`.trim()}
                        </div>
                        {s.envKeys.length > 0 && (
                          <div className="mt-0.5 text-[10px]" style={{ color: 'var(--muted)' }}>
                            env keys: {s.envKeys.join(', ')}
                          </div>
                        )}
                        {s.lastError && <div className="mt-0.5 text-[10.5px]" style={{ color: 'var(--danger)' }}>{s.lastError}</div>}
                      </div>
                      <div className="flex items-center gap-1 shrink-0">
                        <button
                          type="button"
                          onClick={() => void mcpAction({ op: 'reconnect', serverId: s.id })}
                          className="h-7 px-2 rounded text-[11px] hover:bg-[var(--selection)]"
                          style={{ background: 'var(--raised)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                        >
                          Reconnect
                        </button>
                        <button
                          type="button"
                          onClick={() => void mcpAction({ op: 'toggle', serverId: s.id, disabled: !s.disabled })}
                          className="h-7 px-2 rounded text-[11px]"
                          style={{ background: 'var(--raised)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                        >
                          {s.disabled ? 'Enable' : 'Disable'}
                        </button>
                        <button
                          type="button"
                          onClick={() => void mcpAction({ op: 'delete', serverId: s.id })}
                          className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)]"
                          style={{ color: 'var(--danger)' }}
                          title="Delete MCP server"
                        >
                          <Trash2 size={12} />
                        </button>
                      </div>
                    </div>
                  )
                })
              )}
            </div>

            <div className="pt-2 flex flex-col gap-2" style={{ borderTop: '1px solid var(--border)' }}>
              <h3 className="text-[13.5px] font-semibold">Discovered Skills ({skills.length})</h3>
              <div className="flex flex-col gap-1.5">
                {skills.map((sk) => (
                  <div
                    key={sk.id}
                    className="p-2.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-3"
                    style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-1.5">
                        <span className="font-mono-code font-medium text-[12px]">{sk.name || sk.id}</span>
                        <span className="px-1.5 py-0.5 rounded text-[9.5px] font-semibold" style={{ background: 'var(--raised)', color: 'var(--accent)' }}>
                          {sk.scopeTag}
                        </span>
                      </div>
                      {sk.description && <div className="text-[11px] truncate" style={{ color: 'var(--muted)' }}>{sk.description}</div>}
                    </div>
                    <ToggleSwitch
                      ariaLabel={`Toggle skill ${sk.name || sk.id}`}
                      checked={!sk.disabled}
                      onChange={(checked) => void skillToggle(sk.id, !checked)}
                    />
                  </div>
                ))}
              </div>
            </div>
          </>
        )}

        {section === 'nativeHooks' && (
          <>
            <div>
              <h2 className="text-[15px] font-semibold">Native Agent Lifecycle Hooks</h2>
              <p className="text-[11.5px]" style={{ color: 'var(--muted)' }}>
                Deterministic commands executed on PreToolUse, PostToolUse, PostEdit, or Stop inside trusted workspaces.
              </p>
            </div>

            <form
              onSubmit={async (e) => {
                e.preventDefault()
                if (!nhCmd.trim()) return
                const res = await nativeHookAction({
                  op: 'upsert',
                  index: -1,
                  event: nhEvent,
                  matchTool: nhMatch.trim(),
                  command: nhCmd.trim(),
                  args: nhArgs.trim() ? nhArgs.trim().split(/\s+/) : [],
                })
                if (res?.ok) {
                  setNhMatch('')
                  setNhCmd('')
                  setNhArgs('')
                }
              }}
              className="p-3 rounded-[var(--radius)] flex flex-col gap-2"
              style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
            >
              <div className="grid grid-cols-2 md:grid-cols-4 gap-2">
                <select
                  value={nhEvent}
                  onChange={(e) => setNhEvent(e.target.value)}
                  className="h-7 px-2 rounded text-[11.5px] outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                >
                  <option value="PreToolUse">PreToolUse</option>
                  <option value="PostToolUse">PostToolUse</option>
                  <option value="PostEdit">PostEdit</option>
                  <option value="Stop">Stop</option>
                </select>
                <input
                  value={nhMatch}
                  onChange={(e) => setNhMatch(e.target.value)}
                  placeholder="Match tool (optional, *)"
                  className="h-7 px-2 rounded text-[11.5px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
                <input
                  value={nhCmd}
                  onChange={(e) => setNhCmd(e.target.value)}
                  placeholder="Command (e.g. gofmt)"
                  className="h-7 px-2 rounded text-[11.5px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
                <input
                  value={nhArgs}
                  onChange={(e) => setNhArgs(e.target.value)}
                  placeholder="Args (e.g. -w)"
                  className="h-7 px-2 rounded text-[11.5px] font-mono-code outline-none"
                  style={{ background: 'var(--bg)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                />
              </div>
              <div className="flex justify-end">
                <button
                  type="submit"
                  className="h-7 px-3 rounded text-[11.5px] font-medium"
                  style={{ background: 'var(--accent)', color: 'var(--on-accent)' }}
                >
                  + Add Hook Rule
                </button>
              </div>
            </form>

            <div className="flex flex-col gap-2">
              {nativeHooks.length === 0 ? (
                <div className="p-3 rounded-[var(--radius)] text-[12px]" style={{ background: 'var(--surface)', color: 'var(--muted)', border: '1px solid var(--border)' }}>
                  No native lifecycle hooks configured.
                </div>
              ) : (
                nativeHooks.map((h) => (
                  <div
                    key={`${h.index}-${h.event}-${h.command}`}
                    className="p-2.5 rounded-[var(--radius-sm)] flex items-center justify-between gap-3"
                    style={{ background: 'var(--surface)', border: '1px solid var(--border)' }}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="px-1.5 py-0.5 rounded text-[10px] font-semibold" style={{ background: 'var(--raised)', color: 'var(--accent)' }}>
                          {h.event}
                        </span>
                        {h.matchTool && <span className="text-[11px] font-mono-code" style={{ color: 'var(--info)' }}>{h.matchTool}</span>}
                        {h.disabled && <span className="text-[10px]" style={{ color: 'var(--warning)' }}>(disabled)</span>}
                      </div>
                      <div className="mt-0.5 text-[11px] font-mono-code truncate" style={{ color: 'var(--muted)' }}>
                        {h.command} {(h.args || []).join(' ')}
                      </div>
                    </div>
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        onClick={() => void nativeHookAction({ op: 'toggle', index: h.index, disabled: !h.disabled })}
                        className="h-7 px-2 rounded text-[11px]"
                        style={{ background: 'var(--raised)', color: 'var(--muted)', border: '1px solid var(--border)' }}
                      >
                        {h.disabled ? 'Enable' : 'Disable'}
                      </button>
                      <button
                        type="button"
                        onClick={() => void nativeHookAction({ op: 'delete', index: h.index })}
                        className="h-7 w-7 flex items-center justify-center rounded hover:bg-[var(--raised)]"
                        style={{ color: 'var(--danger)' }}
                        title="Delete hook rule"
                      >
                        <Trash2 size={12} />
                      </button>
                    </div>
                  </div>
                ))
              )}
            </div>
          </>
        )}
        </div>
      </div>
    </div>
  )
}
