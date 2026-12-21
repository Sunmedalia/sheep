package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"dodo/internal/daemon"
	o "dodo/internal/orchestration"
)

const orchestrationHelp = `dodo run create|list|show|events|ack|diff|artifacts|integrate|verify [id]
dodo task create|list|show|wait|retry|ask [id]
dodo worker start|list|done|stop [id]
dodo gate list|resolve [id]
dodo workflow validate|run|schedule|trigger <file>
dodo workflow list|unschedule [id]
Start a project daemon first with dodo mux start .`

func orchestrationCLI(args []string) (int, error) {
	if len(args) < 2 || args[1] == "--help" || args[1] == "-h" {
		fmt.Println(orchestrationHelp)
		return 0, nil
	}
	q := o.Request{Op: args[0] + "." + args[1], Caller: os.Getenv("DODO_PANE_UID"), Dispatch: os.Getenv("DODO_DISPATCH_ID")}
	fs := flag.NewFlagSet(q.Op, flag.ContinueOnError)
	g, _, _ := extractMuxGlobals(nil)
	bindCommonMuxFlags(fs, &g)
	fs.StringVar(&q.Run, "run", "", "run ID")
	fs.StringVar(&q.ID, "id", "", "task ID")
	fs.StringVar(&q.Title, "title", "", "run or task title")
	fs.StringVar(&q.Spec, "task", "", "worker prompt")
	fs.StringVar(&q.Name, "name", "", "worktree name")
	fs.StringVar(&q.Agent, "agent", "", "dodo, codex, claude or gemini")
	fs.StringVar(&q.Worktree, "worktree", "", "new, new-child, current, existing:<workspace>")
	fs.StringVar(&q.RequestID, "request-id", "", "idempotency key")
	fs.StringVar(&q.Status, "status", "", "succeeded or failed")
	fs.StringVar(&q.Summary, "summary", "", "result summary")
	fs.StringVar(&q.Question, "question", "", "decision needed")
	fs.StringVar(&q.Choice, "choice", "", "1-based option or answer")
	fs.IntVar(&q.Limit, "max-parallel", 0, "concurrent workers per run (default 3)")
	fs.IntVar(&q.Retries, "retries", 0, "number of retries on explicit failure")
	fs.Int64Var(&q.Since, "since-seq", 0, "last event sequence")
	fs.DurationVar(&q.Every, "every", 0, "schedule interval, minimum 1m")
	dep := fs.String("depends-on", "", "comma separated task IDs")
	timeout := fs.Duration("timeout", 5*time.Minute, "wait deadline")
	for name, list := range map[string]*[]string{"option": &q.Options, "artifact": &q.Artifacts, "evidence": &q.Evidence} {
		fs.Func(name, "repeatable "+name, func(v string) error { *list = append(*list, v); return nil })
	}
	rest, err := parseInterspersedFlags(fs, args[2:])
	if errors.Is(err, flag.ErrHelp) {
		return 0, nil
	}
	if err != nil {
		return 2, err
	}
	if len(rest) > 1 || len(rest) == 1 && q.ID != "" {
		return 2, errors.New("expected a single ID or workflow path")
	}
	if len(rest) == 1 {
		q.ID = rest[0]
	}
	if *dep != "" {
		for _, id := range strings.Split(*dep, ",") {
			q.Depends = append(q.Depends, strings.TrimSpace(id))
		}
	}
	if args[0] == "workflow" && q.Op != "workflow.list" && q.Op != "workflow.unschedule" {
		b, err := os.ReadFile(q.ID)
		if err != nil {
			return 1, err
		}
		q.Workflow, err = o.ParseWorkflow(b)
		if err != nil {
			return 1, err
		}
		if q.Op == "workflow.validate" {
			if g.JSON {
				fmt.Println(`{"valid":true}`)
			} else {
				fmt.Println("valid")
			}
			return 0, nil
		}
		q.ID = ""
		if q.Op == "workflow.trigger" {
			if err := githubTrigger(&q); err != nil {
				return 1, err
			}
		}
	}
	if q.Op == "worker.done" || q.Op == "task.ask" {
		if q.Dispatch == "" {
			return 1, errors.New("run inside a managed worker")
		}
	}
	wait := q.Op == "task.wait"
	if wait {
		q.Op = "task.show"
	}
	d, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	if !d.SameEnv {
		q.Caller = ""
		q.Dispatch = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	code := 0
	var out o.Response
	for {
		out = o.Response{}
		err = daemon.Control(ctx, d.SocketPath, o.Action, q, &out)
		if err != nil {
			if wait && ctx.Err() != nil {
				code = 124
				break
			}
			return 1, err
		}
		if !wait {
			break
		}
		if len(out.Tasks) != 1 {
			return 1, errors.New("task not found")
		}
		status := out.Tasks[0].Status
		if o.Terminal(status) || status == "unknown" {
			if status != "succeeded" {
				code = 1
			}
			break
		}
		select {
		case <-ctx.Done():
			code = 124
		case <-time.After(300 * time.Millisecond):
		}
		if code != 0 {
			break
		}
	}
	enc := json.NewEncoder(os.Stdout)
	if !g.JSON {
		enc.SetIndent("", "  ")
	}
	return code, enc.Encode(out)
}

// githubTrigger consumes metadata from an explicitly configured GitHub Actions
// job. Never put issue bodies, PR titles or other user text in worker prompts.
func githubTrigger(q *o.Request) error {
	var event struct {
		Action      string
		Number      int
		Issue       struct{ Number int }
		WorkflowRun struct {
			ID         int64
			Conclusion string
		} `json:"workflow_run"`
	}
	b, err := os.ReadFile(os.Getenv("GITHUB_EVENT_PATH"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &event); err != nil {
		return err
	}
	var ref string
	switch os.Getenv("GITHUB_EVENT_NAME") {
	case "issues":
		if event.Action == "opened" && event.Issue.Number > 0 {
			ref = fmt.Sprintf("issue #%d", event.Issue.Number)
		}
	case "pull_request":
		if event.Action == "opened" && event.Number > 0 {
			ref = fmt.Sprintf("PR #%d", event.Number)
		}
	case "workflow_run":
		if event.WorkflowRun.Conclusion == "failure" && event.WorkflowRun.ID > 0 {
			ref = fmt.Sprintf("failed workflow run %d", event.WorkflowRun.ID)
		}
	}
	if ref == "" {
		return errors.New("expected opened issue, opened PR or failed workflow run")
	}
	for id, step := range q.Workflow.Tasks {
		step.Prompt += "\nGitHub event: " + ref
		q.Workflow.Tasks[id] = step
	}
	if q.RequestID == "" {
		q.RequestID = "github/" + q.Workflow.Name + "/" + ref
	}
	q.Op = "workflow.run"
	return nil
}
