package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboxToolStandaloneFallback(t *testing.T) {
	inboxFile := filepath.Join(t.TempDir(), "inbox.jsonl")
	t.Setenv("DODO_INBOX_FILE", inboxFile)

	tool := InboxTool{}
	ec := &ExecContext{AgentName: "dodo"}

	// Send message from dodo -> @claude
	sendRaw, _ := json.Marshal(InboxRequest{
		Action:  "send",
		To:      "claude",
		Message: "Ready for review",
	})
	out := tool.Execute(context.Background(), ec, sendRaw)
	if out.IsError || !strings.Contains(out.Text, "dodo -> claude") {
		t.Fatalf("Inbox send failed: %+v", out)
	}

	// Peer reader (claude) lists unread messages
	listRaw, _ := json.Marshal(InboxRequest{
		Action:     "list",
		UnreadOnly: true,
	})
	claudeEC := &ExecContext{AgentName: "claude"}
	listOut := tool.Execute(context.Background(), claudeEC, listRaw)
	if listOut.IsError || !strings.Contains(listOut.Text, "Ready for review") {
		t.Fatalf("Inbox list failed: %+v", listOut)
	}

	// Ack with invalid ID 0 must fail and preserve unread state
	badAckRaw, _ := json.Marshal(InboxRequest{Action: "ack", IDs: []uint64{0}})
	badAckOut := tool.Execute(context.Background(), claudeEC, badAckRaw)
	if !badAckOut.IsError {
		t.Fatalf("expected Inbox ack [0] to return error, got %+v", badAckOut)
	}
	stillUnread := tool.Execute(context.Background(), claudeEC, listRaw)
	if stillUnread.IsError || !strings.Contains(stillUnread.Text, "Ready for review") {
		t.Fatalf("expected message still unread after ack [0], got %+v", stillUnread)
	}

	// Ack for claude
	ackRaw, _ := json.Marshal(InboxRequest{Action: "ack"})
	ackOut := tool.Execute(context.Background(), claudeEC, ackRaw)
	if ackOut.IsError || !strings.Contains(ackOut.Text, "Marked 1 message(s)") {
		t.Fatalf("Inbox ack failed: %+v", ackOut)
	}
}

func TestInboxToolSchemaAndGeneratedIDCursors(t *testing.T) {
	tool := InboxTool{}
	// 1. Validate OpenAI-compatible JSON schema: every property has a "type",
	// and array property "ids" defines "items".
	var schema map[string]any
	if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
		t.Fatalf("invalid InboxTool schema JSON: %v", err)
	}
	props, _ := schema["properties"].(map[string]any)
	for name, rawProp := range props {
		prop, _ := rawProp.(map[string]any)
		typ, _ := prop["type"].(string)
		if typ == "" {
			t.Fatalf("schema property %q missing 'type'", name)
		}
		if typ == "array" {
			if _, ok := prop["items"].(map[string]any); !ok {
				t.Fatalf("array schema property %q missing 'items'", name)
			}
		}
	}

	// 2. Verify since_id, up_to_id, and message_id with generated msg_... IDs.
	inboxFile := filepath.Join(t.TempDir(), "inbox-cursors.jsonl")
	t.Setenv("DODO_INBOX_FILE", inboxFile)
	sender := &ExecContext{AgentName: "dodo"}
	reader := &ExecContext{AgentName: "claude"}

	out1 := tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"claude","message":"first"}`))
	out2 := tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"claude","message":"second"}`))
	if out1.IsError || out2.IsError {
		t.Fatalf("send failed: %+v / %+v", out1, out2)
	}
	extractCode := func(text string) string {
		for _, tok := range strings.Fields(text) {
			if strings.HasPrefix(tok, "msg_") {
				return tok
			}
		}
		return ""
	}
	code1 := extractCode(out1.Text)
	code2 := extractCode(out2.Text)
	if code1 == "" || code2 == "" || code1 == code2 {
		t.Fatalf("expected distinct msg_ codes, got %q and %q", code1, code2)
	}

	// since_id with code1 returns ONLY second message.
	sinceOut := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"list","since_id":"`+code1+`"}`))
	if sinceOut.IsError || strings.Contains(sinceOut.Text, "first") || !strings.Contains(sinceOut.Text, "second") {
		t.Fatalf("since_id=%s expected only second, got %+v", code1, sinceOut)
	}

	// up_to_id with code1 acks ONLY first message (does NOT ack second!).
	upToOut := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"ack","up_to_id":"`+code1+`"}`))
	if upToOut.IsError || !strings.Contains(upToOut.Text, "Marked 1 message(s)") || !strings.Contains(upToOut.Text, "1 remaining unread") {
		t.Fatalf("up_to_id=%s expected 1 marked and 1 remaining unread, got %+v", code1, upToOut)
	}

	// ack with single message_id acks second message cleanly.
	singleAck := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"ack","message_id":"`+code2+`"}`))
	if singleAck.IsError || !strings.Contains(singleAck.Text, "Marked 1 message(s)") || !strings.Contains(singleAck.Text, "0 remaining unread") {
		t.Fatalf("ack message_id=%s failed: %+v", code2, singleAck)
	}

	// send with nonexistent reply_to fails cleanly.
	badReply := tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"claude","reply_to":"msg_000000000000","message":"orphan"}`))
	if !badReply.IsError {
		t.Fatalf("expected send with bogus reply_to to error, got %+v", badReply)
	}

	// String "0" is accepted for since_id and up_to_id per schema docs.
	zeroSince := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"list","since_id":"0"}`))
	if zeroSince.IsError {
		t.Fatalf("expected since_id \"0\" to succeed, got %+v", zeroSince)
	}
	zeroUpTo := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"ack","up_to_id":"0"}`))
	if zeroUpTo.IsError {
		t.Fatalf("expected up_to_id \"0\" to succeed, got %+v", zeroUpTo)
	}

	// Unread list excludes broadcasts by default for agent readers; include_broadcasts=true opts in.
	_ = tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"*","kind":"done","message":"turn broadcast"}`))
	_ = tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"claude","message":"direct task"}`))
	directUnread := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"list","unread_only":true}`))
	if directUnread.IsError || !strings.Contains(directUnread.Text, "direct task") || strings.Contains(directUnread.Text, "turn broadcast") {
		t.Fatalf("expected unread_only to exclude broadcast by default, got: %s", directUnread.Text)
	}
	withBcast := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"list","unread_only":true,"include_broadcasts":true}`))
	if withBcast.IsError || !strings.Contains(withBcast.Text, "turn broadcast") || !strings.Contains(withBcast.Text, "direct task") {
		t.Fatalf("expected include_broadcasts=true to include broadcast, got: %s", withBcast.Text)
	}

	// Supersedes replaces previous message in list by default.
	origOut := tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"claude","message":"old typo"}`))
	origCode := extractCode(origOut.Text)
	supOut := tool.Execute(context.Background(), sender, json.RawMessage(`{"action":"send","to":"claude","supersedes":"`+origCode+`","message":"corrected body"}`))
	if supOut.IsError {
		t.Fatalf("supersedes send failed: %+v", supOut)
	}
	listed := tool.Execute(context.Background(), reader, json.RawMessage(`{"action":"list","unread_only":true}`))
	if strings.Contains(listed.Text, "old typo") || !strings.Contains(listed.Text, "corrected body") {
		t.Fatalf("expected superseded message collapsed from list, got: %s", listed.Text)
	}
}
