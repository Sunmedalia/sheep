package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf8"

	"dodo/internal/toolpath"
)

// ErrGHUnavailable reports that the GitHub CLI is not installed or not on PATH.
var ErrGHUnavailable = errors.New("GitHub CLI (gh) not found; install it and run `gh auth login`")

// MaxPRDiffBytes bounds `gh pr diff` output loaded into memory for TUI viewing.
const MaxPRDiffBytes = 4 << 20 // 4 MiB

// PRState selects which pull requests ListPullRequestsWithOptions returns.
type PRState string

const (
	PRStateOpen   PRState = "open"
	PRStateMerged PRState = "merged"
	PRStateClosed PRState = "closed"
	PRStateAll    PRState = "all"
)

// NormalizePRState coerces unknown or empty states to PRStateOpen.
func NormalizePRState(s PRState) PRState {
	switch PRState(strings.ToLower(strings.TrimSpace(string(s)))) {
	case PRStateMerged:
		return PRStateMerged
	case PRStateClosed:
		return PRStateClosed
	case PRStateAll:
		return PRStateAll
	default:
		return PRStateOpen
	}
}

// PRMergeMethod selects the merge strategy for `gh pr merge`.
type PRMergeMethod string

const (
	PRMergeCommit PRMergeMethod = "merge"
	PRMergeSquash PRMergeMethod = "squash"
	PRMergeRebase PRMergeMethod = "rebase"
)

// PRReviewAction selects the review action for `gh pr review`.
type PRReviewAction string

const (
	PRReviewApprove        PRReviewAction = "approve"
	PRReviewRequestChanges PRReviewAction = "request-changes"
	PRReviewComment        PRReviewAction = "comment"
)

// PRCheck is one CI check or commit status attached to a pull request head.
type PRCheck struct {
	Name, Status, Conclusion string
}

// State collapses CheckRun status/conclusion and StatusContext state into
// pass, fail, pending or skip.
func (c PRCheck) State() string {
	switch strings.ToUpper(c.Conclusion) {
	case "SUCCESS":
		return "pass"
	case "FAILURE", "ERROR", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return "fail"
	case "SKIPPED", "NEUTRAL", "STALE":
		return "skip"
	}
	return "pending"
}

type PRReview struct {
	Author, State, Body, SubmittedAt string
}

type PRComment struct {
	Author, Body, CreatedAt, URL string
}

type PRFile struct {
	Path                 string
	Additions, Deletions int
}

// PullRequest is the subset of `gh pr view --json` the workbench shows.
type PullRequest struct {
	Number                             int
	Title, State, URL, Author          string
	BaseRef, HeadRef                   string
	ReviewDecision, Mergeable, Body    string
	CreatedAt, UpdatedAt               string
	MergedAt, ClosedAt                 string
	IsDraft                            bool
	Additions, Deletions, ChangedFiles int
	Comments                           int
	Labels                             []string
	Assignees                          []string
	Checks                             []PRCheck
	Reviews                            []PRReview
	CommentList                        []PRComment
	Files                              []PRFile
}

// PRSummary is one row of `gh pr list`.
type PRSummary struct {
	Number                                 int
	Title, State, BaseRef, HeadRef, Author string
	ReviewDecision, UpdatedAt, MergedAt    string
	IsDraft                                bool
	Additions, Deletions, ChangedFiles     int
}

// PRListOptions configures `gh pr list`.
type PRListOptions struct {
	State  PRState
	Limit  int
	Search string
}

// CreatePROptions configures `gh pr create`.
type CreatePROptions struct {
	Title string
	Body  string
	Base  string
	Draft bool
}

const (
	prViewFields = "number,title,state,url,author,baseRefName,headRefName,isDraft,reviewDecision,mergeable,additions,deletions,changedFiles,body,statusCheckRollup,reviews,comments,createdAt,updatedAt,mergedAt,closedAt,labels,assignees,files"
	prListFields = "number,title,state,baseRefName,headRefName,author,isDraft,reviewDecision,updatedAt,mergedAt,additions,deletions,changedFiles"
)

func ghCommand(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	resolver := toolpath.FromContext(ctx)
	bin, envPATH := "", ""
	if res, err := resolver.Resolve(toolpath.ResolveRequest{
		ToolID:            "gh",
		Primary:           toolpath.Candidate{Command: "gh"},
		AllowProjectLocal: false,
		DisallowBatch:     true,
	}); err == nil {
		bin, envPATH = res.Path, res.EnvPATH
	} else {
		return nil, ErrGHUnavailable
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = toolpath.ApplyEnv(os.Environ(), envPATH, resolver.ClientEnv(), nil)
	cmd.Env = append(cmd.Env, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GH_PAGER=", "PAGER=cat")
	return cmd, nil
}

func runGH(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd, err := ghCommand(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("gh: %s", msg)
	}
	return out, nil
}

// isNoPR matches gh's message for a branch without an associated pull request.
func isNoPR(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no pull requests found") || strings.Contains(s, "no open pull requests")
}

// ViewPullRequest returns the pull request with the given number, or the one
// for dir's current branch when number is 0. A branch without a PR yields (nil, nil).
func ViewPullRequest(ctx context.Context, dir string, number int) (*PullRequest, error) {
	args := []string{"pr", "view"}
	if number > 0 {
		args = append(args, strconv.Itoa(number))
	}
	args = append(args, "--json", prViewFields)
	out, err := runGH(ctx, dir, args...)
	if isNoPR(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parsePullRequest(out)
}

// ListPullRequests returns open pull requests for dir's repository, newest first.
func ListPullRequests(ctx context.Context, dir string, limit int) ([]PRSummary, error) {
	return ListPullRequestsWithOptions(ctx, dir, PRListOptions{State: PRStateOpen, Limit: limit})
}

// ListPullRequestsWithOptions lists pull requests matching state (open, merged,
// closed, all) and optional GitHub search query.
func ListPullRequestsWithOptions(ctx context.Context, dir string, opts PRListOptions) ([]PRSummary, error) {
	state := NormalizePRState(opts.State)
	limit := opts.Limit
	if limit <= 0 {
		limit = 30
	}
	args := []string{"pr", "list", "--state=" + string(state), "--limit=" + strconv.Itoa(limit)}
	if q := strings.TrimSpace(opts.Search); q != "" {
		args = append(args, "--search="+q)
	}
	args = append(args, "--json="+prListFields)
	out, err := runGH(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	return parsePRList(out)
}

func runGHBounded(ctx context.Context, dir string, maxBytes int, args ...string) ([]byte, bool, error) {
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := ghCommand(subCtx, dir, args...)
	if err != nil {
		return nil, false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(maxBytes)+1))
	truncated := len(data) > maxBytes
	if truncated {
		data = trimTruncatedDiffBytes(data[:maxBytes])
		// Close pipe and cancel child instead of draining unbounded stdout (which
		// can stall until the request timeout on massive diffs).
		_ = stdout.Close()
		cancel()
	}
	waitErr := cmd.Wait()
	if truncated {
		return data, true, nil
	}
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return nil, false, fmt.Errorf("gh: %s (%w)", msg, waitErr)
	}
	return data, false, nil
}

// trimTruncatedDiffBytes trims a truncated byte buffer back to a valid UTF-8
// boundary (and prefers ending at a complete line) so downstream parsers and
// renderers never see half a rune or half a diff header.
func trimTruncatedDiffBytes(b []byte) []byte {
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	if nl := bytes.LastIndexByte(b, '\n'); nl > 0 {
		return b[:nl+1]
	}
	return b
}

// PullRequestDiff returns the raw unified diff of PR number (or current branch PR if 0),
// bounded to MaxPRDiffBytes via streaming LimitReader.
func PullRequestDiff(ctx context.Context, dir string, number int) (string, error) {
	if number < 0 {
		return "", fmt.Errorf("invalid pull request number %d", number)
	}
	args := []string{"pr", "diff"}
	if number > 0 {
		args = append(args, strconv.Itoa(number))
	}
	args = append(args, "--color=never")
	out, truncated, err := runGHBounded(ctx, dir, MaxPRDiffBytes, args...)
	if err != nil {
		return "", err
	}
	if truncated {
		return string(out) + "\n# [diff truncated at 4 MiB — open PR in browser for full diff]\n", nil
	}
	return string(out), nil
}

// CreatePullRequest opens a new pull request from the current branch.
func CreatePullRequest(ctx context.Context, dir string, opts CreatePROptions) (string, error) {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		return "", errors.New("pull request title is empty")
	}
	args := []string{"pr", "create", "--title=" + title, "--body=" + opts.Body}
	if base := strings.TrimSpace(opts.Base); base != "" {
		args = append(args, "--base="+base)
	}
	if opts.Draft {
		args = append(args, "--draft")
	}
	out, err := runGH(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// CheckoutPullRequest checks out the branch of pull request number locally.
func CheckoutPullRequest(ctx context.Context, dir string, number int) error {
	if number <= 0 {
		return errors.New("invalid pull request number")
	}
	_, err := runGH(ctx, dir, "pr", "checkout", strconv.Itoa(number))
	return err
}

// MergePullRequest merges pull request number using method (merge/squash/rebase).
func MergePullRequest(ctx context.Context, dir string, number int, method PRMergeMethod, deleteBranch bool) error {
	if number <= 0 {
		return errors.New("invalid pull request number")
	}
	flag := "--squash"
	switch method {
	case PRMergeCommit:
		flag = "--merge"
	case PRMergeRebase:
		flag = "--rebase"
	case PRMergeSquash, "":
		flag = "--squash"
	default:
		return fmt.Errorf("unknown merge method: %s", method)
	}
	args := []string{"pr", "merge", strconv.Itoa(number), flag}
	if deleteBranch {
		args = append(args, "--delete-branch")
	}
	_, err := runGH(ctx, dir, args...)
	return err
}

// CommentPullRequest adds a comment to pull request number.
func CommentPullRequest(ctx context.Context, dir string, number int, body string) error {
	if number <= 0 {
		return errors.New("invalid pull request number")
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("comment body is empty")
	}
	_, err := runGH(ctx, dir, "pr", "comment", strconv.Itoa(number), "--body="+body)
	return err
}

// ReviewPullRequest submits a review (approve, request-changes, comment) on PR number.
func ReviewPullRequest(ctx context.Context, dir string, number int, action PRReviewAction, body string) error {
	if number <= 0 {
		return errors.New("invalid pull request number")
	}
	var flag string
	switch action {
	case PRReviewApprove:
		flag = "--approve"
	case PRReviewRequestChanges:
		flag = "--request-changes"
		if strings.TrimSpace(body) == "" {
			return errors.New("request-changes review requires a comment body")
		}
	case PRReviewComment:
		flag = "--comment"
		if strings.TrimSpace(body) == "" {
			return errors.New("comment review requires a comment body")
		}
	default:
		return fmt.Errorf("unknown review action: %s", action)
	}
	args := []string{"pr", "review", strconv.Itoa(number), flag}
	if strings.TrimSpace(body) != "" {
		args = append(args, "--body="+body)
	}
	_, err := runGH(ctx, dir, args...)
	return err
}

// ClosePullRequest closes pull request number without merging.
func ClosePullRequest(ctx context.Context, dir string, number int) error {
	if number <= 0 {
		return errors.New("invalid pull request number")
	}
	_, err := runGH(ctx, dir, "pr", "close", strconv.Itoa(number))
	return err
}

// ReopenPullRequest reopens a previously closed pull request.
func ReopenPullRequest(ctx context.Context, dir string, number int) error {
	if number <= 0 {
		return errors.New("invalid pull request number")
	}
	_, err := runGH(ctx, dir, "pr", "reopen", strconv.Itoa(number))
	return err
}

type ghAuthor struct {
	Login string `json:"login"`
}

type ghNamed struct {
	Name string `json:"name"`
}

func parsePullRequest(data []byte) (*PullRequest, error) {
	var raw struct {
		Number         int        `json:"number"`
		Title          string     `json:"title"`
		State          string     `json:"state"`
		URL            string     `json:"url"`
		Author         ghAuthor   `json:"author"`
		BaseRefName    string     `json:"baseRefName"`
		HeadRefName    string     `json:"headRefName"`
		IsDraft        bool       `json:"isDraft"`
		ReviewDecision string     `json:"reviewDecision"`
		Mergeable      string     `json:"mergeable"`
		Additions      int        `json:"additions"`
		Deletions      int        `json:"deletions"`
		ChangedFiles   int        `json:"changedFiles"`
		Body           string     `json:"body"`
		CreatedAt      string     `json:"createdAt"`
		UpdatedAt      string     `json:"updatedAt"`
		MergedAt       string     `json:"mergedAt"`
		ClosedAt       string     `json:"closedAt"`
		Labels         []ghNamed  `json:"labels"`
		Assignees      []ghAuthor `json:"assignees"`
		Comments       []struct {
			Author    ghAuthor `json:"author"`
			Body      string   `json:"body"`
			CreatedAt string   `json:"createdAt"`
			URL       string   `json:"url"`
		} `json:"comments"`
		Files []struct {
			Path      string `json:"path"`
			Additions int    `json:"additions"`
			Deletions int    `json:"deletions"`
		} `json:"files"`
		Reviews []struct {
			Author      ghAuthor `json:"author"`
			State       string   `json:"state"`
			Body        string   `json:"body"`
			SubmittedAt string   `json:"submittedAt"`
		} `json:"reviews"`
		StatusCheckRollup []struct {
			Name       string `json:"name"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("gh: parse pr view: %w", err)
	}
	pr := &PullRequest{
		Number: raw.Number, Title: raw.Title, State: raw.State, URL: raw.URL, Author: raw.Author.Login,
		BaseRef: raw.BaseRefName, HeadRef: raw.HeadRefName, IsDraft: raw.IsDraft,
		ReviewDecision: raw.ReviewDecision, Mergeable: raw.Mergeable, Additions: raw.Additions,
		Deletions: raw.Deletions, ChangedFiles: raw.ChangedFiles, Body: raw.Body,
		CreatedAt: raw.CreatedAt, UpdatedAt: raw.UpdatedAt, MergedAt: raw.MergedAt, ClosedAt: raw.ClosedAt,
		Comments: len(raw.Comments),
	}
	for _, l := range raw.Labels {
		if l.Name != "" {
			pr.Labels = append(pr.Labels, l.Name)
		}
	}
	for _, a := range raw.Assignees {
		if a.Login != "" {
			pr.Assignees = append(pr.Assignees, a.Login)
		}
	}
	for _, cm := range raw.Comments {
		pr.CommentList = append(pr.CommentList, PRComment{
			Author:    cm.Author.Login,
			Body:      cm.Body,
			CreatedAt: cm.CreatedAt,
			URL:       cm.URL,
		})
	}
	for _, f := range raw.Files {
		pr.Files = append(pr.Files, PRFile{
			Path:      f.Path,
			Additions: f.Additions,
			Deletions: f.Deletions,
		})
	}
	for _, r := range raw.Reviews {
		pr.Reviews = append(pr.Reviews, PRReview{
			Author:      r.Author.Login,
			State:       r.State,
			Body:        r.Body,
			SubmittedAt: r.SubmittedAt,
		})
	}
	for _, c := range raw.StatusCheckRollup {
		chk := PRCheck{Name: c.Name, Status: c.Status, Conclusion: c.Conclusion}
		if chk.Name == "" { // StatusContext
			chk.Name = c.Context
			switch strings.ToUpper(c.State) {
			case "SUCCESS":
				chk.Conclusion = "SUCCESS"
			case "FAILURE", "ERROR":
				chk.Conclusion = "FAILURE"
			}
			chk.Status = c.State
		}
		pr.Checks = append(pr.Checks, chk)
	}
	return pr, nil
}

func parsePRList(data []byte) ([]PRSummary, error) {
	var raw []struct {
		Number         int      `json:"number"`
		Title          string   `json:"title"`
		State          string   `json:"state"`
		BaseRefName    string   `json:"baseRefName"`
		HeadRefName    string   `json:"headRefName"`
		Author         ghAuthor `json:"author"`
		IsDraft        bool     `json:"isDraft"`
		ReviewDecision string   `json:"reviewDecision"`
		UpdatedAt      string   `json:"updatedAt"`
		MergedAt       string   `json:"mergedAt"`
		Additions      int      `json:"additions"`
		Deletions      int      `json:"deletions"`
		ChangedFiles   int      `json:"changedFiles"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("gh: parse pr list: %w", err)
	}
	out := make([]PRSummary, 0, len(raw))
	for _, r := range raw {
		state := r.State
		if state == "" {
			state = "OPEN"
		}
		out = append(out, PRSummary{
			Number:         r.Number,
			Title:          r.Title,
			State:          state,
			BaseRef:        r.BaseRefName,
			HeadRef:        r.HeadRefName,
			Author:         r.Author.Login,
			IsDraft:        r.IsDraft,
			ReviewDecision: r.ReviewDecision,
			UpdatedAt:      r.UpdatedAt,
			MergedAt:       r.MergedAt,
			Additions:      r.Additions,
			Deletions:      r.Deletions,
			ChangedFiles:   r.ChangedFiles,
		})
	}
	return out, nil
}

// OpenPullRequestInBrowser opens the PR (number, or the current branch's when 0) via `gh pr view --web`.
func OpenPullRequestInBrowser(ctx context.Context, dir string, number int) error {
	args := []string{"pr", "view"}
	if number > 0 {
		args = append(args, strconv.Itoa(number))
	}
	_, err := runGH(ctx, dir, append(args, "--web")...)
	return err
}
