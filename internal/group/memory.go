package group

// MemberMemory keeps only a session reference and the history boundary. The
// actual transcript stays in the native session store or the group log.
type MemberMemory struct {
	JoinedSeq     int64
	NativeSession string
}

func (s *Store) MemberMemory(memberID string) (MemberMemory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var m MemberMemory
	// Pre-existing members have no saved join cursor. Their first dispatch
	// is a conservative lower bound, even if the alias has changed.
	err := s.db.QueryRow(`SELECT COALESCE(c.joined_seq,
		(SELECT MIN(d.trigger_msg_seq)-1 FROM group_dispatches d
		 WHERE d.group_id=m.group_id AND d.member_id=m.id),m.last_seen_seq),
		COALESCE(c.native_session,'')
		FROM group_members m LEFT JOIN group_member_memory c ON c.member_id=m.id
		WHERE m.id=?`, memberID).Scan(&m.JoinedSeq, &m.NativeSession)
	return m, err
}

// SaveNativeSession pins a session to the member that created it. A detached
// pane or an attached personal agent must never replace the saved session.
func (s *Store) SaveNativeSession(memberID, paneUID, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO group_member_memory(member_id,joined_seq,native_session)
		SELECT m.id,COALESCE((SELECT MIN(d.trigger_msg_seq)-1 FROM group_dispatches d
		 WHERE d.group_id=m.group_id AND d.member_id=m.id),m.last_seen_seq),?
		FROM group_members m WHERE m.id=? AND m.pane_uid=? AND m.pane_uid<>'' AND m.source=?
		ON CONFLICT(member_id) DO UPDATE SET native_session=excluded.native_session`, sessionID, memberID, paneUID, SourceSpawned)
	return err
}
