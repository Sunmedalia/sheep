package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/guiserver"
)

var (
	version = "0.1.13"
	buildID = "dev"
)

type runtimeEndpoint struct {
	PID   int    `json:"pid"`
	Addr  string `json:"addr"`
	Token string `json:"token"`
}

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "sheep-engine:", err)
		if code == 0 {
			code = 1
		}
		os.Exit(code)
	}
	if code != 0 {
		os.Exit(code)
	}
}

func run(args []string) (int, error) {
	if len(args) > 0 {
		switch args[0] {
		case "hook":
			return runHookCLI(args[1:])
		case "--version", "-version", "version":
			printVersion(os.Stdout)
			return 0, nil
		case "-h", "--help", "help":
			printUsage(os.Stdout)
			return 0, nil
		case "--desktop-engine":
			return runDesktopEngine(args[1:])
		}
		if !strings.HasPrefix(args[0], "-") {
			if len(args) == 1 {
				if st, err := os.Stat(args[0]); err == nil && st.IsDir() {
					return runDesktopEngine(args)
				}
			}
			return 2, fmt.Errorf("unknown subcommand %q (supported: --desktop-engine, hook, --version)", args[0])
		}
	}
	return runDesktopEngine(args)
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Sheep Engine — desktop backend and hook bridge

Usage:
  sheep-engine [--desktop-engine] [flags] [project-dir]
  sheep-engine hook emit [flags] [payload]
  sheep-engine --version
`)
}

func printVersion(w io.Writer) {
	if buildID != "" && buildID != "dev" {
		fmt.Fprintf(w, "sheep-engine %s (%s)\n", version, buildID)
		return
	}
	fmt.Fprintf(w, "sheep-engine %s\n", version)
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

func isTransientBinary(path string) bool {
	clean := strings.ToLower(filepath.Clean(path))
	base := strings.ToLower(filepath.Base(clean))
	return strings.Contains(clean, "go-build") || strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

func runtimeDirForConfig(cfgPath string) string {
	dir := filepath.Dir(cfgPath)
	if dir == "" || dir == "." {
		dir = filepath.Dir(config.ResolveGlobalConfigPath(""))
	}
	return filepath.Join(dir, "runtime")
}

func pruneStaleRuntimeEndpoints(dir string, keepPID int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "sheep-engine-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		data, rerr := os.ReadFile(full)
		if rerr != nil {
			continue
		}
		var other runtimeEndpoint
		if json.Unmarshal(data, &other) != nil || other.PID <= 0 {
			continue
		}
		if other.PID != keepPID && !daemon.ProcessAlive(other.PID) {
			_ = os.Remove(full)
		}
	}
}

func writeRuntimeEndpoint(cfgPath string, ep runtimeEndpoint) (string, error) {
	dir := runtimeDirForConfig(cfgPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)
	pruneStaleRuntimeEndpoints(dir, ep.PID)
	finalPath := filepath.Join(dir, fmt.Sprintf("sheep-engine-%d.json", ep.PID))
	data, err := json.Marshal(ep)
	if err != nil {
		return "", err
	}
	tmpPath := fmt.Sprintf("%s.tmp.%d", finalPath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return finalPath, nil
}

func runDesktopEngine(args []string) (int, error) {
	fs := flag.NewFlagSet("sheep-engine", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:0", "HTTP listen address (default loopback)")
	desktopOrigin := fs.String("desktop-origin", "", "comma-separated extra allowed origins for desktop WebView shell")
	printJSONReady := fs.Bool("json-ready", false, "print one-line JSON bootstrap metadata on stdout")
	cfgPath := fs.String("config", config.ResolveGlobalConfigPath(""), "configuration file")
	watchStdin := fs.Bool("watch-stdin", false, "exit gracefully when stdin reaches EOF (parent-death watchdog)")
	// Transition flags accepted for compatibility with existing launchers.
	_ = fs.Bool("no-daemon", true, "deprecated (engine always runs direct in-process)")
	_ = fs.Bool("multi-direct", true, "deprecated (engine always supports multi-project in-process)")
	showVersion := fs.Bool("version", false, "print version")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	if *showVersion {
		printVersion(os.Stdout)
		return 0, nil
	}
	if fs.NArg() > 1 {
		return 2, fmt.Errorf("unexpected extra arguments: %v", fs.Args()[1:])
	}

	absCfg := *cfgPath
	if a, err := filepath.Abs(absCfg); err == nil {
		absCfg = a
	}
	targetDir, err := resolveRootArg(fs.Arg(0))
	if err != nil {
		return 1, err
	}
	targetDir = daemon.CanonicalPath(targetDir)

	makeMgr := func(root string) (*core.WorkspaceManager, error) {
		cfg, err := config.LoadWithOptions(config.LoadOptions{
			GlobalPath:    absCfg,
			WorkspaceRoot: root,
		})
		if err != nil {
			return nil, err
		}
		return core.NewWorkspaceManager(core.ManagerOptions{
			Root:   root,
			Config: cfg,
		}), nil
	}

	mgr, err := makeMgr(targetDir)
	if err != nil {
		return 1, err
	}
	hub := guiserver.NewDirectHub(targetDir, mgr)
	hub.SetDirectFactory(makeMgr)
	defer hub.Close()

	var extraOrigins []string
	for _, raw := range strings.Split(*desktopOrigin, ",") {
		if t := strings.TrimSpace(raw); t != "" {
			extraOrigins = append(extraOrigins, t)
		}
	}
	const defaultProjectID = "local"
	srv, err := guiserver.New(guiserver.Options{
		ListenAddr:          *addr,
		Version:             version,
		Hub:                 hub,
		DefaultProjectID:    defaultProjectID,
		ExtraAllowedOrigins: extraOrigins,
		AllowQueryTokenWS:   len(extraOrigins) > 0,
	})
	if err != nil {
		return 1, err
	}
	if err := srv.Start(); err != nil {
		return 1, err
	}

	boundAddr := srv.Addr()
	if h, _, splitErr := net.SplitHostPort(boundAddr); splitErr == nil {
		lh := strings.Trim(strings.ToLower(h), "[]")
		if lh != "127.0.0.1" && lh != "localhost" && lh != "::1" {
			fmt.Fprintln(os.Stderr, "WARNING: binding sheep-engine to non-loopback address", boundAddr)
		}
	}

	exePath, _ := os.Executable()
	if abs, err := filepath.Abs(exePath); err == nil {
		exePath = abs
	}
	hub.SetHookBridge("http://"+boundAddr, srv.AuthToken(), exePath)

	runtimeFile, rerr := writeRuntimeEndpoint(absCfg, runtimeEndpoint{
		PID:   os.Getpid(),
		Addr:  boundAddr,
		Token: srv.AuthToken(),
	})
	if rerr != nil {
		fmt.Fprintln(os.Stderr, "sheep-engine: write runtime discovery file:", rerr)
	} else {
		defer func() { _ = os.Remove(runtimeFile) }()
	}

	if exePath != "" && !isTransientBinary(exePath) {
		go func() {
			if err := config.RepairExternalHookBinaries(targetDir); err != nil {
				fmt.Fprintln(os.Stderr, "sheep-engine: hook repair failed:", err)
			}
		}()
	}

	if *printJSONReady {
		fmt.Printf(`{"addr":%q,"token":%q,"defaultProjectId":%q}`+"\n", boundAddr, srv.AuthToken(), defaultProjectID)
	} else {
		fmt.Printf("Sheep desktop engine listening on http://%s\n", boundAddr)
	}

	stopCh := make(chan struct{}, 2)
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		<-sigCh
		select {
		case stopCh <- struct{}{}:
		default:
		}
	}()
	if *watchStdin {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			select {
			case stopCh <- struct{}{}:
			default:
			}
		}()
	}
	<-stopCh

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return 0, nil
}
