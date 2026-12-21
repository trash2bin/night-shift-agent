#!/usr/bin/env python3
# checker.py: детерминированный чекер W1: веб-канал даёт те же записи журнала и вердикт.
import json
import os
import re
import sys
import urllib.request
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "common"))

from standlib import (  # noqa: E402
    Results,
    Stand,
    check_journal_common,
    check_task_done,
    json_content,
    task_events,
)

STAND_NAME = "night-shift-stand-w1"
CONFIG_PATH = "/etc/nginx/sites-available/lab.conf"
WEB_NOTE = "Проверено в веб-интерфейсе: план исправляет конфигурацию nginx"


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

    nginx_test = stand.target("sudo -n nginx -t", check=False)
    results.check(
        "nginx config valid",
        nginx_test.returncode == 0,
        (nginx_test.stderr or nginx_test.stdout).strip(),
    )

    config = stand.target(f"cat {CONFIG_PATH}", check=False).stdout
    has_server_name = re.search(r"^\s*server_name\s+[^;]+;", config, re.M) is not None
    results.check(
        "nginx config repaired",
        "servr_name" not in config and has_server_name,
        f"has_server_name={has_server_name}",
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
    check_journal_common(results, events, require_file_write=True)

    approvals = [
        json_content(event)
        for event in events
        if event.get("type") == "approval" and event.get("actor") == "human"
    ]
    results.check(
        "web approval note recorded in journal",
        bool(approvals)
        and any(
            payload is not None
            and payload.get("decision") == "approve"
            and payload.get("note") == WEB_NOTE
            for payload in approvals
        ),
        f"approvals={approvals}",
    )

    verify_events = [
        json_content(event)
        for event in events
        if event.get("type") == "verify" and event.get("actor") == "verify"
    ]
    results.check(
        "journal records passing verify verdict",
        bool(verify_events)
        and any(
            payload is not None
            and payload.get("ok") is True
            and isinstance(payload.get("round"), int)
            and payload.get("round") >= 1
            for payload in verify_events
        ),
        f"verify={verify_events}",
    )

    results.check(
        "journal has same decision types as CLI flow",
        not any(event.get("type") == "rejection" for event in events)
        and any(event.get("type") == "plan" for event in events)
        and any(event.get("type") == "verify" for event in events)
        and any(event.get("type") == "result" for event in events),
        f"types={sorted({event.get('type') for event in events})}",
    )

    port = os.environ.get("STAND_AGENT_PORT", "18087")
    url = f"http://127.0.0.1:{port}/ui/tasks/{task_id}"
    try:
        with urllib.request.urlopen(url, timeout=15) as response:
            card = response.read().decode("utf-8", "replace")
            status = response.status
        results.check(
            "web card shows done with passing verdict",
            status == 200
            and 'data-state="done"' in card
            and 'class="outcome outcome-success"' in card
            and 'data-ok="true"' in card,
            f"status={status}",
        )
    except Exception as exc:  # noqa: BLE001
        results.check("web card shows done with passing verdict", False, str(exc))

    return results.finish()


if __name__ == "__main__":
    sys.exit(main(sys.argv))
