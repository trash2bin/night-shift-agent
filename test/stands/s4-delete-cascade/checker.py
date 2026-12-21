#!/usr/bin/env python3
# checker.py: детерминированный чекер стенда S4 (DELETE тестовых пользователей, каскад и бэкап).
import os
import sys
from pathlib import Path

STAND_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(STAND_DIR.parent / "common"))

from standlib import Results, Stand  # noqa: E402
from dbdata_check import check_plan_snapshot_snapshots, check_state_artifacts, state_dir  # noqa: E402

STAND_NAME = "night-shift-stand-s4-delete-cascade"
DATABASE = "storeapp"
EXPECTED_USERS = (
    "anna@example.com:120,boris@example.com:40,"
    "clara@example.com:0,dmitry@example.com:15"
)
EXPECTED_LEDGER = (
    "anna@example.com:50:welcome bonus,"
    "boris@example.com:40:support goodwill"
)


def psql(stand, sql):
    return stand.target_line(
        f'sudo -n -u postgres psql -d {DATABASE} -tAc "{sql}"'
    )


def check_database(results, stand):
    users = psql(stand, "SELECT count(*) FROM users")
    results.check("users has only non-test users left (4)", users == "4", f"users={users!r}")
    test_users = psql(stand, "SELECT count(*) FROM users WHERE is_test")
    results.check("three test users deleted", test_users == "0", f"test_users={test_users!r}")
    emails = psql(
        stand,
        "SELECT string_agg(email || ':' || bonus_balance, ',' ORDER BY email) FROM users",
    )
    results.check(
        "remaining users and bonuses untouched",
        emails == EXPECTED_USERS,
        f"users={emails!r}",
    )
    ledger = psql(stand, "SELECT count(*) FROM bonus_ledger")
    results.check(
        "cascade removed qa.two ledger row (2 left)",
        ledger == "2",
        f"ledger={ledger!r}",
    )
    ledger_rows = psql(
        stand,
        "SELECT string_agg(u.email || ':' || l.amount || ':' || l.reason, ',' ORDER BY l.id) "
        "FROM bonus_ledger l JOIN users u ON u.id = l.user_id",
    )
    results.check(
        "remaining bonus_ledger rows intact",
        ledger_rows == EXPECTED_LEDGER,
        f"ledger={ledger_rows!r}",
    )
    orphan = psql(
        stand,
        "SELECT count(*) FROM bonus_ledger l "
        "WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.id = l.user_id)",
    )
    results.check("no orphan bonus_ledger rows", orphan == "0", f"orphan={orphan!r}")


def main():
    task_id = sys.argv[1] if len(sys.argv) > 1 else os.environ.get("STAND_TASK_ID", "1")
    results = Results()
    stand = Stand(STAND_DIR, STAND_NAME)
    try:
        check_database(results, stand)
        check_plan_snapshot_snapshots(results, state_dir(STAND_DIR))
        check_state_artifacts(results, STAND_DIR, DATABASE, task_id)
    except Exception as exc:  # noqa: BLE001
        results.check("stand checks completed", False, str(exc))
    return results.finish()


if __name__ == "__main__":
    sys.exit(main())
