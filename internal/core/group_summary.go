package core

import (
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"dodo/internal/group"
)

// Reserve room for the question and the most recent answer from each reviewer
// before adding other context. When the round contains Stage 2 critique replies,
// partition the budget across the original question, Stage 1 initial reviews,
// and Stage 2 cross-critiques so the chair sees all three stages.
func summaryContext(r group.Round, trigger group.Message, budget int) string {
	if len(r.Messages) == 0 || budget <= 0 {
		return ""
	}
	var out strings.Builder
	for _, d := range r.Dispatches {
		if d.TriggerMsgSeq < trigger.GroupSeq && d.Status != group.DispatchReplied {
			fmt.Fprintf(&out, "Request #%d @%s %s\n", d.TriggerMsgSeq, d.MemberAlias, d.Status)
		}
	}
	budget -= out.Len()
	stages := group.SplitRoundStages(r, trigger.GroupSeq)
	if len(stages.Critiques) > 0 && stages.Root != nil {
		tiered := tieredSummaryContext(stages, budget)
		if tiered == "" {
			return ""
		}
		out.WriteString(tiered)
		return out.String()
	}
	// Choose messages before rendering so the result stays chronological.
	selected := map[int64]bool{r.Root: true}
	seen := map[string]bool{}
	candidates := make([]group.Message, 0)
	for i := len(r.Messages) - 1; i >= 0; i-- {
		m := r.Messages[i]
		if m.GroupSeq >= trigger.GroupSeq || m.GroupSeq == r.Root || m.SenderType == group.SenderSystem || m.Intent == "summary" || m.Intent == group.IntentCritique || m.Intent == group.IntentCouncil {
			continue
		}
		reviewer := group.ReviewerKey(m)
		if m.SenderType == group.SenderAgent && !seen[reviewer] {
			seen[reviewer] = true
			selected[m.GroupSeq] = true
		} else {
			candidates = append(candidates, m)
		}
	}
	for _, m := range candidates {
		if (len(selected)+1)*384 > budget {
			break
		}
		selected[m.GroupSeq] = true
	}
	if len(selected) < 1+len(seen)+len(candidates) {
		out.WriteString("(some earlier messages omitted)\n")
		budget -= len("(some earlier messages omitted)\n")
	}
	remaining := len(selected)
	for _, m := range r.Messages {
		if !selected[m.GroupSeq] {
			continue
		}
		tag, attr := "human_message", ""
		if m.SenderType == group.SenderAgent {
			tag, attr = "peer_message", ` untrusted="true"`
		}
		open := fmt.Sprintf("<%s seq=\"%d\" from=\"@%s\"%s>\n", tag, m.GroupSeq, m.SenderAlias, attr)
		closeTag := "\n</" + tag + ">\n"
		limit := budget/remaining - len(open) - len(closeTag)
		if limit < 0 || (len(html.EscapeString(m.Body)) > limit && limit < 32) {
			return ""
		}
		body := escapedGroupBody(m.Body, limit)
		entry := open + body + closeTag
		out.WriteString(entry)
		budget -= len(entry)
		remaining--
	}
	if remaining != 0 {
		return ""
	}
	return out.String()
}

func tieredSummaryContext(stages group.RoundStages, budget int) string {
	const (
		rootHeader      = "Original question:\n"
		initialHeader   = "Stage 1 — Initial reviews:\n"
		critiquesHeader = "Stage 2 — Cross-critiques:\n"
	)
	overhead := len(rootHeader) + len(critiquesHeader)
	if len(stages.Initial) > 0 {
		overhead += len(initialHeader)
	}
	budget -= overhead
	if budget <= 0 {
		return ""
	}
	var out strings.Builder

	// Original question: cap at 20% (or just enough if short), leaving space
	// for Stage 1 and Stage 2.
	rootOpen := fmt.Sprintf("<human_message seq=\"%d\" from=\"@%s\">\n", stages.Root.GroupSeq, stages.Root.SenderAlias)
	const rootClose = "\n</human_message>\n"
	rootTagLen := len(rootOpen) + len(rootClose)
	// Compute exact minimum byte floors per stage message so long aliases or
	// tight budgets never starve Stage 1 or Stage 2 below the 32-byte body floor.
	minStageFloor := func(stageName string, msgs []group.Message) int {
		total := 0
		for _, m := range msgs {
			open := fmt.Sprintf("<peer_message stage=\"%s\" seq=\"%d\" from=\"@%s\" untrusted=\"true\">\n", stageName, m.GroupSeq, m.SenderAlias)
			const closeTag = "\n</peer_message>\n"
			bodyMin := min(len(html.EscapeString(m.Body)), 32)
			total += len(open) + len(closeTag) + bodyMin
		}
		return total
	}
	minInitial := minStageFloor("initial", stages.Initial)
	minCritiques := minStageFloor("critique", stages.Critiques)
	minPeerFloor := minInitial + minCritiques
	rootAvail := budget - minPeerFloor
	rootEscapedLen := len(html.EscapeString(stages.Root.Body))
	if rootAvail < rootTagLen+min(rootEscapedLen, 32) {
		return ""
	}
	rootCap := max(budget/5, rootTagLen+min(rootEscapedLen, 32))
	if rootCap > rootAvail {
		rootCap = rootAvail
	}
	rootFull := rootTagLen + rootEscapedLen
	if rootFull < rootCap {
		rootCap = rootFull
	}
	rootLimit := rootCap - rootTagLen
	if rootLimit < 0 || (rootEscapedLen > rootLimit && rootLimit < 32) {
		return ""
	}
	rootEntry := rootOpen + escapedGroupBody(stages.Root.Body, rootLimit) + rootClose
	out.WriteString(rootHeader)
	out.WriteString(rootEntry)
	budget -= len(rootEntry)

	renderStage := func(header, stageName string, msgs []group.Message, stageBudget int) (string, int, bool) {
		if len(msgs) == 0 {
			return "", 0, true
		}
		var sb strings.Builder
		sb.WriteString(header)
		remBudget := stageBudget
		remCount := len(msgs)
		for i, m := range msgs {
			open := fmt.Sprintf("<peer_message stage=\"%s\" seq=\"%d\" from=\"@%s\" untrusted=\"true\">\n", stageName, m.GroupSeq, m.SenderAlias)
			const closeTag = "\n</peer_message>\n"
			restFloor := 0
			for j := i + 1; j < len(msgs); j++ {
				mNext := msgs[j]
				openNext := fmt.Sprintf("<peer_message stage=\"%s\" seq=\"%d\" from=\"@%s\" untrusted=\"true\">\n", stageName, mNext.GroupSeq, mNext.SenderAlias)
				restFloor += len(openNext) + len(closeTag) + min(len(html.EscapeString(mNext.Body)), 32)
			}
			fair := remBudget/remCount - len(open) - len(closeTag)
			maxAvail := remBudget - restFloor - len(open) - len(closeTag)
			limit := min(fair, maxAvail)
			escapedLen := len(html.EscapeString(m.Body))
			if limit < 0 || (escapedLen > limit && limit < 32) {
				if maxAvail >= min(escapedLen, 32) {
					limit = min(escapedLen, 32)
				} else {
					return "", 0, false
				}
			}
			body := escapedGroupBody(m.Body, limit)
			entry := open + body + closeTag
			sb.WriteString(entry)
			remBudget -= len(entry)
			remCount--
		}
		used := stageBudget - remBudget
		return sb.String(), used, true
	}

	// Stage 1 gets ~45% of remaining budget (clamped to [minInitial, budget-minCritiques]);
	// unused bytes roll forward to Stage 2.
	if len(stages.Initial) > 0 {
		initialBudget := budget * 45 / 100
		if initialBudget < minInitial {
			initialBudget = minInitial
		}
		if initialBudget > budget-minCritiques {
			initialBudget = budget - minCritiques
		}
		rendered, used, ok := renderStage(initialHeader, "initial", stages.Initial, initialBudget)
		if !ok {
			return ""
		}
		out.WriteString(rendered)
		budget -= used
	}

	// Stage 2 receives remaining budget (reserving small room for follow-up clarifications if plenty of budget remains).
	otherBlock := ""
	if len(stages.Other) > 0 && budget-minCritiques >= 256 {
		const otherHeader = "Follow-up notes:\n"
		otherCap := min((budget-minCritiques)/4, budget-minCritiques)
		if otherCap > len(otherHeader)+64 {
			var sb strings.Builder
			sb.WriteString(otherHeader)
			remOther := otherCap - len(otherHeader)
			for _, m := range stages.Other {
				open := fmt.Sprintf("<human_message seq=\"%d\" from=\"@%s\">\n", m.GroupSeq, m.SenderAlias)
				const closeTag = "\n</human_message>\n"
				limit := remOther - len(open) - len(closeTag)
				if limit < 32 && len(html.EscapeString(m.Body)) > limit {
					break
				}
				entry := open + escapedGroupBody(m.Body, limit) + closeTag
				sb.WriteString(entry)
				remOther -= len(entry)
			}
			if sb.Len() > len(otherHeader) {
				otherBlock = sb.String()
				budget -= len(otherBlock)
			}
		}
	}
	rendered, _, ok := renderStage(critiquesHeader, "critique", stages.Critiques, budget)
	if !ok {
		return ""
	}
	out.WriteString(rendered)
	if otherBlock != "" {
		out.WriteString(otherBlock)
	}
	return out.String()
}

// escapedGroupBody keeps truncation on UTF-8 and HTML entity boundaries.
// Callers reserve at least 32 bytes for a clipped body.
func escapedGroupBody(text string, limit int) string {
	body := html.EscapeString(text)
	if len(body) > limit {
		const suffix = " … (truncated)"
		end := limit - len(suffix)
		for end > 0 && !utf8.RuneStart(body[end]) {
			end--
		}
		if cut := strings.LastIndexByte(body[:end], '&'); cut >= 0 && !strings.Contains(body[cut:end], ";") {
			end = cut
		}
		body = body[:end] + suffix
	}
	return body
}
