package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"dodo/internal/agent/harness"
)

type unifiedSessionSearchHit struct {
	SessionID   string    `json:"sessionId"`
	Source      string    `json:"source"` // "native"
	AgentID     string    `json:"agentId,omitempty"`
	Title       string    `json:"title"`
	Model       string    `json:"model,omitempty"`
	Mode        string    `json:"mode,omitempty"`
	MatchedRole string    `json:"matchedRole,omitempty"`
	MatchedTool string    `json:"matchedTool,omitempty"`
	Snippet     string    `json:"snippet"`
	MatchCount  int       `json:"matchCount"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
	Score       int       `json:"score"`
}

func runSearchSessionsCLI(args []string) (int, error) {
	return runSearchSessionsCLIWithEnv(args, defaultMuxCLIEnv())
}

func runSearchSessionsCLIWithEnv(args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("search-sessions", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	var (
		dir, role, sinceStr string
		allWS, useRegex     bool
		asJSON              bool
		limit               int
	)
	fs.StringVar(&dir, "dir", "", "workspace directory to search (defaults to current working directory)")
	fs.BoolVar(&allWS, "all", false, "search sessions across all workspaces")
	fs.StringVar(&role, "role", "", "filter by message role (user|assistant|tool|thinking)")
	fs.BoolVar(&useRegex, "regex", false, "interpret query as a regular expression")
	fs.StringVar(&sinceStr, "since", "", "only include sessions updated since duration/date (e.g. 24h, 7d, 2026-01-01)")
	fs.IntVar(&limit, "limit", 30, "maximum number of matching sessions to return")
	fs.BoolVar(&asJSON, "json", false, "output structured JSON")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	query := strings.TrimSpace(strings.Join(posArgs, " "))
	if query == "" {
		return 1, errors.New("search query is required (usage: dodo search-sessions <query> [--all] [--role user|assistant|tool] [--regex] [--since 7d] [--json])")
	}

	sinceTime, err := parseSinceFilter(sinceStr, time.Now())
	if err != nil {
		return 1, err
	}

	wsKey := strings.TrimSpace(dir)
	if !allWS {
		if wsKey == "" {
			if wd, wdErr := os.Getwd(); wdErr == nil {
				wsKey = wd
			}
		}
		if wsKey != "" {
			if abs, absErr := filepath.Abs(wsKey); absErr == nil {
				wsKey = filepath.Clean(abs)
			}
		}
	}

	nativeHits, err := harness.SearchSessions(harness.SessionSearchOptions{
		WorkspaceKey:  wsKey,
		AllWorkspaces: allWS,
		Query:         query,
		Regex:         useRegex,
		Role:          role,
		Since:         sinceTime,
		Limit:         limit,
	})
	if err != nil {
		return 1, err
	}

	merged := make([]unifiedSessionSearchHit, 0, len(nativeHits))
	for _, h := range nativeHits {
		merged = append(merged, unifiedSessionSearchHit{
			SessionID:   h.SessionID,
			Source:      h.Source,
			AgentID:     "dodo",
			Title:       h.Title,
			Model:       h.Model,
			Mode:        h.Mode,
			MatchedRole: h.MatchedRole,
			MatchedTool: h.MatchedTool,
			Snippet:     h.Snippet,
			MatchCount:  h.MatchCount,
			UpdatedAt:   h.UpdatedAt,
			Score:       h.Score,
		})
	}

	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Score != merged[j].Score {
			return merged[i].Score > merged[j].Score
		}
		return merged[i].UpdatedAt.After(merged[j].UpdatedAt)
	})
	if limit > 0 && len(merged) > limit {
		merged = merged[:limit]
	}

	if asJSON {
		return 0, writeJSON(env.Stdout, merged)
	}
	if len(merged) == 0 {
		fmt.Fprintf(env.Stdout, "No saved agent sessions matched %q.\n", query)
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "SESSION\tUPDATED\tROLE\tHITS\tTITLE\tSNIPPET")
	for _, h := range merged {
		upd := "-"
		if !h.UpdatedAt.IsZero() {
			upd = h.UpdatedAt.Local().Format("2006-01-02 15:04")
		}
		r := h.MatchedRole
		if h.MatchedTool != "" {
			r = r + ":" + h.MatchedTool
		}
		if r == "" {
			r = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\n", h.SessionID, upd, r, h.MatchCount, truncateCLICol(h.Title, 36), truncateCLICol(h.Snippet, 80))
	}
	return 0, tw.Flush()
}

func parseSinceFilter(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	// Support shorthand days/weeks: "7d", "2w".
	low := strings.ToLower(s)
	if strings.HasSuffix(low, "d") {
		if n, err := strconv.Atoi(strings.TrimSuffix(low, "d")); err == nil && n > 0 {
			return now.Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if strings.HasSuffix(low, "w") {
		if n, err := strconv.Atoi(strings.TrimSuffix(low, "w")); err == nil && n > 0 {
			return now.Add(-time.Duration(n) * 7 * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid --since value %q (use e.g. 24h, 7d, 2w, or 2026-01-01)", raw)
}

func truncateCLICol(s string, maxLen int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxLen {
		return s
	}
	return strings.ToValidUTF8(s[:maxLen-1], "") + "…"
}
