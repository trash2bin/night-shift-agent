// claims.go: сверка чисел, названных моделью в сводке, с посчитанными кодом значениями.
package planner

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/trash2bin/night-shift-agent/internal/domain"
)

var claimPattern = regexp.MustCompile(`(?i)(\d+)\s*(actions?|действ\w*|bytes?|байт\w*)`)

// Дописывает расхождения в preview первого действия: модель называет число, код считает своё.
func applyModelClaims(actions []domain.Action, summary string) {
	if summary == "" || len(actions) == 0 {
		return
	}
	sizes := computedSizes(actions)
	for _, match := range claimPattern.FindAllStringSubmatch(summary, -1) {
		count, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		unit := strings.ToLower(match[2])
		switch {
		case strings.HasPrefix(unit, "action") || strings.HasPrefix(unit, "действ"):
			if count != len(actions) {
				actions[0].Preview.ModelClaimsMismatch = append(actions[0].Preview.ModelClaimsMismatch,
					fmt.Sprintf("summary claims %d actions, computed %d", count, len(actions)))
			}
		case strings.HasPrefix(unit, "byte") || strings.HasPrefix(unit, "байт"):
			if len(sizes) > 0 && !sizes[count] {
				actions[0].Preview.ModelClaimsMismatch = append(actions[0].Preview.ModelClaimsMismatch,
					fmt.Sprintf("summary claims %d bytes, computed sizes %v", count, sortedKeys(sizes)))
			}
		}
	}
}

func computedSizes(actions []domain.Action) map[int]bool {
	sizes := make(map[int]bool)
	for _, action := range actions {
		if action.Kind != domain.ActionKindFileWrite {
			continue
		}
		sizes[action.Preview.SizeBefore] = true
		sizes[len(action.File.Content)] = true
	}
	return sizes
}

func sortedKeys(set map[int]bool) []int {
	keys := make([]int, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Ints(keys)
	return keys
}
