package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"dodo/internal/config"
	"dodo/internal/groupmcp"
)

func runMCPCLI(args []string) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMCPCLIWithContext(ctx, muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args, defaultMuxCLIEnv())
}

func runMCPCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return runMCPCLIWithContext(context.Background(), globals, args, env)
}

func runMCPCLIWithContext(ctx context.Context, globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if env.Stdin == nil {
		env.Stdin = os.Stdin
	}
	globals, args = peelGroupGlobals(globals, args)
	if len(args) == 0 {
		printMCPHelp(env.Stdout)
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]
	switch sub {
	case "help", "-h", "--help":
		printMCPHelp(env.Stdout)
		return 0, nil
	case "group":
		return mcpCmdGroup(ctx, globals, subArgs, env)
	case "print-config":
		return mcpCmdPrintConfig(globals, subArgs, env)
	default:
		return 1, fmt.Errorf("unknown mcp subcommand %q (run 'dodo mcp help')", sub)
	}
}

func printMCPHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo MCP Bridge — local stdio MCP server for external CLI agents

Usage:
  dodo mcp group [options]
  dodo mcp print-config [options]

Subcommands:
  group                      Start the local Group MCP stdio JSON-RPC 2.0 server
    --socket <path>          Explicit Dodo daemon Unix socket path
    --daemon <id>            Target Dodo daemon ID
    --dir <path>             Project directory to match a running Dodo daemon
    --config <path>          Dodo configuration file path

  print-config               Print a ready-to-use MCP configuration snippet
    --client <name>          Target client: generic|claude|codex|gemini|opencode|cursor (default generic)
    --dir <path>             Optional project directory passed via --dir
    --json                   Emit machine-readable JSON format
`)
}

func mcpCmdGroup(ctx context.Context, g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mcp group", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	opts := g
	fs.StringVar(&opts.SocketPath, "socket", g.SocketPath, "")
	fs.StringVar(&opts.DaemonID, "daemon", g.DaemonID, "")
	fs.StringVar(&opts.Dir, "dir", g.Dir, "")
	fs.StringVar(&opts.ConfigPath, "config", g.ConfigPath, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printMCPHelp(env.Stdout)
			return 0, nil
		}
		return 1, err
	}
	if len(pos) > 0 {
		return 1, fmt.Errorf("unexpected argument(s) for 'dodo mcp group': %s", strings.Join(pos, " "))
	}
	if opts.ConfigPath == "" {
		opts.ConfigPath = config.ResolveGlobalConfigPath("")
	}
	d, err := resolveMuxDaemon(opts)
	if err != nil {
		return 1, err
	}

	caller := groupmcp.CallerFromEnv()
	srv := groupmcp.NewServer(
		groupmcp.DaemonBackend{SocketPath: d.SocketPath},
		caller,
		groupmcp.Options{
			Version: version,
			Stderr:  env.Stderr,
		},
	)
	if err := srv.Serve(ctx, env.Stdin, env.Stdout); err != nil {
		return 1, err
	}
	return 0, nil
}

func mcpCmdPrintConfig(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mcp print-config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	client := fs.String("client", "generic", "")
	dir := fs.String("dir", g.Dir, "")
	asJSON := fs.Bool("json", g.JSON, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printMCPHelp(env.Stdout)
			return 0, nil
		}
		return 1, err
	}
	if len(pos) > 0 {
		return 1, fmt.Errorf("unexpected argument(s) for 'dodo mcp print-config': %s", strings.Join(pos, " "))
	}
	exe, err := resolveCurrentDodoExecutable()
	if err != nil {
		return 1, err
	}
	out, err := groupmcp.FormatClientConfig(groupmcp.PrintConfigOptions{
		Client:     *client,
		BinaryPath: exe,
		Dir:        *dir,
		JSON:       *asJSON,
	})
	if err != nil {
		return 1, err
	}
	if _, err := io.WriteString(env.Stdout, out); err != nil {
		return 1, err
	}
	return 0, nil
}

func resolveCurrentDodoExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	return exe, nil
}
