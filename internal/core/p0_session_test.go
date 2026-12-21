package core

import (
	"encoding/base64"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

func TestP0ResumeSessionPreservesOldRunnerOnFailureAndBlocksConcurrentSend(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("HOME", cfgHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("APPDATA", cfgHome)

	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	defer ctrl.Close()

	// Seed a target session on disk that ResumeSession can try to open.
	targetStore, err := harness.OpenSessionStore("", root, "target-session-p0")
	if err != nil {
		t.Fatal(err)
	}
	uMsg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "hello target"}}}
	if _, err := targetStore.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &uMsg}); err != nil {
		t.Fatal(err)
	}

	var failNext atomic.Bool
	enteredFactory := make(chan struct{}, 1)
	releaseFactory := make(chan struct{})
	var gateFactory atomic.Bool

	ctrl.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		if gateFactory.Load() {
			select {
			case enteredFactory <- struct{}{}:
			default:
			}
			<-releaseFactory
		}
		if failNext.Load() {
			return nil, errors.New("simulated provider init failure")
		}
		return noopCoreProvider{}, nil
	})

	// 1. Start an initial active session via Send.
	if err := ctrl.Send("initial prompt", nil); err != nil {
		t.Fatalf("initial Send: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ctrl.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	origSID := ctrl.SessionID()
	if origSID == "" {
		t.Fatal("expected non-empty initial SessionID")
	}

	// 2. While ResumeSession is in flight, concurrent Send & ResumeSession must be rejected.
	gateFactory.Store(true)
	failNext.Store(true)
	resumeDone := make(chan error, 1)
	go func() {
		resumeDone <- ctrl.ResumeSession("target-session-p0")
	}()
	select {
	case <-enteredFactory:
	case <-time.After(3 * time.Second):
		t.Fatal("ResumeSession did not reach providerFactory")
	}
	if err := ctrl.Send("concurrent send", nil); err == nil {
		t.Fatal("expected concurrent Send during ResumeSession to be rejected")
	}
	if err := ctrl.ResumeSession("target-session-p0"); err == nil {
		t.Fatal("expected concurrent ResumeSession to be rejected")
	}

	// 3. Release ResumeSession to fail: old runner & SessionID MUST stay intact!
	close(releaseFactory)
	gateFactory.Store(false)
	if err := <-resumeDone; err == nil {
		t.Fatal("expected simulated ResumeSession failure")
	}
	if gotSID := ctrl.SessionID(); gotSID != origSID {
		t.Fatalf("failed ResumeSession destroyed active runner: got SessionID %q, want %q", gotSID, origSID)
	}
	// Verify switching flag was properly cleared so subsequent Send works cleanly.
	failNext.Store(false)
	if err := ctrl.Send("follow-up after failed resume", nil); err != nil {
		t.Fatalf("Send after failed ResumeSession should succeed, got: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && ctrl.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
}

func TestP0ImagePromptReplayAndRewindPointLabel(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("HOME", cfgHome)
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("APPDATA", cfgHome)

	root := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	ctrl := NewAgentController(root, cfg, workspace.NewLocalBackend(), nil, nil)
	ctrl.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return noopCoreProvider{}, nil
	})
	defer ctrl.Close()

	store, err := harness.OpenSessionStore("", root, "img-replay-p0")
	if err != nil {
		t.Fatal(err)
	}
	imgB64 := base64.StdEncoding.EncodeToString([]byte("pngbytes"))
	// Legacy order: text BEFORE image (after disk sanitization, placeholder becomes last part!).
	legacyUser := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{
			{Type: "text", Text: "Fix this screenshot layout bug"},
			{Type: "image", MimeType: "image/png", Data: imgB64},
		},
	}
	if _, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &legacyUser}); err != nil {
		t.Fatal(err)
	}

	if err := ctrl.ResumeSession("img-replay-p0"); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	snap := ctrl.Snapshot()
	foundUser := false
	for _, it := range snap.Items {
		if it.Kind == ItemUser {
			foundUser = true
			if it.Text != "Fix this screenshot layout bug" {
				t.Fatalf("replayed user prompt corrupted: got %q, want %q", it.Text, "Fix this screenshot layout bug")
			}
		}
	}
	if !foundUser {
		t.Fatalf("expected replayed user item in transcript: %+v", snap.Items)
	}

	pts := ctrl.ListRewindPoints()
	if len(pts) != 1 || pts[0].Prompt != "Fix this screenshot layout bug" {
		t.Fatalf("rewind point prompt lost real prompt text: %+v", pts)
	}
}
