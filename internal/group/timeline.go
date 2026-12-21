package group

import (
	"database/sql"
	"strings"
)

const (
	DefaultHistoryPageSize = 100
	DefaultSearchLimit     = 30
	maxTimelineQueryLimit  = 500
)

// escapeLikePattern escapes SQLite LIKE wildcards ('%', '_', and '\') using '\'
// as the ESCAPE character so user queries are matched literally.
func escapeLikePattern(q string) string {
	var b strings.Builder
	b.Grow(len(q))
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c == '\\' || c == '%' || c == '_' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// ListMessagesBefore returns up to limit messages strictly before beforeSeq
// (or the latest page when beforeSeq <= 0) in ascending group_seq order, along
// with hasMore reporting whether even earlier messages exist in the group.
func (s *Store) ListMessagesBefore(groupRef string, beforeSeq int64, limit int) (msgs []Message, hasMore bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = DefaultHistoryPageSize
	}
	if limit > maxTimelineQueryLimit {
		limit = maxTimelineQueryLimit
	}
	var rows *sql.Rows
	if beforeSeq > 0 {
		rows, err = s.db.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ? AND group_seq < ?
			 ORDER BY group_seq DESC LIMIT ?`,
			g.ID, beforeSeq, limit+1,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ?
			 ORDER BY group_seq DESC LIMIT ?`,
			g.ID, limit+1,
		)
	}
	desc, err := readMessages(rows, err)
	if err != nil {
		return nil, false, err
	}
	if len(desc) > limit {
		hasMore = true
		desc = desc[:limit]
	}
	// Reverse into ascending group_seq order for timeline display.
	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	return desc, hasMore, nil
}

// ListMessagesSince returns up to limit messages strictly after sinceSeq in
// ascending group_seq order, along with hasMore reporting whether later messages exist.
func (s *Store) ListMessagesSince(groupRef string, sinceSeq int64, limit int) (msgs []Message, hasMore bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = DefaultHistoryPageSize
	}
	if limit > maxTimelineQueryLimit {
		limit = maxTimelineQueryLimit
	}
	rows, err := s.db.Query(
		`SELECT `+msgSelectCols+` FROM group_messages
		 WHERE group_id = ? AND group_seq > ?
		 ORDER BY group_seq ASC LIMIT ?`,
		g.ID, sinceSeq, limit+1,
	)
	out, err := readMessages(rows, err)
	if err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		hasMore = true
		out = out[:limit]
	}
	return out, hasMore, nil
}

const maxHistoryWindowRows = 2000

// ListMessagesFrom returns messages with group_seq >= fromSeq in ascending order
// (bounded to at most maxHistoryWindowRows, keeping the newest messages when
// fromSeq is very old), along with hasMore indicating whether earlier messages
// exist before the first returned message.
func (s *Store) ListMessagesFrom(groupRef string, fromSeq int64, limit int) (msgs []Message, hasMore bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 || limit > maxHistoryWindowRows {
		limit = maxHistoryWindowRows
	}
	rows, err := s.db.Query(
		`SELECT `+msgSelectCols+` FROM group_messages
		 WHERE group_id = ? AND group_seq >= ?
		 ORDER BY group_seq DESC LIMIT ?`,
		g.ID, fromSeq, limit+1,
	)
	desc, err := readMessages(rows, err)
	if err != nil {
		return nil, false, err
	}
	if len(desc) > limit {
		hasMore = true
		desc = desc[:limit]
	}
	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	if !hasMore && len(desc) > 0 && desc[0].GroupSeq > 1 {
		_ = s.db.QueryRow(
			`SELECT EXISTS(SELECT 1 FROM group_messages WHERE group_id = ? AND group_seq < ?)`,
			g.ID, desc[0].GroupSeq,
		).Scan(&hasMore)
	}
	return desc, hasMore, nil
}

// SearchMessages searches a group's messages by body, sender_alias, or code.
// Leading '@' is stripped when matching sender_alias so "@codex" finds messages
// authored by codex. LIKE wildcards ('%', '_', '\') are escaped strictly.
// Results are returned newest first (descending group_seq).
func (s *Store) SearchMessages(groupRef, query string, limit int) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > maxTimelineQueryLimit {
		limit = maxTimelineQueryLimit
	}
	pattern := "%" + escapeLikePattern(q) + "%"
	aliasQ := strings.TrimSpace(strings.TrimPrefix(q, "@"))
	if aliasQ != "" && aliasQ != q {
		aliasPattern := "%" + escapeLikePattern(aliasQ) + "%"
		rows, err := s.db.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ? AND (
			     body LIKE ? ESCAPE '\' OR
			     sender_alias LIKE ? ESCAPE '\' OR
			     code LIKE ? ESCAPE '\'
			 )
			 ORDER BY group_seq DESC LIMIT ?`,
			g.ID, pattern, aliasPattern, pattern, limit,
		)
		return readMessages(rows, err)
	}
	rows, err := s.db.Query(
		`SELECT `+msgSelectCols+` FROM group_messages
		 WHERE group_id = ? AND (
		     body LIKE ? ESCAPE '\' OR
		     sender_alias LIKE ? ESCAPE '\' OR
		     code LIKE ? ESCAPE '\'
		 )
		 ORDER BY group_seq DESC LIMIT ?`,
		g.ID, pattern, pattern, pattern, limit,
	)
	return readMessages(rows, err)
}
