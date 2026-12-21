package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

type hookCLIEnv struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

func defaultHookCLIEnv() hookCLIEnv {
	return hookCLIEnv{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
}

func runHookCLI(args []string) (int, error) {
	return runHookCLIWithEnv(args, defaultHookCLIEnv())
}

func runHookCLIWithEnv(args []string, env hookCLIEnv) (int, error) {
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if len(args) == 0 {
		printHookHelp(env.Stdout)
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "help", "-h", "--help":
		printHookHelp(env.Stdout)
		return 0, nil
	case "emit", "send", "report":
		return hookCmdEmit(args[1:], env)
	default:
		if strings.HasPrefix(sub, "-") {
			return hookCmdEmit(args, env)
		}
		return 1, fmt.Errorf("unknown hook subcommand %q (supported: emit)", sub)
	}
}

func printHookHelp(w io.Writer) {
	fmt.Fprint(w, `Sheep Hook CLI — bridge external AI CLI agents into Sheep Desktop

Usage:
  sheep-engine hook emit [flags] [payload]

Flags:
  --agent <name>      External agent ID (claude, codex, gemini, cursor, agy, pi, opencode)
  --event <event>     Hook event name (PreToolUse, PostToolUse, PermissionRequest, Stop, etc.)
  --tool <name>       Optional tool name
  --message <text>    Optional status message
  --file <path>       Optional edited file path (triggers Diff Review refresh)
  --session <id>      Optional external session ID
  --cwd <dir>         Working directory of the external agent
  -t, --target <pane> Target pane reference or UID
  --config <path>     Config file path (for runtime discovery fallback)
  --stream            Process stdin JSON Lines in order, one JSON response per event
  --json              Emit machine-readable JSON response
  --strict            Fail non-zero if no Sheep engine is reachable
  --inbox             Force delivering this hook event to the shared inbox
  --no-inbox          Suppress delivering this hook event to the shared inbox
`)
}

func parseInterspersedFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	type boolFlagger interface {
		IsBoolFlag() bool
	}
	var flagArgs []string
	var posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			raw := a[1:]
			if strings.HasPrefix(raw, "-") {
				raw = raw[1:]
			}
			name := raw
			hasEq := false
			if eq := strings.IndexByte(raw, '='); eq >= 0 {
				name = raw[:eq]
				hasEq = true
			}
			if f := fs.Lookup(name); f != nil {
				flagArgs = append(flagArgs, a)
				isBool := false
				if bf, ok := f.Value.(boolFlagger); ok && bf.IsBoolFlag() {
					isBool = true
				}
				if !isBool && !hasEq {
					if i+1 >= len(args) {
						return nil, fmt.Errorf("flag needs an argument: %s", a)
					}
					i++
					flagArgs = append(flagArgs, args[i])
				}
				continue
			}
			if len(posArgs) == 0 {
				flagArgs = append(flagArgs, a)
				continue
			}
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}

func hookCmdEmit(args []string, env hookCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook emit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	agentName := fs.String("agent", "", "external agent id")
	eventName := fs.String("event", "", "hook event name")
	toolName := fs.String("tool", "", "tool name")
	message := fs.String("message", "", "status message")
	filePath := fs.String("file", "", "edited file path")
	sessionID := fs.String("session", "", "external session id")
	cwd := fs.String("cwd", "", "working directory")
	target := fs.String("target", "", "target pane")
	targetShort := fs.String("t", "", "target pane")
	cfgPath := fs.String("config", config.ResolveGlobalConfigPath(""), "sheep/dodo config path")
	// Accept & ignore legacy daemon-routing flags cleanly.
	_ = fs.String("socket", "", "deprecated")
	_ = fs.String("daemon", "", "deprecated")
	_ = fs.String("dir", "", "deprecated")
	stream := fs.Bool("stream", false, "process JSON Lines")
	jsonOut := fs.Bool("json", false, "json output")
	strict := fs.Bool("strict", false, "fail if no Sheep engine is reachable")
	forceInbox := fs.Bool("inbox", false, "always deliver this hook event to the shared inbox")
	noInbox := fs.Bool("no-inbox", false, "suppress delivering this hook event to the shared inbox")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}

	explicitTarget := firstString(*targetShort, *target)
	resolvedTarget := explicitTarget
	targetFromEnv := false
	if resolvedTarget == "" {
		if envTarget := firstString(os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")); envTarget != "" {
			resolvedTarget = envTarget
			targetFromEnv = true
		}
	}

	req := daemon.MuxHookRequest{
		Target:        resolvedTarget,
		TargetFromEnv: targetFromEnv,
		Agent:         strings.TrimSpace(*agentName),
		Event:         strings.TrimSpace(*eventName),
		Tool:          strings.TrimSpace(*toolName),
		Message:       strings.TrimSpace(*message),
		FilePath:      strings.TrimSpace(*filePath),
		SessionID:     strings.TrimSpace(*sessionID),
		CWD:           strings.TrimSpace(*cwd),
		FromHook:      os.Getenv("DODO_HOOK_ACTIVE") == "1",
	}
	if *forceInbox {
		v := true
		req.DeliverInbox = &v
	} else if *noInbox {
		v := false
		req.DeliverInbox = &v
	}

	if *stream {
		if len(pos) != 0 || env.Stdin == nil {
			return 1, errors.New("--stream requires stdin JSON Lines without positional arguments")
		}
		return streamHookEvents(env, req, *cfgPath, *strict)
	}
	var rawPayload []byte
	for _, p := range pos {
		trimmed := strings.TrimSpace(p)
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			rawPayload = []byte(trimmed)
			break
		}
		if req.Event == "" {
			req.Event = trimmed
		} else if req.Message == "" {
			req.Message = trimmed
		}
	}
	if len(rawPayload) == 0 && env.Stdin != nil && !isTerminalReader(env.Stdin) {
		if b, readErr := io.ReadAll(io.LimitReader(env.Stdin, 512*1024)); readErr == nil {
			trimmed := strings.TrimSpace(string(b))
			if strings.HasPrefix(trimmed, "{") {
				rawPayload = []byte(trimmed)
			}
		}
	}
	return emitHookEvent(env, req, *cfgPath, rawPayload, *strict, *jsonOut)
}

func streamHookEvents(env hookCLIEnv, base daemon.MuxHookRequest, cfgPath string, strict bool) (int, error) {
	scan := bufio.NewScanner(env.Stdin)
	scan.Buffer(nil, 512*1024+1)
	stdout := env.Stdout
	var response bytes.Buffer
	env.Stdout = &response
	enc := json.NewEncoder(stdout)
	for scan.Scan() {
		raw := bytes.TrimSpace(scan.Bytes())
		response.Reset()
		if !bytes.HasPrefix(raw, []byte("{")) || !json.Valid(raw) {
			return 1, errors.New("invalid hook JSON object")
		}
		if _, err := emitHookEvent(env, base, cfgPath, raw, strict, true); err != nil {
			return 1, err
		}
		if response.Len() == 0 {
			response.WriteString("{}")
		}
		if err := enc.Encode(json.RawMessage(response.Bytes())); err != nil {
			return 1, err
		}
	}
	if err := scan.Err(); err != nil {
		return 1, err
	}
	return 0, nil
}

func emitHookEvent(env hookCLIEnv, req daemon.MuxHookRequest, cfgPath string, rawPayload []byte, strict, jsonOut bool) (int, error) {
	if len(rawPayload) > 0 {
		mergeHookPayload(&req, rawPayload)
	}
	if req.CWD == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			req.CWD = wd
		}
	}
	if req.Event == "" {
		if strict {
			return 1, errors.New("hook event is required (via --event or JSON payload)")
		}
		if strings.EqualFold(req.Agent, "agy") && !jsonOut {
			fmt.Fprintln(env.Stdout, "{}")
		}
		return 0, nil
	}

	hookURL := strings.TrimSpace(os.Getenv("DODO_HOOK_URL"))
	hookToken := strings.TrimSpace(os.Getenv("DODO_HOOK_TOKEN"))
	hasExplicitTarget := req.Target != "" && !req.TargetFromEnv
	hasSheepEnv := req.TargetFromEnv ||
		hookURL != "" ||
		strings.TrimSpace(os.Getenv("DODO_WORKSPACE_ID")) != "" ||
		strings.TrimSpace(os.Getenv("DODO_WORKSPACE_REF")) != ""
	if !hasExplicitTarget && !hasSheepEnv {
		if !isSharedDaemonHookAgent(req.Agent) {
			if strict {
				return 1, errors.New("hook emit ignored: not running inside a Sheep pane")
			}
			return 0, nil
		}
		req.RequireAgentMatch = true
	}

	acceptCtx := jsonOut || hookCLISupportsAdditionalContext(req.Agent)
	req.AcceptContext = &acceptCtx

	if hookURL == "" || hookToken == "" {
		discoveredURL, discoveredToken, derr := discoverHookEndpoint(cfgPath, req.CWD)
		if derr != nil {
			if strict {
				return 1, derr
			}
			if strings.EqualFold(req.Agent, "agy") && !jsonOut {
				fmt.Fprintln(env.Stdout, "{}")
			}
			return 0, nil
		}
		hookURL = discoveredURL
		hookToken = discoveredToken
	}

	resp, err := postHookRPC(hookURL, hookToken, req)
	if err != nil {
		if strict {
			return 1, err
		}
		if strings.EqualFold(req.Agent, "agy") && !jsonOut {
			fmt.Fprintln(env.Stdout, "{}")
		}
		return 0, nil
	}
	return writeHookResponse(env, req, resp, jsonOut)
}

var loopbackTransport = &http.Transport{
	Proxy: nil,
	DialContext: (&net.Dialer{
		Timeout: 2 * time.Second,
	}).DialContext,
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     30 * time.Second,
}

func newLoopbackHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: loopbackTransport,
	}
}

func postHookRPC(rpcURL, token string, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return daemon.MuxHookResponse{}, err
	}
	body, err := json.Marshal(map[string]any{
		"action":  daemon.ActionMuxHook,
		"payload": json.RawMessage(payload),
	})
	if err != nil {
		return daemon.MuxHookResponse{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, bytes.NewReader(body))
	if err != nil {
		return daemon.MuxHookResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	res, err := newLoopbackHTTPClient(20 * time.Second).Do(httpReq)
	if err != nil {
		return daemon.MuxHookResponse{}, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return daemon.MuxHookResponse{}, err
	}
	var env struct {
		OK     bool                   `json:"ok"`
		Error  string                 `json:"error"`
		Result daemon.MuxHookResponse `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return daemon.MuxHookResponse{}, fmt.Errorf("invalid hook response (status %d)", res.StatusCode)
	}
	if res.StatusCode >= 300 || !env.OK {
		if env.Error != "" {
			return daemon.MuxHookResponse{}, errors.New(env.Error)
		}
		return daemon.MuxHookResponse{}, fmt.Errorf("hook RPC failed (status %d)", res.StatusCode)
	}
	return env.Result, nil
}

func discoverHookEndpoint(cfgPath, cwd string) (string, string, error) {
	dir := runtimeDirForConfig(cfgPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", fmt.Errorf("no running sheep-engine discovered: %w", err)
	}
	targetCanon := daemon.CanonicalPath(cwd)
	bestScore := -1
	bestURL := ""
	bestToken := ""
	client := newLoopbackHTTPClient(800 * time.Millisecond)

	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "sheep-engine-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		var ep runtimeEndpoint
		if json.Unmarshal(data, &ep) != nil || ep.PID <= 0 || ep.Addr == "" || ep.Token == "" {
			continue
		}
		if !daemon.ProcessAlive(ep.PID) {
			continue
		}
		projReq, rerr := http.NewRequest(http.MethodGet, "http://"+ep.Addr+"/api/v1/projects", nil)
		if rerr != nil {
			continue
		}
		projReq.Header.Set("Authorization", "Bearer "+ep.Token)
		resp, derr := client.Do(projReq)
		if derr != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var list struct {
			OK       bool `json:"ok"`
			Projects []struct {
				ID   string `json:"id"`
				Root string `json:"root"`
			} `json:"projects"`
		}
		if json.Unmarshal(body, &list) != nil || !list.OK {
			continue
		}
		for _, p := range list.Projects {
			if p.ID == "" {
				continue
			}
			score := 0
			if targetCanon != "" && p.Root != "" {
				pCanon := daemon.CanonicalPath(p.Root)
				if !daemon.IsPathWithin(pCanon, targetCanon) {
					continue
				}
				score = len(pCanon)
				if pCanon == targetCanon {
					score += 1000
				}
			}
			if score > bestScore {
				bestScore = score
				bestURL = "http://" + ep.Addr + "/api/v1/projects/" + url.PathEscape(p.ID) + "/rpc"
				bestToken = ep.Token
			}
		}
	}
	if bestURL == "" {
		return "", "", errors.New("no running sheep-engine matching cwd")
	}
	return bestURL, bestToken, nil
}

func writeHookResponse(env hookCLIEnv, req daemon.MuxHookRequest, resp daemon.MuxHookResponse, jsonOut bool) (int, error) {
	switch strings.ToLower(strings.TrimSpace(resp.Decision)) {
	case "deny":
		reason := strings.TrimSpace(resp.Reason)
		if reason == "" {
			reason = "blocked by sheep hook"
		}
		if strings.EqualFold(req.Agent, "claude") {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": reason,
				},
			})
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "agy") {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "deny",
				"reason":   reason,
			})
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "codex") {
			if env.Stderr != nil {
				fmt.Fprintln(env.Stderr, reason)
			}
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "block",
				"reason":   reason,
			})
			return 2, nil
		}
		_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
			"decision": "deny",
			"reason":   reason,
		})
		return 2, nil
	case "ask":
		if strings.EqualFold(req.Agent, "claude") {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "ask",
					"permissionDecisionReason": resp.Reason,
				},
			})
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "agy") {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "ask",
				"reason":   resp.Reason,
			})
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.AdditionalContext) != "" && !jsonOut {
		switch strings.ToLower(strings.TrimSpace(req.Agent)) {
		case "claude", "codex":
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "UserPromptSubmit",
					"additionalContext": resp.AdditionalContext,
				},
			})
			return 0, nil
		case "gemini":
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "BeforeAgent",
					"additionalContext": resp.AdditionalContext,
				},
			})
			return 0, nil
		case "agy":
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"injectSteps": []any{
					map[string]any{
						"systemMessage": map[string]any{
							"systemMessage": resp.AdditionalContext,
						},
					},
				},
			})
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.Feedback) != "" && !jsonOut && strings.EqualFold(req.Agent, "claude") {
		normEv := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(req.Event), "-", "_"))
		if normEv == "posttooluse" || normEv == "post_tool_use" || normEv == "postedit" || normEv == "post_edit" {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "PostToolUse",
					"additionalContext": resp.Feedback,
				},
			})
			return 0, nil
		}
	}

	if jsonOut {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(resp)
		return 0, nil
	}
	if strings.EqualFold(req.Agent, "agy") {
		fmt.Fprintln(env.Stdout, "{}")
	}
	return 0, nil
}

func hookCLISupportsAdditionalContext(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "gemini", "codex", "agy":
		return true
	default:
		return false
	}
}

func isSharedDaemonHookAgent(agent string) bool {
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "agy", "antigravity":
		return true
	default:
		return false
	}
}

func isTerminalReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func firstString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func extractLastAssistantFromTranscript(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tailLimit = 64 * 1024
	offset := st.Size() - tailLimit
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, tailLimit))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		role, _ := obj["role"].(string)
		typ, _ := obj["type"].(string)
		if msg, ok := obj["message"].(map[string]any); ok {
			if r, ok := msg["role"].(string); ok && strings.EqualFold(r, "assistant") {
				if txt := extractTranscriptContentText(msg["content"]); txt != "" {
					return txt
				}
			}
		}
		if strings.EqualFold(role, "assistant") || strings.EqualFold(typ, "assistant") {
			if txt := extractTranscriptContentText(obj["content"]); txt != "" {
				return txt
			}
		}
	}
	return ""
}

func extractTranscriptContentText(content any) string {
	switch c := content.(type) {
	case string:
		return strings.TrimSpace(c)
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["type"].(string); t == "text" || t == "" {
					if s, ok := m["text"].(string); ok && strings.TrimSpace(s) != "" {
						parts = append(parts, strings.TrimSpace(s))
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func mergeHookPayload(req *daemon.MuxHookRequest, raw []byte) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return
	}
	if policy, ok := m["pi_policy"].(map[string]any); ok && req.Agent == "pi" {
		fields, _ := policy["fields"].(map[string]any)
		incomplete, valid := policy["incomplete"].(bool)
		req.PiPolicy = &daemon.PiPolicyInput{Fields: fields, Incomplete: !valid || incomplete}
		delete(m, "pi_policy")
	}
	req.Payload = m
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	if req.Event == "" {
		req.Event = str("hook_event_name", "hookEventName", "event", "type")
	}
	if req.Agent == "" {
		req.Agent = str("agent", "agent_name")
	}
	if req.Tool == "" {
		req.Tool = str("tool_name", "toolName", "tool")
	}
	if req.SessionID == "" {
		req.SessionID = str("session_id", "sessionId", "conversationId", "thread-id", "thread_id")
	}
	if req.CWD == "" {
		req.CWD = str("cwd", "workspace", "working_directory")
	}
	if req.FilePath == "" {
		req.FilePath = str("file_path", "filePath", "path")
	}
	if req.Message == "" {
		normEv := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(req.Event), "-", "_"))
		switch normEv {
		case "stop", "subagentstop", "subagent_stop", "afteragent", "after_agent",
			"agent_turn_complete", "turn_complete", "complete", "completed", "done":
			req.Message = str("last_assistant_message", "last-assistant-message", "assistant_message", "assistantMessage", "prompt_response", "response", "final_response", "finalResponse", "message", "error", "reason", "title", "notification_type", "terminationReason")
			if req.Message == "" {
				if tp := str("transcript_path", "transcriptPath"); tp != "" {
					req.Message = extractLastAssistantFromTranscript(tp)
				}
			}
		default:
			req.Message = str("message", "last_assistant_message", "last-assistant-message", "error", "reason", "prompt", "lastUserInput", "title", "notification_type", "terminationReason")
		}
	}
	if tc, ok := m["toolCall"].(map[string]any); ok {
		if req.Tool == "" {
			if name, ok := tc["name"].(string); ok && strings.TrimSpace(name) != "" {
				req.Tool = strings.TrimSpace(name)
			}
		}
		if args, ok := tc["args"].(map[string]any); ok {
			if req.FilePath == "" {
				for _, k := range []string{"Path", "TargetFile", "AbsolutePath", "file_path", "path"} {
					if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
						req.FilePath = strings.TrimSpace(v)
						break
					}
				}
			}
			if req.Message == "" {
				for _, k := range []string{"CommandLine", "command", "Query", "Path", "TargetFile", "file_path", "path"} {
					if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
						req.Message = strings.TrimSpace(v)
						break
					}
				}
			}
		}
	}
	if ti, ok := m["tool_input"].(map[string]any); ok {
		if req.FilePath == "" {
			for _, k := range []string{"file_path", "path", "target_file", "notebook_path"} {
				if v, ok := ti[k].(string); ok && strings.TrimSpace(v) != "" {
					req.FilePath = strings.TrimSpace(v)
					break
				}
			}
		}
		if req.Message == "" {
			for _, k := range []string{"command", "description", "file_path", "path", "pattern"} {
				if v, ok := ti[k].(string); ok && strings.TrimSpace(v) != "" {
					req.Message = strings.TrimSpace(v)
					break
				}
			}
		}
	}
}
