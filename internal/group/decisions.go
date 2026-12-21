package group

const (
	DefaultDecisionsLimit = 20
	maxDecisionsLimit     = 500
)

// ListDecisions returns the most recent messages with intent='decision' in
// ascending group_seq order. When roundSeq > 0, results are scoped to that round.
// When limit <= 0, DefaultDecisionsLimit is used.
func (s *Store) ListDecisions(groupRef string, roundSeq int64, limit int) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultDecisionsLimit
	}
	if limit > maxDecisionsLimit {
		limit = maxDecisionsLimit
	}
	where := "group_id = ? AND intent = 'decision' AND sender_type = ?"
	args := []any{g.ID, SenderHuman}
	if roundSeq > 0 {
		where += " AND round_seq = ?"
		args = append(args, roundSeq)
	}
	query := "SELECT " + msgSelectCols + " FROM (SELECT " + msgSelectCols +
		" FROM group_messages WHERE " + where +
		" ORDER BY group_seq DESC LIMIT ?) ORDER BY group_seq ASC"
	args = append(args, limit)
	return readMessages(s.db.Query(query, args...))
}

// PinnedDecisions returns the most recent confirmed human decisions strictly
// before beforeSeq in ascending group_seq order, along with the total count of
// matching human decisions before beforeSeq.
func (s *Store) PinnedDecisions(groupRef string, beforeSeq int64, limit int) ([]Message, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = DefaultDecisionsLimit
	}
	if limit > maxDecisionsLimit {
		limit = maxDecisionsLimit
	}
	var total int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM group_messages WHERE group_id = ? AND intent = 'decision' AND sender_type = ? AND group_seq < ?`,
		g.ID, SenderHuman, beforeSeq,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	query := "SELECT " + msgSelectCols + " FROM (SELECT " + msgSelectCols +
		" FROM group_messages WHERE group_id = ? AND intent = 'decision' AND sender_type = ? AND group_seq < ?" +
		" ORDER BY group_seq DESC LIMIT ?) ORDER BY group_seq ASC"
	msgs, err := readMessages(s.db.Query(query, g.ID, SenderHuman, beforeSeq, limit))
	if err != nil {
		return nil, 0, err
	}
	return msgs, total, nil
}

// CountDecisions returns the number of decision messages recorded in a group.
func (s *Store) CountDecisions(groupRef string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return 0, err
	}
	var count int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM group_messages WHERE group_id = ? AND intent = 'decision' AND sender_type = ?`,
		g.ID, SenderHuman,
	).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}
