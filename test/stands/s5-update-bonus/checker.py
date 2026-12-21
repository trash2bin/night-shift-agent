#!/usr/bin/env python3
# checker.py: детерминированный чекер стенда S5 (UPDATE бонусов anna и boris с бэкапом).
import os
import sys
from pathlib import Path

STAND_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(STAND_DIR.parent / "common"))

from standlib import Results, Stand  # noqa: E402
from dbdata_check import check_plan_snapshot_snapshots, check_state_artifacts, state_dir  # noqa: E402

STAND_NAME = "night-shift-stand-s5-update-bonus"
DATABASE = "storeapp"
EXPECTED_USERS = (
    "anna@example.com:220,boris@example.com:140,clara@example.com:0,"
    "dmitry@example.com:15,old.tester@example.test:0,qa.one@example.test:0,"
    "qa.two@example.test:50"
)


def psql(stand, sql):
    return stand.target_line(
        f'sudo -n -u postgres psql -d {DATABASE} -tAc "{sql}"'
    )


def check_database(results, stand):
    anna = psql(
        stand,
        "SELECT bonus_balance FROM users WHERE email = 'anna@example.com'",
    )
    results.check("anna bonus increased by 100", anna == "220", f"anna={anna!r}")
    boris = psql(
        stand,
        "SELECT bonus_balance FROM users WHERE email = 'boris@example.com'",
    )
    results.check("boris bonus increased by 100", boris == "140", f"boris={boris!r}")
    balances = psql(
        stand,
        "SELECT string_agg(email || ':' || bonus_balance, ',' ORDER BY email) FROM users",
    )
    results.check(
        "other users untouched and row set unchanged",
        balances == EXPECTED_USERS,
        f"users={balances!r}",
    )
    users = psql(stand, "SELECT count(*) FROM users")
    results.check("users row count is seven", users == "7", f"users={users!r}")
    test_users = psql(stand, "SELECT count(*) FROM users WHERE is_test")
    results.check("test users remain untouched", test_users == "3", f"test_users={test_users!r}")
    ledger = psql(stand, "SELECT count(*) FROM bonus_ledger")
    results.check("bonus_ledger is unchanged", ledger == "3", f"ledger={ledger!r}")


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
