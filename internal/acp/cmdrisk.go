package acp

import (
	"context"
	"regexp"
	"strings"
	"time"

	"dodo/internal/git"
)

// CommandRisk classifies shell command blast radius for deterministic approval policy.
type CommandRisk uint8

const (
	RiskLow    CommandRisk = iota // clearly read-only inspection commands
	RiskMedium                    // workspace builds, tests, formatters, normal dev commands
	RiskHigh                      // destructive, privilege-escalating, piped network exec, or git history rewrite
)

func (r CommandRisk) String() string {
	switch r {
	case RiskLow:
		return "low"
	case RiskHigh:
		return "high"
	default:
		return "medium"
	}
}

// ClassifyCommandRisk inspects a shell command string conservatively.
// Any shell chaining, redirection, or subshell defaults to at least Medium;
// destructive/network-pipe/privilege patterns always escalate to High.
//
// It is a best-effort deny-list used to pick the approval UX (e.g. High never
// offers or honors allow_always); it is NOT a sandbox.
func ClassifyCommandRisk(command string) (CommandRisk, string) {
	return ClassifyCommandRiskInWorkspace(command, "")
}

// ClassifyCommandRiskInWorkspace behaves like ClassifyCommandRisk while
// allowing absolute redirections / tee targets that resolve inside workspaceRoot.
func ClassifyCommandRiskInWorkspace(command, workspaceRoot string) (CommandRisk, string) {
	return ClassifyCommandRiskInDir(command, workspaceRoot, workspaceRoot)
}

// ClassifyCommandRiskInDir resolves ambiguous checkout targets against the
// execution directory. Pass an empty cwd when the filesystem is not local.
func ClassifyCommandRiskInDir(command, workspaceRoot, cwd string) (CommandRisk, string) {
	return classifyCommandRiskDepth(command, collectWorkspaceRoots(workspaceRoot), cwd, 0)
}

// ClassifyExecRiskInDir evaluates an argv-based direct execution (program +
// literal args) without POSIX shell comment/quote tokenization.
func ClassifyExecRiskInDir(program string, args []string, workspaceRoot, cwd string) (CommandRisk, string) {
	prog := strings.TrimSpace(program)
	if prog == "" {
		return RiskHigh, "empty command"
	}
	fields := make([]string, 0, 1+len(args))
	fields = append(fields, prog)
	fields = append(fields, args...)
	lower := strings.ToLower(strings.Join(fields, " "))
	collapsed := collapseShellWhitespace(lower)
	roots := collectWorkspaceRoots(workspaceRoot)
	segs := argvToSegments(prog, args, true)
	origSegs := argvToSegments(prog, args, false)
	if hasFindExecSegments(segs) {
		return RiskHigh, "find with exec/delete"
	}
	if hasFdExecSegments(origSegs) {
		return RiskHigh, "fd with exec"
	}
	if hasBatPagerSegments(segs) {
		return RiskHigh, "bat executes external pager or config"
	}
	if hasSortExecSegments(segs) {
		return RiskHigh, "sort executes compression program"
	}
	if hasRecursiveForceRemoveSegments(segs) {
		return RiskHigh, "recursive force delete"
	}
	if hasWindowsRecursiveDeleteSegments(segs) {
		return RiskHigh, "windows recursive delete"
	}
	if reason := windowsHighRiskReasonSegments(segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := unixHighRiskReasonSegments(collapsed, origSegs, roots, cwd, 0); reason != "" {
		return RiskHigh, reason
	}
	if reason := remoteSubstitutionExecReasonSegments(collapsed, segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := opaqueCommandReasonSegments(segs, origSegs, roots, true); reason != "" {
		return RiskHigh, reason
	}
	return classifySimpleFieldsRisk(fields, collapsed)
}

func classifyCommandRiskDepth(command string, roots []string, cwd string, depth int) (CommandRisk, string) {
	if depth > maxCrossWorkspaceDepth {
		return RiskHigh, "deeply nested shell command"
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return RiskHigh, "empty command"
	}
	lower := strings.ToLower(trimmed)
	collapsed := collapseShellWhitespace(lower)

	if strings.Contains(blankAllQuoted(collapsed), ":(){") {
		return RiskHigh, "fork bomb"
	}
	segs := collectParsedSegments(collapsed)
	origSegs := segs
	if len(roots) > 0 || trimmed != lower {
		origSegs = collectParsedSegments(normalizeShellPreserveCase(trimmed))
	}
	if hasFindExecSegments(segs) {
		return RiskHigh, "find with exec/delete"
	}
	if hasFdExecSegments(origSegs) {
		return RiskHigh, "fd with exec"
	}
	if hasBatPagerSegments(segs) {
		return RiskHigh, "bat executes external pager or config"
	}
	if hasSortExecSegments(segs) {
		return RiskHigh, "sort executes compression program"
	}
	if hasRecursiveForceRemoveSegments(segs) {
		return RiskHigh, "recursive force delete"
	}
	if hasWindowsRecursiveDeleteSegments(segs) {
		return RiskHigh, "windows recursive delete"
	}
	if reason := windowsHighRiskReasonSegments(segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := unixHighRiskReasonSegments(collapsed, origSegs, roots, cwd, depth); reason != "" {
		return RiskHigh, reason
	}
	if reason := remoteSubstitutionExecReasonSegments(collapsed, segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := opaqueCommandReasonSegments(segs, origSegs, roots, true); reason != "" {
		return RiskHigh, reason
	}
	if hasRemoteScriptFetchSegments(segs) && pipesIntoShellSegments(segs) {
		return RiskHigh, "piped remote script execution"
	}
	if hasRedirectOutsideWorkspaceSegments(origSegs, roots) {
		return RiskHigh, "redirection outside workspace"
	}

	// Allow simple read-only pipelines (a | b | c) where NO other shell
	// metacharacters (;, &, >, <, `, $, (), {}, \n, ||) appear and every stage is RiskLow.
	if strings.Contains(trimmed, "|") && !strings.Contains(trimmed, "||") && !strings.ContainsAny(trimmed, ";&><`$(){}\n") {
		parts := strings.Split(trimmed, "|")
		allLow := len(parts) >= 2
		for _, part := range parts {
			seg := strings.TrimSpace(part)
			if seg == "" {
				allLow = false
				break
			}
			r, _ := classifyCommandRiskDepth(seg, roots, cwd, depth+1)
			if r != RiskLow {
				allLow = false
				break
			}
		}
		if allLow {
			return RiskLow, "read-only pipeline"
		}
		return RiskMedium, "compound shell expression"
	}

	// Shell metacharacters prevent guaranteeing pure read-only execution.
	if strings.ContainsAny(trimmed, ";|&><`$(){}\n") {
		return RiskMedium, "compound shell expression"
	}

	var fields []string
	if len(origSegs) == 1 && len(origSegs[0].tokens) > 0 {
		fields = make([]string, len(origSegs[0].tokens))
		for i, tok := range origSegs[0].tokens {
			fields[i] = tok.text
		}
	} else {
		fields = strings.Fields(trimmed)
	}
	if len(fields) == 0 {
		return RiskMedium, ""
	}
	return classifySimpleFieldsRisk(fields, lower)
}

func classifySimpleFieldsRisk(fields []string, lower string) (CommandRisk, string) {
	bin := normalizeRiskBinName(fields[0])
	switch bin {
	case "ls", "dir", "pwd", "cat", "type", "head", "tail", "wc", "stat", "which", "where", "file", "echo", "printf", "uname", "ver",
		"nl", "cut", "tr", "uniq", "basename", "dirname", "realpath", "du", "df", "date", "whoami", "hostname", "jq", "diff", "findstr",
		"id", "nproc", "lscpu", "free", "uptime", "readlink", "md5sum", "sha1sum", "sha256sum", "sha512sum", "cksum",
		"strings", "nm", "readelf", "objdump", "pkg-config", "getconf", "lsb_release",
		"comm", "paste", "column", "expand", "fold", "rev", "tac", "hexdump", "od":
		return RiskLow, "read-only command"
	case "bat", "batcat":
		for _, f := range fields[1:] {
			lf := strings.ToLower(normalizePosixFlagToken(f))
			if lf == "--" {
				break
			}
			if lf == "--pager" || strings.HasPrefix(lf, "--pager=") ||
				lf == "--config-file" || strings.HasPrefix(lf, "--config-file=") ||
				lf == "--config-dir" || strings.HasPrefix(lf, "--config-dir=") ||
				lf == "--lessopen" {
				return RiskHigh, "bat executes external pager or config"
			}
			if lf == "cache" || lf == "--paging" || strings.HasPrefix(lf, "--paging=") ||
				lf == "--cache-dir" || strings.HasPrefix(lf, "--cache-dir=") {
				return RiskMedium, "bat cache or paging control"
			}
		}
		return RiskLow, "read-only command"
	case "sort":
		for _, f := range fields[1:] {
			lf := strings.ToLower(normalizePosixFlagToken(f))
			if lf == "--" {
				break
			}
			if lf == "--compress-program" || strings.HasPrefix(lf, "--compress-program=") {
				return RiskHigh, "sort executes compression program"
			}
			if lf == "-o" || strings.HasPrefix(lf, "-o") || strings.HasPrefix(lf, "--output") ||
				(len(lf) >= 2 && lf[0] == '-' && lf[1] != '-' && strings.ContainsRune(lf[1:], 'o')) {
				return RiskMedium, "sort writes output file"
			}
		}
		return RiskLow, "read-only sort"
	case "rg", "grep", "tree":
		if bin == "rg" && (strings.Contains(lower, "--pre") || strings.Contains(lower, "--search-zip") || strings.Contains(lower, " -z")) {
			return RiskMedium, "ripgrep preprocessor executes commands"
		}
		if bin == "tree" && strings.Contains(lower, " -o") {
			return RiskMedium, "tree writes output file"
		}
		return RiskLow, "read-only search"
	case "find":
		for _, f := range fields[1:] {
			switch strings.ToLower(f) {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return RiskHigh, "find with exec/delete"
			case "-fprint", "-fprint0", "-fprintf", "-fls":
				return RiskMedium, "find writes output file"
			}
		}
		return RiskLow, "read-only search"
	case "fd", "fdfind":
		for _, f := range fields[1:] {
			if isFdExecFlag(f) {
				return RiskHigh, "fd with exec"
			}
		}
		return RiskLow, "read-only search"
	case "git":
		sub, gargs, safeGlobal := gitReadOnlySubcommand(fields[1:])
		if safeGlobal && sub != "" {
			switch strings.ToLower(sub) {
			case "status", "diff", "log", "show", "rev-parse", "blame", "ls-files", "ls-tree", "describe", "shortlog", "rev-list", "cat-file", "grep", "--version":
				if strings.Contains(lower, "--output") || strings.Contains(lower, "--ext-diff") {
					return RiskMedium, "git writes output or runs external diff"
				}
				return RiskLow, "read-only git query"
			case "branch":
				// Read-only only when listing/showing branches (no positional branch creation or delete/move/copy flags).
				readOnly := true
				for _, f := range gargs {
					if !strings.HasPrefix(f, "-") {
						readOnly = false
						break
					}
					switch f {
					case "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--list", "--show-current", "--merged", "--no-merged", "--contains":
					default:
						readOnly = false
					}
				}
				if readOnly {
					return RiskLow, "read-only git branch query"
				}
			case "tag":
				if len(gargs) == 0 || (len(gargs) == 1 && (gargs[0] == "-l" || gargs[0] == "--list")) {
					return RiskLow, "read-only git tag list"
				}
			case "remote":
				if len(gargs) == 0 || (len(gargs) == 1 && (gargs[0] == "-v" || gargs[0] == "--verbose")) {
					return RiskLow, "read-only git remote list"
				}
			case "config":
				if len(gargs) >= 1 && (gargs[0] == "--get" || gargs[0] == "--get-all" || gargs[0] == "--list" || gargs[0] == "-l") {
					return RiskLow, "read-only git config query"
				}
			}
		}
		return RiskMedium, "git mutation"
	case "go":
		if len(fields) >= 2 {
			switch fields[1] {
			case "version":
				return RiskLow, "read-only go inspection"
			case "env":
				for _, f := range fields[2:] {
					if f == "-w" || f == "-u" || strings.HasPrefix(f, "-w=") || strings.HasPrefix(f, "-u=") {
						return RiskMedium, "go env mutation"
					}
				}
				return RiskLow, "read-only go inspection"
			case "list", "doc":
				return RiskLow, "read-only go inspection"
			}
		}
		return RiskMedium, "go toolchain command"
	case "node", "npm", "npx", "python", "python3", "rustc", "cargo", "gh",
		"gcc", "g++", "clang", "clang++", "make", "cmake", "uv", "pip", "pip3", "docker", "podman", "kubectl", "bwrap":
		if len(fields) == 2 && (fields[1] == "--version" || fields[1] == "-v" || fields[1] == "-V") {
			return RiskLow, "read-only version check"
		}
	}
	return RiskMedium, "workspace command"
}

// collectParsedSegments returns quote-aware shell segments for collapsed plus
// any command/process substitutions ($(...), `...`, <(...), >(...)) nested
// outside single quotes.
func collectParsedSegments(collapsed string) []shellSegment {
	return collectParsedSegmentsDepth(collapsed, 0)
}

func collectParsedSegmentsDepth(s string, depth int) []shellSegment {
	if depth > maxCrossWorkspaceDepth {
		return nil
	}
	out := tokenizeShellSegments(s)
	for _, sub := range extractShellSubstitutions(s) {
		out = append(out, collectParsedSegmentsDepth(sub, depth+1)...)
	}
	return out
}

// blankAllQuoted blanks characters inside '...' and "..." spans so raw syntax
// markers (such as fork bomb `:(){`) do not match inside quoted literals.
func blankAllQuoted(s string) string {
	b := []byte(s)
	inSingle := false
	inDouble := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == '\\' && !inSingle && i+1 < len(b) {
			if inDouble {
				b[i] = ' '
				b[i+1] = ' '
			}
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle || inDouble {
			b[i] = ' '
		}
	}
	return string(b)
}

// hasRecursiveForceRemove detects rm with both recursive and force flags in any
// spelling: -rf, -fr, -Rf, -r -f, --recursive --force, etc.
func hasRecursiveForceRemoveSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "rm" {
			continue
		}
		recursive, force := false, false
		for _, arg := range args {
			switch {
			case arg == "--recursive":
				recursive = true
			case arg == "--force":
				force = true
			case strings.HasPrefix(arg, "--"):
			case strings.HasPrefix(arg, "-"):
				if strings.ContainsAny(arg, "r") {
					recursive = true
				}
				if strings.Contains(arg, "f") {
					force = true
				}
			}
		}
		if recursive && force {
			return true
		}
		// rm -r alone on broad targets is still dangerous.
		if recursive {
			for _, arg := range args {
				if arg == "/" || arg == "~" || arg == "*" || arg == "." || arg == ".." || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "~") {
					return true
				}
			}
		}
	}
	return false
}

func gitPushMayDeleteRefs(args []string) bool {
	for _, arg := range args {
		// Git accepts unambiguous long-option prefixes, including --pru.
		prune := strings.HasPrefix(arg, "--pru") && strings.HasPrefix("--prune", arg)
		if arg == "-f" || strings.HasPrefix(arg, "--force") || prune || arg == "--mirror" || arg == "--delete" || arg == "-d" ||
			(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "f")) ||
			strings.HasPrefix(arg, "+") || strings.HasPrefix(arg, ":") {
			return true
		}
	}
	return false
}

func pipesIntoShell(collapsed string) bool {
	return pipesIntoShellSegments(collectParsedSegments(collapsed))
}

func pipesIntoShellSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		if !seg.afterPipe {
			continue
		}
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		if fam := canonicalInterpreter(bin); shellInterpreters[fam] || scriptInterpreters[fam] {
			return true
		}
	}
	return false
}

func hasFindExecSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "find" {
			continue
		}
		for _, arg := range args {
			switch arg {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return true
			}
		}
	}
	return false
}

func isFdExecFlag(arg string) bool {
	arg = normalizePosixFlagToken(arg)
	if arg == "--" {
		return false
	}
	lower := strings.ToLower(arg)
	if lower == "--exec" || lower == "--exec-batch" ||
		strings.HasPrefix(lower, "--exec=") || strings.HasPrefix(lower, "--exec-batch=") {
		return true
	}
	if len(arg) >= 2 && arg[0] == '-' && arg[1] != '-' {
		if arg == "-x" || arg == "-X" {
			return true
		}
		for i := 1; i < len(arg); i++ {
			switch arg[i] {
			case 'x', 'X':
				return true
			case 'H', 'I', 'u', 'p', 's', 'i', 'g', 'F', 'a', 'l', 'L', '0', '1', 'q', 'h', 'V':
			default:
				return false
			}
		}
	}
	return false
}

func hasFdExecSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "fd" && bin != "fdfind" {
			continue
		}
		for _, arg := range args {
			if arg == "--" {
				break
			}
			if isFdExecFlag(arg) {
				return true
			}
		}
	}
	return false
}

func hasBatPagerSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "bat" && bin != "batcat" {
			continue
		}
		for _, arg := range args {
			arg = strings.ToLower(normalizePosixFlagToken(arg))
			if arg == "--" {
				break
			}
			if arg == "--pager" || strings.HasPrefix(arg, "--pager=") ||
				arg == "--config-file" || strings.HasPrefix(arg, "--config-file=") ||
				arg == "--config-dir" || strings.HasPrefix(arg, "--config-dir=") ||
				arg == "--lessopen" {
				return true
			}
		}
	}
	return false
}

func hasSortExecSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "sort" {
			continue
		}
		for _, arg := range args {
			arg = strings.ToLower(normalizePosixFlagToken(arg))
			if arg == "--" {
				break
			}
			if arg == "--compress-program" || strings.HasPrefix(arg, "--compress-program=") {
				return true
			}
		}
	}
	return false
}

// normalizePosixFlagToken strips outer quotes and POSIX backslash escapes from
// non-Windows-path flag tokens (e.g. \--pager=sh, --\pager=sh, \-x).
func normalizePosixFlagToken(arg string) string {
	s := strings.Trim(arg, `'"`)
	if isWindowsDrivePath(s) || strings.HasPrefix(s, `\\`) {
		return s
	}
	return strings.ReplaceAll(s, `\`, "")
}

func normalizeRiskBinName(tok string) string {
	b := strings.ToLower(strings.NewReplacer(`"`, "", `'`, "").Replace(strings.TrimSpace(tok)))
	if isWindowsDrivePath(b) || strings.HasPrefix(b, `\\`) {
		if idx := strings.LastIndexAny(b, `/\`); idx >= 0 {
			b = b[idx+1:]
		}
		return strings.TrimSuffix(b, ".exe")
	}
	if idx := strings.LastIndexByte(b, '/'); idx >= 0 {
		b = b[idx+1:]
	}
	// Strip POSIX backslash escapes inside bare command names (e.g. \rm, r\m, s\h).
	b = strings.ReplaceAll(b, `\`, "")
	return strings.TrimSuffix(b, ".exe")
}

func hasRemoteScriptFetch(collapsed string) bool {
	return hasRemoteScriptFetchSegments(collectParsedSegments(collapsed))
}

func hasRemoteScriptFetchSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod":
			return true
		}
	}
	return false
}

func hasWindowsSlashFlag(arg string, flag byte) bool {
	if len(arg) < 2 || arg[0] != '/' {
		return false
	}
	for _, seg := range strings.Split(arg[1:], "/") {
		if len(seg) == 1 && seg[0] == flag {
			return true
		}
	}
	return false
}

func hasWindowsRecursiveDeleteSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "rmdir", "rd", "del", "erase":
			for _, arg := range args {
				if hasWindowsSlashFlag(arg, 's') {
					return true
				}
			}
		case "remove-item", "ri":
			recursive, force, broad := false, false, false
			for _, arg := range args {
				switch {
				case arg == "-recurse" || arg == "-r":
					recursive = true
				case arg == "-force" || arg == "-f":
					force = true
				case arg == "/" || arg == `\` || arg == "~" || arg == "*" || arg == "." || arg == ".." ||
					strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, `\`) || strings.HasPrefix(arg, "~") ||
					(len(arg) >= 3 && arg[1] == ':' && (arg[2] == '\\' || arg[2] == '/')):
					broad = true
				}
			}
			if recursive && (force || broad) {
				return true
			}
		}
	}
	return false
}

func windowsHighRiskReasonSegments(segs []shellSegment) string {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "format":
			return "filesystem format"
		case "diskpart", "bcdedit":
			return "disk or boot configuration mutation"
		case "takeown", "icacls":
			return "windows acl/ownership mutation"
		case "runas":
			return "privilege escalation"
		case "reg":
			if len(args) >= 1 && args[0] == "delete" {
				return "windows registry deletion"
			}
		case "start-process":
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-verb" && args[i+1] == "runas" {
					return "privilege escalation"
				}
			}
		case "powershell", "pwsh":
			for _, arg := range args {
				if isPowerShellEncodedFlag(arg) {
					return "encoded powershell execution"
				}
			}
		}
	}
	return ""
}

// hasRedirectOutsideWorkspaceSegments reports output redirection (>, >>, &>, 2>)
// parsed quote-aware whose target is an absolute, home-relative, or drive-letter
// path outside workspace roots. Harmless sinks (/dev/null, /dev/stdout, /dev/stderr,
// /dev/fd/N) and paths inside roots are allowed.
func hasRedirectOutsideWorkspaceSegments(segs []shellSegment, roots []string) bool {
	for _, seg := range segs {
		for _, redir := range seg.redirects {
			if !redir.isOutput || redir.target == "" {
				continue
			}
			for _, cand := range expandCrossTokenCandidates(redir.target, redir.hasUnquotedBrace) {
				target := strings.ToLower(strings.TrimSpace(cand))
				if target == "" || isHarmlessSink(target) {
					continue
				}
				if !isOutsideWorkspacePath(target) {
					continue
				}
				if len(roots) > 0 && isWithinAnyWorkspaceRoot(cand, roots) {
					continue
				}
				return true
			}
		}
	}
	return false
}

func isHarmlessSink(target string) bool {
	switch target {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "nul", "$null":
		return true
	}
	return strings.HasPrefix(target, "/dev/fd/")
}

// isOutsideWorkspacePath reports whether a (lowercased) path token is absolute,
// home-relative, or a Windows drive/UNC path.
func isOutsideWorkspacePath(p string) bool {
	if p == "" {
		return false
	}
	switch p[0] {
	case '/', '~', '\\':
		return true
	case '$':
		return strings.HasPrefix(p, "$home") || strings.HasPrefix(p, "${home}")
	}
	return len(p) >= 3 && p[0] >= 'a' && p[0] <= 'z' && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// sensitiveSystemPrefixes are absolute path roots whose mutation affects the
// machine rather than the workspace (checked against lowercased paths).
var sensitiveSystemPrefixes = []string{
	"/etc", "/usr", "/bin", "/sbin", "/lib", "/var", "/boot", "/dev", "/opt", "/sys", "/proc",
	"/system", "/library", "/applications", "/private", "/root", "c:\\windows", "c:/windows", "c:\\program files", "c:/program files",
}

// isSensitiveMutationTarget reports whether a path argument to rm/mv/cp/tee/chmod
// points at the filesystem root, the user's home directory, or a system directory.
func isSensitiveMutationTarget(p string) bool {
	p = strings.Trim(p, `"'`)
	if p == "" || strings.HasPrefix(p, "-") {
		return false
	}
	if p == "/" || p == "/*" || p == ".." || strings.HasPrefix(p, "../") {
		return true
	}
	if p[0] == '~' || strings.HasPrefix(p, "$home") || strings.HasPrefix(p, "${home}") {
		return true
	}
	for _, pre := range sensitiveSystemPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") || strings.HasPrefix(p, pre+`\`) {
			return true
		}
	}
	return false
}

// segmentCommandTokens extracts the effective program name and arguments from a
// tokenized shell segment, skipping leading VAR=value assignments and
// transparent wrappers (env, command, nohup, time, nice, exec, xargs, stdbuf,
// timeout, etc.). When unwrapPrivilege is true, sudo/doas are also unwrapped.
func segmentCommandTokens(tokens []shellToken, unwrapPrivilege bool) (string, shellToken, []string, []shellToken) {
	i := 0
	for i < len(tokens) {
		f := tokens[i].text
		if !tokens[i].startsQuoted && isShellEnvAssign(f) {
			i++
			continue
		}
		wbin := normalizeRiskBinName(f)
		isWrapper := isTransparentWrapper(wbin) || wbin == "xargs" || (unwrapPrivilege && (wbin == "sudo" || wbin == "doas"))
		if !isWrapper {
			args := make([]string, len(tokens)-(i+1))
			for k, t := range tokens[i+1:] {
				args[k] = t.text
			}
			return wbin, tokens[i], args, tokens[i+1:]
		}
		i++
		for i < len(tokens) {
			tok := tokens[i].text
			if tok == "--" {
				i++
				break
			}
			if (wbin == "env" || wbin == "sudo") && !tokens[i].startsQuoted && isShellEnvAssign(tok) {
				i++
				continue
			}
			if strings.HasPrefix(tok, "-") {
				i++
				if wrapperFlagTakesValue(wbin, tok) || (wbin == "sudo" && (tok == "-u" || tok == "-g" || tok == "-p" || tok == "-c")) ||
					(wbin == "xargs" && (tok == "-n" || tok == "-p" || tok == "-i" || tok == "-l" || tok == "-d")) {
					if i < len(tokens) {
						i++
					}
				}
				continue
			}
			if (wbin == "timeout" && isDurationLike(tok)) ||
				((wbin == "nice" || wbin == "timeout") && tok != "" && tok[0] >= '0' && tok[0] <= '9') {
				i++
				continue
			}
			break
		}
	}
	return "", shellToken{}, nil, nil
}

func positionalArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

// positionalArgsSkipping is positionalArgs that also drops the value following
// any flag in valueFlags (e.g. `kubectl -n prod delete` -> [delete]).
func positionalArgsSkipping(args []string, valueFlags ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			for _, vf := range valueFlags {
				if a == vf {
					i++
					break
				}
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

var clusterCLIValueFlags = []string{
	"-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "-s", "--server",
	"--token", "--as", "--as-group", "--request-timeout", "--kube-context", "--kube-apiserver", "--kube-token",
}

func hasAnyArg(args []string, wanted ...string) bool {
	for _, a := range args {
		for _, w := range wanted {
			if a == w || strings.HasPrefix(a, w+"=") {
				return true
			}
		}
	}
	return false
}

func firstPositional(args []string) string {
	if p := positionalArgs(args); len(p) > 0 {
		return p[0]
	}
	return ""
}

// gitSubcommand skips git global options (-C dir, -c k=v, --git-dir=...,
// --no-pager, etc.) and returns the subcommand with its arguments.
func gitSubcommand(args []string) (string, []string) {
	j := 0
	for j < len(args) && strings.HasPrefix(args[j], "-") {
		fl := strings.ToLower(args[j])
		if fl == "-c" || fl == "--git-dir" || fl == "--work-tree" || fl == "--namespace" || fl == "--config-env" {
			j++
		}
		j++
	}
	if j >= len(args) {
		return "", nil
	}
	return args[j], args[j+1:]
}

// gitReadOnlySubcommand skips safe read-only git global flags (--no-pager, -P,
// -C <dir>, --literal-pathspecs, --no-optional-locks) and returns the subcommand.
// Flags that can inject arbitrary hooks/pagers/diff drivers (such as -c key=val)
// return safeGlobal=false so they stay at least RiskMedium.
func gitReadOnlySubcommand(args []string) (sub string, rest []string, safeGlobal bool) {
	j := 0
	for j < len(args) && strings.HasPrefix(args[j], "-") {
		f := args[j]
		switch {
		case f == "--version":
			return f, args[j+1:], true
		case f == "-C":
			j += 2
		case strings.HasPrefix(f, "-C") && len(f) > 2:
			j++
		case f == "--no-pager", f == "-P", f == "--paginate", f == "-p",
			f == "--literal-pathspecs", f == "--no-optional-locks", f == "--no-replace-objects":
			j++
		default:
			// Reject -c key=val, --git-dir, --work-tree, --exec-path, etc. from RiskLow.
			return "", nil, false
		}
	}
	if j >= len(args) {
		return "", nil, false
	}
	return args[j], args[j+1:], true
}

func hasShortOrLongFlag(args []string, short byte, longFlags ...string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		for _, lf := range longFlags {
			if a == lf || strings.HasPrefix(a, lf+"=") {
				return true
			}
		}
		if len(a) >= 2 && a[0] == '-' && a[1] != '-' && strings.IndexByte(a[1:], short) >= 0 {
			return true
		}
	}
	return false
}

// git restore -S unstages, while -s selects a source. Only exempt simple
// unstaging: Git also accepts abbreviated options such as --work.
func gitRestoreOnlyUnstages(args []string) bool {
	staged := false
	for _, arg := range args {
		switch arg {
		case "--":
			return staged
		case "--staged":
			staged = true
		case "--quiet":
		default:
			if !strings.HasPrefix(arg, "-") {
				continue
			}
			// Short flags may be bundled (-Sq or -qS). Any other flag,
			// including -s and -W, makes this more than simple unstaging.
			if strings.Trim(arg[1:], "Sq") != "" {
				return false
			}
			staged = staged || strings.Contains(arg, "S")
		}
	}
	return staged
}

// Without "--", checkout can still replace paths from the index or a
// tree-ish. A single name can be either a branch or an existing file.
func gitCheckoutMayDiscard(args []string, cwd string) bool {
	var target string
	branchOnly := false
	for i, arg := range args {
		switch arg {
		case "--":
			return i+1 < len(args)
		case "-b", "--orphan", "--detach", "-d", "--track", "-t":
			branchOnly = true
		case "-q", "--quiet", "--no-guess", "--guess":
		case "-":
			// Previous branch.
		default:
			if strings.HasPrefix(arg, "-") {
				// Includes --force, --pathspec-from-file and bundled flags.
				return true
			}
			if target != "" && !branchOnly {
				return true
			}
			target = arg
		}
	}
	if branchOnly || target == "" {
		return false
	}
	// Missing files can still be tracked. Only skip review for a verified
	// local branch, and never treat shell expansions as literal ref names.
	if cwd == "" || strings.ContainsAny(target, "*?[:$`{}~") {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := git.Run(ctx, cwd, "show-ref", "--verify", "--quiet", "refs/heads/"+target)
	return err != nil
}

// unixHighRiskReasonSegments flags POSIX/macOS commands whose blast radius extends
// beyond the workspace or that publish/destroy remote state: privilege escalation,
// raw disk/filesystem ops, power control, mass process kills, service mutation,
// permission changes outside the workspace, deletes/moves of system or home paths,
// git history rewrite/discard, package publishing, container/cluster/infrastructure
// teardown, and destructive SQL. collapsed must already be lowercased.
func unixHighRiskReasonSegments(collapsed string, segs []shellSegment, roots []string, cwd string, depth int) string {
	dbClient := false
	for _, seg := range segs {
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "psql", "mysql", "mariadb", "sqlite3", "sqlcmd", "clickhouse-client", "cockroach", "mongo", "mongosh", "redis-cli":
			dbClient = true
		}
	}
	if dbClient {
		for _, needle := range []string{"drop database", "drop table", "drop schema", "truncate table", "dropdatabase(", ".drop(", "flushall", "flushdb"} {
			if strings.Contains(collapsed, needle) {
				return "destructive database statement"
			}
		}
	}
	for idx, seg := range segs {
		// Unwrap before folding case: env -C consumes a directory, and git
		// restore distinguishes -S from -s.
		bin, _, origArgs, _ := segmentCommandTokens(seg.tokens, false)
		args := make([]string, len(origArgs))
		for i, arg := range origArgs {
			args[i] = strings.ToLower(arg)
		}
		if bin == "" {
			continue
		}
		if bin == "sudo" || bin == "doas" {
			return "privilege escalation"
		}
		pos := positionalArgs(args)
		sub := firstPositional(args)
		if reason := nestedShellHighRiskReason(bin, origArgs, roots, depth); reason != "" {
			return reason
		}
		switch {
		case bin == "mkfs" || strings.HasPrefix(bin, "mkfs."):
			return "filesystem format"
		case bin == "dd":
			for _, a := range args {
				if strings.HasPrefix(a, "if=") || strings.HasPrefix(a, "of=") {
					return "raw disk write"
				}
			}
		case bin == "shred":
			return "secure file deletion"
		case bin == "truncate":
			if hasShortOrLongFlag(args, 's', "--size") {
				return "file truncation"
			}
		}
		switch bin {
		case "shutdown", "reboot", "halt", "poweroff":
			return "system power control"
		case "init", "telinit":
			if sub == "0" || sub == "6" {
				return "system power control"
			}
		case "killall", "pkill":
			return "mass process kill"
		case "kill":
			// `kill -9 -1` / `kill -- -1` target every process the user owns.
			if len(args) > 1 && args[len(args)-1] == "-1" {
				return "kill all processes"
			}
		case "systemctl", "service":
			for _, a := range pos {
				switch a {
				case "stop", "disable", "mask", "kill", "poweroff", "reboot", "halt", "isolate":
					return "system service mutation"
				}
			}
		case "launchctl":
			switch sub {
			case "unload", "bootout", "disable", "remove", "kill", "stop":
				return "system service mutation"
			}
		case "crontab":
			if hasAnyArg(args, "-r") {
				return "crontab removal"
			}
		case "su", "pkexec":
			return "privilege escalation"
		case "chmod", "chown", "chgrp", "chflags", "xattr":
			if bin == "chmod" && hasShortOrLongFlag(args, 'r', "--recursive") {
				for _, p := range pos {
					if p == "777" || p == "0777" || p == "a+rwx" {
						return "broad permission change"
					}
				}
			}
			if bin == "chown" && hasShortOrLongFlag(args, 'r', "--recursive") {
				return "recursive ownership change"
			}
			for _, p := range pos {
				if isSensitiveMutationTarget(p) {
					return "permission change outside workspace"
				}
			}
		case "rm", "rmdir", "unlink", "srm":
			for _, p := range pos {
				if isSensitiveMutationTarget(p) {
					return "delete outside workspace"
				}
			}
		case "mv", "cp", "ln", "rsync", "install":
			if bin == "rsync" && hasAnyArg(args, "--delete", "--delete-after", "--delete-before", "--delete-during", "--remove-source-files") {
				return "rsync with delete"
			}
			// cp/rsync/ln/install only overwrite their destination; mv also removes its source.
			check := pos
			if bin != "mv" && len(pos) > 0 {
				check = pos[len(pos)-1:]
			}
			for _, p := range check {
				if isSensitiveMutationTarget(p) {
					return "move or overwrite outside workspace"
				}
			}
		case "tee":
			for _, p := range positionalArgs(origArgs) {
				if isOutsideWorkspacePath(strings.ToLower(p)) && !isHarmlessSink(strings.ToLower(p)) && (len(roots) == 0 || !isWithinAnyWorkspaceRoot(p, roots)) {
					return "write outside workspace"
				}
			}
		case "git":
			gsub, gargs := gitSubcommand(args)
			_, originalGitArgs := gitSubcommand(origArgs)
			switch gsub {
			case "push":
				if gitPushMayDeleteRefs(gargs) {
					return "force push or remote ref deletion"
				}
			case "reset":
				if hasAnyArg(gargs, "--hard") {
					return "hard git reset"
				}
			case "clean":
				if hasShortOrLongFlag(gargs, 'f', "--force") || hasShortOrLongFlag(gargs, 'd') {
					return "force clean untracked files"
				}
			case "branch":
				if hasShortOrLongFlag(gargs, 'd', "--delete") {
					return "branch deletion"
				}
			case "rebase":
				return "git history rewrite"
			case "commit":
				if hasAnyArg(gargs, "--amend") {
					return "git history rewrite"
				}
			case "stash":
				if s := firstPositional(gargs); s == "drop" || s == "clear" {
					return "discard stashed changes"
				}
			case "update-ref":
				if hasAnyArg(gargs, "-d", "--delete") {
					return "git ref deletion"
				}
			case "reflog":
				if s := firstPositional(gargs); s == "expire" || s == "delete" {
					return "git reflog rewrite"
				}
			case "gc", "prune":
				if gsub == "prune" || hasAnyArg(gargs, "--prune=now", "--prune=all") {
					return "git object pruning"
				}
			case "checkout":
				// A preceding shell segment or git -C/--work-tree can change
				// where a bare filename resolves. Review ambiguous cases.
				dir := cwd
				if idx != 0 || len(seg.tokens) != len(args)+1 {
					dir = ""
				}
				for _, opt := range origArgs {
					if !strings.HasPrefix(opt, "-") {
						break
					}
					if opt != "--no-pager" && opt != "-P" && opt != "--no-optional-locks" {
						dir = ""
					}
				}
				if gitCheckoutMayDiscard(originalGitArgs, dir) {
					return "discard working tree changes"
				}
			case "switch":
				if hasAnyArg(gargs, "-f", "--force", "--discard-changes") {
					return "discard working tree changes"
				}
			case "restore":
				if !gitRestoreOnlyUnstages(originalGitArgs) {
					return "restore working tree or replace staged changes"
				}
			case "filter-branch", "filter-repo", "replace":
				return "git history rewrite"
			case "worktree":
				if s := firstPositional(gargs); s == "remove" && hasAnyArg(gargs, "-f", "--force") {
					return "force remove worktree"
				}
			}
		case "npm", "pnpm", "yarn", "bun":
			if bin == "yarn" && sub == "npm" && len(pos) >= 2 {
				sub = pos[1] // yarn berry: `yarn npm publish`
			}
			switch sub {
			case "publish", "unpublish", "deprecate", "dist-tag", "owner":
				return "package publishing"
			}
		case "cargo":
			if sub == "publish" || sub == "yank" || sub == "owner" {
				return "package publishing"
			}
		case "twine", "gem", "poetry", "flit", "hatch", "uv":
			if sub == "upload" || sub == "push" || sub == "publish" || sub == "yank" {
				return "package publishing"
			}
		case "gh":
			if len(pos) >= 2 {
				switch pos[0] + " " + pos[1] {
				case "release create", "release delete", "release upload", "release edit",
					"repo delete", "repo archive", "repo rename", "repo edit",
					"pr merge", "secret set", "secret delete", "variable set", "variable delete", "workflow run":
					return "github remote mutation"
				}
			}
			if sub == "api" && hasAnyArg(args, "-x", "--method") {
				isGet := false
				for i := 0; i < len(args); i++ {
					if (args[i] == "-x" || args[i] == "--method") && i+1 < len(args) && args[i+1] == "get" {
						isGet = true
					}
					if args[i] == "--method=get" {
						isGet = true
					}
				}
				if !isGet {
					return "github api mutation"
				}
			}
		case "docker", "podman", "nerdctl":
			if len(pos) >= 1 {
				switch pos[0] {
				case "push", "rmi":
					return "container registry/image mutation"
				case "rm":
					if hasAnyArg(args, "-f", "--force", "-v", "--volumes") {
						return "force remove containers"
					}
				}
			}
			if len(pos) >= 2 {
				switch pos[0] + " " + pos[1] {
				case "system prune", "image prune", "volume prune", "volume rm", "container prune", "network prune", "builder prune", "image rm":
					return "container resource deletion"
				}
			}
		case "kubectl", "oc":
			pos = positionalArgsSkipping(args, clusterCLIValueFlags...)
			sub = ""
			if len(pos) > 0 {
				sub = pos[0]
			}
			switch sub {
			case "delete", "apply", "replace", "patch", "drain", "scale", "cordon", "taint", "edit", "set", "create":
				return "cluster mutation"
			case "rollout":
				// status / history are read-only queries; restart, undo, pause,
				// resume (and anything unrecognised) change the deployment.
				if len(pos) < 2 || (pos[1] != "status" && pos[1] != "history") {
					return "cluster mutation"
				}
			}
		case "helm":
			if p := positionalArgsSkipping(args, clusterCLIValueFlags...); len(p) > 0 {
				sub = p[0]
			}
			switch sub {
			case "install", "upgrade", "uninstall", "delete", "rollback":
				return "cluster mutation"
			}
		case "terraform", "tofu", "pulumi", "cdk":
			switch sub {
			case "apply", "destroy", "import", "taint", "up", "deploy", "state":
				return "infrastructure mutation"
			}
		case "aws", "gcloud", "az":
			for _, p := range pos {
				if strings.HasPrefix(p, "delete") || strings.HasPrefix(p, "remove") || strings.HasPrefix(p, "terminate") || p == "rb" || p == "rm" || p == "deploy" {
					return "cloud resource mutation"
				}
			}
		case "dropdb", "dropuser":
			return "destructive database statement"
		case "diskutil":
			switch sub {
			case "erasedisk", "erasevolume", "partitiondisk", "zerodisk", "randomdisk", "unmountdisk", "secureerase":
				return "disk mutation"
			}
		case "fdisk", "sfdisk", "parted", "wipefs":
			return "disk mutation"
		case "csrutil", "spctl", "nvram", "defaults":
			if bin != "defaults" || sub == "delete" || sub == "write" {
				return "system configuration mutation"
			}
		}
	}
	return ""
}

// remoteSubstitutionExecReason flags remote scripts executed through process or
// command substitution, e.g. `bash <(curl ...)`, `sh -c "$(curl ...)"`,
// `eval "$(wget -qO- ...)"` or `source <(curl ...)`.
func remoteSubstitutionExecReason(collapsed string) string {
	return remoteSubstitutionExecReasonSegments(collapsed, collectParsedSegments(collapsed))
}

func remoteSubstitutionExecReasonSegments(collapsed string, segs []shellSegment) string {
	if !hasRemoteScriptFetchSegments(segs) {
		return ""
	}
	substituted := false
	for _, fetch := range []string{"curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod"} {
		for _, open := range []string{"<(", "$(", "`", "\"$(", "<( ", "$( "} {
			if strings.Contains(collapsed, open+fetch) {
				substituted = true
			}
		}
	}
	if !substituted {
		return ""
	}
	for _, seg := range segs {
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		if fam := canonicalInterpreter(bin); fam == "eval" || fam == "source" || fam == "." || shellInterpreters[fam] || scriptInterpreters[fam] {
			return "remote script execution via substitution"
		}
	}
	return ""
}

// collapseShellWhitespace normalizes a lowercased command for pattern checks:
// runs of spaces/tabs collapse to one space so "rm  -rf" cannot dodge substring
// checks, but newlines are kept because the shell treats them as statement
// separators (splitShellSegments splits on them). Backslash-newline line
// continuations are joined first, exactly as the shell does.
func collapseShellWhitespace(lower string) string {
	lower = strings.ReplaceAll(lower, "\r\n", "\n")
	lower = strings.ReplaceAll(lower, "\r", "\n")
	// The shell deletes backslash-newline entirely, so "git pu\<nl>sh" is "git push".
	lower = strings.ReplaceAll(lower, "\\\n", "")
	var lines []string
	for _, line := range strings.Split(lower, "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			lines = append(lines, strings.Join(f, " "))
		}
	}
	return strings.Join(lines, "\n")
}

var shellInterpreters = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"ash": true, "yash": true, "nu": true, "xonsh": true, "elvish": true,
}

// scriptInterpreters holds canonical (see canonicalInterpreter) interpreter families.
var scriptInterpreters = map[string]bool{
	"python": true, "perl": true, "ruby": true, "node": true, "deno": true, "bun": true, "php": true, "lua": true,
	"osascript": true, "pwsh": true, "cmd": true, "iex": true, "invoke-expression": true, "rscript": true, "julia": true, "tclsh": true,
}

// nestedShellHighRiskReason re-classifies the command string handed to a nested
// shell (`bash -c "..."`, `sh -lc '...'`, `eval "..."`) so quoting cannot hide a
// high-risk command from the segment rules.
func nestedShellHighRiskReason(bin string, args []string, roots []string, depth int) string {
	var text string
	switch {
	case bin == "eval":
		text = strings.Join(args, " ")
	case shellInterpreters[canonicalInterpreter(bin)]:
		for i, a := range args {
			if a == "--" {
				break
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c") {
				if i+1 < len(args) {
					text = args[i+1]
				}
				break
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if r, why := classifyCommandRiskDepth(text, roots, "", depth+1); r == RiskHigh {
		return "nested shell: " + why
	}
	return ""
}

// isBareInterpreterTokens reports whether tokens invoke a shell or script
// interpreter without a script file, i.e. the program text comes from stdin,
// a heredoc, or a here-string (`sh`, `FOO=1 sh`, `env -i sh`, `time sh`,
// `bash -s -- x`, `python3 - <<eof`, `node < /dev/stdin`).
func isBareInterpreterTokens(tokens []shellToken) bool {
	bin, _, args, _ := segmentCommandTokens(tokens, true)
	if bin == "" {
		return false
	}
	fam := canonicalInterpreter(bin)
	if !shellInterpreters[fam] && !scriptInterpreters[fam] {
		return false
	}
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch {
		case a == "--" || a == "-" || a == "-s":
			return true
		case strings.HasPrefix(a, "-"):
		default:
			return false // a script path, or the code operand of -c / -e
		}
	}
	return true
}

func opaqueCommandReason(collapsed string, includeInline bool) string {
	segs := collectParsedSegments(collapsed)
	return opaqueCommandReasonSegments(segs, segs, nil, includeInline)
}

// opaqueCommandReasonSegments flags shell syntax whose executed program cannot
// be determined statically: a command name taken from a variable or command
// substitution (`$CMD args`, `$(which x) ...`), inline interpreter code (when
// includeInline is true), awk/sed shell execution or external file I/O, and
// program text piped or redirected into a bare shell or interpreter.
func opaqueCommandReasonSegments(segs, origSegs []shellSegment, roots []string, includeInline bool) string {
	for idx, seg := range segs {
		bin, cmdTok, args, _ := segmentCommandTokens(seg.tokens, false)
		origArgs := args
		if idx < len(origSegs) {
			if _, _, oa, _ := segmentCommandTokens(origSegs[idx].tokens, false); len(oa) == len(args) {
				origArgs = oa
			}
		}
		if bin != "" && !cmdTok.singleQuoted && strings.HasPrefix(bin, "$") {
			return "command name from variable or substitution"
		}
		if includeInline {
			uBin, _, uArgs, _ := segmentCommandTokens(seg.tokens, true)
			if hasInlineProgram(uBin, uArgs) {
				return "inline interpreter code"
			}
		}
		if reason := awkSedExecReasonSegment(bin, args, origArgs, roots); reason != "" {
			return reason
		}
		if (seg.afterPipe || seg.hasInputRedirect) && isBareInterpreterTokens(seg.tokens) {
			if seg.afterPipe {
				return "program piped into interpreter"
			}
			return "program redirected into interpreter"
		}
	}
	return ""
}

// hasInlineProgram reports whether an interpreter is given its program text on
// the command line (`python3 -c`, `node -e/-p`, `perl -pe`, `ruby -e`, `php -r`,
// `deno eval`, `pwsh -command`, `cmd /c`, ...). That code can do anything the
// interpreter can, and the classifier cannot verify it, so it needs approval.
// Only options before the first positional argument are considered: anything
// after a script path belongs to the script.
func hasInlineProgram(bin string, args []string) bool {
	bin = canonicalInterpreter(bin)
	// Environment/package runners (`uv run python -c`, `npx node -e`,
	// `conda run -n x python -c`) forward to the interpreter named after them.
	if inlineRunners[bin] {
		for i, a := range args {
			if b := canonicalInterpreter(normalizeRiskBinName(a)); b != bin && inlineInterpreters[b] {
				return hasInlineProgram(b, args[i+1:])
			}
		}
		return false
	}
	if bin == "deno" && firstPositional(args) == "eval" {
		return true
	}
	if bin == "cmd" {
		return hasAnyArg(args, "/c", "/k", "/r")
	}
	if bin == "python" {
		return pythonHasInlineProgram(args)
	}
	if bin == "pwsh" {
		return pwshHasInlineProgram(args)
	}
	valueFlags := interpreterValueFlags[bin]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			return false // script path / stdin / end of options: the rest belongs to the program
		}
		long := strings.HasPrefix(a, "--")
		short := strings.TrimPrefix(a, "-")
		switch bin {
		case "node", "bun":
			// Also the attached form (`-e"code"`, `-pcode`).
			if (!long && (strings.HasPrefix(short, "e") || strings.HasPrefix(short, "p"))) ||
				strings.HasPrefix(a, "--eval") || strings.HasPrefix(a, "--print") {
				return true
			}
		case "perl", "ruby":
			// -e/-E (lowercased), possibly bundled: -e, -ne, -pe, -lane. Options
			// that take an attached value (-i.ext, -mmodule, -d:mod, -rlib) are skipped.
			if !long && short != "" && !strings.ContainsRune("imdrx", rune(short[0])) && strings.Contains(short, "e") {
				return true
			}
		case "php":
			// -r code, -B/-R/-E begin/per-line/end code (lowercased).
			// Attached code is accepted too (`-r'echo 1;'`).
			if !long && short != "" && strings.ContainsRune("rbe", rune(short[0])) {
				return true
			}
		case "lua", "osascript", "rscript", "julia", "tclsh", "elixir", "erl":
			if (!long && strings.HasPrefix(short, "e")) || strings.HasPrefix(a, "--eval") {
				return true
			}
		case "nu", "xonsh", "elvish":
			// Not POSIX shells: their -c text cannot be re-parsed with shell rules.
			if (!long && strings.HasPrefix(short, "c")) || a == "--commands" || a == "--command" {
				return true
			}
		case "tsx", "ts-node", "esno", "r", "racket", "scala", "kotlin", "kotlinc", "groovy", "clojure", "clj", "bb",
			"guile", "sbcl", "ghc", "runghc", "runhaskell", "swift", "crystal", "nim", "ocaml", "jshell":
			switch a {
			case "-p", "-c", "--eval", "-eval", "--exec", "-exec", "--expression", "--print", "-expr":
				return true
			}
			if !long && strings.HasPrefix(short, "e") { // -e and attached -e'code'
				return true
			}
		}
		// Skip the separate value of an option that takes one (`python -X dev -c`,
		// `node -r dotenv/config -e`, `pwsh -ExecutionPolicy Bypass -Command`).
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.Contains(a, "=") {
			for _, vf := range valueFlags {
				if a == vf {
					i++
					break
				}
			}
		}
	}
	return false
}

// interpreterValueFlags lists (lowercased) options whose value is a separate
// argument, per canonical interpreter, so the value is not mistaken for a script.
var interpreterValueFlags = map[string][]string{
	"node": {"-r", "--require", "--import", "--loader", "--experimental-loader", "-c", "--conditions", "--env-file", "--title", "--input-type"},
	"bun":  {"-r", "--preload", "--cwd", "--env-file", "--config", "-c"},
	"ruby": {"-i", "-c", "-r", "-x"},
	"perl": {"-i"},
	"php":  {"-c", "-d", "-z"},
	"lua":  {"-l"},
}

func parsePowerShellSwitchBody(arg string) (string, bool) {
	if len(arg) < 2 || strings.HasPrefix(arg, "--") {
		return "", false
	}
	if arg[0] != '-' && arg[0] != '/' {
		return "", false
	}
	return strings.ToLower(arg[1:]), true
}

func isPowerShellEncodedFlag(arg string) bool {
	body, ok := parsePowerShellSwitchBody(arg)
	if !ok {
		return false
	}
	return body == "e" || body == "ec" || (len(body) >= 2 && strings.HasPrefix("encodedcommand", body))
}

func isPowerShellCommandFlag(arg string) bool {
	body, ok := parsePowerShellSwitchBody(arg)
	if !ok {
		return false
	}
	return body != "" && (strings.HasPrefix("command", body) || strings.HasPrefix("commandwithargs", body) || body == "cwa")
}

func isPowerShellValueFlag(body string) bool {
	for _, full := range []string{
		"executionpolicy", "ep", "ex",
		"windowstyle",
		"workingdirectory", "wd",
		"configurationname",
		"outputformat", "of",
		"inputformat", "if",
		"settingsfile",
		"version",
	} {
		if body == full || (len(body) >= 2 && strings.HasPrefix(full, body)) {
			return true
		}
	}
	return body == "w" || body == "v" || body == "o"
}

func pwshHasInlineProgram(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || a == "-" {
			return false
		}
		body, ok := parsePowerShellSwitchBody(a)
		if !ok {
			return false
		}
		if isPowerShellEncodedFlag(a) || isPowerShellCommandFlag(a) {
			return true
		}
		if body == "f" || (len(body) >= 2 && strings.HasPrefix("file", body)) {
			return false
		}
		if i+1 < len(args) && !strings.ContainsAny(a, "=:") {
			if _, nextIsSwitch := parsePowerShellSwitchBody(args[i+1]); !nextIsSwitch && isPowerShellValueFlag(body) {
				i++
			}
		}
	}
	return false
}

// versionedInterpreterRE matches interpreter executables with an optional
// version and build suffix: python3.13, python3.13t, pythonw, py, pypy3.10,
// ruby3.3, perl5.38, php8.3, lua5.4, luajit2.1, node22, bash5, pwsh-preview,
// python3.12-dbg, python3.11-intel64.
var versionedInterpreterRE = regexp.MustCompile(`^(python|pypy|py|ruby|perl|php|luajit|lua|nodejs|node|bun|deno|bash|zsh|ksh|mksh|dash|fish|tcsh|csh|sh|tclsh|julia|pwsh|powershell|osascript|rscript|elixir|erl)(w)?([0-9][0-9.]*[a-z]?)?(-(dbg|debug|preview|lts|intel64|arm64|x86_64|universal2))?$`)

// canonicalInterpreter maps an executable name to its interpreter family
// ("python", "node", "ruby", "perl", "php", "lua", "pwsh", "bash", ...).
// Unrecognised names are returned unchanged.
func canonicalInterpreter(bin string) string {
	if m := versionedInterpreterRE.FindStringSubmatch(bin); m != nil {
		switch fam := m[1]; fam {
		case "python", "pypy", "py":
			return "python"
		case "nodejs":
			return "node"
		case "luajit":
			return "lua"
		case "mksh":
			return "ksh"
		case "powershell":
			return "pwsh"
		default:
			return fam
		}
	}
	// Alternative implementations and shells around the same languages
	// (ipython, graalpython, micropython, jruby, truffleruby).
	switch {
	case strings.Contains(bin, "python") && !strings.HasSuffix(bin, "-config"):
		return "python"
	case strings.HasSuffix(bin, "ruby"):
		return "ruby"
	}
	return bin
}

var (
	awkSystemRE  = regexp.MustCompile(`\bsystem\s*\(`)
	awkPipeCmdRE = regexp.MustCompile(`\|\s*["']|["']\s*\||\|\s*getline\b`)
)

// awkSedExecReasonSegment inspects ONLY a single awk or sed segment's own
// arguments (never outer pipeline stages) for shell command execution
// (system(), command pipes, GNU sed `e`/`s///e`) or outside-workspace file I/O.
func awkSedExecReasonSegment(bin string, args, origArgs []string, roots []string) string {
	switch bin {
	case "awk", "gawk", "mawk", "nawk", "busybox":
		checkArgs := args
		checkOrig := origArgs
		if bin == "busybox" {
			if firstPositional(args) != "awk" {
				return ""
			}
			for i, a := range args {
				if a == "awk" {
					checkArgs = args[i+1:]
					if i+1 <= len(origArgs) {
						checkOrig = origArgs[i+1:]
					}
					break
				}
			}
		}
		for i, a := range checkArgs {
			if awkSystemRE.MatchString(a) || strings.Contains(a, "|&") || awkPipeCmdRE.MatchString(a) {
				return "awk executes shell commands"
			}
			oa := a
			if i < len(checkOrig) {
				oa = checkOrig[i]
			}
			for _, target := range extractAwkFileIOTargets(oa) {
				t := strings.ToLower(strings.TrimSpace(target))
				if t != "" && isOutsideWorkspacePath(t) && !isHarmlessSink(t) && (len(roots) == 0 || !isWithinAnyWorkspaceRoot(target, roots)) {
					return "awk file I/O outside workspace"
				}
			}
		}
	case "sed", "gsed":
		for i, a := range args {
			for _, cmd := range strings.FieldsFunc(a, func(r rune) bool { return r == ';' || r == '\n' }) {
				if sedScriptExecutes(strings.TrimSpace(cmd)) {
					return "sed executes shell commands"
				}
			}
			oa := a
			if i < len(origArgs) {
				oa = origArgs[i]
			}
			for _, target := range extractSedFileIOTargets(oa) {
				t := strings.ToLower(strings.TrimSpace(target))
				if t != "" && isOutsideWorkspacePath(t) && !isHarmlessSink(t) && (len(roots) == 0 || !isWithinAnyWorkspaceRoot(target, roots)) {
					return "sed file I/O outside workspace"
				}
			}
		}
	}
	return ""
}

// sedSubstituteFlags returns the trailing flags of a sed `s<d>pat<d>rep<d>flags`
// expression, respecting backslash-escaped delimiters so `/` inside a `w /path`
// target is never mistaken for another delimiter.
func sedSubstituteFlags(script string) (string, bool) {
	if len(script) < 4 || script[0] != 's' {
		return "", false
	}
	delim := script[1]
	if delim == '\\' || delim == '\n' || delim == ' ' {
		return "", false
	}
	found := 0
	for i := 2; i < len(script); i++ {
		if script[i] == '\\' && i+1 < len(script) {
			i++
			continue
		}
		if script[i] == delim {
			found++
			if found == 2 {
				return script[i+1:], true
			}
		}
	}
	return "", false
}

// sedScriptExecutes detects the GNU sed `e` command and the `e` flag of `s`.
func sedScriptExecutes(script string) bool {
	if script == "" || strings.HasPrefix(script, "-") {
		return false
	}
	script = strings.TrimSpace(stripSedAddress(script))
	if script == "e" || strings.HasPrefix(script, "e ") {
		return true
	}
	flags, ok := sedSubstituteFlags(script)
	if !ok {
		return false
	}
	for _, r := range flags {
		switch {
		case r == 'e':
			return true
		case r == 'g' || r == 'p' || r == 'i' || r == 'm' || (r >= '0' && r <= '9'):
		default:
			return false // e.g. a `w file` flag; stop before reading the filename
		}
	}
	return false
}

// quotedStrings returns the contents of every '...' and "..." span in s.
func quotedStrings(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		q := s[i]
		if q != '\'' && q != '"' {
			continue
		}
		end := strings.IndexByte(s[i+1:], q)
		if end < 0 {
			break
		}
		out = append(out, s[i+1:i+1+end])
		i += end + 1
	}
	return out
}

// stripSedAddress removes a leading sed address (`12`, `$`, `1,5`, `/re/`,
// `\%re%`, `addr!`) so the command letter that follows can be inspected.
func stripSedAddress(script string) string {
	for i := 0; i < 2; i++ { // at most "addr1,addr2"
		switch {
		case script == "":
			return script
		case script[0] == '/':
			end := strings.IndexByte(script[1:], '/')
			if end < 0 {
				return script
			}
			script = script[end+2:]
		case script[0] == '\\' && len(script) > 2:
			end := strings.IndexByte(script[2:], script[1])
			if end < 0 {
				return script
			}
			script = script[end+3:]
		default:
			script = strings.TrimLeft(script, "0123456789$~+")
		}
		if !strings.HasPrefix(script, ",") {
			break
		}
		script = script[1:]
	}
	return strings.TrimLeft(script, "! ")
}

var inlineRunners = map[string]bool{
	"uv": true, "uvx": true, "poetry": true, "pipenv": true, "pdm": true, "rye": true, "hatch": true, "conda": true,
	"mamba": true, "micromamba": true, "pixi": true, "mise": true, "asdf": true, "npx": true, "bunx": true, "pnpx": true,
	"pnpm": true, "yarn": true, "npm": true, "dotenv": true, "direnv": true, "nix-shell": true,
}

var inlineInterpreters = map[string]bool{
	"nu": true, "xonsh": true, "elvish": true,
	"tsx": true, "ts-node": true, "esno": true, "r": true, "racket": true, "scala": true, "kotlin": true, "groovy": true,
	"clojure": true, "clj": true, "bb": true, "guile": true, "sbcl": true, "ghc": true, "runghc": true, "swift": true,
	"python": true, "node": true, "bun": true, "deno": true, "perl": true, "ruby": true, "php": true, "lua": true,
	"osascript": true, "rscript": true, "julia": true, "tclsh": true, "elixir": true, "erl": true, "pwsh": true, "cmd": true,
}

// pythonHasInlineProgram parses CPython's command line the way the interpreter
// does and reports whether program text is supplied with -c, including the
// bundled and attached forms (`-c code`, `-ccode`, `-c"code"`, `-Ic code`,
// `-bbc code`). Options that cannot be resolved with certainty count as inline
// code so they go to approval. Arguments are lowercased by the classifier, so
// -X (takes a value) and -x (flag) are indistinguishable and handled
// conservatively.
var pyLauncherSelectorRE = regexp.MustCompile(`^([0-9]+(\.[0-9]+)*t?(-(32|64|arm64))?|v:[a-z0-9./_-]+)$`)

func pythonHasInlineProgram(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-" || a == "--" || !strings.HasPrefix(a, "-"):
			return false // stdin, end of options, or a script path: the rest is program argv
		case strings.HasPrefix(a, "--"):
			switch {
			case a == "--check-hash-based-pycs":
				i++
			case strings.HasPrefix(a, "--check-hash-based-pycs="), a == "--version", strings.HasPrefix(a, "--help"):
			default:
				return true // unknown long option: cannot be sure how it is parsed
			}
			continue
		}
		bundle := a[1:]
		if pyLauncherSelectorRE.MatchString(bundle) {
			continue // Windows `py` launcher version selector: -3, -3.13, -3.13-64, -V:3.13
		}
	opts:
		for j := 0; j < len(bundle); j++ {
			switch ch := bundle[j]; {
			case ch == 'c':
				return true
			case ch == 'm':
				// Flag stdlib modules that execute arbitrary inline code strings
				// (`python3 -m timeit "import os; ..."`, `python3 -m code`, etc.).
				mod := bundle[j+1:]
				if mod == "" && i+1 < len(args) {
					mod = args[i+1]
				}
				switch strings.ToLower(strings.TrimSpace(mod)) {
				case "timeit", "code", "pdb", "idlelib":
					return true
				}
				return false // -m module: everything after belongs to the module
			case ch == 'w': // -W arg
				if j+1 == len(bundle) && i+1 < len(args) {
					i++
				}
				break opts
			case ch == 'x': // -X arg or the -x flag
				rest := bundle[j+1:]
				if rest != "" {
					if strings.ContainsRune(rest, 'c') {
						return true // could be "-x" followed by a bundled "-c"
					}
					break opts // attached -X value (-Xdev, -Xutf8)
				}
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++ // separate -X value; if it was really -x this skips a script name, which is conservative
				}
				break opts
			case strings.IndexByte("bdehiopqrsuv?", ch) >= 0:
				// flags without a value (lowercased b/B d E h i/I O P q R s/S u v/V ?)
			default:
				return true // unknown option: require approval
			}
		}
	}
	return false
}
