package daemon

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseAndFormatSSHRemote(t *testing.T) {
	spec, err := ParseSSHRemote("alice@devbox.internal:2222")
	if err != nil {
		t.Fatalf("ParseSSHRemote: %v", err)
	}
	if spec.User != "alice" || spec.Host != "devbox.internal" || spec.Port != 2222 {
		t.Fatalf("unexpected parsed spec: %+v", spec)
	}
	spec.Dir = "/srv/my repo"
	spec.AutoStart = true
	spec.RemoteBin = "/usr/local/bin/dodo"

	uri := FormatSSHRemoteEndpoint(spec)
	if !IsSSHEndpoint(uri) {
		t.Fatalf("expected ssh:// endpoint, got %q", uri)
	}
	roundTrip, err := ParseSSHRemote(uri)
	if err != nil {
		t.Fatalf("ParseSSHRemote(roundTrip %q): %v", uri, err)
	}
	if roundTrip != spec {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", roundTrip, spec)
	}

	args := BuildSSHBridgeArgs(roundTrip, 5*time.Second)
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-p 2222 -- alice@devbox.internal") {
		t.Fatalf("unexpected ssh args: %v", args)
	}
	remoteCmd := args[len(args)-1]
	if !strings.Contains(remoteCmd, `'/usr/local/bin/dodo' daemon bridge --dir '/srv/my repo' --auto-start`) {
		t.Fatalf("unexpected remote bridge command: %q", remoteCmd)
	}

	// IPv6 host + port.
	v6, err := ParseSSHRemote("bob@[::1]:2200")
	if err != nil || v6.User != "bob" || v6.Host != "::1" || v6.Port != 2200 {
		t.Fatalf("unexpected IPv6 parse: %+v err=%v", v6, err)
	}

	// Reject SSH option injection and malformed hosts.
	for _, bad := range []string{
		"",
		"-oProxyCommand=id",
		"-evil@host",
		"alice@-evil",
		"host with space",
		"host:99999",
	} {
		if _, err := ParseSSHRemote(bad); err == nil {
			t.Fatalf("expected ParseSSHRemote(%q) to fail", bad)
		}
	}
}

func TestDialBridgeCommandEndToEndControlFrame(t *testing.T) {
	if os.Getenv("DODO_TEST_BRIDGE_HELPER") == "1" {
		// Child helper: act as a minimal mock daemon server over stdin/stdout frames.
		typ, payload, err := ReadFrame(os.Stdin)
		if err != nil || typ != FrameHello {
			os.Exit(2)
		}
		var hello HelloRequest
		if err := DecodeJSONFrame(payload, &hello); err != nil {
			os.Exit(3)
		}
		resBytes, _ := json.Marshal(map[string]any{"echoAction": hello.ControlAction, "ok": true})
		_ = WriteJSONFrame(os.Stdout, FrameWelcome, WelcomeResponse{
			OK:              true,
			ProtocolVersion: ProtocolVersion,
			ControlResult:   resBytes,
		})
		// Wait until client closes stdin.
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}

	t.Setenv("DODO_TEST_BRIDGE_HELPER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := DialBridgeCommand(ctx, exe, "-test.run=^TestDialBridgeCommandEndToEndControlFrame$")
	if err != nil {
		t.Fatalf("DialBridgeCommand: %v", err)
	}
	defer conn.Close()

	if err := WriteJSONFrame(conn, FrameHello, HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeControl,
		ControlAction:   ActionMuxPS,
	}); err != nil {
		t.Fatalf("WriteJSONFrame: %v", err)
	}
	typ, raw, err := ReadFrame(conn)
	if err != nil || typ != FrameWelcome {
		t.Fatalf("ReadFrame: typ=%d err=%v", typ, err)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(raw, &welcome); err != nil {
		t.Fatalf("DecodeJSONFrame: %v", err)
	}
	if !welcome.OK || !strings.Contains(string(welcome.ControlResult), ActionMuxPS) {
		t.Fatalf("unexpected bridged welcome: %+v", welcome)
	}
}

func TestValidateSSHSpecRejectsControlChars(t *testing.T) {
	cases := []SSHRemoteSpec{
		{Host: "devbox\x00.local"},
		{Host: "devbox\x1b"},
		{Host: "devbox", User: "alice\x07"},
		{Host: "devbox", RemoteBin: "/usr/local/bin/dodo\nrm"},
	}
	for _, tc := range cases {
		if err := validateSSHSpec(tc); err == nil {
			t.Fatalf("expected control char rejection for %+v", tc)
		}
	}
}
