package group

import "testing"

func TestMemberMemoryLifecycle(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	postRoundMessage(t, e, g, "before joining", "")
	add := func(alias, source string) Member {
		t.Helper()
		mem, err := e.store.AddMember(Member{GroupID: g.ID, Alias: alias, AgentID: "dodo", PaneUID: "pn_" + alias, Source: source}, false)
		if err != nil {
			t.Fatal(err)
		}
		return mem
	}
	check := func(s *Store, mem Member, seq int64, sid string) {
		t.Helper()
		got, err := s.MemberMemory(mem.ID)
		if err != nil || got.JoinedSeq != seq || got.NativeSession != sid {
			t.Fatalf("memory=%+v, err=%v, want seq=%d session=%q", got, err, seq, sid)
		}
	}
	a := add("writer", SourceSpawned)
	b := add("personal", SourceAttached)
	for _, m := range []Member{a, b} {
		if err := e.store.SaveNativeSession(m.ID, m.PaneUID, "session"); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.SaveNativeSession(a.ID, "pn_stale", "wrong"); err != nil {
		t.Fatal(err)
	}
	path := e.store.Path()
	if err := e.store.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check(s, a, 1, "session")
	check(s, b, 1, "")
	if err := s.ClearMessages(g.ID); err != nil {
		t.Fatal(err)
	}
	check(s, a, 0, "")
	if _, err := s.RemoveMember(g.ID, a.Alias); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM group_member_memory WHERE member_id=?", a.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatal("orphaned memory", rows, err)
	}
}

func TestMemberMemoryLegacyDatabase(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	postRoundMessage(t, e, g, "before first dispatch", "")
	r := postRoundMessage(t, e, g, "@alice first", "")
	d := r.Dispatches[0]
	if err := e.store.UpdateMemberLastSeen(d.MemberID, d.PaneUID, d.TriggerMsgSeq); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.db.Exec("DROP TABLE group_member_memory"); err != nil {
		t.Fatal(err)
	}
	path := e.store.Path()
	if err := e.store.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.MemberMemory(d.MemberID)
	if err != nil || got.JoinedSeq != 1 || got.NativeSession != "" {
		t.Fatal(got, err)
	}
	var ver int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != schemaVersion {
		t.Fatal(ver, err)
	}
}
