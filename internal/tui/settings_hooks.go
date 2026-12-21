package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/config"
)

func (a *App) rootHooksSummaryItem(v *configPaneView, navGlyph string) configItem {
	badge := "Hooks"
	bStyle := "muted"
	lifecycleCount := len(a.cfg.NativeAgent.Hooks)
	if v.harnessesDone {
		hooked, detected, needsRepair := 0, 0, 0
		for _, h := range v.harnesses {
			if h.Hooked {
				hooked++
				if h.NeedsRepair {
					needsRepair++
				}
			}
			if h.Detected {
				detected++
			}
		}
		switch {
		case needsRepair > 0:
			badge = fmt.Sprintf("%d hooked · repair", hooked)
			bStyle = "warning"
		case hooked > 0:
			badge = fmt.Sprintf("%d hooked", hooked)
			bStyle = "success"
		case detected > 0:
			badge = fmt.Sprintf("%d detected", detected)
			bStyle = "accent"
		}
	}
	if lifecycleCount > 0 {
		ruleStr := fmt.Sprintf("%d rule", lifecycleCount)
		if lifecycleCount > 1 {
			ruleStr += "s"
		}
		if badge == "Hooks" {
			badge = ruleStr
			bStyle = "accent"
		} else {
			badge += " · " + ruleStr
		}
	}
	return configItem{
		id:         "page.hooks",
		category:   "Hooks",
		label:      configPageHooks.title(),
		detail:     "External CLI bridges",
		badge:      badge + " " + navGlyph,
		badgeStyle: bStyle,
		keywords:   "agent hooks claude gemini codex cursor opencode pi agy harnesses lifecycle",
		action: func() {
			a.refreshConfigHarnesses(v)
			v.push(configPageFrame{kind: configPageHooks})
		},
	}
}

func (a *App) buildHooksConfigItems(v *configPaneView) []configItem {
	if !v.harnessesDone && !v.harnessesLoading {
		a.refreshConfigHarnesses(v)
	}
	scope := "user"
	scopeDetail := "User-wide (~/.claude, etc.)"
	if v.hookProjectScope {
		scope = "project"
		wsRoot := "."
		if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
			wsRoot = shortenHomePath(ws.Root)
		}
		scopeDetail = fmt.Sprintf("Project (%s)", wsRoot)
	}

	items := []configItem{
		{
			id:         "hooks.scope",
			category:   "Hooks",
			label:      "Hook Install Scope",
			detail:     scopeDetail,
			badge:      scope,
			badgeStyle: "accent",
			action: func() {
				v.hookProjectScope = !v.hookProjectScope
				a.refreshConfigHarnesses(v)
				nextScope := "user"
				if v.hookProjectScope {
					nextScope = "project"
				}
				a.Toast("Hook scope: " + nextScope)
			},
		},
	}

	pendingInstall := 0
	hookedCount := 0
	repairCount := 0
	for _, h := range v.harnesses {
		st := h
		if st.SupportsHook {
			if st.Hooked {
				hookedCount++
				if st.NeedsRepair {
					repairCount++
				}
			} else if st.Detected {
				pendingInstall++
			}
			lbl := st.Name
			badge := "install"
			bStyle := "accent"
			if st.Hooked && st.NeedsRepair {
				lbl = "! " + lbl
				badge = "needs repair · manage"
				bStyle = "warning"
			} else if st.Hooked {
				lbl = "* " + lbl
				badge = "hooked · uninstall"
				bStyle = "success"
			} else if !st.Detected {
				badge = "not found · install"
				bStyle = "muted"
			}
			var parts []string
			if st.Hooked && st.NeedsRepair && len(st.HookIssues) > 0 {
				parts = append(parts, st.HookIssues[0])
			} else {
				switch {
				case st.BinaryPath != "":
					parts = append(parts, "installed: "+shortenHomePath(st.BinaryPath))
				case st.ConfigDirHit:
					parts = append(parts, "config dir found")
				default:
					parts = append(parts, "not found in PATH")
				}
			}
			if st.SettingsPath != "" {
				parts = append(parts, a.formatHookDisplayPath(st.SettingsPath))
			}
			items = append(items, configItem{
				id:         "hooks.ext." + st.ID,
				category:   "Hooks",
				label:      lbl,
				detail:     strings.Join(parts, " · "),
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					if st.SettingsPath == "" {
						a.Toast("Could not resolve settings path for " + st.Name)
						return
					}
					if st.Hooked && st.NeedsRepair {
						a.openManageRepairHookModal(v, st, scope)
						return
					}
					if st.Hooked {
						a.confirmUninstallSingleHook(v, st, scope)
						return
					}
					a.installSingleHook(v, st)
				},
			})
			continue
		}

		detail := shortenHomePath(st.BinaryPath)
		if st.Note != "" {
			if detail != "" {
				detail += " · " + st.Note
			} else {
				detail = st.Note
			}
		}
		items = append(items, configItem{
			id:         "hooks.cli." + st.ID,
			category:   "Hooks",
			label:      st.Name,
			detail:     detail,
			badge:      "detected",
			badgeStyle: "muted",
			action: func() {
				a.Toast(fmt.Sprintf("%s detected (%s) — run in a terminal pane", st.Name, shortenHomePath(st.BinaryPath)))
			},
		})
	}

	if repairCount > 0 {
		items = append(items, configItem{
			id:         "hooks.repairAll",
			category:   "Hooks",
			label:      fmt.Sprintf("! Repair Outdated Hooks (%d)", repairCount),
			detail:     fmt.Sprintf("Fix outdated hooks (%s)", scope),
			badge:      "Repair All",
			badgeStyle: "warning",
			action: func() {
				var missingBin string
				repaired, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Hooked || !st.NeedsRepair || st.SettingsPath == "" {
						continue
					}
					hookBin, resolved := config.ResolveHookBinary(st.ID, "")
					if !resolved {
						missingBin = hookBin
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, hookBin, false); err != nil {
						failed++
					} else {
						repaired++
					}
				}
				a.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Repaired %d hook(s), %d failed", repaired, failed))
				} else if missingBin != "" {
					a.Toast(fmt.Sprintf("Repaired %d hook(s) (warning: %q not in PATH)", repaired, missingBin))
				} else {
					a.Toast(fmt.Sprintf("Repaired %d harness hook(s)", repaired))
				}
			},
		})
	}

	if pendingInstall > 0 {
		items = append(items, configItem{
			id:         "hooks.installAll",
			category:   "Hooks",
			label:      fmt.Sprintf("+ Install Hooks for All Detected (%d)", pendingInstall),
			detail:     fmt.Sprintf("Install all detected (%s)", scope),
			badge:      "Install All",
			badgeStyle: "accent",
			action: func() {
				var missingBin string
				installed, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Detected || st.Hooked || st.SettingsPath == "" {
						continue
					}
					hookBin, resolved := config.ResolveHookBinary(st.ID, "")
					if !resolved {
						missingBin = hookBin
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, hookBin, false); err != nil {
						failed++
					} else {
						installed++
					}
				}
				a.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Installed %d hook(s), %d failed", installed, failed))
				} else if missingBin != "" {
					a.Toast(fmt.Sprintf("Installed hooks for %d harness(es) (warning: %q not in PATH)", installed, missingBin))
				} else {
					a.Toast(fmt.Sprintf("Installed hooks for %d detected harness(es)", installed))
				}
			},
		})
	}
	if hookedCount > 0 {
		items = append(items, configItem{
			id:         "hooks.test",
			category:   "Hooks",
			label:      fmt.Sprintf("▶ Test Installed Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Run hook diagnostics (%s)", scope),
			badge:      "Test",
			badgeStyle: "accent",
			action: func() {
				var hooked []config.ExternalHarnessStatus
				for _, st := range v.harnesses {
					if st.SupportsHook && st.Hooked {
						hooked = append(hooked, st)
					}
				}
				a.openHookDiagnosticsModal(v, hooked)
			},
		})
		items = append(items, configItem{
			id:         "hooks.uninstallAll",
			category:   "Hooks",
			label:      fmt.Sprintf("× Uninstall All Dodo Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Remove all hooks (%s)", scope),
			badge:      "Uninstall All",
			badgeStyle: "warning",
			action: func() {
				a.confirmUninstallAllHooks(v, scope)
			},
		})
	}
	items = append(items, configItem{
		id:         "hooks.rescan",
		category:   "Hooks",
		label:      "↻ Rescan Installed Harnesses",
		detail:     "Re-detect CLI tools",
		badge:      "Rescan",
		badgeStyle: "muted",
		action: func() {
			a.refreshConfigHarnesses(v)
			det, hk, rep := 0, 0, 0
			for _, st := range v.harnesses {
				if st.Detected {
					det++
				}
				if st.Hooked {
					hk++
					if st.NeedsRepair {
						rep++
					}
				}
			}
			if rep > 0 {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked (%d need repair)", det, hk, rep))
			} else {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked", det, hk))
			}
		},
	})

	hooksFromProject := a.cfg.Sources["nativeAgent.hooks"] == config.SourceProject
	for i, hk := range a.cfg.NativeAgent.Hooks {
		idx := i
		h := hk
		tool := fallback(h.MatchTool, "*")
		cmdSummary := h.Command
		if len(h.Args) > 0 {
			cmdSummary += " " + strings.Join(h.Args, " ")
		}
		detail := fmt.Sprintf("%s · %ds", cmdSummary, h.EffectiveTimeoutSec())
		srcTag := ""
		if hooksFromProject {
			srcTag = "[project]"
			detail += " · defined in project config"
		}
		items = append(items, configItem{
			id:         fmt.Sprintf("hooks.native.%d", idx),
			category:   "Hooks",
			label:      fmt.Sprintf("[dodo] %s (%s)", h.Event, tool),
			detail:     detail,
			badge:      boolBadge(!h.Disabled),
			badgeStyle: boolBadgeStyle(!h.Disabled),
			sourceTag:  srcTag,
			modified:   true,
			action: func() {
				if hooksFromProject {
					a.Toast("Hook is defined in " + filepath.Base(a.cfg.ProjectFilePath) + " — edit project config directly")
					return
				}
				a.openManageLifecycleHookModal(v, idx, h)
			},
		})
	}
	items = append(items, configItem{
		id:         "hooks.native.add",
		category:   "Hooks",
		label:      "+ Add Dodo Lifecycle Hook…",
		detail:     "Add shell hook",
		badge:      "Add Hook",
		badgeStyle: "accent",
		action: func() {
			a.openAddLifecycleHookModal(v)
		},
	})
	return items
}

var lifecycleHookEvents = []struct {
	id, detail string
}{
	{"PreToolUse", "Run before a Native Agent tool executes"},
	{"PostToolUse", "Run after a Native Agent tool finishes"},
	{"PostEdit", "Run after file edits (e.g. gofmt / prettier / linter)"},
	{"Stop", "Run when a Native Agent turn finishes"},
}

func (a *App) openAddLifecycleHookModal(v *configPaneView) {
	items := make([]ModalItem, 0, len(lifecycleHookEvents))
	for _, ev := range lifecycleHookEvents {
		eventID := ev.id
		items = append(items, ModalItem{
			Label:  eventID,
			Detail: ev.detail,
			Action: func() {
				v.startEdit(&configInlineEdit{
					title:       "Hook Command (" + eventID + ")",
					placeholder: `e.g. gofmt -w $DODO_FILE  or  "/path/with space/hook.sh" "--dir" "/tmp/My Project"`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							v.setEditError(err.Error())
							a.Toast(err.Error())
							return false
						}
						if len(fields) == 0 || strings.TrimSpace(fields[0]) == "" {
							v.setEditError("Enter a command to execute")
							a.Toast("Enter a command to execute")
							return false
						}
						hk := config.AgentHookConfig{
							Event:   eventID,
							Command: fields[0],
							Args:    fields[1:],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.Hooks = append(c.Hooks, hk)
							return nil
						}); err != nil {
							v.setEditError(err.Error())
							a.Toast("Save hook failed: " + err.Error())
							return false
						}
						a.Toast("Added lifecycle hook: " + eventID)
						return true
					},
				})
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Add Dodo Lifecycle Hook",
		Placeholder: "Select hook event…",
		Hint:        "Enter chooses event · Esc cancels",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) openManageLifecycleHookModal(v *configPaneView, idx int, h config.AgentHookConfig) {
	tool := fallback(h.MatchTool, "*")
	argsJSON := formatArgsJSON(h.Args)
	cmdLine := h.Command
	if len(h.Args) > 0 {
		cmdLine += " " + argsJSON
	}
	toggleLbl := "Disable Hook"
	if h.Disabled {
		toggleLbl = "Enable Hook"
	}
	a.openModal(&Modal{
		Title: fmt.Sprintf("Lifecycle Hook: %s (%s)", h.Event, tool),
		BodyLines: []string{
			"Command: " + fallback(h.Command, "(unset)"),
			"Args:    " + argsJSON,
			fmt.Sprintf("Matcher: %s · Timeout: %ds · Status: %s", tool, h.EffectiveTimeoutSec(), boolBadge(!h.Disabled)),
		},
		Hint: "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  toggleLbl,
				Detail: "Switch this lifecycle hook ON / OFF in config.json",
				Badge:  boolBadge(h.Disabled),
				Action: func() {
					nextDisabled := !h.Disabled
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						if idx < 0 || idx >= len(c.Hooks) {
							return fmt.Errorf("hook index %d out of range", idx)
						}
						c.Hooks[idx].Disabled = nextDisabled
						return nil
					}); err != nil {
						a.Toast("Save hook failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("Hook %s: %s", h.Event, boolBadge(!nextDisabled)))
				},
			},
			{
				Label:  "Change Event…",
				Detail: "Switch hook trigger event without deleting (" + h.Event + ")",
				Badge:  h.Event,
				Action: func() {
					evItems := make([]ModalItem, 0, len(lifecycleHookEvents))
					for _, ev := range lifecycleHookEvents {
						evID := ev.id
						evItems = append(evItems, ModalItem{
							Label:  evID,
							Detail: ev.detail,
							Action: func() {
								if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
									if idx < 0 || idx >= len(c.Hooks) {
										return fmt.Errorf("hook index %d out of range", idx)
									}
									c.Hooks[idx].Event = evID
									return nil
								}); err != nil {
									a.Toast("Save hook failed: " + err.Error())
									return
								}
								a.Toast("Updated hook event: " + evID)
							},
						})
					}
					a.openModal(&Modal{
						Title:       "Select Hook Event",
						Items:       evItems,
						NoBack:      true,
						mouseSelect: true,
					})
				},
			},
			{
				Label:  "Edit Command…",
				Detail: fallback(h.Command, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Hook Command (" + h.Event + ")",
						placeholder: "Executable path or command name",
						value:       h.Command,
						onSubmit: func(raw string) bool {
							cmd := strings.TrimSpace(raw)
							if cmd == "" {
								v.setEditError("Command is required")
								a.Toast("Command is required")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].Command = cmd
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook command")
							return true
						},
					})
				},
			},
			{
				Label:  "Edit Arguments…",
				Detail: argsJSON,
				Badge:  "JSON",
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Hook Arguments (" + h.Event + ")",
						placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
						value:       argsJSON,
						onSubmit: func(raw string) bool {
							args, err := parseArgsJSON(raw)
							if err != nil {
								v.setEditError("Invalid args: " + err.Error())
								a.Toast("Invalid args: " + err.Error())
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].Args = args
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook arguments")
							return true
						},
					})
				},
			},
			{
				Label:  "Edit Tool Matcher…",
				Detail: "Exact tool name (e.g. Bash, Write, Edit) or * for all tools",
				Badge:  tool,
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Tool Matcher (" + h.Event + ")",
						placeholder: "* or tool name (empty = all)",
						value:       h.MatchTool,
						onSubmit: func(raw string) bool {
							m := strings.TrimSpace(raw)
							if m == "*" {
								m = ""
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].MatchTool = m
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook matcher: " + fallback(m, "*"))
							return true
						},
					})
				},
			},
			{
				Label:  "Edit Timeout (sec)…",
				Detail: "0 = default 15s (1..120s)",
				Badge:  fmt.Sprintf("%ds", h.EffectiveTimeoutSec()),
				Action: func() {
					v.startEdit(&configInlineEdit{
						title:       "Hook Timeout (seconds)",
						placeholder: "0 = default 15s (1..120)",
						value:       strconv.Itoa(h.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 120 {
								v.setEditError("Enter seconds between 0 and 120")
								a.Toast("Enter seconds between 0 and 120")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].TimeoutSec = n
								return nil
							}); err != nil {
								v.setEditError(err.Error())
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("Hook timeout: %ds", n))
							return true
						},
					})
				},
			},
			{
				Label:  "Delete Hook…",
				Detail: "Remove this hook from nativeAgent.hooks in config.json",
				Badge:  "Delete",
				Action: func() {
					a.openConfirmDetailsModal(
						"Delete Lifecycle Hook?",
						[]string{
							fmt.Sprintf("Event:   %s (%s)", h.Event, tool),
							fmt.Sprintf("Command: %s", cmdLine),
						},
						"Yes, delete hook",
						func() {
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks = append(c.Hooks[:idx], c.Hooks[idx+1:]...)
								return nil
							}); err != nil {
								a.Toast("Delete hook failed: " + err.Error())
								return
							}
							a.Toast("Deleted lifecycle hook: " + h.Event)
						},
					)
				},
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) installSingleHook(v *configPaneView, st config.ExternalHarnessStatus) {
	bin, resolved := config.ResolveHookBinary(st.ID, "")
	res, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false)
	if err != nil {
		a.Toast("Install failed: " + err.Error())
		return
	}
	a.refreshConfigHarnesses(v)
	if res.AlreadyInstalled {
		a.Toast(st.Name + " hook already installed and up to date")
		return
	}
	msg := fmt.Sprintf("Installed %s hooks (%s)", st.Name, a.formatHookDisplayPath(res.Path))
	if res.Updated > 0 && res.Added == 0 {
		msg = fmt.Sprintf("Repaired %d %s hook(s) (%s)", res.Updated, st.Name, a.formatHookDisplayPath(res.Path))
	} else if res.Updated > 0 {
		msg = fmt.Sprintf("Installed %d & repaired %d %s hook(s) (%s)", res.Added, res.Updated, st.Name, a.formatHookDisplayPath(res.Path))
	}
	if !resolved {
		msg += fmt.Sprintf(" · warning: %q not in PATH", bin)
	}
	a.Toast(msg)
}

func (a *App) openManageRepairHookModal(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", a.formatHookDisplayPath(st.SettingsPath)),
		"Detected issue(s):",
	}
	for _, issue := range st.HookIssues {
		lines = append(lines, "  ! "+issue)
	}
	a.openModal(&Modal{
		Title:     "Manage " + st.Name + " Hooks",
		BodyLines: lines,
		Hint:      "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  "Repair / Upgrade Hooks",
				Detail: "Fix invalid matchers, missing events, and resolve dodo binary path",
				Badge:  "Repair",
				Action: func() { a.installSingleHook(v, st) },
			},
			{
				Label:  "Test Hook Diagnostics",
				Detail: "Check settings file, binary path, and daemon reachability",
				Badge:  "Test",
				Action: func() { a.openHookDiagnosticsModal(v, []config.ExternalHarnessStatus{st}) },
			},
			{
				Label:  "Uninstall Hooks…",
				Detail: "Preview entries to remove and confirm",
				Badge:  "Uninstall",
				Action: func() { a.confirmUninstallSingleHook(v, st, scope) },
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) confirmUninstallSingleHook(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
	if err != nil {
		a.Toast("Uninstall preview failed: " + err.Error())
		return
	}
	if plan.NotFound || plan.Removed == 0 {
		a.refreshConfigHarnesses(v)
		a.Toast("No removable Dodo hooks found for " + st.Name)
		return
	}
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", a.formatHookDisplayPath(plan.Path)),
		fmt.Sprintf("Will remove %d Dodo hook(s):", plan.Removed),
	}
	lines = append(lines, wrapHookEventLines(plan.RemovedEvents, 64)...)
	if cmd := uniqueHookCommandsSummary(plan.RemovedEntries); cmd != "" {
		lines = append(lines, "Command: "+cmd)
	}
	if plan.PreservedUser {
		lines = append(lines, "(Other user settings & custom hooks will be preserved.)")
	}
	if plan.SkippedCombined > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d combined shell command(s) will be kept untouched.", plan.SkippedCombined))
	}

	a.openConfirmDetailsModal(
		"Confirm Uninstall: "+st.Name+" Hooks",
		lines,
		fmt.Sprintf("Yes, remove %d hook(s)", plan.Removed),
		func() {
			res, uErr := config.UninstallExternalHook(st.ID, st.SettingsPath)
			if uErr != nil {
				a.Toast("Uninstall failed: " + uErr.Error())
				return
			}
			a.refreshConfigHarnesses(v)
			if res.Removed == 0 {
				a.Toast("No Dodo hook removed for " + st.Name)
				return
			}
			dispPath := a.formatHookDisplayPath(res.Path)
			evSummary := strings.Join(res.RemovedEvents, ", ")
			a.Toast(fmt.Sprintf("Uninstalled %s (%d hook(s)) from %s [%s]", st.Name, res.Removed, dispPath, evSummary))
			summaryLines := []string{
				fmt.Sprintf("Deleted %d Dodo hook(s) for %s:", res.Removed, st.Name),
				fmt.Sprintf("File: %s", dispPath),
				"Removed events:",
			}
			summaryLines = append(summaryLines, wrapHookEventLines(res.RemovedEvents, 64)...)
			if res.PreservedUser {
				summaryLines = append(summaryLines, "(Other user settings & custom hooks were preserved.)")
			}
			a.openInfoModal("Uninstalled "+st.Name+" Hooks", summaryLines)
		},
	)
}

func (a *App) confirmUninstallAllHooks(v *configPaneView, scope string) {
	type plannedHarness struct {
		status config.ExternalHarnessStatus
		plan   config.UninstallHookResult
	}
	var planned []plannedHarness
	var skipped []string
	totalEntries := 0
	for _, st := range v.harnesses {
		if !st.SupportsHook || !st.Hooked || st.SettingsPath == "" {
			continue
		}
		plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", st.Name, err))
			continue
		}
		if plan.Removed == 0 {
			continue
		}
		planned = append(planned, plannedHarness{status: st, plan: plan})
		totalEntries += plan.Removed
	}
	if len(planned) == 0 {
		if len(skipped) > 0 {
			a.Toast("Cannot auto-uninstall: " + skipped[0])
		} else {
			a.Toast("No removable Dodo hooks found")
		}
		return
	}

	lines := []string{
		fmt.Sprintf("Will remove %d Dodo hook(s) across %d file(s) (%s scope):", totalEntries, len(planned), scope),
	}
	for _, item := range planned {
		lines = append(lines, fmt.Sprintf("  • %s — %s (%d: %s)",
			item.status.Name,
			a.formatHookDisplayPath(item.plan.Path),
			item.plan.Removed,
			strings.Join(item.plan.RemovedEvents, ", "),
		))
	}
	for _, sk := range skipped {
		lines = append(lines, "  ! Skipped "+sk)
	}
	lines = append(lines, "(Other user settings & custom hooks will be preserved.)")

	a.openConfirmDetailsModal(
		fmt.Sprintf("Confirm Uninstall All (%d harness(es))", len(planned)),
		lines,
		fmt.Sprintf("Yes, remove %d hook(s) from %d file(s)", totalEntries, len(planned)),
		func() {
			var deletedLines []string
			var failedLines []string
			removedFiles := 0
			removedEntries := 0
			for _, item := range planned {
				res, err := config.UninstallExternalHook(item.status.ID, item.status.SettingsPath)
				if err != nil {
					failedLines = append(failedLines, fmt.Sprintf("  ! %s: %v", item.status.Name, err))
					continue
				}
				if res.Removed > 0 {
					removedFiles++
					removedEntries += res.Removed
					deletedLines = append(deletedLines, fmt.Sprintf("  • %s — %s (%d: %s)",
						item.status.Name,
						a.formatHookDisplayPath(res.Path),
						res.Removed,
						strings.Join(res.RemovedEvents, ", "),
					))
				}
			}
			a.refreshConfigHarnesses(v)
			if len(failedLines) > 0 {
				a.Toast(fmt.Sprintf("Uninstalled %d hook(s) from %d file(s), %d failed", removedEntries, removedFiles, len(failedLines)))
			} else {
				a.Toast(fmt.Sprintf("Uninstalled %d Dodo hook(s) from %d file(s)", removedEntries, removedFiles))
			}
			summary := []string{
				fmt.Sprintf("Removed %d Dodo hook(s) from %d file(s):", removedEntries, removedFiles),
			}
			summary = append(summary, deletedLines...)
			summary = append(summary, failedLines...)
			summary = append(summary, "(Other user settings & custom hooks were preserved.)")
			a.openInfoModal("Uninstall Complete", summary)
		},
	)
}

func (a *App) openHookDiagnosticsModal(v *configPaneView, targets []config.ExternalHarnessStatus) {
	a.refreshConfigHarnesses(v)
	byID := map[string]config.ExternalHarnessStatus{}
	for _, h := range v.harnesses {
		byID[h.ID] = h
	}
	var lines []string
	if a.daemon != nil {
		lines = append(lines, "[OK] Dodo daemon active (external hooks can reach this session)")
	} else {
		lines = append(lines, "! Running without daemon (--no-daemon): external hooks cannot connect")
	}
	for _, orig := range targets {
		st := orig
		if refreshed, ok := byID[orig.ID]; ok {
			st = refreshed
		}
		if !st.Hooked {
			lines = append(lines, fmt.Sprintf("! %s: not installed (%s)", st.Name, a.formatHookDisplayPath(st.SettingsPath)))
			continue
		}
		if st.NeedsRepair && len(st.HookIssues) > 0 {
			lines = append(lines, fmt.Sprintf("[FAIL] %s (%s): %s", st.Name, a.formatHookDisplayPath(st.SettingsPath), st.HookIssues[0]))
		} else {
			lines = append(lines, fmt.Sprintf("[OK] %s (%s): %d event(s) healthy", st.Name, a.formatHookDisplayPath(st.SettingsPath), len(st.HookEvents)))
		}
	}
	lines = append(lines, "(Tip: run `dodo hook test claude` in terminal for a full live round-trip.)")
	a.openInfoModal("Agent Hook Diagnostics", lines)
}

func (a *App) formatHookDisplayPath(p string) string {
	if p == "" {
		return ""
	}
	if a.mgr != nil {
		if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
			prefix := ws.Root
			if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
				prefix += string(os.PathSeparator)
			}
			if strings.HasPrefix(p, prefix) {
				return "./" + strings.TrimPrefix(p, prefix)
			}
		}
	}
	short := shortenHomePath(p)
	if len(short) <= 56 {
		return short
	}
	sep := string(os.PathSeparator)
	parts := strings.Split(short, sep)
	if len(parts) >= 3 {
		return "…" + sep + strings.Join(parts[len(parts)-2:], sep)
	}
	return short
}

func wrapHookEventLines(events []string, maxWidth int) []string {
	if len(events) == 0 {
		return nil
	}
	var lines []string
	cur := "  • "
	for i, ev := range events {
		sep := ""
		if cur != "  • " {
			sep = ", "
		}
		if cur != "  • " && len(cur)+len(sep)+len(ev) > maxWidth {
			lines = append(lines, cur)
			cur = "  • " + ev
		} else {
			cur += sep + ev
		}
		if i == len(events)-1 {
			lines = append(lines, cur)
		}
	}
	return lines
}

func uniqueHookCommandsSummary(entries []config.RemovedHookEntry) string {
	var cmds []string
	seen := map[string]bool{}
	for _, e := range entries {
		c := strings.TrimSpace(e.Command)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		cmds = append(cmds, c)
	}
	if len(cmds) == 0 {
		return ""
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return fmt.Sprintf("%s (+%d more)", cmds[0], len(cmds)-1)
}
