package groupmcp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// SupportedClients lists all external CLI clients supported by FormatClientConfig.
var SupportedClients = []string{"generic", "claude", "codex", "gemini", "opencode", "cursor"}

// PrintConfigOptions controls how dodo mcp print-config formats its snippet.
type PrintConfigOptions struct {
	Client     string
	BinaryPath string
	Dir        string
	JSON       bool
}

// DefaultCodexEnvVars lists the Dodo environment variables Codex must allowlist
// so stdio MCP subprocesses keep daemon discovery and pane identity.
var DefaultCodexEnvVars = []string{
	"DODO_DAEMON_SOCK",
	"DODO_DAEMON_ID",
	"DODO_PANE_UID",
	"DODO_PANE_REF",
	"DODO_GROUP_ID",
}

// FormatClientConfig generates a ready-to-use MCP configuration snippet pointing
// at opts.BinaryPath (normalized to an absolute path when possible).
func FormatClientConfig(opts PrintConfigOptions) (string, error) {
	client := strings.ToLower(strings.TrimSpace(opts.Client))
	if client == "" {
		client = "generic"
	}
	switch client {
	case "generic", "claude", "codex", "gemini", "opencode", "cursor":
	default:
		return "", fmt.Errorf("unsupported client %q (supported: %s)", opts.Client, strings.Join(SupportedClients, ", "))
	}

	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = "dodo"
	} else if filepath.IsAbs(bin) || strings.ContainsAny(bin, "/\\") {
		if abs, err := filepath.Abs(bin); err == nil {
			bin = abs
		}
	}

	args := []string{"mcp", "group"}
	if dir := strings.TrimSpace(opts.Dir); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		args = append(args, "--dir", dir)
	}

	switch client {
	case "opencode":
		cmd := append([]string{bin}, args...)
		payload := map[string]any{
			"mcp": map[string]any{
				ServerName: map[string]any{
					"type":    "local",
					"command": cmd,
					"enabled": true,
				},
			},
		}
		return marshalPrettyJSON(payload)

	case "claude":
		if opts.JSON {
			return marshalStandardMCPServersJSON(bin, args)
		}
		quote := shellQuote
		if runtime.GOOS == "windows" {
			quote = windowsQuote
		}
		var parts []string
		parts = append(parts, "claude", "mcp", "add", ServerName, "--", quote(bin))
		for _, a := range args {
			parts = append(parts, quote(a))
		}
		return strings.Join(parts, " ") + "\n", nil

	case "codex":
		if opts.JSON {
			return marshalStandardMCPServersJSON(bin, args)
		}
		quotedArgs := make([]string, len(args))
		for i, a := range args {
			quotedArgs[i] = tomlQuote(a)
		}
		quotedEnv := make([]string, len(DefaultCodexEnvVars))
		for i, v := range DefaultCodexEnvVars {
			quotedEnv[i] = tomlQuote(v)
		}
		return fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = [%s]\nenv_vars = [%s]\n",
			ServerName, tomlQuote(bin), strings.Join(quotedArgs, ", "), strings.Join(quotedEnv, ", ")), nil

	default:
		// generic, gemini, cursor all share the standard mcpServers schema.
		return marshalStandardMCPServersJSON(bin, args)
	}
}

func marshalStandardMCPServersJSON(bin string, args []string) (string, error) {
	payload := map[string]any{
		"mcpServers": map[string]any{
			ServerName: map[string]any{
				"command": bin,
				"args":    args,
			},
		},
	}
	return marshalPrettyJSON(payload)
}

func marshalPrettyJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("/_.-:@=+", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// windowsQuote encodes s for Windows cmd.exe / Win32 CommandLineToArgvW.
// Backslashes immediately preceding a quote or the closing quote are doubled.
func windowsQuote(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"&|<>^();%$\r\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			bs++
		case '"':
			for range bs*2 + 1 {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			bs = 0
		default:
			for range bs {
				b.WriteByte('\\')
			}
			bs = 0
			b.WriteByte(c)
		}
	}
	for range bs * 2 {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}

// tomlQuote encodes s as a TOML 1.0 basic string.
func tomlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
