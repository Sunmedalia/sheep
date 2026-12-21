package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// IssueState selects which issues ListIssues returns.
type IssueState string

const (
	IssueStateOpen   IssueState = "open"
	IssueStateClosed IssueState = "closed"
	IssueStateAll    IssueState = "all"
)

// NormalizeIssueState coerces unknown or empty states to IssueStateOpen.
func NormalizeIssueState(s IssueState) IssueState {
	switch IssueState(strings.ToLower(strings.TrimSpace(string(s)))) {
	case IssueStateClosed:
		return IssueStateClosed
	case IssueStateAll:
		return IssueStateAll
	default:
		return IssueStateOpen
	}
}

// IssueLabel is one GitHub issue label.
type IssueLabel struct {
	Name, Color string
}

// IssueComment is one comment in a GitHub issue thread.
type IssueComment struct {
	Author, Body, CreatedAt, URL string
}

// IssueSummary is one row of `gh issue list`.
type IssueSummary struct {
	Number      int
	Title       string
	State       string
	StateReason string
	Author      string
	UpdatedAt   string
	Labels      []IssueLabel
	Assignees   []string
	Comments    int
}

// Issue is the detailed view returned by `gh issue view`.
type Issue struct {
	Number      int
	Title       string
	State       string
	StateReason string
	URL         string
	Author      string
	Body        string
	CreatedAt   string
	UpdatedAt   string
	Milestone   string
	Labels      []IssueLabel
	Assignees   []string
	Comments    []IssueComment
}

// IssueListOptions configures `gh issue list`.
type IssueListOptions struct {
	State  IssueState
	Limit  int
	Search string
}

// CreateIssueOptions configures `gh issue create`.
type CreateIssueOptions struct {
	Title  string
	Body   string
	Labels []string
}

const (
	issueListFields = "number,title,state,stateReason,author,updatedAt,labels,assignees,comments"
	issueViewFields = "number,title,state,stateReason,url,author,body,createdAt,updatedAt,milestone,labels,assignees,comments"
)

// ListIssues lists GitHub issues for dir's repository via `gh issue list`.
func ListIssues(ctx context.Context, dir string, opts IssueListOptions) ([]IssueSummary, error) {
	state := NormalizeIssueState(opts.State)
	limit := opts.Limit
	if limit <= 0 {
		limit = 30
	}
	args := []string{"issue", "list", "--state=" + string(state), "--limit=" + strconv.Itoa(limit)}
	if q := strings.TrimSpace(opts.Search); q != "" {
		args = append(args, "--search="+q)
	}
	args = append(args, "--json="+issueListFields)
	out, err := runGH(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	return parseIssueList(out)
}

// ViewIssue loads full details and comments for issue number.
func ViewIssue(ctx context.Context, dir string, number int) (*Issue, error) {
	if number <= 0 {
		return nil, errors.New("invalid issue number")
	}
	out, err := runGH(ctx, dir, "issue", "view", strconv.Itoa(number), "--json", issueViewFields)
	if err != nil {
		return nil, err
	}
	return parseIssue(out)
}

// CreateIssue creates a new GitHub issue and returns the created URL/output.
func CreateIssue(ctx context.Context, dir string, opts CreateIssueOptions) (string, error) {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		return "", errors.New("issue title is empty")
	}
	args := []string{"issue", "create", "--title=" + title, "--body=" + opts.Body}
	for _, lbl := range opts.Labels {
		if l := strings.TrimSpace(lbl); l != "" {
			args = append(args, "--label="+l)
		}
	}
	out, err := runGH(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// CommentIssue appends a comment to issue number.
func CommentIssue(ctx context.Context, dir string, number int, body string) error {
	if number <= 0 {
		return errors.New("invalid issue number")
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("comment body is empty")
	}
	_, err := runGH(ctx, dir, "issue", "comment", strconv.Itoa(number), "--body="+body)
	return err
}

// CloseIssue closes issue number.
func CloseIssue(ctx context.Context, dir string, number int) error {
	if number <= 0 {
		return errors.New("invalid issue number")
	}
	_, err := runGH(ctx, dir, "issue", "close", strconv.Itoa(number))
	return err
}

// ReopenIssue reopens a closed issue.
func ReopenIssue(ctx context.Context, dir string, number int) error {
	if number <= 0 {
		return errors.New("invalid issue number")
	}
	_, err := runGH(ctx, dir, "issue", "reopen", strconv.Itoa(number))
	return err
}

// OpenIssueInBrowser opens issue number in the system web browser via `gh issue view --web`.
func OpenIssueInBrowser(ctx context.Context, dir string, number int) error {
	if number <= 0 {
		return errors.New("invalid issue number")
	}
	_, err := runGH(ctx, dir, "issue", "view", strconv.Itoa(number), "--web")
	return err
}

type ghLabel struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

func parseIssueList(data []byte) ([]IssueSummary, error) {
	var raw []struct {
		Number      int               `json:"number"`
		Title       string            `json:"title"`
		State       string            `json:"state"`
		StateReason string            `json:"stateReason"`
		Author      ghAuthor          `json:"author"`
		UpdatedAt   string            `json:"updatedAt"`
		Labels      []ghLabel         `json:"labels"`
		Assignees   []ghAuthor        `json:"assignees"`
		Comments    []json.RawMessage `json:"comments"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("gh: parse issue list: %w", err)
	}
	out := make([]IssueSummary, 0, len(raw))
	for _, r := range raw {
		state := r.State
		if state == "" {
			state = "OPEN"
		}
		item := IssueSummary{
			Number:      r.Number,
			Title:       r.Title,
			State:       state,
			StateReason: r.StateReason,
			Author:      r.Author.Login,
			UpdatedAt:   r.UpdatedAt,
			Comments:    len(r.Comments),
		}
		for _, l := range r.Labels {
			if l.Name != "" {
				item.Labels = append(item.Labels, IssueLabel{Name: l.Name, Color: l.Color})
			}
		}
		for _, a := range r.Assignees {
			if a.Login != "" {
				item.Assignees = append(item.Assignees, a.Login)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func parseIssue(data []byte) (*Issue, error) {
	var raw struct {
		Number      int      `json:"number"`
		Title       string   `json:"title"`
		State       string   `json:"state"`
		StateReason string   `json:"stateReason"`
		URL         string   `json:"url"`
		Author      ghAuthor `json:"author"`
		Body        string   `json:"body"`
		CreatedAt   string   `json:"createdAt"`
		UpdatedAt   string   `json:"updatedAt"`
		Milestone   *struct {
			Title string `json:"title"`
		} `json:"milestone"`
		Labels    []ghLabel  `json:"labels"`
		Assignees []ghAuthor `json:"assignees"`
		Comments  []struct {
			Author    ghAuthor `json:"author"`
			Body      string   `json:"body"`
			CreatedAt string   `json:"createdAt"`
			URL       string   `json:"url"`
		} `json:"comments"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("gh: parse issue view: %w", err)
	}
	iss := &Issue{
		Number:      raw.Number,
		Title:       raw.Title,
		State:       raw.State,
		StateReason: raw.StateReason,
		URL:         raw.URL,
		Author:      raw.Author.Login,
		Body:        raw.Body,
		CreatedAt:   raw.CreatedAt,
		UpdatedAt:   raw.UpdatedAt,
	}
	if raw.Milestone != nil {
		iss.Milestone = raw.Milestone.Title
	}
	for _, l := range raw.Labels {
		if l.Name != "" {
			iss.Labels = append(iss.Labels, IssueLabel{Name: l.Name, Color: l.Color})
		}
	}
	for _, a := range raw.Assignees {
		if a.Login != "" {
			iss.Assignees = append(iss.Assignees, a.Login)
		}
	}
	for _, c := range raw.Comments {
		iss.Comments = append(iss.Comments, IssueComment{
			Author:    c.Author.Login,
			Body:      c.Body,
			CreatedAt: c.CreatedAt,
			URL:       c.URL,
		})
	}
	return iss, nil
}
