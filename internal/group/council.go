package group

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	IntentCritique        = "critique"
	IntentCouncil         = "council"
	MinCritiqueResponses  = 2
	CouncilStageInitial   = "stage1_independent"
	CouncilStageCritique  = "stage2_critique"
	CouncilStageSummary   = "stage3_summary"
	CouncilStageDone      = "completed"
	CouncilStageAborted   = "aborted"
	CouncilStageCancelled = "cancelled"
)

// CouncilStatus summarizes a 3-stage council pipeline round.
type CouncilStatus struct {
	RoundSeq    int64    `json:"roundSeq"`
	RootCode    string   `json:"rootCode"`
	Stage       string   `json:"stage"`
	Anonymous   bool     `json:"anonymous"`
	Reviewers   []string `json:"reviewers,omitempty"`
	Chair       string   `json:"chair,omitempty"`
	Aborted     bool     `json:"aborted,omitempty"`
	AbortReason string   `json:"abortReason,omitempty"`
}

// RoundStages partitions a round's messages into original prompt, latest Stage 1
// initial review per reviewer, latest Stage 2 critique per reviewer, and any
// remaining non-system context messages.
type RoundStages struct {
	Root      *Message
	Initial   []Message
	Critiques []Message
	Other     []Message
}

// AnonymizedEntry represents one peer review ready for Stage 2 cross-critique.
// In anonymous mode Alias and AgentID are intentionally empty.
type AnonymizedEntry struct {
	Label   string
	Message Message
	Alias   string
	AgentID string
}

// ReviewerKey returns the stable identity key for a message author within a round.
// Prefer normalized alias so reopening/restarting a member pane preserves identity.
func ReviewerKey(m Message) string {
	if norm := NormalizeAlias(m.SenderAlias); norm != "" {
		return norm
	}
	return strings.TrimSpace(m.SenderPaneUID)
}

// SplitRoundStages separates a round into root, initial reviews, and critiques
// strictly prior to beforeSeq (or across the whole round when beforeSeq <= 0).
func SplitRoundStages(r Round, beforeSeq int64) RoundStages {
	var stages RoundStages
	if len(r.Messages) == 0 {
		return stages
	}
	intentByCode := make(map[string]string, len(r.Messages))
	for _, m := range r.Messages {
		intentByCode[m.Code] = m.Intent
	}
	initialByReviewer := make(map[string]Message)
	critiqueByReviewer := make(map[string]Message)
	var other []Message

	for i := range r.Messages {
		m := r.Messages[i]
		if beforeSeq > 0 && m.GroupSeq >= beforeSeq {
			continue
		}
		if m.GroupSeq == r.Root {
			cp := m
			stages.Root = &cp
			continue
		}
		if m.SenderType == SenderSystem || m.Intent == "summary" || m.Intent == IntentCritique || m.Intent == IntentCouncil || m.Intent == "decision" {
			continue
		}
		parentIntent := intentByCode[m.ReplyToCode]
		if parentIntent == "summary" {
			continue
		}
		if m.SenderType == SenderAgent {
			key := ReviewerKey(m)
			if parentIntent == IntentCritique {
				critiqueByReviewer[key] = m
			} else {
				initialByReviewer[key] = m
			}
			continue
		}
		other = append(other, m)
	}

	// Preserve chronological ordering for deterministic rendering and budgeting.
	initial := make([]Message, 0, len(initialByReviewer))
	for _, m := range initialByReviewer {
		initial = append(initial, m)
	}
	sort.Slice(initial, func(i, j int) bool { return initial[i].GroupSeq < initial[j].GroupSeq })

	critiques := make([]Message, 0, len(critiqueByReviewer))
	for _, m := range critiqueByReviewer {
		critiques = append(critiques, m)
	}
	sort.Slice(critiques, func(i, j int) bool { return critiques[i].GroupSeq < critiques[j].GroupSeq })

	stages.Initial = initial
	stages.Critiques = critiques
	stages.Other = other
	return stages
}

// CritiqueIsAnonymous reports whether a critique trigger message runs in blind
// anonymous mode. Anonymous mode is the default unless explicitly attributed.
func CritiqueIsAnonymous(msg Message) bool {
	return !strings.Contains(strings.ToLower(msg.Body), "(attributed)")
}

// CritiqueTriggerBody builds the human-visible body for a critique trigger.
func CritiqueTriggerBody(targets []string, roundSeq int64, anonymous bool) string {
	mode := "anonymous"
	if !anonymous {
		mode = "attributed"
	}
	var prefix strings.Builder
	for _, a := range targets {
		norm := NormalizeAlias(a)
		if norm == "" {
			continue
		}
		if prefix.Len() > 0 {
			prefix.WriteByte(' ')
		}
		prefix.WriteByte('@')
		prefix.WriteString(norm)
	}
	if prefix.Len() > 0 {
		prefix.WriteByte(' ')
	}
	return fmt.Sprintf("%sCross-critique round #%d (%s). Verify evidence, flag false positives, note missed risks and disagreements with P0-P3 severity, confidence, and evidence locations. Do not delegate or change files.",
		prefix.String(), roundSeq, mode)
}

func responseLabel(idx int) string {
	if idx < 0 {
		idx = 0
	}
	if idx < 26 {
		return "Response " + string(rune('A'+idx))
	}
	return fmt.Sprintf("Response %c%c", rune('A'+(idx/26)-1), rune('A'+(idx%26)))
}

// AnonymizePeerResponses prepares initial review messages for a target reviewer.
// Self's prior reply is always excluded to eliminate self-preference bias.
// When anonymous is true, peer replies are deterministically shuffled using a
// salted SHA-256 digest and labeled Response A / Response B / ... with no alias
// or agentId exposed.
func AnonymizePeerResponses(roundRootCode, triggerCode, selfKey string, initial []Message, anonymous bool) ([]AnonymizedEntry, map[string]string) {
	type candidate struct {
		msg  Message
		sort string
	}
	cands := make([]candidate, 0, len(initial))
	for _, m := range initial {
		key := ReviewerKey(m)
		if selfKey != "" && key == selfKey {
			continue
		}
		sortKey := fmt.Sprintf("%020d", m.GroupSeq)
		if anonymous {
			sum := sha256.Sum256([]byte(roundRootCode + ":" + triggerCode + ":" + selfKey + ":" + key))
			sortKey = hex.EncodeToString(sum[:])
		}
		cands = append(cands, candidate{msg: m, sort: sortKey})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].sort != cands[j].sort {
			return cands[i].sort < cands[j].sort
		}
		return cands[i].msg.GroupSeq < cands[j].msg.GroupSeq
	})
	entries := make([]AnonymizedEntry, 0, len(cands))
	aliasToLabel := make(map[string]string, len(cands))
	for i, c := range cands {
		label := responseLabel(i)
		entry := AnonymizedEntry{
			Label:   label,
			Message: c.msg,
		}
		if !anonymous {
			entry.Alias = c.msg.SenderAlias
			entry.AgentID = c.msg.SenderAgentID
		} else if norm := NormalizeAlias(c.msg.SenderAlias); norm != "" {
			aliasToLabel[norm] = label
		}
		entries = append(entries, entry)
	}
	return entries, aliasToLabel
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isASCIIAliasByte(b byte) bool {
	return isASCIIAlnum(b) || b == '_' || b == '-'
}

// RedactPeerMentions replaces @alias references to non-self group members inside
// anonymized critique text with [Response X] (when mapped) or [peer].
// It handles adjacent mentions (@bob@carol), punctuation prefixes (done.@bob,
// @bob/@carol, -@bob, _@bob), while preserving email addresses (alice@bob.com).
func RedactPeerMentions(text string, aliasToLabel map[string]string, members []Member, selfAlias string) string {
	selfNorm := NormalizeAlias(selfAlias)
	peerAliases := make(map[string]string, len(members)+len(aliasToLabel))
	for _, m := range members {
		a := NormalizeAlias(m.Alias)
		if a == "" || a == selfNorm {
			continue
		}
		if lbl, ok := aliasToLabel[a]; ok {
			peerAliases[a] = "[" + lbl + "]"
		} else {
			peerAliases[a] = "[peer]"
		}
	}
	for a, lbl := range aliasToLabel {
		if a == selfNorm {
			continue
		}
		peerAliases[a] = "[" + lbl + "]"
	}
	if len(peerAliases) == 0 || !strings.ContainsRune(text, '@') {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	afterAtToken := false
	for i := 0; i < len(text); {
		if text[i] != '@' {
			out.WriteByte(text[i])
			afterAtToken = false
			i++
			continue
		}
		// Reject alphanumeric-preceded '@' (emails like user@domain), unless we
		// immediately finished an adjacent @mention token (@bob@carol, @alice@bob, @all@bob).
		if i > 0 && isASCIIAlnum(text[i-1]) && !afterAtToken {
			out.WriteByte(text[i])
			afterAtToken = false
			i++
			continue
		}
		// Alias starts with [a-zA-Z0-9] followed by up to 31 [a-zA-Z0-9_-].
		j := i + 1
		if j < len(text) && isASCIIAlnum(text[j]) {
			j++
			for j < len(text) && j-(i+1) < 32 && isASCIIAliasByte(text[j]) {
				j++
			}
			// If longer than max alias length, treat as a non-alias identifier.
			if j < len(text) && isASCIIAliasByte(text[j]) {
				out.WriteByte(text[i])
				afterAtToken = false
				i++
				continue
			}
			rawToken := text[i+1 : j]
			lowerToken := strings.ToLower(rawToken)
			if rep, ok := peerAliases[lowerToken]; ok {
				out.WriteString(rep)
				afterAtToken = true
				i = j
				continue
			}
			// Handle Markdown emphasis / trailing punctuation such as _@bob_, __@bob__, @bob--.
			matched := false
			for trimEnd := len(lowerToken) - 1; trimEnd >= 1; trimEnd-- {
				ch := lowerToken[trimEnd]
				if ch != '_' && ch != '-' {
					break
				}
				candidate := lowerToken[:trimEnd]
				if rep, ok := peerAliases[candidate]; ok {
					out.WriteString(rep)
					afterAtToken = true
					i = i + 1 + trimEnd
					matched = true
					break
				}
			}
			if matched {
				continue
			}
			// Unredacted @mention (e.g. @alice or @all): still allow adjacent @bob.
			out.WriteString(text[i:j])
			afterAtToken = true
			i = j
			continue
		}
		out.WriteByte(text[i])
		afterAtToken = false
		i++
	}
	return out.String()
}

// HasBlindActiveDispatchForPane reports whether paneUID currently has an active
// dispatch in groupID whose context requires blind isolation (either an
// independent-mode non-summary dispatch or an anonymous cross-critique dispatch).
func (s *Store) HasBlindActiveDispatchForPane(groupID, paneUID string) (bool, error) {
	if strings.TrimSpace(groupID) == "" || strings.TrimSpace(paneUID) == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(
		`SELECT m.intent, m.body, m.round_seq
		 FROM group_dispatches d
		 JOIN group_messages m ON m.code = d.trigger_msg_code
		 WHERE d.group_id = ? AND d.pane_uid = ? AND d.status IN (?, ?, ?, ?)`,
		groupID, paneUID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
	)
	if err != nil {
		return false, err
	}
	type item struct {
		intent, body string
		roundSeq     int64
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.intent, &it.body, &it.roundSeq); err != nil {
			_ = rows.Close()
			return false, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	_ = rows.Close()
	if len(items) == 0 {
		return false, nil
	}
	baseGroup, err := s.getGroupLocked(tx, groupID)
	if err != nil {
		return false, err
	}
	for _, it := range items {
		if it.intent == IntentCritique {
			if CritiqueIsAnonymous(Message{Body: it.body}) {
				return true, nil
			}
			// Attributed critique intentionally exposes peer identities.
			continue
		}
		if it.intent == "summary" {
			continue
		}
		g := baseGroup
		if err := applyRoundPolicy(tx, &g, it.roundSeq); err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return true, err
			}
			continue
		}
		if g.Policy.DispatchMode == DispatchModeIndependent {
			return true, nil
		}
	}
	return false, nil
}

func countInitialReviewersTx(tx *sql.Tx, groupID string, roundSeq, beforeSeq int64) (int, error) {
	rows, err := tx.Query(`SELECT code, group_seq, sender_type, sender_alias, sender_pane_uid, reply_to_code, intent FROM group_messages WHERE group_id=? AND round_seq=? ORDER BY group_seq`, groupID, roundSeq)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type rowItem struct {
		code, senderType, alias, paneUID, replyToCode, intent string
		seq                                                   int64
	}
	var items []rowItem
	intentByCode := make(map[string]string)
	for rows.Next() {
		var it rowItem
		if err := rows.Scan(&it.code, &it.seq, &it.senderType, &it.alias, &it.paneUID, &it.replyToCode, &it.intent); err != nil {
			return 0, err
		}
		items = append(items, it)
		intentByCode[it.code] = it.intent
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	seen := make(map[string]bool)
	for _, it := range items {
		if it.seq == roundSeq || (beforeSeq > 0 && it.seq >= beforeSeq) {
			continue
		}
		if it.senderType != SenderAgent || it.intent == "summary" || it.intent == IntentCritique || it.intent == IntentCouncil || it.intent == "decision" {
			continue
		}
		parentIntent := intentByCode[it.replyToCode]
		if parentIntent == "summary" || parentIntent == IntentCritique {
			continue
		}
		key := NormalizeAlias(it.alias)
		if key == "" {
			key = strings.TrimSpace(it.paneUID)
		}
		seen[key] = true
	}
	return len(seen), nil
}

// Critique initiates Stage 2 cross-critique on an existing round. It verifies
// that no dispatches are active in the round, at least two distinct reviewers
// have submitted initial replies, and dispatches the critique trigger to the
// requested targets (defaulting to participating initial reviewers). Anonymous
// blind mode is used when anonymous is true.
func (e *Engine) Critique(groupRef, roundRef string, targets []string, anonymous bool) (PostResult, error) {
	r, err := e.store.Round(groupRef, roundRef)
	if err != nil {
		return PostResult{}, err
	}
	if r.Active > 0 {
		return PostResult{}, errors.New("wait for pending replies or stop the round before requesting critique")
	}
	stages := SplitRoundStages(r, 0)
	if len(stages.Initial) < MinCritiqueResponses {
		return PostResult{}, fmt.Errorf("critique requires at least %d initial replies from distinct reviewers (got %d)", MinCritiqueResponses, len(stages.Initial))
	}
	g, err := e.store.GetGroup(groupRef)
	if err != nil {
		return PostResult{}, err
	}
	if g.Archived {
		return PostResult{}, ErrGroupArchived
	}
	members, err := e.store.ListMembers(g.ID)
	if err != nil {
		return PostResult{}, err
	}

	var targetAliases []string
	if len(targets) > 0 {
		seen := make(map[string]bool, len(targets))
		byAlias := make(map[string]Member, len(members))
		for _, m := range members {
			byAlias[NormalizeAlias(m.Alias)] = m
		}
		for _, raw := range targets {
			norm := NormalizeAlias(raw)
			if norm == "" {
				continue
			}
			if _, ok := byAlias[norm]; !ok {
				return PostResult{}, fmt.Errorf("%w: @%s", ErrMemberNotFound, norm)
			}
			if !seen[norm] {
				seen[norm] = true
				targetAliases = append(targetAliases, norm)
			}
		}
		if len(targetAliases) == 0 {
			return PostResult{}, errors.New("critique requires at least one valid target member")
		}
	} else {
		reviewerSet := make(map[string]bool, len(stages.Initial)*2)
		for _, m := range stages.Initial {
			if norm := NormalizeAlias(m.SenderAlias); norm != "" {
				reviewerSet[norm] = true
			}
			if pane := strings.TrimSpace(m.SenderPaneUID); pane != "" {
				reviewerSet[pane] = true
			}
		}
		var online, fallback []string
		for _, mem := range members {
			normAlias := NormalizeAlias(mem.Alias)
			paneKey := strings.TrimSpace(mem.PaneUID)
			if !reviewerSet[normAlias] && (paneKey == "" || !reviewerSet[paneKey]) {
				continue
			}
			fallback = append(fallback, mem.Alias)
			if paneKey != "" {
				online = append(online, mem.Alias)
			}
		}
		if len(online) > 0 {
			targetAliases = online
		} else {
			targetAliases = fallback
		}
		if len(targetAliases) == 0 {
			return PostResult{}, errors.New("no initial reviewers remain in the group for critique")
		}
	}

	body := CritiqueTriggerBody(targetAliases, r.Root, anonymous)
	return e.PostMessage(PostInput{
		GroupRef:   groupRef,
		SenderType: SenderHuman,
		ReplyToRef: r.Messages[0].Code,
		Intent:     IntentCritique,
		Targets:    targetAliases,
		Body:       body,
	})
}
