package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/tui"
	"github.com/gdamore/tcell/v3"
)

var (
	version = "0.1.6"
	buildID = "dev"
)

func main() {
	if len(os.Args) >= 3 && os.Args[1] == daemon.SpawnHelperArg {
		if err := daemon.RunSpawnHelper(os.Args[2:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	code, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dodo:", err)
		if code == 0 {
			code = 1
		}
		os.Exit(code)
	}
	if code != 0 {
		os.Exit(code)
	}
}

func checkInteractiveLaunch() error {
	if strings.TrimSpace(os.Getenv("DODO_PANE_REF")) != "" || strings.TrimSpace(os.Getenv("DODO_PANE_UID")) != "" {
		return errors.New("cannot start a nested Dodo UI inside a Dodo pane. Use dodo mux split or open Dodo in an external terminal")
	}
	return nil
}

func repairStartupHooks(root string) {
	if err := config.RepairExternalHookBinaries(root); err != nil {
		fmt.Fprintln(os.Stderr, "dodo: hook repair failed:", err)
	}
}

func run() (int, error) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "run", "task", "worker", "gate", "workflow":
			return orchestrationCLI(os.Args[1:])
		}
	}

	if len(os.Args) >= 2 && (os.Args[1] == "mux" || os.Args[1] == "mx") {
		return runMuxCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "hook" {
		return runHookCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "inbox" {
		return runInboxCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "group" {
		return runGroupCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "mcp" {
		return runMCPCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "config" {
		return runConfigCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && (os.Args[1] == "search-sessions" || os.Args[1] == "search") {
		return runSearchSessionsCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "daemon" {
		return runDaemonSubcommandCLI(os.Args[2:])
	}
	if len(os.Args) >= 2 && os.Args[1] == "--desktop-engine" {
		return runDesktopEngineCLI(os.Args[2:])
	}

	cfgFlag := flag.String("config", config.ResolveGlobalConfigPath(""), "configuration file")
	doctor := flag.Bool("doctor", false, "check toolchain and built-in dodo agent")
	noDaemon := flag.Bool("no-daemon", false, "run directly in foreground without background daemon")
	noSession := flag.Bool("no-session", false, "skip automatic session restoration on startup")
	resumeFlag := flag.String("resume", "", "resume a saved Native Agent session on startup (session ID or 'latest')")
	listDaemons := flag.Bool("list-daemons", false, "list running background project daemons")
	killDaemon := flag.Bool("kill-daemon", false, "stop the background daemon matching the current or given directory")
	killAllDaemons := flag.Bool("kill-all-daemons", false, "stop all running background daemons")
	force := flag.Bool("force", false, "force stop background daemon(s)")
	remoteFlag := flag.String("remote", "", "attach to a remote dodo daemon over SSH (e.g. user@host or user@host:2222)")
	remoteBinFlag := flag.String("remote-bin", "", "remote dodo executable path when using --remote (default \"dodo\")")
	showVersion := flag.Bool("version", false, "print version")

	// Built-in dodo agent headless CLI flags.
	agentRun := flag.String("agent-run", "", "run the built-in dodo agent headlessly on a single prompt ("+agentRunExitCodeHelp+")")
	agentMode := flag.String("agent-mode", "", "override dodo mode for --agent-run (auto|plan|ask|bypass)")
	agentProvider := flag.String("agent-provider", "", "override dodo LLM provider ID for --agent-run")
	agentModel := flag.String("agent-model", "", "override dodo model ID for --agent-run")
	agentAutoApprove := flag.Bool("agent-auto-approve", false, "auto-approve tool permissions in --agent-run mode")
	agentTrustWorkspaceMCP := flag.Bool("agent-trust-workspace-mcp", false, "trust and launch workspace .dodo/mcp.json / .mcp.json servers during --agent-run")
	agentJSON := flag.Bool("agent-json", false, "emit NDJSON harness events to stdout during --agent-run")
	agentMaxSteps := flag.Int("agent-max-steps", -1, "optional per-turn model/tool step cap for --agent-run (-1 = use config, 0 = unlimited)")
	agentMaxCost := flag.Float64("agent-max-cost", -1, "optional estimated USD budget for --agent-run (-1 = use config, 0 = unlimited)")
	agentTimeout := flag.Duration("agent-timeout", 0, "optional wall-clock timeout for --agent-run, e.g. 30m (0 = none)")

	// Internal daemon launcher flags.
	daemonServe := flag.Bool("daemon-serve", false, "")
	daemonHeadless := flag.Bool("daemon-headless", false, "")
	daemonRestoreSession := flag.Bool("daemon-restore-session", false, "")
	daemonID := flag.String("daemon-id", "", "")
	daemonSock := flag.String("daemon-sock", "", "")
	daemonMeta := flag.String("daemon-meta", "", "")
	daemonReadyFD := flag.Int("daemon-ready-fd", -1, "")

	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: dodo [options] [directory]")
		fmt.Fprintln(os.Stderr, "       dodo --remote <user@host[:port]> [remote-dir]")
		fmt.Fprintln(os.Stderr, "       dodo mux [--remote <host>] <command> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo search-sessions <query> [--all] [--role user|assistant|tool] [--regex] [--json]")
		fmt.Fprintln(os.Stderr, "       dodo hook <emit|config|install|uninstall|status|test> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo run|task|worker|gate|workflow --help")
		fmt.Fprintln(os.Stderr, "       dodo inbox <list|send|ack|watch|clear|path> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo group <create|list|show|add|remove|send|reply|history|continue|stop|watch> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo mcp <group|print-config> [args...]")
		fmt.Fprintln(os.Stderr, "       dodo config <path|schema|validate|effective|reload|secret|mcp-secret|secret-backend> [args...]")
		fmt.Fprintln(os.Stderr, "")
		flag.VisitAll(func(f *flag.Flag) {
			if strings.HasPrefix(f.Name, "daemon-") {
				return
			}
			s := fmt.Sprintf("  -%s", f.Name)
			name, usage := flag.UnquoteUsage(f)
			if name != "" {
				s += " " + name
			}
			if len(s) <= 4 {
				s += "\t"
			} else {
				s += "\n    \t"
			}
			s += usage
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
				s += fmt.Sprintf(" (default %q)", f.DefValue)
			}
			fmt.Fprintln(os.Stderr, s)
		})
	}
	flag.Parse()

	if *showVersion {
		if buildID != "" && buildID != "dev" {
			fmt.Printf("dodo %s (%s)\n", version, buildID)
		} else {
			fmt.Println("dodo", version)
		}
		return 0, nil
	}

	cfgPath := *cfgFlag
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}

	if *daemonServe {
		if err := runDaemonServer(cfgPath, *daemonHeadless, *noSession, *daemonRestoreSession, strings.TrimSpace(*resumeFlag), *daemonID, *daemonSock, *daemonMeta, *daemonReadyFD, flag.Arg(0)); err != nil {
			return 1, err
		}
		return 0, nil
	}

	if *listDaemons {
		return 0, cmdListDaemons(cfgPath)
	}
	if *killAllDaemons {
		return 0, cmdKillAllDaemons(cfgPath, *force)
	}
	if *killDaemon {
		return 0, cmdKillDaemon(cfgPath, flag.Arg(0), *force)
	}

	posArg := flag.Arg(0)
	if strings.TrimSpace(*remoteFlag) != "" || (!*doctor && strings.TrimSpace(*agentRun) == "") {
		if err := checkInteractiveLaunch(); err != nil {
			return 1, err
		}
	}
	if strings.TrimSpace(*remoteFlag) != "" {
		spec, err := daemon.ParseSSHRemote(*remoteFlag)
		if err != nil {
			return 1, err
		}
		if strings.TrimSpace(posArg) != "" {
			spec.Dir = strings.TrimSpace(posArg)
		}
		if strings.TrimSpace(*remoteBinFlag) != "" {
			spec.RemoteBin = strings.TrimSpace(*remoteBinFlag)
		}
		spec.AutoStart = true
		return runRemoteAttach(daemon.FormatSSHRemoteEndpoint(spec), spec.Host, spec.Dir)
	}
	if !*doctor && strings.TrimSpace(*agentRun) == "" && !*noDaemon && daemon.Supported() {
		// Do not block attaching to an already-running daemon on a transient config edit error;
		// the daemon validates and displays reload banners cleanly on its own.
		return runWithDaemon(cfgPath, posArg, *noSession, strings.TrimSpace(*resumeFlag))
	}

	wsRoot, _ := resolveRootArg(posArg)
	var cliOverrides *config.CLIOverrides
	if strings.TrimSpace(*agentMode) != "" ||
		strings.TrimSpace(*agentProvider) != "" ||
		strings.TrimSpace(*agentModel) != "" ||
		*agentMaxSteps >= 0 ||
		*agentMaxCost >= 0 {
		ov := &config.CLIOverrides{
			Mode:       strings.TrimSpace(*agentMode),
			ProviderID: strings.TrimSpace(*agentProvider),
			Model:      strings.TrimSpace(*agentModel),
		}
		if *agentMaxSteps >= 0 {
			ms := *agentMaxSteps
			ov.MaxSteps = &ms
		}
		if *agentMaxCost >= 0 {
			mc := *agentMaxCost
			ov.MaxCostUSD = &mc
		}
		cliOverrides = ov
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
		CLIOverrides:  cliOverrides,
	})
	if err != nil {
		return 1, err
	}
	if *doctor {
		fmt.Print(config.DoctorWithOptions(cfg, config.DoctorOptions{
			WorkspaceRoot: wsRoot,
			Trusted:       config.IsLocalFolderTrusted(cfg.TrustedFolders, wsRoot),
		}))
		return 0, nil
	}
	if strings.TrimSpace(*agentRun) != "" {
		return runNativeAgentCLI(cfg, agentCLIOptions{
			Prompt:            *agentRun,
			Mode:              *agentMode,
			ProviderID:        *agentProvider,
			Model:             *agentModel,
			AutoApprove:       *agentAutoApprove,
			TrustWorkspaceMCP: *agentTrustWorkspaceMCP,
			JSONOutput:        *agentJSON,
			Workspace:         posArg,
			MaxSteps:          *agentMaxSteps,
			MaxCostUSD:        *agentMaxCost,
			Timeout:           *agentTimeout,
		})
	}
	if *noDaemon || !daemon.Supported() {
		return 0, runStandalone(cfg, posArg, strings.TrimSpace(*resumeFlag))
	}
	return runWithDaemon(cfgPath, posArg, *noSession, strings.TrimSpace(*resumeFlag))
}

func resolveRootArg(arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return os.Getwd()
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err == nil && !st.IsDir() {
		return filepath.Dir(abs), nil
	}
	return abs, nil
}

func runStandalone(cfg config.Config, target, resumeID string) error {
	root, err := resolveRootArg(target)
	if err != nil {
		return err
	}
	tty, err := tcell.NewDevTty()
	if err != nil {
		return err
	}
	repairStartupHooks(root)
	inputTTY := terminal.NewInputTty(tty, os.Getenv("TERM"))
	colorTTY := terminal.NewColorTty(inputTTY)
	screen, err := tcell.NewTerminfoScreenFromTty(colorTTY)
	if err != nil {
		_ = tty.Close()
		return err
	}
	if err = screen.Init(); err != nil {
		_ = tty.Close()
		return err
	}
	defer screen.Fini()
	defer colorTTY.DisableColorSchemeNotifications()
	if cfg.MouseCapture {
		screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	screen.EnablePaste()
	screen.EnableFocus()
	colorTTY.RequestColors()
	colorTTY.EnableColorSchemeNotifications()

	var appPtr atomic.Pointer[tui.App]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:   root,
		Config: cfg,
		OnChange: func() {
			if a := appPtr.Load(); a != nil {
				a.Notify()
			}
		},
		OnTermOutput: func() {
			if a := appPtr.Load(); a != nil {
				a.NotifyTerm()
			}
		},
		OnTermClipboard: func(text string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermClipboard(text)
			}
		},
		OnTermNotify: func(title, body string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermNotification(title, body)
			}
		},
		OnTermProgress: func(info terminal.ProgressInfo) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermProgress(info)
			}
		},
	})
	defer mgr.Close()

	startupToast := applyStartupResume(mgr, resumeID)
	app := tui.New(tui.AppOptions{
		Manager:      mgr,
		Config:       cfg,
		Screen:       screen,
		ColorTTY:     colorTTY,
		Version:      version,
		StartupToast: startupToast,
	})
	appPtr.Store(app)
	return app.Run(context.Background())
}

func applyStartupResume(mgr *core.WorkspaceManager, resumeID string) string {
	resumeID = strings.TrimSpace(resumeID)
	if mgr == nil || resumeID == "" {
		return ""
	}
	ws := mgr.ActiveWorkspace()
	if ws == nil || ws.PrimaryAgent() == nil {
		return ""
	}
	ag := ws.PrimaryAgent()
	if strings.EqualFold(resumeID, "latest") {
		sid, err := ag.ResumeLatestSession()
		if err != nil {
			return "Resume failed: " + err.Error()
		}
		return "Resumed session " + sid
	}
	if err := ag.ResumeSession(resumeID); err != nil {
		return "Resume failed: " + err.Error()
	}
	return "Resumed session " + resumeID
}

func runWithDaemon(cfgPath, targetArg string, noSession bool, resumeID string) (int, error) {
	root, file, err := daemon.ResolveTarget(targetArg)
	if err != nil {
		return 1, err
	}
	var notice daemon.DetachPayload
	var upgradeHint string
	for attempt := 0; attempt < 2; attempt++ {
		tty, err := tcell.NewDevTty()
		if err != nil {
			return 1, err
		}
		if attempt == 0 {
			repairStartupHooks(root)
		}
		sock, existing, hint, err := projectSocket(cfgPath, root, noSession, resumeID, false)
		if err != nil {
			_ = tty.Close()
			return 1, err
		}
		upgradeHint = hint
		var switched bool
		notice, switched, err = attachProjects(cfgPath, sock, root, file, tty)
		if err != nil && !switched && attempt == 0 && existing && daemon.IsRetryableAttachError(err) {
			upgradeHint = ""
			continue
		}
		if upgradeHint != "" {
			fmt.Fprintln(os.Stderr, "dodo:", upgradeHint)
		}
		if notice.Message != "" && (err == nil || notice.Message != err.Error()) {
			fmt.Fprintln(os.Stderr, notice.Message)
		}
		if err != nil {
			return 1, err
		}
		return notice.ExitCode, nil
	}
	return 1, err
}

// Normal launches may reuse a parent. An explicit project selection must
// never silently land in another checkout, even when nested under it.
func projectSocket(cfgPath, targetDir string, noSession bool, resumeID string, exact bool) (string, bool, string, error) {
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return "", false, "", err
	}
	var sockPath string
	var existing bool
	var upgradeHint string
	err = daemon.WithRegistryLock(runtimeDir, func() error {
		if exact {
			// Re-resolve under the registry lock, including paths from old history.
			targetDir = daemon.CanonicalPath(targetDir)
			if st, err := os.Stat(targetDir); err != nil || !st.IsDir() {
				return fmt.Errorf("invalid project directory %q", targetDir)
			}
			p, found, err := daemon.ProjectForRoot(cfgPath, targetDir)
			if err != nil {
				return err
			}
			if found {
				if !p.Switchable() {
					return fmt.Errorf("project unavailable or requires daemon upgrade: %s", targetDir)
				}
				if p.Running() {
					sockPath = p.Socket
					existing = true
					return nil
				}
			}
		} else {
			list, err := daemon.ListInDir(runtimeDir)
			if err != nil {
				return err
			}
			if match, ok := daemon.FindBestMatch(list, targetDir); ok {
				sockPath = match.SocketPath
				existing = true
				if mismatch, hint := daemon.CheckVersionUpgrade(match.Version, match.BuildID, match.BinaryHash, version, buildID, daemon.CurrentBinaryHash()); mismatch && hint != "" {
					upgradeHint = hint
				}
				return nil
			}
		}
		id, idErr := daemon.GenerateID()
		if idErr != nil {
			return idErr
		}
		sockPath = daemon.DaemonEndpoint(runtimeDir, cfgPath, id)
		metaPath := filepath.Join(runtimeDir, id+".json")
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		spawnArgs := []string{
			"--daemon-serve",
			"--daemon-id", id,
			"--daemon-sock", sockPath,
			"--daemon-meta", metaPath,
			"--config", cfgPath,
		}
		if noSession {
			spawnArgs = append(spawnArgs, "--no-session")
		}
		if resumeID != "" {
			spawnArgs = append(spawnArgs, "--resume", resumeID)
		}
		spawnArgs = append(spawnArgs, targetDir)
		return daemon.SpawnAndWait(exe, spawnArgs, 8*time.Second)
	})
	return sockPath, existing, upgradeHint, err
}

func attachProjects(cfg, sock, root, file string, tty tcell.Tty) (daemon.DetachPayload, bool, error) {
	views := map[string]daemon.DetachPayload{}
	var previous string
	var attachNotice string
	var fallbackErr error
	switched := false
	for {
		view := views[sock]
		if tty == nil {
			var err error
			tty, err = tcell.NewDevTty()
			if err != nil {
				if fallbackErr != nil {
					return daemon.DetachPayload{}, switched, fmt.Errorf("%w (reconnect failed: %v)", fallbackErr, err)
				}
				return daemon.DetachPayload{}, switched, err
			}
		}
		attached := false
		notice, err := daemon.AttachWithOptions(sock, root, file, tty, daemon.AttachOptions{
			WorkspaceMode: "ade",
			ProjectSwitch: true,
			ProjectView:   view.ProjectView,
			ViewWorkspace: view.ViewWorkspace,
			ViewTab:       view.ViewTab,
			Notice:        attachNotice,
			OnAttached: func() {
				attached = true
				fallbackErr = nil
			},
		})
		attachNotice = ""
		if err != nil {
			_ = tty.Close()
		}
		tty = nil
		if notice.Reason == daemon.DetachError {
			msg := strings.TrimSpace(notice.Message)
			if msg == "" {
				msg = "daemon error"
			}
			err = errors.New(msg)
		}
		if err == nil && notice.Reason != daemon.DetachProject {
			return notice, switched, nil
		}
		if err == nil {
			switched = true
			views[sock] = notice
			previous = sock
			root, file = notice.ProjectRoot, ""
			if st, statErr := os.Stat(root); !filepath.IsAbs(root) || statErr != nil || !st.IsDir() {
				err = fmt.Errorf("invalid project directory %q", root)
			} else {
				repairStartupHooks(root)
				sock, _, _, err = projectSocket(cfg, root, false, "", true)
			}
			if err == nil {
				continue
			}
			attached = false
		}
		if previous == "" {
			if fallbackErr != nil {
				return notice, switched, fmt.Errorf("%w (reconnect failed: %v)", fallbackErr, err)
			}
			return notice, switched, err
		}
		fallbackErr = err
		if attached {
			attachNotice = "Project disconnected: " + err.Error()
		} else {
			attachNotice = "Project switch failed: " + err.Error()
		}
		sock, root, file, previous = previous, "", "", ""
	}
}

func runDaemonServer(cfgPath string, headless, noSession, forceRestore bool, resumeID, id, sockPath, metaPath string, readyFD int, targetArg string) error {
	daemon.IgnoreSIGHUP()
	if id == "" || sockPath == "" || metaPath == "" {
		err := errors.New("missing internal daemon arguments")
		daemon.SignalReady(readyFD, err)
		return err
	}
	root, err := resolveRootArg(targetArg)
	if err != nil {
		daemon.SignalReady(readyFD, err)
		return err
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: root,
	})
	if err != nil {
		daemon.SignalReady(readyFD, err)
		return err
	}

	if headless {
		repairStartupHooks(root)
	}
	var appPtr atomic.Pointer[tui.App]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:       root,
		Config:     cfg,
		DaemonID:   id,
		DaemonSock: sockPath,
		OnChange: func() {
			if a := appPtr.Load(); a != nil {
				a.Notify()
			}
		},
		OnTermOutput: func() {
			if a := appPtr.Load(); a != nil {
				a.NotifyTerm()
			}
		},
		OnTermClipboard: func(text string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermClipboard(text)
			}
		},
		OnTermNotify: func(title, body string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermNotification(title, body)
			}
		},
		OnTermProgress: func(info terminal.ProgressInfo) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermProgress(info)
			}
		},
	})
	defer mgr.Close()

	var restoreSideOpen *bool
	var restoreSideW int
	var startupToast string
	var pauseAutoSave bool
	if !noSession && (forceRestore || cfg.SessionRestore != "off") {
		snapPath := mgr.SessionSnapshotPath()
		if snap, loadErr := core.LoadWorkbenchSnapshot(snapPath); loadErr == nil {
			mode := cfg.SessionRestore
			if forceRestore {
				mode = "auto"
			}
			switch mode {
			case "prompt":
				pauseAutoSave = true
				startupToast = "Saved session available — Ctrl+K -> Restore Last Snapshot (auto-save paused)"
			default: // "auto"
				if res, restErr := mgr.RestoreWorkbenchSnapshotWithOptions(context.Background(), snap, core.RestoreOptions{AsyncAgents: true, AsyncViews: !headless}); restErr == nil {
					restoreSideOpen = res.SidebarOpen
					restoreSideW = res.SidebarWidth
					startupToast = fmt.Sprintf("Restored session (%d workspace(s), %d tab(s), %d pane(s))", res.Workspaces, res.Tabs, res.Panes)
					if len(res.Warnings) > 0 {
						startupToast += " · " + res.Warnings[0]
					}
				}
			}
		} else if !os.IsNotExist(loadErr) {
			backupPath := fmt.Sprintf("%s.corrupt.%d", snapPath, time.Now().Unix())
			if renErr := os.Rename(snapPath, backupPath); renErr == nil {
				startupToast = fmt.Sprintf("Corrupt session snapshot backed up to %s", filepath.Base(backupPath))
			} else {
				startupToast = "Corrupt session snapshot skipped: " + loadErr.Error()
			}
		}
	}

	if msg := applyStartupResume(mgr, resumeID); msg != "" {
		if startupToast != "" {
			startupToast += " · " + msg
		} else {
			startupToast = msg
		}
	}

	srv, err := daemon.NewServer(id, sockPath, metaPath, cfgPath, version, root)
	if err != nil {
		daemon.SignalReady(readyFD, err)
		return err
	}
	srv.SetBuildIdentity(buildID, daemon.CurrentBinaryHash())
	defer srv.Close()

	app := tui.New(tui.AppOptions{
		Manager:                   mgr,
		Config:                    cfg,
		Daemon:                    srv,
		Headless:                  headless,
		Version:                   version,
		SessionAutoSave:           !noSession && cfg.SessionRestore != "off",
		PauseAutoSaveUntilRestore: pauseAutoSave,
		StartupToast:              startupToast,
		RestoreSidebarOpen:        restoreSideOpen,
		RestoreSidebarWidth:       restoreSideW,
	})
	appPtr.Store(app)

	attachTimeout := 15 * time.Second
	if headless {
		attachTimeout = 0
	}
	srv.Start(attachTimeout)
	daemon.SignalReady(readyFD, nil)
	return app.RunDaemon(context.Background())
}

func cmdListDaemons(cfgPath string) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := daemon.ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("No running dodo daemons.")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPID\tSTATE\tCLIENTS\tAGENTS\tTERMS\tROOT")
	for _, d := range list {
		state := "detached"
		if d.Attached {
			state = "attached"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%d\t%s\n", d.ID, d.PID, state, d.AttachedClients, d.ActiveAgents, d.Terminals, d.Root)
	}
	return tw.Flush()
}

func cmdKillDaemon(cfgPath, targetArg string, force bool) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	targetDir, _, err := daemon.ResolveTarget(targetArg)
	if err != nil {
		return err
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := daemon.ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	match, ok := daemon.FindBestMatch(list, targetDir)
	if !ok {
		return fmt.Errorf("no running daemon matches %s", targetDir)
	}
	if err := daemon.StopDaemon(match, force, 8*time.Second); err != nil {
		return err
	}
	clearDaemonSessionSnapshot(cfgPath, match.Root)
	fmt.Printf("Stopped Dodo daemon %s (%s)\n", match.ID, match.Root)
	return nil
}

func clearDaemonSessionSnapshot(cfgPath, root string) {
	if strings.TrimSpace(root) == "" {
		return
	}
	cfgDir := ""
	if strings.TrimSpace(cfgPath) != "" {
		cfgDir = filepath.Dir(cfgPath)
	}
	snapPath := core.DefaultSessionSnapshotPath(cfgDir, root)
	if snapPath != "" {
		_ = os.Remove(snapPath)
	}
}

func cmdKillAllDaemons(cfgPath string, force bool) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := daemon.ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("No running dodo daemons.")
		return nil
	}
	for _, d := range list {
		if err := daemon.StopDaemon(d, force, 8*time.Second); err != nil {
			return err
		}
		clearDaemonSessionSnapshot(cfgPath, d.Root)
		fmt.Printf("Stopped Dodo daemon %s (%s)\n", d.ID, d.Root)
	}
	return nil
}
