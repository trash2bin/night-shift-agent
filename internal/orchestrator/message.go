// message.go: сборка message человека по шаблонам состояний из docs/contracts.md.
package orchestrator

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/trash2bin/night-shift-agent/internal/domain"
	"github.com/trash2bin/night-shift-agent/internal/executor"
)

const (
	maxMessageRunes = 2000
	noQuestionText  = "(no text)"
)

var messageNewlines = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// BuildMessage собирает одну строку message для состояния задачи: не длиннее 2000 рун,
// без переводов строк, стабильную при одних данных.
func BuildMessage(task domain.Task) string {
	switch task.State {
	case domain.StateInvestigating:
		return fitSlot("Investigating: task ", string(task.ID), " is in progress", "")
	case domain.StateAwaitingApproval:
		planID, summary := "", ""
		if task.Plan != nil {
			planID = task.Plan.ID
			summary = task.Plan.Summary
		}
		return fitSlot("Plan ready: ", planID+" "+strings.TrimSpace(summary), "", "")
	case domain.StateAwaitingReply:
		text := strings.TrimSpace(task.AwaitText)
		if text == "" {
			text = noQuestionText
		}
		return fitSlot("Question: ", text, "", "")
	case domain.StateExecuting:
		if task.Message == executor.WaitMessage {
			return executor.WaitMessage
		}
		if task.Plan == nil {
			return fitSlot("Executing plan", "", "", " (0 actions)")
		}
		actions := len(task.Plan.Actions)
		return fitSlot("Executing plan ", task.Plan.ID, " ("+strconv.Itoa(actions)+" actions)", "")
	case domain.StateVerifying:
		round := max(task.VerifyRound, 1)
		roundText := "round " + strconv.Itoa(round)
		if task.Plan == nil {
			return fitSlot("Verifying task ", string(task.ID)+", "+roundText, "", "")
		}
		return fitSlot("Verifying plan ", task.Plan.ID+", "+roundText, "", "")
	case domain.StateDone:
		checks := 0
		if task.Verdict != nil {
			checks = len(task.Verdict.Checks)
		}
		return fitSlot("Done: verify passed (", strconv.Itoa(checks), " checks)", "")
	case domain.StateFailed:
		reason := string(task.Failed)
		if reason == "" {
			reason = "unknown"
		}
		base := "Failed: " + reason
		if task.FailedFrom == domain.StateExecuting &&
			(task.Failed == domain.FailureTimeout || task.Failed == domain.FailureInterrupted) {
			executed, total := executedActions(task)
			base += " (" + strconv.Itoa(executed) + "/" + strconv.Itoa(total) + " actions executed)"
		}
		return fitSlot(base, "", "", "")
	default:
		return "Investigating: task " + string(task.ID) + " is in progress"
	}
}

func executedActions(task domain.Task) (int, int) {
	if task.Plan == nil {
		return 0, 0
	}
	total := len(task.Plan.Actions)
	executed := 0
	seen := make(map[int]bool)
	for _, entry := range task.Pool {
		if entry.PlanID != task.Plan.ID || entry.ExecutionsUsed <= 0 || seen[entry.Index] {
			continue
		}
		seen[entry.Index] = true
		executed++
	}
	return executed, total
}

func fitSlot(prefix, slot, middle, suffix string) string {
	slot = strings.TrimSpace(messageNewlines.Replace(slot))
	fixed := prefix + middle + suffix
	allowed := maxMessageRunes - utf8.RuneCountInString(fixed)
	if allowed <= 0 {
		return fixed
	}
	runes := []rune(slot)
	if len(runes) > allowed {
		if allowed == 1 {
			slot = "…"
		} else {
			cut := strings.TrimSpace(string(runes[:allowed-1]))
			if idx := strings.LastIndexAny(cut, " \t"); idx > 0 &&
				utf8.RuneCountInString(cut[:idx]) >= allowed/2 {
				cut = strings.TrimSpace(cut[:idx])
			}
			if cut == "" {
				cut = strings.TrimSpace(string(runes[:allowed-1]))
			}
			slot = cut + "…"
		}
	} else {
		slot = strings.TrimSpace(slot)
	}
	return prefix + slot + middle + suffix
}
