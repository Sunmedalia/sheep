package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

const (
	defaultOutputMaxBytes = 16 * 1024
	headKeepBytes         = 4 * 1024
	tailKeepBytes         = 11 * 1024
)

// FileDiff records a single file change produced by a tool call for UI & Review.
type FileDiff struct {
	Path      string
	OldText   string
	OldExists bool
	NewText   string
	Added     int
	Removed   int
}

// ToolOutput is the structured result returned by Tool.Execute.
type ToolOutput struct {
	Text      string
	IsError   bool
	Title     string
	Locations []acp.ToolCallLocation
	Diffs     []FileDiff
	Images    []llm.ContentPart
	TermTail  string
	SpillPath string
	Metadata  map[string]any
}

// SubagentRequest is passed by spawn_subagent to the harness orchestrator.
type SubagentRequest struct {
	Role     string
	Prompt   string
	MaxSteps int
}

// ExecContext provides host services and harness callbacks to a tool execution.
type ExecContext struct {
	Host                     agent.HostEnv
	Mode                     string // "auto" | "plan" | "bypass" | "ask" (legacy "code" -> "auto")
	AgentName                string
	ScratchDir               string
	AllowedReadRoots         []string                        // read-only roots outside workspace (e.g. bundled skill scripts/references)
	Reads                    *ReadTracker                    // nil disables read-before-write checks
	BgProcs                  *agent.BackgroundProcessManager // session-scoped background process manager (optional)
	SensitiveFilePolicy      string
	Web                      config.NativeWebConfig
	RequireCommandPermission bool
	BypassPermissions        bool
	SandboxCommands          bool
	AllowSubagent            bool

	OnStreamTail              func(tail string)
	OnPlanUpdate              func(entries []acp.PlanEntry)
	RecordWritten             func(string, agent.DiskText, [32]byte) error
	RecordBeforeWrite         func(absPath string, prev agent.DiskText) error
	SpawnSubagent             func(ctx context.Context, req SubagentRequest) (string, error)
	LoadSkill                 func(ctx context.Context, name string) (string, error)
	ReadMCPResource           func(ctx context.Context, serverID, uri string) (string, string, error)
	SearchMCPTools            func(ctx context.Context, query, server string, limit int) (string, error)
	SearchMCPToolsWithOptions func(ctx context.Context, query, server string, limit int, activate *bool) (string, error)
	InboxHandler              func(ctx context.Context, req InboxRequest) (string, error)
}

// Tool defines one callable ACI primitive in the Native Agent harness.
type Tool interface {
	Name() string
	Description() string
	Kind() string // "read" | "edit" | "execute" | "search" | "think" | "other"
	ReadOnly() bool
	Schema() json.RawMessage
	Execute(ctx context.Context, ec *ExecContext, rawInput json.RawMessage) ToolOutput
}

// Registry holds built-in and dynamically attached (e.g. MCP) tools.
// All operations are safe for concurrent use while MCP servers attach/detach.
// Tools registered via RegisterDeferred stay callable via Get(name) and
// discoverable via mcp_tool_search without inflating req.Tools or busting the
// prompt cache prefix until explicitly activated via ActivateDeferred.
type Registry struct {
	standard    bool
	mu          sync.RWMutex
	order       []string
	byID        map[string]Tool
	deferred    map[string]bool
	activated   map[string]bool
	activeOrder []string
}

func NewRegistry(tools ...Tool) *Registry {
	r := &Registry{
		byID:      make(map[string]Tool, len(tools)),
		deferred:  make(map[string]bool),
		activated: make(map[string]bool),
	}
	for _, t := range tools {
		r.Register(t)
	}
	return r
}

func (r *Registry) Register(t Tool) {
	if t == nil || t.Name() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[string]Tool)
	}
	name := t.Name()
	if _, exists := r.byID[name]; !exists {
		r.order = append(r.order, name)
	}
	r.byID[name] = t
	delete(r.deferred, name)
}

// RegisterDeferred registers t so it can be searched, inspected, and executed,
// while omitting its full schema from StableSpecs until ActivateDeferred(name)
// is called. If name was already activated earlier in the session, it remains active.
func (r *Registry) RegisterDeferred(t Tool) {
	if t == nil || t.Name() == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = make(map[string]Tool)
	}
	if r.deferred == nil {
		r.deferred = make(map[string]bool)
	}
	if r.activated == nil {
		r.activated = make(map[string]bool)
	}
	name := t.Name()
	if _, exists := r.byID[name]; !exists {
		r.order = append(r.order, name)
	}
	r.byID[name] = t
	if !r.activated[name] {
		r.deferred[name] = true
	}
}

// ActivateDeferred promotes a deferred tool into the append-only active list so
// subsequent StableSpecs calls include its schema at the tail without mutating
// any earlier tool prefix.
func (r *Registry) ActivateDeferred(name string) bool {
	if name == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[name]; !ok {
		return false
	}
	// If already visible (eagerly registered or previously activated), leave its
	// existing StableSpecs slot untouched so prompt-cache prefix order never shifts.
	if !r.deferred[name] {
		return true
	}
	if r.activated == nil {
		r.activated = make(map[string]bool)
	}
	delete(r.deferred, name)
	if !r.activated[name] {
		r.activated[name] = true
		r.activeOrder = append(r.activeOrder, name)
	}
	return true
}

// DeferIfPresent hides an already-registered built-in tool from StableSpecs
// until ActivateDeferred(name) is called (no-op if already explicitly activated).
func (r *Registry) DeferIfPresent(name string) {
	if name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[name]; !ok {
		return
	}
	if r.activated[name] {
		return
	}
	if r.deferred == nil {
		r.deferred = make(map[string]bool)
	}
	r.deferred[name] = true
}

// IsDeferred reports whether name is registered but currently hidden from StableSpecs.
func (r *Registry) IsDeferred(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.deferred[name]
}

func (r *Registry) Unregister(name string) {
	if name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[name]; !exists {
		return
	}
	delete(r.byID, name)
	delete(r.deferred, name)
	delete(r.activated, name)
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	for i, n := range r.activeOrder {
		if n == name {
			r.activeOrder = append(r.activeOrder[:i], r.activeOrder[i+1:]...)
			break
		}
	}
}

// UnregisterWhere removes every tool matching pred.
func (r *Registry) UnregisterWhere(pred func(Tool) bool) int {
	if pred == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	removed := 0
	removedNames := map[string]bool{}
	kept := r.order[:0]
	for _, name := range r.order {
		t := r.byID[name]
		if t != nil && pred(t) {
			delete(r.byID, name)
			delete(r.deferred, name)
			delete(r.activated, name)
			removedNames[name] = true
			removed++
			continue
		}
		kept = append(kept, name)
	}
	r.order = kept
	if len(removedNames) > 0 && len(r.activeOrder) > 0 {
		keptActive := r.activeOrder[:0]
		for _, name := range r.activeOrder {
			if !removedNames[name] {
				keptActive = append(keptActive, name)
			}
		}
		r.activeOrder = keptActive
	}
	return removed
}

func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.byID[name]
	return t, ok
}

// Names returns registered tool names in registration order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// StableSpecs returns the mode-invariant tool schema list for the primary
// harness loop so switching between auto/plan/ask/bypass never mutates
// the leading req.Tools array and never invalidates the provider KV prompt cache.
// Deferred tools (e.g. asynchronously connected MCP tools) are omitted until
// explicitly promoted via ActivateDeferred, at which point they are appended in
// monotonic activation order at the tail of the slice.
func (r *Registry) StableSpecs(allowSubagent bool) []llm.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	builtins := make([]llm.ToolSpec, 0, len(r.order))
	var eagerMCP []llm.ToolSpec
	for _, name := range r.order {
		if r.deferred[name] || r.activated[name] {
			continue
		}
		t := r.byID[name]
		if !AllowedInMode(t, "auto", allowSubagent) {
			continue
		}
		spec := llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		}
		if strings.HasPrefix(name, "mcp__") {
			eagerMCP = append(eagerMCP, spec)
		} else {
			builtins = append(builtins, spec)
		}
	}
	if len(eagerMCP) > 1 {
		sort.Slice(eagerMCP, func(i, j int) bool { return eagerMCP[i].Name < eagerMCP[j].Name })
	}
	out := append(builtins, eagerMCP...)
	for _, name := range r.activeOrder {
		if r.deferred[name] {
			continue
		}
		t, ok := r.byID[name]
		if !ok || !AllowedInMode(t, "auto", allowSubagent) {
			continue
		}
		out = append(out, llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		})
	}
	return out
}

// SpecsForMode returns tool schemas allowed in mode ("auto", "plan", "bypass",
// "ask"; legacy "code" maps to "auto"). Built-in tools retain their
// canonical order while dynamically registered MCP tools are sorted alphabetically
// so concurrent MCP connects/reconnects never churn the prompt cache prefix.
func (r *Registry) SpecsForMode(mode string, allowSubagent bool) []llm.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	builtins := make([]llm.ToolSpec, 0, len(r.order))
	var mcpSpecs []llm.ToolSpec
	for _, name := range r.order {
		if r.deferred[name] {
			continue
		}
		t := r.byID[name]
		if !AllowedInMode(t, mode, allowSubagent) {
			continue
		}
		spec := llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: t.Schema(),
		}
		if strings.HasPrefix(name, "mcp__") {
			mcpSpecs = append(mcpSpecs, spec)
		} else {
			builtins = append(builtins, spec)
		}
	}
	if len(mcpSpecs) > 1 {
		sort.Slice(mcpSpecs, func(i, j int) bool { return mcpSpecs[i].Name < mcpSpecs[j].Name })
	}
	return append(builtins, mcpSpecs...)
}

// AllowedInMode enforces mode-level capability boundaries deterministically.
func AllowedInMode(t Tool, mode string, allowSubagent bool) bool {
	if t == nil {
		return false
	}
	if t.Name() == "spawn_subagent" && !allowSubagent {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "plan":
		return t.ReadOnly() || t.Name() == "update_plan"
	case "ask", "review": // legacy "review" aliases to strictly read-only "ask"
		return t.ReadOnly()
	default: // "auto", "bypass", legacy "code"
		return true
	}
}

// DefaultRegistry builds the standard toolset.
func DefaultRegistry() *Registry {
	r := NewRegistry(
		ReadTool{},
		OutlineTool{},
		ListDirTool{},
		EditTool{},
		MultiEditTool{},
		WriteTool{},
		GlobTool{},
		GrepTool{},
		GitTool{},
		BashTool{},
		BashProcessTool{},
		UpdatePlanTool{},
		SpawnSubagentTool{},
		LoadSkillTool{},
		WebSearchTool{},
		WebFetchTool{},
		InboxTool{},
		MCPToolSearchTool{},
	)
	r.standard = true
	return r
}

var spillSeq atomic.Uint64

// ShapeOutput enforces SWE-agent ACI bounded-output discipline: if text exceeds
// maxBytes, it keeps head + tail, surfaces high-signal error/failure lines from
// the omitted middle, and spills the complete output into scratchDir with an
// actionable file pointer so the model never suffers context blow-up.
func ShapeOutput(text, scratchDir, tag string, maxBytes int) (shaped string, spillPath string) {
	return ShapeOutputWithSpill(text, "", scratchDir, tag, maxBytes)
}

// ShapeOutputWithSpill shapes text to maxBytes, reusing existingSpillPath when
// the runner already streamed the complete raw output to disk so we never
// overwrite a complete spill file with an already-truncated in-memory buffer.
func ShapeOutputWithSpill(text, existingSpillPath, scratchDir, tag string, maxBytes int) (shaped string, spillPath string) {
	if maxBytes <= 0 {
		maxBytes = defaultOutputMaxBytes
	}
	if len(text) <= maxBytes {
		return text, existingSpillPath
	}
	head := headKeepBytes
	tail := tailKeepBytes
	if head+tail >= maxBytes {
		head = maxBytes / 3
		tail = maxBytes - head - 256
		if tail < 256 {
			tail = maxBytes / 2
			head = maxBytes - tail
		}
	}
	headStr := validUTF8Prefix(text, head)
	tailStr := validUTF8Suffix(text, tail)

	// Extract high-signal error/failure lines from the omitted middle so the
	// first compiler error or failing assertion isn't hidden in a spill file.
	midStart := len(headStr)
	midEnd := len(text) - len(tailStr)
	var signalBlock string
	if midEnd > midStart {
		signalBudget := min(maxBytes/5, 3072)
		if signalBudget >= 256 {
			startLine := strings.Count(text[:midStart], "\n") + 1
			signalBlock = extractOmittedSignalLines(text[midStart:midEnd], startLine, 18, signalBudget)
			if signalBlock != "" {
				// Carve signal block space out of head/tail to stay within budget.
				trim := len(signalBlock)
				tailTrim := min(trim*2/3, max(0, tail-1024))
				headTrim := min(trim-tailTrim, max(0, head-512))
				if tailTrim > 0 || headTrim > 0 {
					head -= headTrim
					tail -= tailTrim
					headStr = validUTF8Prefix(text, head)
					tailStr = validUTF8Suffix(text, tail)
				}
			}
		}
	}

	omitted := len(text) - len(headStr) - len(tailStr)
	totalLines := strings.Count(text, "\n") + 1

	note := fmt.Sprintf("\n\n... [output truncated: %d bytes omitted across %d total lines", omitted, totalLines)
	if existingSpillPath != "" {
		spillPath = existingSpillPath
		note += fmt.Sprintf("; full raw output saved to %s (search with Grep path=<that path> pattern=... or page with Read file_path=<that path> offset=N)", existingSpillPath)
	} else if scratchDir != "" {
		if err := os.MkdirAll(scratchDir, 0700); err == nil {
			safeTag := sanitizeTag(tag)
			fname := fmt.Sprintf("%s-%d.txt", safeTag, spillSeq.Add(1))
			full := filepath.Join(scratchDir, fname)
			if err := os.WriteFile(full, []byte(text), 0600); err == nil {
				spillPath = full
				note += fmt.Sprintf("; full output saved to %s (search with Grep path=<that path> pattern=... or page with Read file_path=<that path> offset=N)", full)
			}
		}
	}
	note += "] ..."
	if signalBlock != "" {
		note += "\n" + signalBlock
	}
	note += "\n\n"
	return headStr + note + tailStr, spillPath
}

func extractOmittedSignalLines(mid string, startLine, maxLines, maxBytes int) string {
	if mid == "" || maxLines <= 0 || maxBytes <= 0 {
		return ""
	}
	const header = "Key error/failure lines from omitted middle:\n"
	headQuota := maxLines
	tailQuota := 0
	if maxLines >= 4 {
		headQuota = (maxLines*5 + 4) / 9 // ~10 for maxLines=18
		tailQuota = maxLines - headQuota // ~8 for maxLines=18
	}
	type signalEntry struct {
		lineNo  int
		snippet string
	}
	seen := make(map[string]bool, maxLines*2)
	headEntries := make([]signalEntry, 0, headQuota)
	tailEntries := make([]signalEntry, 0, tailQuota)

	lineNo := startLine
	rest := mid
	for len(rest) > 0 {
		var line string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			line = rest[:nl]
			rest = rest[nl+1:]
		} else {
			line = rest
			rest = ""
		}
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed != "" && isHighSignalErrorLine(trimmed) && !seen[trimmed] {
			seen[trimmed] = true
			snippet := trimmed
			if len(snippet) > 220 {
				snippet = validUTF8Prefix(snippet, 220) + "…"
			}
			ent := signalEntry{lineNo: lineNo, snippet: snippet}
			if len(headEntries) < headQuota {
				headEntries = append(headEntries, ent)
				if tailQuota == 0 && len(headEntries) >= headQuota {
					break
				}
			} else if tailQuota > 0 {
				if len(tailEntries) < tailQuota {
					tailEntries = append(tailEntries, ent)
				} else {
					copy(tailEntries, tailEntries[1:])
					tailEntries[tailQuota-1] = ent
				}
			}
		}
		lineNo++
	}
	if len(headEntries) == 0 && len(tailEntries) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(header)
	kept := 0
	appendEnt := func(e signalEntry) bool {
		entry := fmt.Sprintf("  L%d: %s\n", e.lineNo, e.snippet)
		if sb.Len()+len(entry) > maxBytes {
			return false
		}
		sb.WriteString(entry)
		kept++
		return true
	}
	for _, e := range headEntries {
		if !appendEnt(e) {
			break
		}
	}
	for _, e := range tailEntries {
		if !appendEnt(e) {
			break
		}
	}
	if kept == 0 {
		return ""
	}
	return strings.TrimRight(sb.String(), "\n")
}

var errorSignalKeywords = []string{
	"error", "fail", "failed", "fatal", "panic", "exception", "traceback", "assertion",
}

func isHighSignalErrorLine(trimmed string) bool {
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "--- fail:") ||
		strings.HasPrefix(lower, "fail\t") ||
		strings.Contains(lower, "undefined:") ||
		strings.Contains(lower, "undefined reference") ||
		strings.Contains(lower, "linker command failed") ||
		strings.Contains(lower, "compilation terminated") ||
		strings.Contains(lower, "collect2: error") ||
		strings.Contains(lower, "error[e") ||
		strings.Contains(lower, "make: ***") ||
		strings.Contains(lower, "no such file or directory") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "command not found") ||
		strings.Contains(lower, "cannot find ") ||
		strings.Contains(lower, "core dumped") ||
		strings.Contains(lower, "out of memory") ||
		strings.Contains(lower, "oom-killer") ||
		strings.Contains(lower, "exit status ") ||
		strings.Contains(lower, "syntaxerror") ||
		strings.Contains(lower, "typeerror") ||
		strings.Contains(lower, "referenceerror") ||
		strings.Contains(lower, "modulenotfounderror") ||
		strings.Contains(lower, "importerror") ||
		strings.Contains(lower, "attributeerror") ||
		strings.Contains(lower, "keyerror") ||
		strings.Contains(lower, "valueerror") ||
		strings.Contains(lower, "runtimeerror") ||
		strings.Contains(lower, "segmentation fault") {
		return true
	}
	for _, kw := range errorSignalKeywords {
		if containsSignalOutsideZeroCount(trimmed, lower, kw) {
			return true
		}
	}
	return false
}

func isSignalWordBoundary(raw, lower string, pos, end int) bool {
	leftOK := pos == 0 ||
		(!isASCIIIdentByte(lower[pos-1])) ||
		(len(raw) == len(lower) && raw[pos] >= 'A' && raw[pos] <= 'Z' && raw[pos-1] >= 'a' && raw[pos-1] <= 'z')
	rightOK := end >= len(lower) || !isASCIIIdentByte(lower[end])
	return leftOK && rightOK
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsSignalOutsideZeroCount(raw, lower, kw string) bool {
	sameLen := len(raw) == len(lower)
	for start := 0; start < len(lower); {
		rel := strings.Index(lower[start:], kw)
		if rel < 0 {
			return false
		}
		pos := start + rel
		after := pos + len(kw)
		if after < len(lower) && lower[after] == 's' {
			after++
		}
		if sameLen && !isSignalWordBoundary(raw, lower, pos, after) {
			start = pos + 1
			continue
		}
		// Skip benign zero counts like "0 errors", "0 failed", "errors: 0".
		if isZeroCountContext(lower, pos, pos+len(kw)) {
			start = pos + 1
			continue
		}
		return true
	}
	return false
}

func isZeroCountContext(lower string, pos, end int) bool {
	p := pos
	for p > 0 && (lower[p-1] == ' ' || lower[p-1] == '\t') {
		p--
	}
	if p > 0 && lower[p-1] == '0' && (p < 2 || !isASCIIIdentByte(lower[p-2])) {
		return true
	}
	q := end
	if q < len(lower) && lower[q] == 's' {
		q++
	}
	if q < len(lower) && (lower[q] == ':' || lower[q] == '=') {
		q++
		for q < len(lower) && (lower[q] == ' ' || lower[q] == '\t') {
			q++
		}
		if q < len(lower) && lower[q] == '0' && (q+1 >= len(lower) || !isASCIIIdentByte(lower[q+1])) {
			return true
		}
	}
	return false
}

func validUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for i > 0 && (s[i]&0xC0) == 0x80 {
		i--
	}
	return s[:i]
}

func validUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	i := len(s) - maxBytes
	for i < len(s) && (s[i]&0xC0) == 0x80 {
		i++
	}
	return s[i:]
}

func sanitizeTag(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 24 {
			break
		}
	}
	if b.Len() == 0 {
		return "tool"
	}
	return b.String()
}

func relDisplay(root, abs string, isRemote bool) string {
	if isRemote {
		trimmed := strings.TrimPrefix(abs, strings.TrimSuffix(root, "/")+"/")
		if trimmed != abs {
			return strings.TrimPrefix(trimmed, "/")
		}
		return abs
	}
	if rel, err := filepath.Rel(root, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return abs
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
