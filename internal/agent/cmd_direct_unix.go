package agent

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// unixShellBuiltins lists POSIX/bash built-in commands and reserved keywords
// that cannot be executed directly via execve and must run through a shell.
var unixShellBuiltins = map[string]bool{
	":":         true,
	".":         true,
	"[":         true,
	"[[":        true,
	"alias":     true,
	"bg":        true,
	"bind":      true,
	"break":     true,
	"builtin":   true,
	"caller":    true,
	"case":      true,
	"cd":        true,
	"chdir":     true,
	"command":   true,
	"compgen":   true,
	"complete":  true,
	"compopt":   true,
	"continue":  true,
	"coproc":    true,
	"declare":   true,
	"dirs":      true,
	"disown":    true,
	"do":        true,
	"done":      true,
	"echo":      true,
	"elif":      true,
	"else":      true,
	"enable":    true,
	"esac":      true,
	"eval":      true,
	"exec":      true,
	"exit":      true,
	"export":    true,
	"false":     true,
	"fc":        true,
	"fg":        true,
	"fi":        true,
	"for":       true,
	"function":  true,
	"getopts":   true,
	"hash":      true,
	"help":      true,
	"history":   true,
	"if":        true,
	"in":        true,
	"jobs":      true,
	"kill":      true,
	"let":       true,
	"local":     true,
	"logout":    true,
	"mapfile":   true,
	"popd":      true,
	"printf":    true,
	"pushd":     true,
	"pwd":       true,
	"read":      true,
	"readarray": true,
	"readonly":  true,
	"return":    true,
	"select":    true,
	"set":       true,
	"shift":     true,
	"shopt":     true,
	"source":    true,
	"suspend":   true,
	"test":      true,
	"then":      true,
	"time":      true,
	"times":     true,
	"trap":      true,
	"true":      true,
	"type":      true,
	"typeset":   true,
	"ulimit":    true,
	"umask":     true,
	"unalias":   true,
	"unset":     true,
	"until":     true,
	"wait":      true,
	"while":     true,
}

// ParseDirectUnixCommand reports whether command is a simple single external
// invocation that can be launched directly via execve without spawning a POSIX
// shell. Any shell metacharacter, glob, tilde/variable expansion, newline,
// env assignment prefix, or shell builtin returns ok=false so callers fall back
// to `shell -c`.
func ParseDirectUnixCommand(command string) (prog string, args []string, ok bool) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", nil, false
	}

	var tokens []string
	var cur strings.Builder
	hasToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			switch c {
			case '"':
				inDouble = false
			case '$', '`', '!':
				// Variable/command/history expansion requires a shell.
				return "", nil, false
			case '\\':
				if i+1 >= len(trimmed) {
					return "", nil, false
				}
				next := trimmed[i+1]
				switch next {
				case '"', '\\', '$', '`':
					cur.WriteByte(next)
					i++
				default:
					cur.WriteByte('\\')
					cur.WriteByte(next)
					i++
				}
			default:
				cur.WriteByte(c)
			}
			continue
		}

		switch c {
		case ' ', '\t':
			if hasToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				hasToken = false
			}
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case '\\':
			if i+1 >= len(trimmed) {
				return "", nil, false
			}
			i++
			cur.WriteByte(trimmed[i])
			hasToken = true
		case '|', '&', ';', '>', '<', '`', '$', '(', ')', '{', '}', '*', '?', '[', ']', '~', '#', '!':
			// Any unquoted shell syntax, glob, comment, or expansion falls back to shell.
			return "", nil, false
		default:
			cur.WriteByte(c)
			hasToken = true
		}
	}
	if inSingle || inDouble {
		return "", nil, false
	}
	if hasToken {
		tokens = append(tokens, cur.String())
	}
	if len(tokens) == 0 || tokens[0] == "" {
		return "", nil, false
	}

	prog = tokens[0]
	// Reject env-var assignment prefix (e.g. "FOO=bar go test").
	if strings.ContainsRune(prog, '=') {
		return "", nil, false
	}
	// Reject POSIX/bash built-ins and keywords when invoked as bare command names.
	if !strings.ContainsRune(prog, '/') && unixShellBuiltins[prog] {
		return "", nil, false
	}
	return prog, tokens[1:], true
}

// resolveDirectUnixProgram locates an executable program using the explicit
// PATH in env (honoring ToolResolver overrides) rather than os.Getenv("PATH").
func resolveDirectUnixProgram(prog, cwd string, env []string) (string, error) {
	if prog == "" || strings.ContainsRune(prog, 0) {
		return "", errors.New("invalid executable name")
	}
	if strings.ContainsRune(prog, '/') {
		cand := prog
		if !filepath.IsAbs(cand) && cwd != "" {
			cand = filepath.Join(cwd, cand)
		}
		if !filepath.IsAbs(cand) {
			if abs, err := filepath.Abs(cand); err == nil {
				cand = abs
			}
		}
		cand = filepath.Clean(cand)
		if isExecutableFile(cand) {
			return cand, nil
		}
		return "", fmt.Errorf("executable not found: %s", prog)
	}
	pathVal := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
			pathVal = v
		}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			dir = "."
		}
		if !filepath.IsAbs(dir) && cwd != "" {
			dir = filepath.Join(cwd, dir)
		}
		cand := filepath.Join(dir, prog)
		if !filepath.IsAbs(cand) {
			if abs, err := filepath.Abs(cand); err == nil {
				cand = abs
			}
		}
		cand = filepath.Clean(cand)
		if isExecutableFile(cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("executable file not found in $PATH: %s", prog)
}
