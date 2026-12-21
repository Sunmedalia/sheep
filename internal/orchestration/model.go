// Package orchestration tracks durable tasks independently of terminal lifetimes.
package orchestration

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

const Action = "mux.orchestration"

func ID(prefix string) string {
	var b [12]byte
	rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

type Request struct {
	Op                                    string
	ID, Run, RequestID                    string
	Caller, Dispatch, Coordinator         string
	Title, Spec, Agent, Worktree, Name    string
	Status, Summary, Question, Choice     string
	Depends, Options, Evidence, Artifacts []string
	Limit, Retries                        int
	Since                                 int64
	Workflow                              *Workflow
	Every                                 time.Duration
	SourceGroupID                         string `json:"sourceGroupId,omitempty"`
	SourceGroupRootCode                   string `json:"sourceGroupRootCode,omitempty"`
	SourceGroupRoundSeq                   int64  `json:"sourceGroupRoundSeq,omitempty"`
}

type Run struct {
	Integration string  `json:"integration,omitempty"`
	Conflict    string  `json:"integrationBlocked,omitempty"`
	ID          string  `json:"runId"`
	Title       string  `json:"title"`
	Coordinator string  `json:"coordinator,omitempty"`
	Limit       int     `json:"maxParallel"`
	Status      string  `json:"status"`
	Tasks       []*Task `json:"tasks"`
}

type Task struct {
	ID                  string      `json:"taskId"`
	Title               string      `json:"title"`
	Spec                string      `json:"spec"`
	Agent               string      `json:"agent"`
	Worktree            string      `json:"worktree"`
	Name                string      `json:"name,omitempty"`
	Depends             []string    `json:"dependsOn,omitempty"`
	Retries             int         `json:"retries,omitempty"`
	Status              string      `json:"status"`
	Reason              string      `json:"reason,omitempty"`
	Attempts            []*Dispatch `json:"attempts,omitempty"`
	Gates               []*Gate     `json:"gates,omitempty"`
	SourceGroupID       string      `json:"sourceGroupId,omitempty"`
	SourceGroupRootCode string      `json:"sourceGroupRootCode,omitempty"`
	SourceGroupRoundSeq int64       `json:"sourceGroupRoundSeq,omitempty"`
	GroupFeedbackPosted bool        `json:"groupFeedbackPosted,omitempty"`
	GroupFeedbackStatus string      `json:"groupFeedbackStatus,omitempty"`
}

type Dispatch struct {
	ID        string `json:"dispatchId"`
	Worker    string `json:"workerId"`
	Agent     string `json:"agent"`
	Attempt   int    `json:"attempt"`
	RequestID string `json:"requestId,omitempty"`
	Location
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished,omitempty"`
	Status   string     `json:"status"`
	Result   *Result    `json:"result,omitempty"`
}

type Location struct {
	Pane      string `json:"paneUid,omitempty"`
	Workspace string `json:"workspaceUid,omitempty"`
	Root      string `json:"root,omitempty"`
	Base      string `json:"base,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Delivery  string `json:"delivery,omitempty"`
	Session   string `json:"sessionId,omitempty"`
}

type Result struct {
	Status    string   `json:"status"`
	Summary   string   `json:"summary"`
	Evidence  []string `json:"evidence,omitempty"`
	Artifacts []string `json:"artifacts,omitempty"`
}

type Gate struct {
	ID         string   `json:"gateId"`
	Question   string   `json:"question"`
	Options    []string `json:"options,omitempty"`
	Resolution string   `json:"resolution,omitempty"`
}

type Event struct {
	Seq    int64     `json:"seq"`
	Run    string    `json:"runId"`
	Type   string    `json:"type"`
	Detail string    `json:"detail"`
	Time   time.Time `json:"time"`
}

type Response struct {
	Schedules  []Schedule  `json:"schedules,omitempty"`
	RunID      string      `json:"runId,omitempty"`
	TaskID     string      `json:"taskId,omitempty"`
	DispatchID string      `json:"dispatchId,omitempty"`
	WorkerID   string      `json:"workerId,omitempty"`
	Runs       []*Run      `json:"runs,omitempty"`
	Tasks      []*Task     `json:"tasks,omitempty"`
	Workers    []*Dispatch `json:"workers,omitempty"`
	Gates      []*Gate     `json:"gates,omitempty"`
	Events     []Event     `json:"events,omitempty"`
	Output     string      `json:"output,omitempty"`
}

// A decision survives worker loss and daemon restart. Neither the
// dispatch status nor its diagnostic reason owns the gate lifecycle.
func (t *Task) openGate() *Gate {
	for _, g := range t.Gates {
		if g.Resolution == "" {
			return g
		}
	}
	return nil
}

// OpenGate returns the first unresolved gate for this task, if any.
func (t *Task) OpenGate() *Gate {
	return t.openGate()
}

func (t *Task) Current() *Dispatch {
	if len(t.Attempts) == 0 {
		return nil
	}
	return t.Attempts[len(t.Attempts)-1]
}

func Terminal(s string) bool { return s == "succeeded" || s == "failed" || s == "cancelled" }
func (r *Run) task(id string) *Task {
	for _, t := range r.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (r *Run) validate() error {
	seen := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		if seen[id] == 1 {
			return fmt.Errorf("dependency cycle at %s", id)
		}
		if seen[id] == 2 {
			return nil
		}
		t := r.task(id)
		if t == nil {
			return fmt.Errorf("unknown dependency %s", id)
		}
		seen[id] = 1
		for _, dep := range t.Depends {
			if err := visit(dep); err != nil {
				return err
			}
		}
		seen[id] = 2
		return nil
	}
	for _, t := range r.Tasks {
		if err := visit(t.ID); err != nil {
			return err
		}
	}
	return nil
}

func (r *Run) schedule(req string) {
	busy := 0
	for _, t := range r.Tasks {
		switch t.Status {
		case "running", "dispatching", "unknown", "blocked":
			if d := t.Current(); d != nil && !Terminal(d.Status) {
				busy++
			}
		}
	}
	for _, t := range r.Tasks {
		if t.Status != "pending" && t.Status != "ready" && !(t.Status == "blocked" && strings.HasPrefix(t.Reason, "dependency:")) {
			continue
		}
		t.Status, t.Reason = "ready", ""
		for _, id := range t.Depends {
			dep := r.task(id)
			if dep.Status == "succeeded" {
				continue
			}
			if Terminal(dep.Status) || dep.Status == "unknown" || dep.Status == "blocked" {
				t.Status, t.Reason = "blocked", "dependency:"+id
				break
			}
			t.Status = "pending"
		}
		if t.Status != "ready" || busy >= r.Limit {
			continue
		}
		t.Status = "dispatching"
		t.Attempts = append(t.Attempts, &Dispatch{ID: ID("dispatch"), Worker: ID("worker"), Agent: t.Agent, Attempt: len(t.Attempts) + 1, RequestID: req, Started: time.Now().UTC(), Status: t.Status})
		busy++
	}
	r.Status = "pending"
	if len(r.Tasks) > 0 {
		r.Status = "succeeded"
	}
	for _, t := range r.Tasks {
		switch t.Status {
		case "running", "dispatching", "ready":
			r.Status = "running"
			return
		case "unknown", "blocked":
			r.Status = "blocked"
		case "failed", "cancelled":
			if r.Status != "blocked" {
				r.Status = t.Status
			}
		case "pending":
			if r.Status == "succeeded" {
				r.Status = "pending"
			}
		}
	}
}

func (r *Run) Prompt(t *Task) string {
	d := t.Current()
	var b strings.Builder
	fmt.Fprintf(&b, "Dodo supervised worker %s, task %s, dispatch %s. Do not delegate. Use the DODO_CLI environment variable as the executable path for dodo commands. Before ending, call WorkerReport if available, otherwise execute dodo worker done --status succeeded --summary \"what changed\" (use --status failed on failure). For a decision execute dodo task ask --question \"your question\" then stop.\n", d.Worker, t.ID, d.ID)
	for _, g := range t.Gates {
		if g.Resolution != "" && g.Resolution != "closed" && g.Resolution != "superseded" {
			fmt.Fprintf(&b, "Decision %q: %q\n", g.Question, g.Resolution)
		}
	}
	for _, id := range t.Depends {
		dep := r.task(id).Current()
		fmt.Fprintf(&b, "Upstream %s (%s): %s; artifacts: %q\n", id, dep.Root, dep.Result.Summary, dep.Result.Artifacts)
	}
	b.WriteString(t.Spec)
	return b.String()
}
