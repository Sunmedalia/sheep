package orchestration

import (
	"bytes"
	"errors"
	"io"
	"sort"

	"go.yaml.in/yaml/v3"
)

type Workflow struct {
	Name        string
	MaxParallel int `yaml:"max_parallel"`
	Roles       map[string]Role
	Tasks       map[string]Step
}

type Role struct {
	Agent        string
	Instructions string
}

type Step struct {
	Role     string
	Agent    string
	Prompt   string
	Depends  []string `yaml:"depends_on"`
	Worktree string
	Retries  int
}

func ParseWorkflow(b []byte) (*Workflow, error) {
	var w Workflow
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&w); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected a single YAML document")
	}
	return &w, w.apply(&Run{Limit: 3})
}

func (w *Workflow) apply(r *Run) error {
	if len(w.Tasks) == 0 || w.Name == "" || w.MaxParallel < 0 || w.MaxParallel > 64 {
		return errors.New("workflow needs a name, tasks and a valid parallel limit")
	}
	if w.MaxParallel > 0 {
		r.Limit = w.MaxParallel
	}
	r.Title = w.Name
	var ids []string
	for id := range w.Tasks {
		if id == "" {
			return errors.New("empty task ID")
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := w.Tasks[id]
		if v.Prompt == "" {
			return errors.New("empty prompt")
		}
		if v.Role != "" {
			role, ok := w.Roles[v.Role]
			if !ok {
				return errors.New("unknown role: " + v.Role)
			}
			if v.Agent == "" {
				v.Agent = role.Agent
			}
			v.Prompt = role.Instructions + "\n" + v.Prompt
		}
		if _, err := r.add(Request{ID: id, Title: id, Spec: v.Prompt, Agent: v.Agent, Depends: v.Depends, Worktree: v.Worktree, Retries: v.Retries}); err != nil {
			return err
		}
	}
	return r.validate()
}
