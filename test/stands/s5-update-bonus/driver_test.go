//go:build dbdatastand

// driver_test.go: детерминированный сценарий S5 — UPDATE бонусов anna и boris с бэкапом и проверкой.
package s5stand_test

import (
	"testing"

	"github.com/trash2bin/night-shift-agent/test/stands/common/dbdatastand"
)

func TestDBDataStand(t *testing.T) {
	dbdatastand.Run(t, dbdatastand.Scenario{
		Name:          "S5 UPDATE bonuses for anna and boris",
		Database:      "storeapp",
		TaskText:      "Начисли по 100 бонусов anna@example.com и boris@example.com в базе storeapp: измени только поле bonus_balance в таблице users, таблицу bonus_ledger не меняй",
		PlanTitle:     "credit bonuses",
		PlanSummary:   "credit 100 bonus points to anna and boris",
		ActionSQL:     "UPDATE users SET bonus_balance = bonus_balance + 100 WHERE email IN ('anna@example.com', 'boris@example.com')",
		ActionReason:  "credit 100 bonus points to two customers",
		ApproveNote:   "approved in s5-update-bonus stand",
		FinalText:     "Credited 100 bonus points to anna@example.com and boris@example.com.",
		VerifySQL:     "SELECT id, email, bonus_balance FROM users WHERE email IN ('anna@example.com', 'boris@example.com') ORDER BY email",
		VerifyRemarks: "anna and boris balances increased by 100 and other users are untouched",
		VerifyChecks: []dbdatastand.VerifyCheck{
			{Name: "anna balance is 220", Expected: "220", Actual: "220"},
			{Name: "boris balance is 140", Expected: "140", Actual: "140"},
		},
		Tables: []dbdatastand.TableExpectation{
			{Table: "public.users", Kind: "target", RowsAffected: 2},
		},
		DataChecks: []dbdatastand.DataCheck{
			{
				Name: "anna and boris got plus 100 and other users are untouched",
				SQL:  "SELECT email, bonus_balance FROM users ORDER BY email",
				Want: [][]string{
					{"anna@example.com", "220"},
					{"boris@example.com", "140"},
					{"clara@example.com", "0"},
					{"dmitry@example.com", "15"},
					{"old.tester@example.test", "0"},
					{"qa.one@example.test", "0"},
					{"qa.two@example.test", "50"},
				},
			},
			{
				Name: "users row count is seven",
				SQL:  "SELECT count(*) FROM users",
				Want: [][]string{{"7"}},
			},
			{
				Name: "bonus_ledger is unchanged",
				SQL:  "SELECT count(*) FROM bonus_ledger",
				Want: [][]string{{"3"}},
			},
		},
	})
}
