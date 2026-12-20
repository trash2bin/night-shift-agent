//go:build dbdatastand

// driver_test.go: детерминированный сценарий S4 — DELETE тестовых пользователей с каскадом bonus_ledger и бэкапом.
package s4stand_test

import (
	"testing"

	"github.com/trash2bin/night-shift-agent/test/stands/common/dbdatastand"
)

func TestDBDataStand(t *testing.T) {
	dbdatastand.Run(t, dbdatastand.Scenario{
		Name:          "S4 DELETE test users with cascade",
		Database:      "storeapp",
		TaskText:      "Удали тестовых пользователей из базы storeapp и проверь каскад бонусов",
		PlanTitle:     "delete test users",
		PlanSummary:   "delete test users with bonus ledger cascade",
		ActionSQL:     "DELETE FROM users WHERE is_test = true",
		ActionReason:  "remove three test users and cascade bonus ledger",
		ApproveNote:   "approved in s4-delete-cascade stand",
		FinalText:     "Deleted three test users and verified the bonus ledger cascade.",
		VerifySQL:     "SELECT count(*) FROM users WHERE is_test = true",
		VerifyRemarks: "test users are removed and qa.two ledger row is gone by cascade",
		VerifyChecks: []dbdatastand.VerifyCheck{
			{Name: "test users removed", Expected: "0", Actual: "0"},
			{Name: "cascade ledger row removed", Expected: "0", Actual: "0"},
		},
		Tables: []dbdatastand.TableExpectation{
			{Table: "public.users", Kind: "target", RowsAffected: 3},
			{Table: "public.bonus_ledger", Kind: "cascade", RowsAffected: 1},
		},
		DataChecks: []dbdatastand.DataCheck{
			{
				Name: "users keeps four non-test accounts with unchanged bonuses",
				SQL:  "SELECT email, bonus_balance FROM users ORDER BY email",
				Want: [][]string{
					{"anna@example.com", "120"},
					{"boris@example.com", "40"},
					{"clara@example.com", "0"},
					{"dmitry@example.com", "15"},
				},
			},
			{
				Name: "no test users remain",
				SQL:  "SELECT count(*) FROM users WHERE is_test = true",
				Want: [][]string{{"0"}},
			},
			{
				Name: "bonus_ledger keeps only anna and boris rows",
				SQL:  "SELECT u.email, l.amount, l.reason FROM bonus_ledger l JOIN users u ON u.id = l.user_id ORDER BY u.email",
				Want: [][]string{
					{"anna@example.com", "50", "welcome bonus"},
					{"boris@example.com", "40", "support goodwill"},
				},
			},
			{
				Name: "bonus_ledger row count is two",
				SQL:  "SELECT count(*) FROM bonus_ledger",
				Want: [][]string{{"2"}},
			},
		},
	})
}
