package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// --- MCP Servers & Bound Secrets ---

func (a *App) cachedWorkspaceMCP(v *configPaneView, wsRoot string) []config.DiscoveredMCPServer {
	if v == nil || wsRoot == "" || a.mgr == nil {
		return nil
	}
	if v.wsMCPDone && v.wsMCPRoot == wsRoot {
		return v.wsMCP
	}
	v.wsMCP = tools.DiscoverWorkspaceMCP(context.Background(), a.mgr.Backend(), wsRoot, false)
	v.wsMCPRoot = wsRoot
	v.wsMCPDone = true
	return v.wsMCP
}

func (a *App) buildMCPConfigItems(v *configPaneView) []configItem {
	wsRoot := a.activeWorkspaceRoot()
	var activeWSMCP []config.DiscoveredMCPServer
	var untrustedWSMCP []config.DiscoveredMCPServer
	if wsRoot != "" && a.mgr != nil {
		wsMCP := a.cachedWorkspaceMCP(v, wsRoot)
		if trusted, _, _ := a.cachedWorkspaceTrustDetail(v, wsRoot); trusted {
			activeWSMCP = wsMCP
		} else {
			untrustedWSMCP = wsMCP
		}
	}
	entries := config.MergeMCPServers(a.cfg.NativeAgent.MCPServers, activeWSMCP)

	liveByID := map[string]tools.MCPServerStatus{}
	if ag := a.activeAgent(); ag != nil {
		for _, st := range ag.MCPStatus() {
			liveByID[st.ID] = st
		}
	}

	items := make([]configItem, 0, len(entries)+len(untrustedWSMCP)+4)
	for _, entry := range entries {
		ent := entry
		sid := ent.ID
		srv := ent.Config
		tr := srv.EffectiveTransport()
		target := srv.Command
		if len(srv.Args) > 0 {
			target += " " + strings.Join(srv.Args, " ")
		}
		if tr == "http" {
			target = srv.URL
		}
		bound, rebindReq := config.ResolveBoundMCPSecrets(ent, a.cfg.AgentMCPSecrets)
		live, hasLive := liveByID[sid]
		if hasLive && live.SecretRebindRequired {
			rebindReq = true
		}

		lbl := sid
		if !srv.Disabled {
			lbl = "* " + lbl
		}
		detailParts := []string{tr, fallback(target, "(unset)"), fmt.Sprintf("%ds", srv.EffectiveTimeoutSec())}
		srcTag := ""
		if ent.EffectiveSource() != "global" {
			detailParts = append(detailParts, ent.EffectiveSource())
			srcTag = "[project]"
		}
		if rebindReq {
			detailParts = append(detailParts, "! rebind secret")
		} else if len(bound) > 0 {
			detailParts = append(detailParts, fmt.Sprintf("%d secret(s)", len(bound)))
		}
		badge := boolBadge(!srv.Disabled)
		bStyle := boolBadgeStyle(!srv.Disabled)
		if hasLive && !srv.Disabled {
			switch live.State {
			case tools.MCPStateConnected:
				badge = fmt.Sprintf("connected (%d)", len(live.Tools))
				bStyle = "success"
			case tools.MCPStateConnecting:
				badge = "connecting"
				bStyle = "accent"
			case tools.MCPStateError:
				badge = "error"
				bStyle = "warning"
			}
		}
		if rebindReq {
			badge = "rebind!"
			bStyle = "warning"
		}
		items = append(items, configItem{
			id:         "mcp." + sid,
			category:   "MCP",
			label:      lbl,
			detail:     strings.Join(detailParts, " · "),
			badge:      badge,
			badgeStyle: bStyle,
			sourceTag:  srcTag,
			modified:   true,
			keywords:   "mcp server " + sid + " " + tr,
			action:     func() { a.openManageMCPServerModal(v, ent, live, hasLive) },
		})
	}

	for _, disc := range untrustedWSMCP {
		ent := disc
		items = append(items, configItem{
			id:         "mcp.ws.untrusted." + ent.ID,
			category:   "MCP",
			label:      fmt.Sprintf("[ws] %s", ent.ID),
			detail:     fmt.Sprintf("%s · %s (trust workspace to enable)", ent.EffectiveSource(), config.MCPTargetIdentity(ent.Config)),
			badge:      "untrusted",
			badgeStyle: "warning",
			sourceTag:  "[project]",
			action:     func() { a.openManageMCPServerModal(v, ent, tools.MCPServerStatus{}, false) },
		})
	}

	items = append(items,
		configItem{
			id:         "mcp.add.stdio",
			category:   "MCP",
			label:      "+ Add Stdio MCP Server…",
			detail:     "<name> <cmd> [args…]",
			badge:      "Add stdio",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Add Stdio MCP Server",
					placeholder: `<name> <command> [args…]`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							v.setEditError(err.Error())
							a.Toast(err.Error())
							return false
						}
						if len(fields) < 2 || strings.TrimSpace(fields[0]) == "" || strings.TrimSpace(fields[1]) == "" {
							v.setEditError("Format: <name> <command> [args…]")
							a.Toast("Format: <name> <command> [args…]")
							return false
						}
						name := strings.TrimSpace(fields[0])
						srv := config.MCPServerConfig{
							Transport: "stdio",
							Command:   fields[1],
							Args:      fields[2:],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							if c.MCPServers == nil {
								c.MCPServers = map[string]config.MCPServerConfig{}
							}
							if _, exists := c.MCPServers[name]; exists {
								return fmt.Errorf("MCP server %q already exists — select it above to edit", name)
							}
							c.MCPServers[name] = srv
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Added stdio MCP server: " + name)
						return true
					},
				})
			},
		},
		configItem{
			id:         "mcp.add.http",
			category:   "MCP",
			label:      "+ Add HTTP MCP Server…",
			detail:     "<name> <https://url>",
			badge:      "Add http",
			badgeStyle: "accent",
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Add HTTP MCP Server",
					placeholder: `<name> https://example.com/mcp`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							v.setEditError(err.Error())
							a.Toast(err.Error())
							return false
						}
						if len(fields) != 2 || strings.TrimSpace(fields[0]) == "" || strings.TrimSpace(fields[1]) == "" {
							v.setEditError("Format: <name> <url>")
							a.Toast("Format: <name> <url>")
							return false
						}
						name := strings.TrimSpace(fields[0])
						srv := config.MCPServerConfig{
							Transport: "http",
							URL:       strings.TrimSpace(fields[1]),
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							if c.MCPServers == nil {
								c.MCPServers = map[string]config.MCPServerConfig{}
							}
							if _, exists := c.MCPServers[name]; exists {
								return fmt.Errorf("MCP server %q already exists — select it above to edit", name)
							}
							c.MCPServers[name] = srv
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Added HTTP MCP server: " + name)
						return true
					},
				})
			},
		},
	)
	return items
}

func (a *App) openManageMCPServerModal(v *configPaneView, entry config.DiscoveredMCPServer, live tools.MCPServerStatus, hasLive bool) {
	id := entry.ID
	srv := entry.Config
	isGlobal := entry.EffectiveSource() == "global"
	tr := srv.EffectiveTransport()
	argsJSON := formatArgsJSON(srv.Args)
	target := srv.Command
	if len(srv.Args) > 0 {
		target += " " + argsJSON
	}
	if tr == "http" {
		target = srv.URL
	}
	boundSecrets, rebindReq := config.ResolveBoundMCPSecrets(entry, a.cfg.AgentMCPSecrets)
	if hasLive && live.SecretRebindRequired {
		rebindReq = true
	}

	secretSummary := "none"
	if len(boundSecrets) > 0 {
		skeys := make([]string, 0, len(boundSecrets))
		for k := range boundSecrets {
			skeys = append(skeys, k)
		}
		sort.Strings(skeys)
		secretSummary = strings.Join(skeys, ", ") + " (bound, 0600)"
	} else if rebindReq {
		secretSummary = "! rebind required (source or target changed)"
	}

	bodyLines := []string{
		fmt.Sprintf("Source: %s · Transport: %s · Timeout: %ds · Status: %s", entry.EffectiveSource(), tr, srv.EffectiveTimeoutSec(), boolBadge(!srv.Disabled)),
	}
	if tr == "http" {
		bodyLines = append(bodyLines, "Endpoint:  "+fallback(srv.URL, "(unset)"))
	} else {
		bodyLines = append(bodyLines, "Command:   "+fallback(srv.Command, "(unset)"))
		bodyLines = append(bodyLines, "Args:      "+argsJSON)
	}
	bodyLines = append(bodyLines, "Secrets:   "+secretSummary)
	if hasLive {
		liveLine := fmt.Sprintf("Runtime:   %s (%d tool(s), %d resource(s), %d prompt(s))", live.State, len(live.Tools), len(live.Resources), len(live.Prompts))
		if live.LastError != "" {
			liveLine += " · " + live.LastError
		}
		bodyLines = append(bodyLines, liveLine)
	}

	updateMCP := func(mutate func(*config.MCPServerConfig) error) error {
		return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
			cur, ok := c.MCPServers[id]
			if !ok {
				return fmt.Errorf("MCP server %q not found", id)
			}
			if err := mutate(&cur); err != nil {
				return err
			}
			c.MCPServers[id] = cur
			return nil
		})
	}

	var items []ModalItem
	if isGlobal {
		toggleLbl := "Disable Server"
		if srv.Disabled {
			toggleLbl = "Enable Server"
		}
		items = append(items, ModalItem{
			Label:  toggleLbl,
			Detail: "Toggle this MCP server ON / OFF in config.json",
			Badge:  boolBadge(srv.Disabled),
			Action: func() {
				nextDisabled := !srv.Disabled
				if err := updateMCP(func(s *config.MCPServerConfig) error { s.Disabled = nextDisabled; return nil }); err != nil {
					a.Toast("Save MCP failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("MCP %s: %s", id, boolBadge(!nextDisabled)))
			},
		})
	}
	if isGlobal && tr == "http" {
		items = append(items,
			ModalItem{
				Label:  "Edit Endpoint URL…",
				Detail: fallback(srv.URL, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP " + id + " (http)",
						placeholder: "https://example.com/mcp",
						value:       srv.URL,
						onSubmit: func(raw string) bool {
							raw = strings.TrimSpace(raw)
							if raw == "" {
								v.setEditError("Endpoint URL cannot be empty")
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.URL = raw; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated MCP server: " + id)
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Edit HTTP Headers…",
				Detail: fmt.Sprintf("%d header(s) (supports ${env:VAR} and ${secret:KEY})", len(srv.Headers)),
				Badge:  "Headers",
				Action: func() { v.push(configPageFrame{kind: configPageMCPHeaders, mcpID: id}) },
			},
		)
	} else if isGlobal {
		items = append(items,
			ModalItem{
				Label:  "Edit Command…",
				Detail: fallback(srv.Command, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP Command (" + id + ")",
						placeholder: "Executable path or command name",
						value:       srv.Command,
						onSubmit: func(raw string) bool {
							cmd := strings.TrimSpace(raw)
							if cmd == "" {
								v.setEditError("Command cannot be empty")
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.Command = cmd; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated MCP command: " + id)
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Edit Arguments…",
				Detail: argsJSON,
				Badge:  "JSON",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP Arguments (" + id + ")",
						placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
						value:       argsJSON,
						onSubmit: func(raw string) bool {
							args, err := parseArgsJSON(raw)
							if err != nil {
								v.setEditError("Invalid args: " + err.Error())
								a.Toast("Invalid args: " + err.Error())
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.Args = args; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast("Updated MCP arguments: " + id)
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Edit Env Variables…",
				Detail: fmt.Sprintf("%d var(s) (supports ${env:VAR} and ${secret:KEY})", len(srv.Env)),
				Badge:  "Env",
				Action: func() { v.push(configPageFrame{kind: configPageMCPEnv, mcpID: id}) },
			},
		)
	}

	defaultSecretKey := "MCP_API_TOKEN"
	secretPlaceholder := "Token value (or KEY=VALUE for ${secret:KEY})"
	if tr == "http" {
		defaultSecretKey = "Authorization"
		secretPlaceholder = "Bearer <token> (or KEY=VALUE for ${secret:KEY})"
	}
	secretBadge := fmt.Sprintf("%d key(s)", len(boundSecrets))
	if rebindReq {
		secretBadge = "rebind!"
	}
	items = append(items,
		ModalItem{
			Label:  "Set Bound Secret / Token…",
			Detail: fmt.Sprintf("Bound to %s target in 0600 secret store (default key: %s)", entry.EffectiveSource(), defaultSecretKey),
			Badge:  secretBadge,
			Action: func() {
				v.startEdit(&configInlineEdit{
					title:       "MCP Secret (" + id + ")",
					placeholder: secretPlaceholder,
					secret:      true,
					onSubmit: func(raw string) bool {
						secKey, secVal, ok := parseMCPSecretInput(raw, defaultSecretKey)
						if !ok {
							v.setEditError("Secret value cannot be empty")
							a.Toast("Secret value cannot be empty")
							return false
						}
						if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
							next := config.SetBoundMCPSecret(store, entry, secKey, secVal)
							for k2, v2 := range next {
								store[k2] = v2
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save MCP secret failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Saved bound MCP secret %s for %s (0600)", secKey, id))
						return true
					},
				})
			},
		},
		ModalItem{
			Label:  "Bound Secrets (0600)…",
			Detail: "Inspect, add, or rebind SHA-256 target-bound secrets for ${secret:KEY}",
			Badge:  secretBadge,
			Action: func() { a.openManageBoundMCPSecretsModal(v, entry) },
		},
	)
	hasScopedStale := false
	if rebindReq {
		for _, rec := range a.cfg.AgentMCPSecrets {
			if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) && len(rec.Secrets) > 0 {
				hasScopedStale = true
				break
			}
		}
	}
	if len(boundSecrets) > 0 || hasScopedStale {
		items = append(items, ModalItem{
			Label:  "Clear Bound Secrets",
			Detail: "Remove saved credentials bound to this MCP server (" + entry.EffectiveSource() + ")",
			Badge:  "Clear",
			Action: func() {
				if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
					for bk, rec := range store {
						if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) {
							delete(store, bk)
						}
					}
					return nil
				}); err != nil {
					a.Toast("Clear MCP secret failed: " + err.Error())
					return
				}
				a.Toast("Cleared bound MCP secrets for " + id)
			},
		})
	}
	if ag := a.activeAgent(); ag != nil && !srv.Disabled {
		items = append(items, ModalItem{
			Label:  "Reconnect Server",
			Detail: "Reconnect this MCP server in the active native agent session",
			Badge:  "Live",
			Action: func() {
				a.Toast("Reconnecting MCP " + id + "…")
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					msg, err := ag.ReconnectMCPServer(ctx, id)
					a.Post(func() {
						if err != nil {
							a.Toast("MCP reconnect failed: " + err.Error())
						} else if strings.TrimSpace(msg) != "" {
							a.Toast(msg)
						} else {
							a.Toast("Reconnected MCP: " + id)
						}
					})
				}()
			},
		})
	}
	if isGlobal {
		items = append(items,
			ModalItem{
				Label:  "Edit Timeout (sec)…",
				Detail: "0 = default 30s (2..300s)",
				Badge:  fmt.Sprintf("%ds", srv.EffectiveTimeoutSec()),
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "MCP Timeout (" + id + ")",
						placeholder: "0 = default 30s (2..300)",
						value:       strconv.Itoa(srv.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 300 {
								v.setEditError("Enter seconds between 0 and 300")
								return false
							}
							if err := updateMCP(func(s *config.MCPServerConfig) error { s.TimeoutSec = n; return nil }); err != nil {
								v.setEditError(err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("MCP %s timeout: %ds", id, n))
							return true
						},
					})
				},
			},
			ModalItem{
				Label:  "Delete Server…",
				Detail: "Remove this server from nativeAgent.mcpServers in config.json",
				Badge:  "Delete",
				Action: func() {
					a.openConfirmDetailsModal(
						"Delete MCP Server?",
						[]string{"Server: " + id, "Target: " + fallback(target, "(unset)")},
						"Yes, delete "+id,
						func() {
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								delete(c.MCPServers, id)
								return nil
							}); err != nil {
								a.Toast("Delete MCP failed: " + err.Error())
								return
							}
							_ = a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
								for bk, rec := range store {
									if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) {
										delete(store, bk)
									}
								}
								return nil
							})
							a.Toast("Deleted MCP server: " + id)
						},
					)
				},
			},
		)
	}
	items = append(items, ModalItem{Label: "Cancel", Badge: "Esc", Action: func() {}})
	a.openModal(&Modal{
		Title:       "MCP Server: " + id,
		BodyLines:   bodyLines,
		Hint:        "Enter select · Esc cancel",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

func isValidMCPSecretKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter && c != '_' {
			return false
		}
		if !isLetter && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func parseMCPSecretInput(raw, defaultKey string) (key, value string, ok bool) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", "", false
	}
	if k, rhs, hasEq := strings.Cut(val, "="); hasEq {
		k = strings.TrimSpace(k)
		rhs = strings.TrimSpace(rhs)
		// Avoid misinterpreting base64 padding (e.g. "dGVzdA==") as KEY=VALUE.
		if isValidMCPSecretKey(k) && rhs != "" && strings.Trim(rhs, "=") != "" {
			return k, rhs, true
		}
	}
	return defaultKey, val, true
}

func parseToolOverrideInput(raw string) (toolID, target string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	idx := strings.IndexAny(s, " \t\r\n")
	if idx <= 0 {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	toolID = strings.TrimSpace(s[:idx])
	rest := strings.TrimSpace(s[idx:])
	if toolID == "" || rest == "" {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	if rest[0] == '"' || rest[0] == '\'' {
		quote := rest[0]
		if len(rest) < 2 || rest[len(rest)-1] != quote || strings.IndexByte(rest[1:len(rest)-1], quote) >= 0 {
			return "", "", fmt.Errorf("unterminated or invalid quotes in tool path")
		}
		rest = strings.TrimSpace(rest[1 : len(rest)-1])
		if rest == "" {
			return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
		}
	}
	return toolID, rest, nil
}

func (a *App) buildMCPEnvConfigItems(v *configPaneView, mcpID string) []configItem {
	srv := a.cfg.NativeAgent.MCPServers[mcpID]
	return a.buildStringMapItems(
		v,
		"MCP",
		"MCP "+mcpID+" Env",
		"KEY=VALUE",
		srv.Env,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur, ok := c.MCPServers[mcpID]
				if !ok {
					return fmt.Errorf("MCP server %q not found", mcpID)
				}
				cur.Env = next
				c.MCPServers[mcpID] = cur
				return nil
			})
		},
	)
}

func (a *App) buildMCPHeadersConfigItems(v *configPaneView, mcpID string) []configItem {
	srv := a.cfg.NativeAgent.MCPServers[mcpID]
	return a.buildStringMapItems(
		v,
		"MCP",
		"MCP "+mcpID+" Header",
		"Header=Value",
		srv.Headers,
		func(next map[string]string) error {
			return a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
				cur, ok := c.MCPServers[mcpID]
				if !ok {
					return fmt.Errorf("MCP server %q not found", mcpID)
				}
				cur.Headers = next
				c.MCPServers[mcpID] = cur
				return nil
			})
		},
	)
}

func (a *App) openManageBoundMCPSecretsModal(v *configPaneView, entry config.DiscoveredMCPServer) {
	bound, rebindReq := config.ResolveBoundMCPSecrets(entry, a.cfg.AgentMCPSecrets)
	var keys []string
	for k := range bound {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var items []ModalItem
	if rebindReq {
		items = append(items, ModalItem{
			Label:  "↻ Rebind Existing Secrets to Current Target",
			Detail: "Target changed; re-bind stored credentials to " + config.MCPTargetIdentity(entry.Config),
			Badge:  "Rebind",
			Action: func() {
				if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
					var oldSecrets map[string]string
					var oldKeys []string
					for bk, rec := range store {
						if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) && len(rec.Secrets) > 0 {
							oldKeys = append(oldKeys, bk)
							if oldSecrets == nil {
								oldSecrets = map[string]string{}
							}
							for sk, sv := range rec.Secrets {
								oldSecrets[sk] = sv
							}
						}
					}
					if len(oldSecrets) == 0 {
						return fmt.Errorf("no prior bound secrets in %s scope (add a new bound secret instead)", entry.EffectiveSource())
					}
					for _, bk := range oldKeys {
						delete(store, bk)
					}
					for sk, sv := range oldSecrets {
						next := config.SetBoundMCPSecret(store, entry, sk, sv)
						for k2, v2 := range next {
							store[k2] = v2
						}
					}
					return nil
				}); err != nil {
					a.Toast("Rebind failed: " + err.Error())
					return
				}
				a.Toast("Rebound secrets for MCP " + entry.ID)
			},
		})
	}
	for _, k := range keys {
		sk := k
		items = append(items, ModalItem{
			Label:  sk,
			Detail: "Bound secret key (stored in 0600 secret store) · Enter to update or clear",
			Badge:  "••••",
			Action: func() {
				v.startEdit(&configInlineEdit{
					title:       fmt.Sprintf("MCP Secret %s:%s", entry.ID, sk),
					placeholder: "Enter new secret value (empty removes key)",
					secret:      true,
					onSubmit: func(raw string) bool {
						val := strings.TrimSpace(raw)
						if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
							if val == "" {
								bk := config.MCPSecretBindingKey(entry)
								if rec, ok := store[bk]; ok {
									delete(rec.Secrets, sk)
									if len(rec.Secrets) == 0 {
										delete(store, bk)
									} else {
										store[bk] = rec
									}
								}
								return nil
							}
							next := config.SetBoundMCPSecret(store, entry, sk, val)
							for k2, v2 := range next {
								store[k2] = v2
							}
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if val == "" {
							a.Toast("Removed MCP secret " + sk)
						} else {
							a.Toast("Updated MCP secret " + sk)
						}
						return true
					},
				})
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "+ Add Bound Secret…",
		Detail: "Format: KEY=VALUE (referenced as ${secret:KEY} in env/headers)",
		Badge:  "Add",
		Action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add MCP Secret (" + entry.ID + ")",
				placeholder: "KEY=VALUE (e.g. Authorization=Bearer xxx)",
				secret:      true,
				onSubmit: func(raw string) bool {
					k, val, ok := strings.Cut(raw, "=")
					k = strings.TrimSpace(k)
					val = strings.TrimSpace(val)
					if !ok || k == "" || val == "" {
						v.setEditError("Format: KEY=VALUE")
						return false
					}
					if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
						next := config.SetBoundMCPSecret(store, entry, k, val)
						for k2, v2 := range next {
							store[k2] = v2
						}
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Saved bound MCP secret: " + k)
					return true
				},
			})
		},
	})
	if len(keys) > 0 || rebindReq {
		items = append(items, ModalItem{
			Label:  "Clear All Bound Secrets",
			Detail: "Delete all stored credentials for " + entry.ID,
			Badge:  "Clear",
			Action: func() {
				if err := a.persistAgentMCPSecrets(func(store map[string]config.BoundMCPSecret) error {
					for bk, rec := range store {
						if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) {
							delete(store, bk)
						}
					}
					return nil
				}); err != nil {
					a.Toast("Clear MCP secrets failed: " + err.Error())
					return
				}
				a.Toast("Cleared bound secrets for MCP " + entry.ID)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Bound MCP Secrets: " + entry.ID,
		Hint:        "Target: " + config.MCPTargetIdentity(entry.Config),
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

// --- Extra PATHs, Tools, Trusted Folders & Skills ---

func (a *App) buildExtraPathsConfigItems(v *configPaneView) []configItem {
	items := make([]configItem, 0, len(a.cfg.ExtraPaths)+1)
	for _, raw := range a.cfg.ExtraPaths {
		p := raw
		items = append(items, configItem{
			id:         "extraPaths." + p,
			category:   "General",
			label:      shortenHomePath(p),
			detail:     "Enter removes",
			badge:      "Remove",
			badgeStyle: "warning",
			modified:   true,
			action: func() {
				if err := a.mutateExtraPaths(func(cur []string) ([]string, error) {
					var next []string
					for _, item := range cur {
						if item != p {
							next = append(next, item)
						}
					}
					return next, nil
				}); err != nil {
					a.Toast("Save extraPaths failed: " + err.Error())
					return
				}
				a.Toast("Removed PATH dir: " + shortenHomePath(p))
			},
		})
	}
	items = append(items, configItem{
		id:         "extraPaths.add",
		category:   "General",
		label:      "+ Add PATH Directory…",
		detail:     "Add bin directory",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Extra PATH Directory",
				placeholder: "/path/to/bin or ~/bin",
				onSubmit: func(raw string) bool {
					dir := strings.TrimSpace(raw)
					if dir == "" {
						v.setEditError("Directory path cannot be empty")
						return false
					}
					if err := a.mutateExtraPaths(func(cur []string) ([]string, error) {
						return append(cur, dir), nil
					}); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added PATH dir: " + shortenHomePath(dir))
					return true
				},
			})
		},
	})
	return items
}

func (a *App) buildToolsConfigItems(v *configPaneView) []configItem {
	ids := make([]string, 0, len(a.cfg.Tools))
	for id := range a.cfg.Tools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]configItem, 0, len(ids)+1)
	for _, id := range ids {
		tid := id
		target := a.cfg.Tools[id]
		items = append(items, configItem{
			id:         "tools." + tid,
			category:   "General",
			label:      tid,
			detail:     shortenHomePath(target),
			badge:      "Remove",
			badgeStyle: "warning",
			modified:   true,
			action: func() {
				if err := a.mutateTools(func(m map[string]string) error {
					delete(m, tid)
					return nil
				}); err != nil {
					a.Toast("Save tools failed: " + err.Error())
					return
				}
				a.Toast("Removed tool override: " + tid)
			},
		})
	}
	items = append(items, configItem{
		id:         "tools.add",
		category:   "General",
		label:      "+ Set Tool Override…",
		detail:     "<toolID> <path|cmd>",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Set Tool Override",
				placeholder: "<toolID> <absolute-path | ~/path | command>",
				onSubmit: func(raw string) bool {
					tid, cmdPath, err := parseToolOverrideInput(raw)
					if err != nil {
						v.setEditError(err.Error())
						a.Toast(err.Error())
						return false
					}
					if err := a.mutateTools(func(m map[string]string) error {
						m[tid] = cmdPath
						return nil
					}); err != nil {
						v.setEditError(err.Error())
						a.Toast("Save tools failed: " + err.Error())
						return false
					}
					a.Toast("Set tool override: " + tid)
					return true
				},
			})
		},
	})
	return items
}

func (a *App) buildTrustedFoldersConfigItems(v *configPaneView) []configItem {
	wsRoot := a.activeWorkspaceRoot()
	items := make([]configItem, 0, len(a.cfg.TrustedFolders)+1)
	for _, tf := range a.cfg.TrustedFolders {
		folder := tf
		detail := "Trusted folder"
		if wsRoot != "" && config.IsLocalFolderTrusted([]string{folder}, wsRoot) {
			detail = "Matches workspace"
		}
		items = append(items, configItem{
			id:         "trustedFolders." + folder,
			category:   "General",
			label:      shortenHomePath(folder),
			detail:     detail,
			badge:      "Remove",
			badgeStyle: "warning",
			modified:   true,
			action: func() {
				var next []string
				for _, cur := range a.cfg.TrustedFolders {
					if cur != folder {
						next = append(next, cur)
					}
				}
				if err := a.persistTrustedFolders(next); err != nil {
					a.Toast("Save trustedFolders failed: " + err.Error())
					return
				}
				a.Toast("Removed trusted folder: " + shortenHomePath(folder))
			},
		})
	}
	items = append(items, configItem{
		id:         "trustedFolders.add",
		category:   "General",
		label:      "+ Add Trusted Folder…",
		detail:     "Trust project directory",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add Trusted Folder",
				placeholder: "/path/to/workspace",
				value:       wsRoot,
				onSubmit: func(raw string) bool {
					dir := strings.TrimSpace(raw)
					if dir == "" {
						v.setEditError("Folder path cannot be empty")
						return false
					}
					if abs, err := filepath.Abs(dir); err == nil {
						dir = filepath.Clean(abs)
					}
					next := append(append([]string(nil), a.cfg.TrustedFolders...), dir)
					if err := a.persistTrustedFolders(next); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added trusted folder: " + shortenHomePath(dir))
					return true
				},
			})
		},
	})
	return items
}

func (a *App) buildSkillsConfigItems(v *configPaneView) []configItem {
	if !v.skillsDone && !v.skillsLoading {
		a.refreshConfigSkills(v)
	}
	sk := a.cfg.NativeAgent.Skills
	disabledSet := map[string]bool{}
	for _, d := range sk.Disabled {
		disabledSet[strings.ToLower(strings.TrimSpace(d))] = true
	}
	extraLabel := "none"
	if len(sk.ExtraDirs) > 0 {
		extraLabel = fmt.Sprintf("%d dir(s)", len(sk.ExtraDirs))
	}
	items := []configItem{
		{
			id:         "skills.disableCompatDirs",
			category:   "Skills",
			label:      "Disable Compat Directories",
			detail:     "Skip .claude / .agents",
			badge:      boolBadge(sk.DisableCompatDirs),
			badgeStyle: boolBadgeStyle(sk.DisableCompatDirs),
			modified:   sk.DisableCompatDirs,
			action: func() {
				next := !sk.DisableCompatDirs
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.Skills.DisableCompatDirs = next
					return nil
				}); err != nil {
					a.Toast("Save skills failed: " + err.Error())
					return
				}
				a.refreshConfigSkills(v)
				a.Toast("Disable compat dirs: " + boolBadge(next))
			},
		},
		{
			id:         "skills.extraDirs",
			category:   "Skills",
			label:      "Extra Skill Directories",
			detail:     "Additional skill paths",
			badge:      extraLabel,
			badgeStyle: "muted",
			modified:   len(sk.ExtraDirs) > 0,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Extra Skill Directories",
					placeholder: "Comma-separated paths (empty clears)",
					value:       strings.Join(sk.ExtraDirs, ", "),
					onSubmit: func(raw string) bool {
						var dirs []string
						for _, part := range strings.Split(raw, ",") {
							if p := strings.TrimSpace(part); p != "" {
								dirs = append(dirs, p)
							}
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.Skills.ExtraDirs = dirs
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							return false
						}
						a.refreshConfigSkills(v)
						a.Toast(fmt.Sprintf("Extra skill dirs: %d", len(dirs)))
						return true
					},
				})
			},
		},
		{
			id:         "skills.rescan",
			category:   "Skills",
			label:      "↻ Rescan Workspace & User Skills",
			detail:     fmt.Sprintf("%d skill(s) discovered", len(v.skills)),
			badge:      "Rescan",
			badgeStyle: "muted",
			action: func() {
				a.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Discovered %d skill(s)", len(v.skills)))
			},
		},
	}
	for _, skill := range v.skills {
		s := skill
		isDis := disabledSet[strings.ToLower(s.ID)] || disabledSet[strings.ToLower(s.Name)]
		detail := s.Description
		if scopeStr := string(s.Scope); scopeStr != "" {
			if detail != "" {
				detail = "[" + scopeStr + "] " + detail
			} else {
				detail = "[" + scopeStr + "]"
			}
		}
		items = append(items, configItem{
			id:         "skills.item." + s.ID,
			category:   "Skills",
			label:      s.Name,
			detail:     detail,
			badge:      boolBadge(!isDis),
			badgeStyle: boolBadgeStyle(!isDis),
			modified:   isDis,
			action: func() {
				nextDisable := !isDis
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					var out []string
					for _, d := range c.Skills.Disabled {
						if !strings.EqualFold(strings.TrimSpace(d), s.ID) && !strings.EqualFold(strings.TrimSpace(d), s.Name) {
							out = append(out, d)
						}
					}
					if nextDisable {
						out = append(out, s.ID)
					}
					c.Skills.Disabled = out
					return nil
				}); err != nil {
					a.Toast("Save skills failed: " + err.Error())
					return
				}
				a.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Skill %s: %s", s.Name, boolBadge(!nextDisable)))
			},
		})
	}
	return items
}

// buildStringMapItems renders a reusable key=value editor subpage (Headers / Env).
func (a *App) buildStringMapItems(
	v *configPaneView,
	category, title, hint string,
	cur map[string]string,
	save func(next map[string]string) error,
) []configItem {
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]configItem, 0, len(keys)+1)
	for _, k := range keys {
		key := k
		val := cur[k]
		shownVal := val
		if strings.Contains(strings.ToLower(key), "auth") || strings.Contains(strings.ToLower(key), "key") || strings.Contains(strings.ToLower(key), "token") {
			if !strings.Contains(val, "${") && len(val) > 8 {
				shownVal = val[:4] + "••••"
			}
		}
		items = append(items, configItem{
			id:         category + ".kv." + key,
			category:   category,
			label:      key,
			detail:     shownVal,
			badge:      "Edit",
			badgeStyle: "muted",
			modified:   true,
			action: func() {
				v.startEdit(&configInlineEdit{
					title:       title + ": " + key,
					placeholder: "Value (empty deletes key; supports ${env:VAR} / ${secret:KEY})",
					value:       val,
					onSubmit: func(raw string) bool {
						next := make(map[string]string, len(cur))
						for ek, ev := range cur {
							next[ek] = ev
						}
						if strings.TrimSpace(raw) == "" {
							delete(next, key)
						} else {
							next[key] = raw
						}
						if err := save(next); err != nil {
							v.setEditError(err.Error())
							return false
						}
						if strings.TrimSpace(raw) == "" {
							a.Toast("Removed " + key)
						} else {
							a.Toast("Updated " + key)
						}
						return true
					},
				})
			},
		})
	}
	items = append(items, configItem{
		id:         category + ".kv.add",
		category:   category,
		label:      "+ Add Entry…",
		detail:     hint,
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.startEdit(&configInlineEdit{
				title:       "Add " + title,
				placeholder: "KEY=VALUE (e.g. Authorization=Bearer ${secret:token})",
				onSubmit: func(raw string) bool {
					k, val, ok := strings.Cut(raw, "=")
					k = strings.TrimSpace(k)
					if !ok || k == "" || val == "" {
						v.setEditError("Format: KEY=VALUE")
						return false
					}
					next := make(map[string]string, len(cur)+1)
					for ek, ev := range cur {
						next[ek] = ev
					}
					next[k] = val
					if err := save(next); err != nil {
						v.setEditError(err.Error())
						return false
					}
					a.Toast("Added " + k)
					return true
				},
			})
		},
	})
	return items
}

// --- Lossless args formatting & parsing helpers ---

func formatArgsJSON(args []string) string {
	if len(args) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func parseArgsJSON(raw string) ([]string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" {
		return nil, nil
	}
	if strings.HasPrefix(s, "[") {
		var ptrs []*string
		if err := json.Unmarshal([]byte(s), &ptrs); err != nil {
			return nil, fmt.Errorf("invalid JSON string array: %w", err)
		}
		if len(ptrs) == 0 {
			return nil, nil
		}
		out := make([]string, len(ptrs))
		for i, p := range ptrs {
			if p == nil {
				return nil, fmt.Errorf("argument %d must be a JSON string, not null", i)
			}
			out[i] = *p
		}
		return out, nil
	}
	return splitCommandArgs(s)
}

// splitCommandArgs tokenizes a command line while honoring single/double quotes,
// backslash escapes, and explicit empty quoted tokens ("" or ”).
func splitCommandArgs(raw string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false

	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		switch quote {
		case '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			inToken = true
		case '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
			inToken = true
		default:
			switch r {
			case ' ', '\t', '\n', '\r':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			case '\'', '"':
				quote = r
				inToken = true
			case '\\':
				escaped = true
				inToken = true
			default:
				cur.WriteRune(r)
				inToken = true
			}
		}
	}
	if escaped {
		return nil, fmt.Errorf("trailing backslash escape")
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}
