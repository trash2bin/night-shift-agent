#!/usr/bin/env python3
# dbdata_check.py: общие проверки артефактов стендов данных S4/S5: задача, журнал, бэкап и undo.
import hashlib
import json
import os
import stat
from pathlib import Path


def state_dir(stand_dir):
    raw = os.environ.get("STAND_STATE_DIR", "").strip()
    if raw:
        return Path(raw)
    return Path(stand_dir).resolve() / ".state"


def parse_journal(path):
    events = []
    with open(path, encoding="utf-8") as handle:
        for number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            try:
                event = json.loads(line)
            except json.JSONDecodeError as exc:
                raise ValueError(f"journal line {number}: {exc}") from exc
            if not isinstance(event, dict):
                raise ValueError(f"journal line {number} is not an object")
            events.append(event)
    return events


def json_content(event):
    try:
        value = json.loads(event.get("content", ""))
    except (TypeError, json.JSONDecodeError):
        return None
    return value if isinstance(value, dict) else None


def file_sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for chunk in iter(lambda: handle.read(65536), b""):
            digest.update(chunk)
    return digest.hexdigest()


def is_private(path):
    return stat.S_IMODE(path.stat().st_mode) == 0o600


def check_task(results, state, database, task_id):
    task_path = state / "tasks" / f"{task_id}.json"
    if not task_path.is_file():
        results.check("done task file exists", False, f"path={task_path}")
        return False
    results.check("done task file exists", True)
    task = json.loads(task_path.read_text(encoding="utf-8"))
    verdict = task.get("verdict") or {}
    results.check(
        "task done with passing verify verdict",
        task.get("state") == "done"
        and verdict.get("ok") is True
        and bool(verdict.get("checks")),
        f"state={task.get('state')} ok={verdict.get('ok')} checks={len(verdict.get('checks') or [])}",
    )
    results.check(
        "done task cleared plan, pool and decision",
        not task.get("plan") and not task.get("pool") and not task.get("decision"),
        "plan/pool/decision must be absent",
    )
    results.check(
        "done task cleared execution facts",
        not task.get("executions"),
        f"executions={len(task.get('executions') or [])}",
    )
    return True


def check_journal(results, state, database, task_id):
    journal_path = state / "journal.jsonl"
    if not journal_path.is_file():
        results.check("journal file exists", False, f"path={journal_path}")
        return
    results.check("journal file exists", True)
    events = [
        event for event in parse_journal(journal_path) if str(event.get("task")) == str(task_id)
    ]
    command_events = [event for event in events if event.get("type") == "command"]
    results.check(
        "journal commands all have exit_code",
        bool(events) and bool(command_events)
        and all(isinstance(event.get("exit_code"), int) for event in command_events),
        f"events={len(events)} commands={len(command_events)}",
    )
    plans = [
        (index, json_content(event))
        for index, event in enumerate(events)
        if event.get("type") == "plan" and event.get("actor") == "ops"
    ]
    approvals = [
        (index, json_content(event))
        for index, event in enumerate(events)
        if event.get("type") == "approval" and event.get("actor") == "human"
    ]
    first_approval = approvals[0][0] if approvals else None
    approval_ok = False
    backup_flags_ok = False
    if plans and approvals and plans[-1][1] and approvals[-1][1]:
        plan_payload = plans[-1][1]
        approval_payload = approvals[-1][1]
        approval_ok = (
            approval_payload.get("decision") == "approve"
            and approval_payload.get("plan_id") == plan_payload.get("plan_id")
            and approval_payload.get("plan_hash") == plan_payload.get("plan_hash")
            and approvals[-1][0] > plans[-1][0]
        )
        backup_flags_ok = (
            approval_payload.get("create_backup") is not False
            and not approval_payload.get("delete_backup_after_verify")
        )
    results.check(
        "journal has matching plan and approval",
        bool(plans) and bool(approvals) and approval_ok,
        f"plans={len(plans)} approvals={len(approvals)}",
    )
    results.check(
        "approval has mandatory backup and default delete flag",
        bool(approvals) and backup_flags_ok,
        f"approval={approvals[-1][1] if approvals else None}",
    )
    backup_events = [
        (index, event)
        for index, event in enumerate(events)
        if event.get("type") == "command"
        and event.get("actor") == "ops"
        and str(event.get("content", "")).startswith("backup ")
        and not str(event.get("content", "")).startswith(("backup verify ", "backup delete "))
        and event.get("exit_code") == 0
        and f"database={database}" in str(event.get("output", ""))
        and "size=" in str(event.get("output", ""))
        and "sha256=" in str(event.get("output", ""))
    ]
    verify_backups = [
        (index, event)
        for index, event in enumerate(events)
        if event.get("type") == "command"
        and str(event.get("content", "")).startswith("backup verify ")
        and event.get("exit_code") == 0
        and str(event.get("output", "")) == "ok=true"
    ]
    sql_events = [
        (index, event)
        for index, event in enumerate(events)
        if event.get("type") == "command"
        and str(event.get("content", "")).startswith("sql_exec ")
    ]
    results.check(
        "journal has sql_exec actions all after approval",
        bool(sql_events)
        and first_approval is not None
        and all(index > first_approval for index, _ in sql_events),
        f"count={len(sql_events)} first_approval={first_approval} "
        f"indices={[i for i, _ in sql_events]}",
    )
    sql_ok = bool(sql_events) and all(
        event.get("exit_code") == 0
        and str(event.get("content", "")).startswith(f"sql_exec {database}: ")
        and str(event.get("output", "")).startswith("rows=")
        and " undo=" in str(event.get("output", ""))
        and "\n" not in str(event.get("output", ""))
        for _, event in sql_events
    )
    results.check(
        "sql_exec journal summary has rows and undo without row data",
        sql_ok,
        f"events={[event for _, event in sql_events]}",
    )
    order_ok = (
        first_approval is not None
        and bool(backup_events)
        and bool(verify_backups)
        and bool(sql_events)
        and first_approval < backup_events[0][0] < verify_backups[0][0] < sql_events[0][0]
    )
    results.check(
        "journal records database backup and backup verify before sql_exec",
        order_ok,
        f"approval={first_approval} backups={[i for i, _ in backup_events]} "
        f"verify={[i for i, _ in verify_backups]} sql={[i for i, _ in sql_events]}",
    )
    verify_verdicts = [
        json_content(event)
        for event in events
        if event.get("type") == "verify" and event.get("actor") == "verify"
    ]
    results.check(
        "journal records passing verify verdict",
        any(verdict and verdict.get("ok") is True for verdict in verify_verdicts),
        f"verdicts={verify_verdicts}",
    )
    verify_queries = [
        event
        for event in events
        if event.get("type") == "command"
        and event.get("actor") == "verify"
        and str(event.get("content", "")).startswith("db_query ")
    ]
    results.check(
        "verify used read-only db_query",
        bool(verify_queries),
        f"count={len(verify_queries)}",
    )
    result_events = [
        json_content(event)
        for event in events
        if event.get("type") == "result" and event.get("actor") == "system"
    ]
    results.check(
        "journal records done result",
        bool(result_events) and result_events[-1] == {"state": "done"},
        f"results={result_events}",
    )
    deleted = [
        event
        for event in events
        if event.get("type") == "command"
        and event.get("actor") == "system"
        and str(event.get("content", "")).startswith("backup delete ")
    ]
    results.check("backup was not deleted after verify", not deleted, f"deleted={len(deleted)}")
    check_backup_artifacts(results, state, database, backup_events, sql_events, sql_ok)


def state_path(raw, state):
    text = str(raw)
    prefix = "/var/lib/agent/"
    if text.startswith(prefix):
        return state / text[len(prefix):]
    return Path(text)


def check_backup_artifacts(results, state, database, backup_events, sql_events, sql_ok):
    if not backup_events:
        results.check("database backup dump exists and starts with PGDMP", False, "no backup event")
        return
    dump_path = state_path(str(backup_events[0][1].get("content", ""))[len("backup "):], state)
    dump_ok = (
        dump_path.is_file()
        and dump_path.stat().st_size > 0
        and is_private(dump_path)
        and dump_path.read_bytes()[:5] == b"PGDMP"
    )
    results.check(
        "database backup dump exists and starts with PGDMP",
        dump_ok,
        f"path={dump_path}",
    )
    meta_path = Path(str(dump_path) + ".meta.json")
    meta = {}
    if meta_path.is_file():
        meta = json.loads(meta_path.read_text(encoding="utf-8"))
    sha_ok = (
        bool(meta)
        and dump_path.is_file()
        and meta.get("sha256") == file_sha256(dump_path)
        and meta.get("size") == dump_path.stat().st_size
    )
    results.check(
        "backup meta matches dump size and sha256",
        meta_path.is_file() and is_private(meta_path) and sha_ok and meta.get("database") == database,
        f"meta={meta}",
    )
    results.check(
        "backup meta verified=true",
        meta.get("verified") is True,
        f"verified={meta.get('verified')}",
    )
    if not sql_ok:
        results.check("undo log finalized and private", False, "sql_exec event is missing")
        return
    undo_paths = [
        state_path(str(event.get("output", "")).split(" undo=", 1)[1], state)
        for _, event in sql_events
    ]
    results.check(
        "undo log finalized and private",
        bool(undo_paths) and all(
            path.is_file() and path.stat().st_size > 0 and is_private(path)
            for path in undo_paths
        ),
        f"paths={undo_paths}",
    )
    pending_paths = [Path(str(path) + ".pending") for path in undo_paths]
    results.check(
        "pending undo log is removed",
        bool(pending_paths) and all(not path.exists() for path in pending_paths),
        f"paths={pending_paths}",
    )


def check_state_artifacts(results, stand_dir, database, task_id):
    state = state_dir(stand_dir)
    if not check_task(results, state, database, task_id):
        return
    check_journal(results, state, database, task_id)


def check_plan_snapshot_snapshots(results, state):
    path = Path(state) / "plan-snapshot.json"
    if not path.is_file() or path.stat().st_size == 0:
        results.check("plan snapshot with table snapshots exists", False, f"path={path}")
        return
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        results.check("plan snapshot with table snapshots is valid json", False, str(exc))
        return
    ok = True
    details = []
    for action in (data.get("plan") or {}).get("actions") or []:
        if action.get("kind") != "sql_exec":
            continue
        sql_preview = (action.get("preview") or {}).get("sql") or {}
        for table in sql_preview.get("tables") or []:
            before = table.get("before")
            affected = table.get("rows_affected")
            digest = (before or {}).get("sha256")
            valid = (
                isinstance(before, dict)
                and before.get("complete") is True
                and isinstance(before.get("rows"), int)
                and isinstance(affected, int)
                and before.get("rows") >= affected
                and isinstance(digest, str)
                and len(digest) == 64
            )
            ok = ok and valid
            details.append(f"{table.get('table')}:{before}")
    results.check("plan preview has complete before table snapshots", ok and bool(details), f"{details}")


def check_execution_snapshots(results, state, task_id):
    path = Path(state) / "tasks" / f"{task_id}.json"
    if not path.is_file():
        return
    task = json.loads(path.read_text(encoding="utf-8"))
    executions = task.get("executions") or []
    if not executions:
        # done task clears execution facts; snapshots are checked in the plan preview and DB state
        return
    ok = True
    details = []
    for fact in executions:
        sql_fact = fact.get("sql") or {}
        for table in sql_fact.get("tables") or []:
            before = table.get("before")
            after = table.get("after")
            ok = ok and isinstance(before, dict) and isinstance(after, dict)
            ok = ok and isinstance(before.get("rows"), int) and isinstance(after.get("rows"), int)
            ok = ok and isinstance(before.get("complete"), bool) and isinstance(after.get("complete"), bool)
            details.append(f"{table.get('table')}:{before}->{after}")
    results.check("execution facts have before/after snapshots", ok, f"{details}")
