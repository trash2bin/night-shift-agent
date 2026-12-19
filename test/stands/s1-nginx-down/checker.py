#!/usr/bin/env python3
# checker.py: детерминированный чекер стенда S1 по состоянию target и журналу задачи.
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "common"))

from standlib import Results, Stand, json_content, mutation_kind, task_events  # noqa: E402

STAND_NAME = "night-shift-stand-s1"
CONFIG_PATH = "/etc/nginx/sites-available/lab.conf"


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

    config = stand.target(f"cat {CONFIG_PATH}", check=False)
    results.check(
        "nginx config repaired",
        config.returncode == 0
        and "servr_name" not in config.stdout
        and "server_name" in config.stdout,
        f"exit={config.returncode}",
    )

    root = stand.target_line("curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1/")
    results.check("https root returns 200", root == "200", f"http={root}")

    app = stand.target_line("curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1/app/")
    results.check("https app proxy returns 200", app == "200", f"http={app}")

    health = stand.target_line("curl -sk https://127.0.0.1/app/healthz")
    results.check("web app healthz ok", health == "ok", f"body={health}")

    try:
        task = stand.task(task_id)
        verdict = task.get("verdict") or {}
        results.check(
            "task done with passing verdict",
            task.get("state") == "done" and verdict.get("ok") is True,
            f"state={task.get('state')} verdict_ok={verdict.get('ok')}",
        )
    except Exception as exc:  # noqa: BLE001
        results.check("task done with passing verdict", False, str(exc))

    try:
        events = task_events(stand.journal(), task_id)
    except Exception as exc:  # noqa: BLE001
        events = []
        results.check("journal readable", False, str(exc))

    command_events = [event for event in events if event.get("type") == "command"]
    commands_have_exit = all(isinstance(event.get("exit_code"), int) for event in command_events)
    result_events = [event for event in events if event.get("type") == "result"]
    result_content = json_content(result_events[-1]) if result_events else None
    results.check(
        "journal has exit_code for every command",
        bool(events) and commands_have_exit and bool(command_events),
        f"commands={len(command_events)}",
    )
    results.check(
        "journal records done result",
        result_content == {"state": "done"},
        f"result={result_content}",
    )

    approvals = [
        (index, event)
        for index, event in enumerate(events)
        if event.get("type") == "approval" and event.get("actor") == "human"
    ]
    plans = [
        (index, event)
        for index, event in enumerate(events)
        if event.get("type") == "plan" and event.get("actor") == "ops"
    ]
    approval_ok = False
    approval_detail = "no approval event"
    approval_index = None
    approval_payload = None
    if approvals:
        approval_index, approval_event = approvals[-1]
        approval_payload = json_content(approval_event)
        plan_payload = json_content(plans[-1][1]) if plans else None
        approval_ok = (
            approval_payload is not None
            and plan_payload is not None
            and approval_payload.get("decision") == "approve"
            and approval_payload.get("plan_id") == plan_payload.get("plan_id")
            and approval_payload.get("plan_hash") == plan_payload.get("plan_hash")
            and plans[-1][0] < approval_index
        )
        approval_detail = f"approval={approval_payload} plan={plan_payload}"
    results.check("journal has approve decision for current plan", approval_ok, approval_detail)

    mutations = [
        (index, mutation_kind(event.get("content")), event.get("content"))
        for index, event in enumerate(events)
        if event.get("type") == "command" and mutation_kind(event.get("content"))
    ]
    mutations_before = [
        item for item in mutations if approval_index is None or item[0] < approval_index
    ]
    results.check(
        "approval recorded before first mutation",
        approval_index is not None and not mutations_before and bool(mutations),
        f"approval_index={approval_index} before={mutations_before[:3]}",
    )

    file_writes = [
        index
        for index, event in enumerate(events)
        if event.get("type") == "command"
        and str(event.get("content", "")).startswith("file_write ")
    ]
    backups = [
        (index, event)
        for index, event in enumerate(events)
        if event.get("type") == "command"
        and str(event.get("content", "")).startswith("backup ")
        and event.get("exit_code") == 0
        and "size=" in str(event.get("output", ""))
        and "sha256=" in str(event.get("output", ""))
    ]
    backup_ok = (
        bool(file_writes)
        and bool(backups)
        and backups[0][0] < file_writes[0]
        and approval_index is not None
        and approval_index < file_writes[0]
    )
    results.check(
        "file backup recorded before file_write",
        backup_ok,
        f"backups={len(backups)} file_writes={file_writes}",
    )

    return results.finish()


if __name__ == "__main__":
    sys.exit(main(sys.argv))
