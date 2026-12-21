package tui

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
)

// --- Providers & Models Management (Provider -> Models) ---

func validateProviderID(raw string, existing map[string]config.LLMProviderConfig) (string, error) {
	pID := strings.TrimSpace(raw)
	if pID == "" {
		return "", fmt.Errorf("Provider ID is required")
	}
	if strings.ContainsAny(pID, " \t\r\n\x00/\\{}$") {
		return "", fmt.Errorf("Provider ID cannot contain spaces, slashes, or braces")
	}
	for k := range existing {
		if strings.EqualFold(k, pID) {
			return "", fmt.Errorf("provider %q already exists", k)
		}
	}
	return pID, nil
}

func validateDraftBaseURLSyntax(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("Base URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("must be a valid http(s):// URL without credentials or fragments")
	}
	if port := u.Port(); port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid port %q", port)
		}
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func cloneProviderConfig(pc config.LLMProviderConfig) config.LLMProviderConfig {
	out := pc
	if pc.Models != nil {
		out.Models = append([]config.ModelConfig(nil), pc.Models...)
	}
	if pc.Headers != nil {
		out.Headers = make(map[string]string, len(pc.Headers))
		for k, v := range pc.Headers {
			out.Headers[k] = v
		}
	}
	return out
}

func resolveEditableProvider(c *config.NativeAgentConfig, pID string, fallbackCfg config.LLMProviderConfig) config.LLMProviderConfig {
	if c.Providers == nil {
		c.Providers = map[string]config.LLMProviderConfig{}
	}
	cur, exists := c.Providers[pID]
	if !exists {
		cur = cloneProviderConfig(fallbackCfg)
	}
	return cur
}

func (a *App) buildEndpointsConfigItems(v *configPaneView) []configItem {
	navGlyph := a.navGlyph()
	providers := a.cfg.NativeAgent.Providers
	items := []configItem{
		{
			id:         "provider.add",
			category:   "Providers",
			label:      "+ Add Provider…",
			detail:     "Set protocol, endpoint and credentials",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			keywords:   "add new custom provider endpoint baseurl api proxy llm",
			action: func() {
				v.openNewProviderPage()
			},
		},
	}
	items = append(items, a.secretPermissionItems(v)...)
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		badge := pc.Kind
		bStyle := "accent"
		if pc.Disabled {
			badge = "disabled"
			bStyle = "warning"
		} else if pc.AllowInsecureHTTP {
			badge = pc.Kind + " · http"
			bStyle = "warning"
		}
		label := pID
		if name := strings.TrimSpace(pc.Name); name != "" && !strings.EqualFold(name, pID) {
			label = fmt.Sprintf("%s (%s)", name, pID)
		}
		detail := fallback(pc.BaseURL, "(missing endpoint)")
		if _, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets); keySrc != "" {
			detail += " · key: " + keySrc
		} else if config.ProviderIsLocal(pc) {
			detail += " · local"
		} else {
			detail += " · no key"
		}
		modelCount := len(a.cfg.NativeAgent.ModelsForProvider(pID))
		detail += fmt.Sprintf(" · %d model(s)", modelCount)
		if len(pc.Headers) > 0 {
			detail += fmt.Sprintf(" · %d header(s)", len(pc.Headers))
		}
		kw := "provider endpoint baseurl header api key " + pID + " " + pc.Kind + " " + pc.Name
		items = append(items, configItem{
			id:         "provider." + pID,
			category:   "Providers",
			label:      label,
			detail:     detail,
			badge:      badge + " " + navGlyph,
			badgeStyle: bStyle,
			keywords:   kw,
			action: func() {
				v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID})
			},
		})
	}
	return items
}

func nextProviderKind(current string) string {
	kinds := []string{"openai-chat", "openai-responses", "anthropic", "gemini"}
	for i, k := range kinds {
		if strings.EqualFold(current, k) {
			return kinds[(i+1)%len(kinds)]
		}
	}
	return kinds[0]
}

func advancedProviderItem(v *configPaneView) configItem {
	badge := "Show"
	if v.current().advanced {
		badge = "Hide"
	}
	return configItem{id: "provider.advanced", category: "Providers", label: "Advanced", badge: badge, action: func() { v.current().advanced = !v.current().advanced }}
}

func (a *App) buildNewProviderConfigItems(v *configPaneView) []configItem {
	d := &v.newProvider
	if d.kind == "" {
		d.kind = "openai-chat"
	}
	idBadge, idStyle := "required", "warning"
	if strings.TrimSpace(d.id) != "" {
		idBadge, idStyle = strings.TrimSpace(d.id), "accent"
	}
	urlBadge, urlStyle := "required", "warning"
	urlDetail := "API endpoint URL"
	if strings.TrimSpace(d.baseURL) != "" {
		urlBadge, urlStyle = "Edit", "accent"
		urlDetail = strings.TrimSpace(d.baseURL)
	}
	keyBadge, keyStyle := "(optional)", "muted"
	keyDetail := "Stored in secrets"
	if strings.TrimSpace(d.apiKey) != "" {
		keyBadge, keyStyle = "set", "success"
	}

	canCreate := strings.TrimSpace(d.id) != "" && strings.TrimSpace(d.baseURL) != ""
	needsInsecureHTTP := false
	if strings.TrimSpace(d.baseURL) != "" && !d.allowInsecureHTTP {
		if u, err := validateDraftBaseURLSyntax(d.baseURL); err == nil && u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
			needsInsecureHTTP = true
		}
	}
	createBadge, createStyle := "Fill Name & URL", "warning"
	createDetail := "Fill Name & URL first"
	if canCreate && needsInsecureHTTP {
		createBadge, createStyle = "Enable HTTP", "warning"
		createDetail = "Enable HTTP in Advanced"
	} else if canCreate {
		createBadge, createStyle = "Next "+a.navGlyph(), "success"
		createDetail = "Save & add models"
	}

	saveProvider := func() {
		pID, err := validateProviderID(d.id, a.cfg.NativeAgent.Providers)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		baseURL := strings.TrimSpace(d.baseURL)
		if baseURL == "" {
			a.Toast("Base URL is required")
			return
		}
		u, err := validateDraftBaseURLSyntax(baseURL)
		if err != nil {
			a.Toast("Base URL: " + err.Error())
			return
		}
		if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) && !d.allowInsecureHTTP {
			a.Toast("Enable 'Allow Insecure HTTP (LAN)' for plain http:// LAN endpoints")
			return
		}
		kind := strings.ToLower(strings.TrimSpace(d.kind))
		if !config.ValidProviderKind(kind) {
			kind = "openai-chat"
		}
		apiKeyEnv := strings.TrimSpace(d.apiKeyEnv)
		apiKey := strings.TrimSpace(d.apiKey)
		allowHTTP := d.allowInsecureHTTP

		if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			if c.Providers == nil {
				c.Providers = map[string]config.LLMProviderConfig{}
			}
			if _, err := validateProviderID(pID, c.Providers); err != nil {
				return err
			}
			c.Providers[pID] = config.LLMProviderConfig{
				Kind:              kind,
				BaseURL:           baseURL,
				APIKeyEnv:         apiKeyEnv,
				AllowInsecureHTTP: allowHTTP,
			}
			return nil
		}); err != nil {
			a.Toast("Create provider failed: " + err.Error())
			return
		}

		var secretErr error
		if apiKey != "" {
			secretErr = a.persistAgentSecrets(func(secrets map[string]string) error {
				secrets[pID] = apiKey
				return nil
			})
		}

		v.newProvider = defaultNewProviderDraft()
		v.edit = nil
		v.pop()
		v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID})
		if secretErr != nil {
			a.Toast(fmt.Sprintf("Saved provider %s, but saving API key failed: %v", pID, secretErr))
		} else {
			v.openAddModelPage(pID)
			a.Toast("Saved provider " + pID + " — now add models")
		}
	}

	items := []configItem{
		{
			id:         "newProvider.id",
			category:   "Providers",
			label:      "Name",
			detail:     "Unique provider ID",
			badge:      idBadge,
			badgeStyle: idStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Name",
					placeholder: "e.g. my-api",
					value:       d.id,
					onSubmit: func(raw string) bool {
						pID, err := validateProviderID(raw, a.cfg.NativeAgent.Providers)
						if err != nil {
							v.setEditError(err.Error())
							return false
						}
						d.id = pID
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.kind",
			category:   "Providers",
			label:      "API Protocol",
			detail:     "API wire format",
			badge:      d.kind,
			badgeStyle: "accent",
			action: func() {
				next := nextProviderKind(d.kind)
				d.kind = next
				a.Toast("Protocol kind: " + next)
			},
		},
		{
			id:         "newProvider.baseURL",
			category:   "Providers",
			label:      "Base URL",
			detail:     urlDetail,
			badge:      urlBadge,
			badgeStyle: urlStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Provider Base URL",
					placeholder: "https://example.com/v1",
					value:       d.baseURL,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						u, err := validateDraftBaseURLSyntax(val)
						if err != nil {
							v.setEditError(err.Error())
							return false
						}
						d.baseURL = val
						if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) && !d.allowInsecureHTTP {
							a.Toast("Tip: enable 'Allow Insecure HTTP (LAN)' below for plain http:// LAN endpoints")
						}
						return true
					},
				})
			},
		},
		{
			id:         "newProvider.apiKey",
			category:   "Providers",
			label:      "API Key (Secret)",
			detail:     keyDetail,
			badge:      keyBadge,
			badgeStyle: keyStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Provider API Key",
					placeholder: "Paste API key (empty clears)…",
					value:       d.apiKey,
					secret:      true,
					onSubmit: func(raw string) bool {
						d.apiKey = strings.TrimSpace(raw)
						return true
					},
				})
			},
		},
		advancedProviderItem(v),
	}
	if v.current().advanced {
		items = append(items, []configItem{
			{
				id:         "newProvider.apiKeyEnv",
				category:   "Providers",
				label:      "API Key Env Variable",
				detail:     "Env var name (optional)",
				badge:      fallback(strings.TrimSpace(d.apiKeyEnv), "(none)"),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       "API Key Env Variable",
						placeholder: "e.g. MY_API_KEY (empty = stored secret only)",
						value:       d.apiKeyEnv,
						onSubmit: func(raw string) bool {
							val := strings.TrimSpace(raw)
							if val != "" && strings.ContainsAny(val, "=\x00 \t\r\n") {
								v.setEditError("Invalid env var name (no spaces or '=')")
								return false
							}
							d.apiKeyEnv = val
							return true
						},
					})
				},
			},
			{
				id:         "newProvider.allowInsecureHTTP",
				category:   "Providers",
				label:      "Allow Insecure HTTP (LAN)",
				detail:     "Allow plain http:// on LAN",
				badge:      boolBadge(d.allowInsecureHTTP),
				badgeStyle: boolBadgeStyle(d.allowInsecureHTTP),
				action: func() {
					d.allowInsecureHTTP = !d.allowInsecureHTTP
				},
			},
		}...)
	}
	return append(items, configItem{
		id:         "newProvider.createAndModels",
		category:   "Providers",
		label:      "✓ Save Provider & Add Models…",
		detail:     createDetail,
		badge:      createBadge,
		badgeStyle: createStyle,
		action:     saveProvider,
	})
}

// The settings view has access to saved credentials. Resolve ambiguous
// replacements here before writing the new default pair to disk.
func (a *App) persistModelAvailabilityChange(change func(*config.NativeAgentConfig)) error {
	return a.persistNativeConfig(func(n *config.NativeAgentConfig) error {
		previous := n.DefaultProvider
		change(n)
		if previous != "" && n.DefaultProvider == "" {
			n.DefaultProvider, _, n.DefaultModel = config.ResolveActiveNativeProvider(*n, a.cfg.AgentSecrets)
		}
		return nil
	})
}

func (a *App) buildProviderDetailConfigItems(v *configPaneView, pID string) []configItem {
	navGlyph := a.navGlyph()
	pc, ok := a.cfg.NativeAgent.Providers[pID]
	if !ok {
		return []configItem{{label: "Provider not found: " + pID, badgeStyle: "warning", action: func() { v.pop() }}}
	}
	updateProv := func(mutate func(*config.LLMProviderConfig) error) error {
		return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			cur := resolveEditableProvider(c, pID, pc)
			if err := mutate(&cur); err != nil {
				return err
			}
			c.Providers[pID] = cur
			return nil
		})
	}

	_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
	keyBadge, keyStyle := "missing", "muted"
	keyDetail := "Stored in secrets"
	if keySrc != "" {
		keyBadge, keyStyle = keySrc, "success"
		if keySrc == "secrets" && a.cfg.SecretBackend == "keychain" {
			keyBadge = "keychain"
		}
		if strings.HasPrefix(keySrc, "env:") && strings.TrimSpace(a.cfg.AgentSecrets[pID]) != "" {
			keyDetail = "Env overrides stored"
		}
	} else if config.ProviderIsLocal(pc) {
		keyBadge, keyStyle = "local", "accent"
	}

	boundModels := a.cfg.NativeAgent.ModelsForProvider(pID)

	// Keep item 0 as "Base URL" for navigation consistency.
	items := []configItem{
		{
			id:         "provider." + pID + ".baseURL",
			category:   "Providers",
			label:      "Base URL",
			detail:     fallback(pc.BaseURL, "(missing)"),
			badge:      "Edit",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       pID + " Base URL",
					placeholder: "https://api.example.com/v1",
					value:       pc.BaseURL,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := updateProv(func(p *config.LLMProviderConfig) error { p.BaseURL = val; return nil }); err != nil {
							v.setEditError(err.Error())
							a.Toast("Invalid endpoint: " + err.Error())
							return false
						}
						a.Toast("Updated " + pID + " baseURL")
						return true
					},
				})
			},
		},
		{
			id:         "provider." + pID + ".apiKey",
			category:   "Providers",
			label:      "API Key (Secret)",
			detail:     keyDetail,
			badge:      keyBadge,
			badgeStyle: keyStyle,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "API Key for " + pID,
					placeholder: "Paste API key (empty clears saved key)…",
					secret:      true,
					onSubmit: func(raw string) bool {
						key := strings.TrimSpace(raw)
						if err := a.persistAgentSecrets(func(secrets map[string]string) error {
							if key == "" {
								delete(secrets, pID)
							} else {
								secrets[pID] = key
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save key failed: " + err.Error())
							return false
						}
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
						return true
					},
				})
			},
		},
		{
			id:         "provider." + pID + ".kind",
			category:   "Providers",
			label:      "API Protocol",
			detail:     "API wire format",
			badge:      fallback(pc.Kind, "openai-chat"),
			badgeStyle: "accent",
			action: func() {
				next := nextProviderKind(pc.Kind)
				if err := updateProv(func(p *config.LLMProviderConfig) error { p.Kind = next; return nil }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s protocol: %s", pID, next))
			},
		},
		advancedProviderItem(v),
	}
	if v.current().advanced {
		items = append(items, []configItem{
			{
				id:         "provider." + pID + ".name",
				category:   "Providers",
				label:      "Display Name",
				detail:     "Picker label",
				badge:      pc.EffectiveName(pID),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " Display Name",
						placeholder: "e.g. Work Relay",
						value:       pc.Name,
						onSubmit: func(raw string) bool {
							val := strings.TrimSpace(raw)
							if err := updateProv(func(p *config.LLMProviderConfig) error { p.Name = val; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated " + pID + " display name")
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".apiKeyEnv",
				category:   "Providers",
				label:      "API Key Env Variable",
				detail:     "Env var name (empty = stored secret only)",
				badge:      fallback(pc.APIKeyEnv, "(none)"),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " API Key Env Var",
						placeholder: "e.g. MY_API_KEY (empty clears)",
						value:       pc.APIKeyEnv,
						onSubmit: func(raw string) bool {
							val := strings.TrimSpace(raw)
							if err := updateProv(func(p *config.LLMProviderConfig) error { p.APIKeyEnv = val; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated " + pID + " apiKeyEnv")
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".allowInsecureHTTP",
				category:   "Providers",
				label:      "Allow Insecure HTTP (LAN)",
				detail:     "Allow plain http:// on LAN",
				badge:      boolBadge(pc.AllowInsecureHTTP),
				badgeStyle: boolBadgeStyle(pc.AllowInsecureHTTP),
				action: func() {
					next := !pc.AllowInsecureHTTP
					if err := updateProv(func(p *config.LLMProviderConfig) error { p.AllowInsecureHTTP = next; return nil }); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("%s AllowInsecureHTTP: %s", pID, boolBadge(next)))
				},
			},
			{
				id:         "provider." + pID + ".timeoutSec",
				category:   "Providers",
				label:      "HTTP Timeout (sec)",
				detail:     "0 = 180s default",
				badge:      fmt.Sprintf("%ds", pc.EffectiveTimeoutSec()),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " Timeout (sec)",
						placeholder: "0 = default 180s (10..600)",
						value:       strconv.Itoa(pc.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 600 {
								v.setEditError("Enter seconds between 0 and 600")
								return false
							}
							if err := updateProv(func(p *config.LLMProviderConfig) error { p.TimeoutSec = n; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("%s timeout: %ds", pID, n))
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".contextWindow",
				category:   "Providers",
				label:      "Default Context Window / Max Output",
				detail:     fmt.Sprintf("Ctx %s · Out %s (fallback for models)", formatOptionalTokens(pc.ContextWindow), formatOptionalTokens(pc.MaxOutputTokens)),
				badge:      formatOptionalTokens(pc.ContextWindow),
				badgeStyle: "muted",
				action: func() {
					v.startEdit(&configInlineEdit{
						title:       pID + " Context & Max Output",
						placeholder: "e.g. 200000 16384 (or 0 0 to clear)",
						value:       fmt.Sprintf("%d %d", pc.ContextWindow, pc.MaxOutputTokens),
						onSubmit: func(raw string) bool {
							fields := strings.Fields(raw)
							if len(fields) < 1 || len(fields) > 2 {
								v.setEditError("Format: <contextWindow> [maxOutputTokens]")
								return false
							}
							cw, err := strconv.Atoi(fields[0])
							if err != nil || cw < 0 {
								v.setEditError("Invalid contextWindow integer")
								return false
							}
							mo := pc.MaxOutputTokens
							if len(fields) == 2 {
								mo, err = strconv.Atoi(fields[1])
								if err != nil || mo < 0 {
									v.setEditError("Invalid maxOutputTokens integer")
									return false
								}
							}
							if err := updateProv(func(p *config.LLMProviderConfig) error {
								p.ContextWindow = cw
								p.MaxOutputTokens = mo
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated " + pID + " token limits")
							return true
						},
					})
				},
			},
			{
				id:         "provider." + pID + ".headers",
				category:   "Providers",
				label:      "Custom HTTP Headers",
				detail:     "Extra request headers",
				badge:      fmt.Sprintf("%d header(s) %s", len(pc.Headers), navGlyph),
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageProviderHeaders, providerID: pID}) },
			},
		}...)
	}
	items = append(items, a.buildProviderModelsConfigItems(v, pID)...)
	return append(items, []configItem{
		{
			id:         "provider." + pID + ".enabled",
			category:   "Providers",
			label:      "Provider Enabled",
			detail:     "Show bound models in model pickers",
			badge:      boolBadge(!pc.Disabled),
			badgeStyle: boolBadgeStyle(!pc.Disabled),
			action: func() {
				next := !pc.Disabled
				if err := a.persistModelAvailabilityChange(func(c *config.NativeAgentConfig) {
					cur := resolveEditableProvider(c, pID, pc)
					c.Providers[pID] = cur
					c.SetProviderDisabled(pID, next)
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Provider %s: %s", pID, boolBadge(!next)))
			},
		},
		{
			id:         "provider." + pID + ".delete",
			category:   "Providers",
			label:      "× Delete Provider…",
			detail:     "Remove provider and its bound models",
			badge:      "Delete",
			badgeStyle: "warning",
			action: func() {
				details := []string{
					"Provider: " + pID,
					"BaseURL:  " + pc.BaseURL,
				}
				if len(boundModels) > 0 {
					details = append(details, fmt.Sprintf("Models:   %d bound model(s) will also be removed", len(boundModels)))
				}
				a.openConfirmDetailsModal("Delete Provider?", details, "Yes, delete "+pID, func() {
					var removedModels int
					if err := a.persistModelAvailabilityChange(func(c *config.NativeAgentConfig) {
						removedModels = c.RemoveProviderCascade(pID)
					}); err != nil {
						a.Toast("Delete provider failed: " + err.Error())
						return
					}
					if strings.TrimSpace(a.cfg.AgentSecrets[pID]) != "" {
						_ = a.persistAgentSecrets(func(secrets map[string]string) error {
							delete(secrets, pID)
							return nil
						})
					}
					v.pop()
					if removedModels > 0 {
						a.Toast(fmt.Sprintf("Deleted provider %s and %d model(s)", pID, removedModels))
					} else {
						a.Toast("Deleted provider: " + pID)
					}
				})
			},
		},
	}...)
}

func (a *App) buildProviderHeadersConfigItems(v *configPaneView, pID string) []configItem {
	pc := a.cfg.NativeAgent.Providers[pID]
	return a.buildStringMapItems(
		v,
		"Providers",
		pID+" HTTP Header",
		"Header=Value",
		pc.Headers,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur := resolveEditableProvider(c, pID, pc)
				cur.Headers = next
				c.Providers[pID] = cur
				return nil
			})
		},
	)
}

func (a *App) buildProviderModelsConfigItems(v *configPaneView, pID string) []configItem {
	navGlyph := a.navGlyph()
	models := a.cfg.NativeAgent.ModelsForProvider(pID)
	activePID, _, activeModel := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	if ag := a.activeAgent(); ag != nil {
		snap := ag.Snapshot()
		if snap.ProviderID != "" {
			activePID = snap.ProviderID
		}
		if snap.Model != "" {
			activeModel = snap.Model
		}
	}

	items := []configItem{
		{
			id:         "provider." + pID + ".model.add",
			category:   "Models",
			label:      "+ Add Model…",
			detail:     "Fetch /models or enter an ID",
			badge:      "Add " + navGlyph,
			badgeStyle: "accent",
			action:     func() { v.openAddModelPage(pID) },
		},
	}
	if a.cfg.NativeAgent.Providers[pID].Disabled {
		items = nil
	}
	for _, m := range models {
		mc := m
		isCur := pID == activePID && strings.EqualFold(mc.ID, activeModel)
		lbl := mc.EffectiveName()
		if !strings.EqualFold(lbl, mc.ID) {
			lbl = fmt.Sprintf("%s (%s)", lbl, mc.ID)
		}
		badge, bStyle := "Edit "+navGlyph, "muted"
		if mc.Disabled {
			badge, bStyle = "disabled "+navGlyph, "warning"
		} else if isCur {
			lbl = "* " + lbl
			badge, bStyle = "Active "+navGlyph, "accent"
		}
		detail := fmt.Sprintf("ctx=%s · out=%s", formatOptionalTokens(mc.ContextWindow), formatOptionalTokens(mc.MaxOutputTokens))
		items = append(items, configItem{
			id:         fmt.Sprintf("provider.%s.model.%s", pID, mc.ID),
			category:   "Models",
			label:      lbl,
			detail:     detail,
			badge:      badge,
			badgeStyle: bStyle,
			action: func() {
				v.push(configPageFrame{kind: configPageModelDetail, providerID: pID, modelID: mc.ID})
			},
			deleteAction: func() {
				a.confirmDeleteModel(pID, mc.ID, nil)
			},
		})
	}
	return items
}

func (a *App) confirmDeleteModel(pID, mID string, onDeleted func()) {
	a.openConfirmDetailsModal("Remove Model?", []string{
		"Model:    " + mID,
		"Provider: " + pID,
	}, "Yes, remove "+mID, func() {
		if err := a.persistModelAvailabilityChange(func(c *config.NativeAgentConfig) {
			c.RemoveModel(pID, mID)
		}); err != nil {
			a.Toast("Remove model failed: " + err.Error())
			return
		}
		if onDeleted != nil {
			onDeleted()
		}
		a.Toast("Removed model: " + mID)
	})
}

func (a *App) buildAddModelConfigItems(v *configPaneView, paneID int, pID string, ag *core.AgentController) []configItem {
	pc, ok := a.cfg.NativeAgent.Providers[pID]
	if !ok || pc.Disabled {
		return []configItem{{label: "Provider unavailable", action: func() { v.pop() }}}
	}
	fetchLabel := "↻ Fetch Live Models from " + pID + " (/models API)…"
	fetchBadge := "Fetch"
	if v.remoteLoading && v.remotePID == pID {
		fetchLabel = spinnerGlyph(a.animFrame, a.ascii) + " Fetching models from " + pID + a.ellipsis()
		fetchBadge = "Loading"
	}

	items := []configItem{
		{
			id:         "addModel.fetch",
			category:   "Model",
			label:      fetchLabel,
			detail:     "Discover available models dynamically from provider endpoint (shortcut: f)",
			badge:      fetchBadge,
			badgeStyle: "accent",
			keywords:   "fetch live remote models api discover",
			action: func() {
				a.fetchConfigPaneModels(paneID, pID)
			},
		},
		{
			id:         "addModel.custom",
			category:   "Model",
			label:      "+ Enter Custom Model ID…",
			detail:     "Manually type any model ID to bind to " + pID,
			badge:      "Manual",
			badgeStyle: "accent",
			keywords:   "custom manual model id type",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Add Custom Model ID (" + pID + ")",
					placeholder: "e.g. model-a",
					onSubmit: func(raw string) bool {
						mID := strings.TrimSpace(raw)
						if mID == "" {
							v.setEditError("Model ID is required")
							return false
						}
						if _, exists := a.cfg.NativeAgent.FindModel(pID, mID); exists {
							v.setEditError("Model already configured")
							return false
						}
						if err := a.commitConfiguredModels(ag, config.ModelConfig{
							ID:       mID,
							Provider: pID,
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Add model failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Added model: %s / %s", pID, mID))
						return true
					},
				})
			},
		},
	}

	if v.remotePID != pID {
		return items
	}
	frame := v.current()
	if frame.selectedModels == nil {
		frame.selectedModels = map[string]bool{}
	}
	selected := frame.selectedModels
	seen := map[string]bool{}
	for _, m := range a.cfg.NativeAgent.ModelsForProvider(pID) {
		seen[strings.ToLower(m.ID)] = true
	}
	var batch []config.ModelConfig
	for _, rm := range v.remoteModels {
		id := strings.TrimSpace(rm.ID)
		key := strings.ToLower(id)
		if id == "" || seen[key] {
			continue
		}
		seen[key] = true

		badge := "[ ]"
		if selected[id] {
			badge = "[x]"
			batch = append(batch, config.ModelConfig{Provider: pID, ID: id, Name: rm.DisplayName, ContextWindow: rm.ContextWindow, MaxOutputTokens: rm.MaxOutputTokens})
		}
		items = append(items, configItem{
			id:         "addModel.item." + id,
			category:   "Model",
			label:      id,
			detail:     rm.DisplayName,
			badge:      badge,
			badgeStyle: "accent",
			action:     func() { selected[id] = !selected[id] },
		})
	}
	if len(items) > 2 {
		save := configItem{
			id: "addModel.save", category: "Model",
			label: "Save Selected", badge: fmt.Sprint(len(batch)), badgeStyle: "success",
			action: func() {
				if len(batch) == 0 {
					a.Toast("Select models first")
					return
				}
				if err := a.commitConfiguredModels(ag, batch...); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				v.pop()
			}}
		items = append([]configItem{save}, items...)
	}
	return items
}

func (a *App) buildModelDetailConfigItems(v *configPaneView, pID, mID string, ag *core.AgentController) []configItem {
	mc, ok := a.cfg.NativeAgent.FindModel(pID, mID)
	if !ok {
		return []configItem{{label: "Model not found: " + mID, badgeStyle: "warning", action: func() { v.pop() }}}
	}
	activePID, _, activeModel := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	if ag != nil {
		snap := ag.Snapshot()
		if snap.ProviderID != "" {
			activePID = snap.ProviderID
		}
		if snap.Model != "" {
			activeModel = snap.Model
		}
	}
	isActive := pID == activePID && strings.EqualFold(mID, activeModel) && !mc.Disabled

	updateModel := func(mutate func(*config.ModelConfig)) error {
		return a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
			cur, found := na.FindModel(pID, mID)
			if !found {
				cur = mc
			}
			mutate(&cur)
			na.UpsertModel(cur)
			return nil
		})
	}

	thinkingBadge := "auto"
	thinkingStyle := "muted"
	if mc.SupportsThinking != nil {
		thinkingBadge = boolBadge(*mc.SupportsThinking)
		thinkingStyle = boolBadgeStyle(*mc.SupportsThinking)
	}

	return []configItem{
		{
			id:         "modelDetail.setActive",
			category:   "Model",
			label:      "Use as Active Model",
			detail:     fmt.Sprintf("%s / %s", pID, mID),
			badge:      boolBadge(isActive),
			badgeStyle: boolBadgeStyle(isActive),
			action: func() {
				a.selectConfiguredModel(ag, pID, mID)
			},
		},
		{
			id:         "modelDetail.name",
			category:   "Model",
			label:      "Display Name",
			detail:     "Friendly label shown in model pickers",
			badge:      fallback(mc.Name, "(auto: "+mc.ID+")"),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       mID + " Display Name",
					placeholder: "e.g. Model A (empty uses model ID)",
					value:       mc.Name,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := updateModel(func(m *config.ModelConfig) { m.Name = val }); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated display name")
						return true
					},
				})
			},
		},
		{
			id:         "modelDetail.limits",
			category:   "Model",
			label:      "Context Window / Max Output",
			detail:     fmt.Sprintf("Ctx %s · Out %s", formatOptionalTokens(mc.ContextWindow), formatOptionalTokens(mc.MaxOutputTokens)),
			badge:      formatOptionalTokens(mc.ContextWindow),
			badgeStyle: "muted",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       mID + " Context & Max Output",
					placeholder: "<contextWindow> [maxOutputTokens] (0 = auto)",
					value:       fmt.Sprintf("%d %d", mc.ContextWindow, mc.MaxOutputTokens),
					onSubmit: func(raw string) bool {
						fields := strings.Fields(raw)
						if len(fields) < 1 || len(fields) > 2 {
							v.setEditError("Format: <contextWindow> [maxOutputTokens]")
							return false
						}
						cw, err := strconv.Atoi(fields[0])
						if err != nil || cw < 0 {
							v.setEditError("Invalid contextWindow")
							return false
						}
						mo := mc.MaxOutputTokens
						if len(fields) == 2 {
							mo, err = strconv.Atoi(fields[1])
							if err != nil || mo < 0 {
								v.setEditError("Invalid maxOutputTokens")
								return false
							}
						}
						if err := updateModel(func(m *config.ModelConfig) {
							m.ContextWindow = cw
							m.MaxOutputTokens = mo
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.Toast("Updated token limits for " + mID)
						return true
					},
				})
			},
		},
		{
			id:         "modelDetail.thinking",
			category:   "Model",
			label:      "Supports Thinking",
			detail:     "Override reasoning/thinking capability detection",
			badge:      thinkingBadge,
			badgeStyle: thinkingStyle,
			action: func() {
				var next *bool
				if mc.SupportsThinking == nil {
					t := true
					next = &t
				} else if *mc.SupportsThinking {
					f := false
					next = &f
				}
				if err := updateModel(func(m *config.ModelConfig) { m.SupportsThinking = next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				lbl := "auto"
				if next != nil {
					lbl = boolBadge(*next)
				}
				a.Toast("Supports thinking: " + lbl)
			},
		},
		{
			id:         "modelDetail.enabled",
			category:   "Model",
			label:      "Model Enabled",
			detail:     "Show in model switcher & dropdown",
			badge:      boolBadge(!mc.Disabled),
			badgeStyle: boolBadgeStyle(!mc.Disabled),
			action: func() {
				next := !mc.Disabled
				if err := a.persistModelAvailabilityChange(func(na *config.NativeAgentConfig) {
					cur, found := na.FindModel(pID, mID)
					if !found {
						cur = mc
					}
					cur.Disabled = next
					na.UpsertModel(cur)
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Model %s: %s", mID, boolBadge(!next)))
			},
		},
		{
			id:         "modelDetail.delete",
			category:   "Model",
			label:      "× Remove Model…",
			detail:     fmt.Sprintf("Remove %s from %s", mID, pID),
			badge:      "Delete",
			badgeStyle: "warning",
			action: func() {
				a.confirmDeleteModel(pID, mID, func() {
					v.pop()
				})
			},
		},
	}
}

func formatOptionalTokens(n int) string {
	if n <= 0 {
		return "auto"
	}
	return formatCompactTokens(n)
}
