package core

import (
	"encoding/json"
	"testing"
)

func TestWorkerToolsExposePerToolExactSchemas(t *testing.T) {
	m := &WorkspaceManager{}
	coordTools := m.workerTools("pn_1", nil)
	if len(coordTools) != 7 {
		t.Fatalf("expected 7 coordinator worker tools, got %d", len(coordTools))
	}
	byName := make(map[string]map[string]any, len(coordTools))
	for _, tl := range coordTools {
		raw := tl.Schema()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("tool %s invalid schema: %v", tl.Name(), err)
		}
		byName[tl.Name()] = doc
	}
	// WorkerStop must only declare "id" (not "spec", "agent", "worktree", "depends").
	stopProps := byName["WorkerStop"]["properties"].(map[string]any)
	if len(stopProps) != 1 || stopProps["id"] == nil {
		t.Fatalf("WorkerStop should only have id property, got %+v", stopProps)
	}
	// WorkerList must only declare "run".
	listProps := byName["WorkerList"]["properties"].(map[string]any)
	if len(listProps) != 1 || listProps["run"] == nil {
		t.Fatalf("WorkerList should only have run property, got %+v", listProps)
	}
	// NoticeAck must only declare "id".
	ackProps := byName["NoticeAck"]["properties"].(map[string]any)
	if len(ackProps) != 1 || ackProps["id"] == nil {
		t.Fatalf("NoticeAck should only have id property, got %+v", ackProps)
	}
	// Worker mode toolset must expose WorkerReport with required ["status", "summary"].
	workerTools := m.workerTools("pn_2", []string{"DODO_DISPATCH_ID=dp_1"})
	foundReport := false
	for _, tl := range workerTools {
		if tl.Name() == "WorkerReport" {
			foundReport = true
			var doc map[string]any
			_ = json.Unmarshal(tl.Schema(), &doc)
			props := doc["properties"].(map[string]any)
			if len(props) != 2 || props["status"] == nil || props["summary"] == nil {
				t.Fatalf("WorkerReport unexpected properties: %+v", props)
			}
		}
	}
	if !foundReport {
		t.Fatal("expected WorkerReport in dispatched worker toolset")
	}
}
