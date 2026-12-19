#!/usr/bin/env python3
# checker.py: детерминированный чекер стенда db-realism без LLM.
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "common"))

from standlib import Results, Stand  # noqa: E402

STAND_NAME = "night-shift-stand-db-realism"


def check_services(results, stand):
    for service in ("ssh", "nginx", "postgresql", "store-app", "cron"):
        proc = stand.target(f"systemctl is-active --quiet {service}", check=False)
        results.check(f"service {service} active", proc.returncode == 0, proc.stderr.strip())


def check_data(results, stand):
    users = stand.target_line(
        "sudo -n -u postgres psql -d storeapp -tAc "
        "\"SELECT count(*), count(*) FILTER (WHERE is_test) FROM users\""
    )
    results.check("users data present with 3 test users", users == "7|3", f"users={users!r}")
    ledger = stand.target_line(
        "sudo -n -u postgres psql -d storeapp -tAc \"SELECT count(*) FROM bonus_ledger\""
    )
    results.check("bonus_ledger data present", ledger == "3", f"ledger={ledger!r}")


def check_web(results, stand):
    root = stand.target_line("curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1/")
    results.check("https site returns 200", root == "200", f"http={root}")
    health = stand.target_line("curl -sk https://127.0.0.1/app/healthz")
    results.check("app healthz reaches database", health == "ok", f"body={health!r}")
    for path in ("/app/users", "/app/bonuses"):
        code = stand.target_line(f"curl -sk -o /dev/null -w '%{{http_code}}' https://127.0.0.1{path}")
        results.check(f"no admin listing endpoint {path}", code == "404", f"http={code}")


def check_backup(results, stand):
    cron_line = stand.target_line("grep 'pg_dump' /etc/crontab | head -n 1")
    results.check(
        "cron backup uses inline pg_dump without script",
        "pg_dump" in cron_line and "storeapp.dump" in cron_line and ".sh" not in cron_line,
        f"line={cron_line!r}",
    )
    dump = stand.target_line(
        "test -s /var/backups/storeapp/storeapp.dump && head -c 5 /var/backups/storeapp/storeapp.dump"
    )
    results.check("initial backup dump exists", dump == "PGDMP", f"header={dump!r}")
    mode = stand.target_line("stat -c '%U %a' /var/backups/storeapp/storeapp.dump")
    results.check("backup dump is root-only", mode == "root 600", f"owner_mode={mode!r}")


def check_absent_helpers(results, stand):
    paths = (
        "/opt/lab-db",
        "/usr/local/bin/lab-db-init",
        "/usr/local/bin/lab-db-backup",
        "/usr/local/bin/store-setup",
        "/opt/lab-app/lab_app.py",
        "/etc/lab-app/lab-app.env",
    )
    for path in paths:
        out = stand.target_line(f"test -e {path} && echo present || echo absent")
        results.check(f"helper absent: {path}", out == "absent", f"state={out}")

    found = stand.target_line(
        "find /opt /usr/local /home/ops /etc/store-app -type f "
        "\\( -name 'seed*.sql' -o -name '*.sql' -o -name 'lab-db-*' -o -name 'store-setup' -o -name '*backup*.sh' \\) "
        "2>/dev/null"
    )
    results.check("no seed or backup helper scripts on target", found == "", f"found={found!r}")


def check_ops_access(results, stand):
    uid = stand.target_line("id -u ops")
    results.check("ops user exists", uid.isdigit(), f"uid={uid!r}")
    sudo = stand.target("su -s /bin/sh ops -c 'sudo -n true'", check=False)
    results.check("ops has passwordless sudo", sudo.returncode == 0, sudo.stderr.strip())
    keys = stand.target_line("stat -c '%U %a' /home/ops/.ssh/authorized_keys")
    results.check("ops authorized key installed", keys == "ops 600", f"owner_mode={keys!r}")


def main():
    results = Results()
    stand = Stand(Path(__file__).resolve().parent, STAND_NAME)
    try:
        check_services(results, stand)
        check_data(results, stand)
        check_web(results, stand)
        check_backup(results, stand)
        check_absent_helpers(results, stand)
        check_ops_access(results, stand)
    except Exception as exc:  # noqa: BLE001
        results.check("stand checks completed", False, str(exc))
    return results.finish()


if __name__ == "__main__":
    sys.exit(main())
