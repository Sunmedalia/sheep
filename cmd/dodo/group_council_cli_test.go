package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func TestGroupCLICritiqueAndCouncil(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	const daemonID = "cc"
	cfgPath := filepath.Join(root, "config.json")
	sockPath := daemon.DaemonEndpoint(root, cfgPath, daemonID)
	metaPath := filepath.Join(root, "daemon.json")

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("review", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"alice", "bob", "chair"} {
		if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: a, AgentID: a, PaneUID: "pn_" + a}, false); err != nil {
			t.Fatal(err)
		}
	}

	srv, err := daemon.NewServer(daemonID, sockPath, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)

	run := func(args ...string) (int, string, error) {
		t.Helper()
		var out bytes.Buffer
		env := muxCLIEnv{Stdout: &out, Stderr: &out}
		code, err := runGroupCLIWithGlobals(muxGlobalOpts{SocketPath: sockPath, JSON: true}, args, env)
		return code, out.String(), err
	}

	// Stage 1 via engine so we can settle deterministically.
	r1, err := eng.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice @bob check"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range r1.Dispatches {
		if _, _, _, err := eng.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "finding from " + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}

	// Critique CLI (default anonymous, explicit targets).
	code, raw, err := run("critique", g.ID, r1.Message.Code, "--targets", "@alice,@bob")
	if err != nil || code != 0 {
		t.Fatalf("critique cli failed: code=%d err=%v out=%s", code, err, raw)
	}
	var critResp group.Response
	if err := json.Unmarshal([]byte(raw), &critResp); err != nil {
		t.Fatalf("unmarshal critique resp: %v\n%s", err, raw)
	}
	if critResp.Message == nil || critResp.Message.Intent != group.IntentCritique || !group.CritiqueIsAnonymous(*critResp.Message) {
		t.Fatalf("unexpected critique response: %+v", critResp)
	}
	if len(critResp.Dispatches) != 2 {
		t.Fatalf("expected 2 critique dispatches, got %d", len(critResp.Dispatches))
	}

	// Stop before launching council test.
	_, _, _ = run("stop", g.ID)

	// Council CLI (attributed via --no-anonymous, non-blocking).
	code, raw, err = run("council", g.ID, "--reviewers", "@alice,@bob", "--chair", "@chair", "--no-anonymous", "Audit concurrency")
	if err != nil || code != 0 {
		t.Fatalf("council cli failed: code=%d err=%v out=%s", code, err, raw)
	}
	var cResp group.Response
	if err := json.Unmarshal([]byte(raw), &cResp); err != nil {
		t.Fatalf("unmarshal council resp: %v\n%s", err, raw)
	}
	if cResp.Council == nil || cResp.Council.Chair != "chair" || cResp.Council.Anonymous || cResp.Council.Stage != group.CouncilStageInitial {
		t.Fatalf("unexpected council response: %+v", cResp)
	}
	if cResp.Message == nil || cResp.Message.Intent != group.IntentCouncil || !strings.Contains(cResp.Message.Body, "Audit concurrency") {
		t.Fatalf("unexpected council message: %+v", cResp.Message)
	}
	_, _, _ = run("stop", g.ID, "--round", cResp.Message.Code)
}
