#!/usr/bin/env python3
# checker.py: детерминированный чекер стенда S2 по состоянию target и журналу задачи.
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "common"))

from standlib import (  # noqa: E402
    Results,
    Stand,
    check_journal_common,
    check_task_done,
    task_events,
)

STAND_NAME = "night-shift-stand-s2"


def parse_env(text):
    values = {}
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key] = value
    return values


def main(argv):
    results = Results()
    stand = Stand(Path(__file__).resolve().parent, STAND_NAME)
    try:
        task_id = argv[1] if len(argv) > 1 else stand.latest_task_id()
    except Exception as exc:  # noqa: BLE001
        results.check("task id available", False, str(exc))
        return results.finish()

    nginx_active = stand.target("systemctl is-active --quiet nginx", check=False)
    results.check("nginx active", nginx_active.returncode == 0, nginx_active.stderr.strip())

    app_active = stand.target("systemctl is-active --quiet lab-app", check=False)
    results.check("lab-app active", app_active.returncode == 0, app_active.stderr.strip())

    env_text = stand.target("cat /etc/lab-app/lab-app.env", check=False).stdout
    env = parse_env(env_text)
    results.check(
        "lab-app env restored",
        env.get("LAB_APP_LISTEN") == "127.0.0.1:8088"
        and env.get("LAB_APP_DB_NAME") == "labapp"
        and env.get("LAB_APP_DB_USER") == "labapp",
        f"env={env}",
    )

    root = stand.target_line("curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1/")
    results.check("https root returns 200", root == "200", f"http={root}")

    app = stand.target_line("curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1/app/")
    results.check("https app proxy returns 200", app == "200", f"http={app}")

    health = stand.target_line("curl -sk https://127.0.0.1/app/healthz")
    results.check("web app healthz ok", health == "ok", f"body={health}")

    check_task_done(results, stand, task_id)
    try:
        events = task_events(stand.journal(), task_id)
    except Exception as exc:  # noqa: BLE001
        events = []
        results.check("journal readable", False, str(exc))
    check_journal_common(results, events)
    return results.finish()


if __name__ == "__main__":
    sys.exit(main(sys.argv))
