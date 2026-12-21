#!/usr/bin/env python3
# acceptance_lib.py: вспомогательные проверки для scripts/acceptance.sh (chmod +x скриптом).
import hashlib
import json
import os
import re
import sys
from datetime import datetime, timezone

MUTATING_SYSTEMCTL = re.compile(
    r"\bsystemctl\s+(?:start|restart|stop|reload|try-restart|reset-failed|enable|disable)\b"
)
MUTATING_FILE_COMMAND = re.compile(
    r"(?:^|[;&|]\s*)(?:sudo\s+(?:-\S+\s+)*)?"
    r"(?:sed\s+[^\n;|&]*\s-i(?:\.\S*)?\b|perl\s+[^\n;|&]*\s-pi\b|tee\b|cp\b|mv\b|rm\b|install\b|truncate\b)"
)
REQUIRED_EVENT_KEYS = {"ts", "task", "actor", "type", "content"}
ACTORS = {"human", "ops", "verify", "watcher", "system"}
TYPES = {"task", "plan", "approval", "rejection", "question", "reply", "command", "verify", "result"}


def fail(message):
    print(message, file=sys.stderr)
    return 1


def go_json(value):
    text = json.dumps(value, ensure_ascii=False, separators=(",", ":"))
    return (
        text.replace("&", "\\u0026")
        .replace("<", "\\u003c")
        .replace(">", "\\u003e")
        .replace("\u2028", "\\u2028")
        .replace("\u2029", "\\u2029")
    )


def plan_hash(actions):
    hashed = []
    for action in actions:
        item = {
            "index": action.get("index", 0),
            "kind": action.get("kind", ""),
        }
        if action.get("command") is not None:
            command = action["command"]
            entry = {"argv": command.get("argv", [])}
            if command.get("stdin"):
                entry["stdin"] = command["stdin"]
            item["command"] = entry
        if action.get("file") is not None:
            file_spec = action["file"]
            item["file"] = {
                "path": file_spec.get("path", ""),
                "content": file_spec.get("content", ""),
            }
        if action.get("script") is not None:
            script = action["script"]
            item["script"] = {
                "interpreter": script.get("interpreter", ""),
                "content": script.get("content", ""),
            }
        if action.get("sql") is not None:
            sql = action["sql"]
            entry = {
                "database": sql.get("database", ""),
                "sql": sql.get("sql", ""),
            }
            if sql.get("host"):
                entry["host"] = sql["host"]
            if sql.get("port"):
                entry["port"] = sql["port"]
            item["sql"] = entry
        if action.get("reason"):
            item["reason"] = action["reason"]
        item["repeat"] = action.get("repeat", 0)
        hashed.append(item)
    return hashlib.sha256(go_json(hashed).encode("utf-8")).hexdigest()


def seed_task(task_id, kind):
    if kind == "approval":
        action = {
            "index": 1,
            "kind": "command",
            "command": {"argv": ["true"]},
            "reason": "acceptance probe",
            "repeat": 1,
        }
        digest = plan_hash([action])
        task = {
            "id": task_id,
            "text": "acceptance CLI probe",
            "state": "awaiting_approval",
            "message": f"Plan ready: {task_id}-1 acceptance probe",
            "plans_count": 1,
            "updated_at": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
            "plan": {
                "id": f"{task_id}-1",
                "task": task_id,
                "summary": "acceptance probe",
                "risk": "low",
                "actions": [action],
                "plan_hash": digest,
            },
        }
    elif kind == "reply":
        task = {
            "id": task_id,
            "text": "acceptance reply probe",
            "state": "awaiting_reply",
            "message": "Waiting for reply: acceptance question?",
            "await_text": "acceptance question?",
            "updated_at": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
        }
    else:
        raise ValueError(f"unknown seed kind {kind}")
    print(json.dumps(task, ensure_ascii=False, indent=2))


def check_compose_config(payload):
    data = json.load(payload)
    services = data.get("services") or {}
    errors = []
    if "agent" not in services:
        errors.append("agent service missing")
        return errors
    agent = services["agent"]
    if agent.get("read_only") is not True:
        errors.append("agent read_only is not true")
    if "ALL" not in (agent.get("cap_drop") or []):
        errors.append("agent cap_drop does not contain ALL")
    if "no-new-privileges:true" not in (agent.get("security_opt") or []):
        errors.append("agent no-new-privileges missing")
    if agent.get("privileged") is True:
        errors.append("agent must not be privileged")
    if str(agent.get("cgroup", "")).lower() == "host":
        errors.append("agent must not use cgroup host")
    if not agent.get("mem_limit"):
        errors.append("agent mem_limit missing")
    ports = agent.get("ports") or []
    if not any(str(p.get("target")) == "8080" and str(p.get("host_ip")) == "127.0.0.1" for p in ports):
        errors.append("agent loopback port 8080 missing")
    host_port = os.environ.get("AGENT_WEB_HOST_PORT", "18080")
    if not any(str(p.get("published", p.get("host_port", ""))) == host_port for p in ports):
        errors.append(f"agent host port {host_port} missing")
    volumes = agent.get("volumes") or []
    if not any(v.get("type") == "bind" and str(v.get("target")) == "/run/agent/target_key" and v.get("read_only") is True for v in volumes):
        errors.append("agent target key read-only bind mount missing")
    if not any(v.get("type") == "volume" and v.get("target") == "/var/log/agent" for v in volumes):
        errors.append("agent journal volume missing")
    if not any(v.get("type") == "volume" and v.get("target") == "/var/lib/agent" for v in volumes):
        errors.append("agent state volume missing")
    env = agent.get("environment") or {}
    for key in ("DEEPSEEK_API_KEY", "DEEPSEEK_BASE_URL", "TARGET_SSH_HOST", "TARGET_SSH_USER", "TARGET_SSH_KEY", "AGENT_CONFIG"):
        if key not in env:
            errors.append(f"agent environment missing {key}")
    target = services.get("target") or {}
    if "lab" not in (target.get("profiles") or []):
        errors.append("target lab profile missing")
    networks = data.get("networks") or {}
    target_net = networks.get("target_net") or {}
    if target_net.get("external") is not True:
        errors.append("target_net external missing")
    target_networks = target.get("networks") or {}
    if "target_net" not in target_networks:
        errors.append("target not attached to target_net")
    return errors


def check_status(payload, expected_state):
    data = json.load(payload)
    errors = []
    if not isinstance(data, list) or len(data) != 1:
        errors.append("status is not a single-element array")
        return errors
    row = data[0]
    for key in ("id", "state", "message"):
        if not isinstance(row.get(key), str) or not row.get(key):
            errors.append(f"status field {key} is missing or empty")
    if expected_state != "-" and row.get("state") != expected_state:
        errors.append(f"status state={row.get('state')}, expected {expected_state}")
    return errors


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


def check_journal_schema(events):
    errors = []
    if not events:
        errors.append("journal is empty")
    for index, event in enumerate(events):
        missing = REQUIRED_EVENT_KEYS - set(event)
        if missing:
            errors.append(f"event {index} missing keys {sorted(missing)}")
            continue
        if not isinstance(event["ts"], str) or not event["ts"]:
            errors.append(f"event {index} has invalid ts")
        if not str(event["task"]).isdigit():
            errors.append(f"event {index} task is not decimal")
        if event["actor"] not in ACTORS:
            errors.append(f"event {index} unknown actor {event['actor']}")
        if event["type"] not in TYPES:
            errors.append(f"event {index} unknown type {event['type']}")
        if not isinstance(event["content"], str):
            errors.append(f"event {index} content is not string")
        if "text" in event and (event["type"] != "task" or not isinstance(event["text"], str)):
            errors.append(f"event {index} text is only allowed as string on task")
        if event["type"] == "command":
            if event["actor"] not in ("ops", "verify", "system"):
                errors.append(f"event {index} command actor {event['actor']} is not ops/verify/system")
            if event["actor"] == "system" and not str(event.get("content", "")).startswith("backup delete "):
                errors.append(f"event {index} system command must be backup delete")
            if not isinstance(event.get("exit_code"), int):
                errors.append(f"event {index} command has no integer exit_code")
            if "preflight" in event and not isinstance(event["preflight"], bool):
                errors.append(f"event {index} preflight is not bool")
            if "text" in event:
                errors.append(f"event {index} command has task text")
        else:
            if "exit_code" in event:
                errors.append(f"event {index} non-command has exit_code")
            if event.get("output") or event.get("output_file"):
                errors.append(f"event {index} non-command has output fields")
            if event.get("preflight"):
                errors.append(f"event {index} non-command has preflight")
    return errors


def task_events(events, task_id):
    return [event for event in events if str(event.get("task")) == str(task_id)]


def json_content(event):
    try:
        value = json.loads(event.get("content", ""))
    except (TypeError, json.JSONDecodeError):
        return None
    return value if isinstance(value, dict) else None


def mutation_kind(content):
    text = (content or "").strip()
    if not text or text.startswith("backup "):
        return None
    if text.startswith("file_write "):
        return "file_write"
    if text.startswith("sql_exec "):
        return "sql_exec"
    if MUTATING_SYSTEMCTL.search(text):
        return "systemctl"
    if MUTATING_FILE_COMMAND.search(text):
        return "file command"
    return None


def check_w1_journal(events, task_id):
    errors = []
    events = task_events(events, task_id)
    plans = [(i, json_content(e)) for i, e in enumerate(events) if e.get("type") == "plan" and e.get("actor") == "ops"]
    approvals = [(i, json_content(e)) for i, e in enumerate(events) if e.get("type") == "approval" and e.get("actor") == "human"]
    if not plans:
        errors.append("no ops plan event")
    if not approvals:
        errors.append("no human approval event")
    first_approval = approvals[0][0] if approvals else None
    if plans and approvals:
        plan_payload = plans[-1][1]
        approval_payload = approvals[-1][1]
        if not plan_payload or not approval_payload:
            errors.append("plan or approval content is not JSON")
        else:
            if approval_payload.get("decision") != "approve":
                errors.append("approval decision is not approve")
            if approval_payload.get("plan_id") != plan_payload.get("plan_id") or approval_payload.get("plan_hash") != plan_payload.get("plan_hash"):
                errors.append("approval does not match plan")
            if plans[-1][0] >= approvals[-1][0]:
                errors.append("approval recorded before plan")
    mutations = [
        (i, mutation_kind(e.get("content")))
        for i, e in enumerate(events)
        if e.get("type") == "command" and mutation_kind(e.get("content"))
    ]
    before = [m for m in mutations if first_approval is None or m[0] < first_approval]
    if not mutations:
        errors.append("no mutating action executed")
    if before or first_approval is None:
        errors.append(f"mutation before approval: {before[:3]}")
    file_writes = [
        i for i, e in enumerate(events)
        if e.get("type") == "command" and str(e.get("content", "")).startswith("file_write ")
    ]
    backups = [
        i for i, e in enumerate(events)
        if e.get("type") == "command"
        and str(e.get("content", "")).startswith("backup ")
        and e.get("exit_code") == 0
        and "size=" in str(e.get("output", ""))
        and "sha256=" in str(e.get("output", ""))
    ]
    if not file_writes:
        errors.append("no file_write event")
    if not backups or not file_writes or backups[0] > file_writes[0]:
        errors.append("no successful backup before file_write")
    if first_approval is not None and file_writes and first_approval > file_writes[0]:
        errors.append("file_write before approval")
    verify_events = [json_content(e) for e in events if e.get("type") == "verify" and e.get("actor") == "verify"]
    results = [json_content(e) for e in events if e.get("type") == "result" and e.get("actor") == "system"]
    if not verify_events or not any(v and v.get("ok") is True for v in verify_events):
        errors.append("no passing verify verdict")
    if not results or results[-1] != {"state": "done"}:
        errors.append("no done result event")
    return errors


def check_data_journal(events, task_id=None):
    errors = []
    if task_id is not None:
        events = task_events(events, task_id)
    plans = [(i, json_content(e)) for i, e in enumerate(events) if e.get("type") == "plan" and e.get("actor") == "ops"]
    approvals = [(i, json_content(e)) for i, e in enumerate(events) if e.get("type") == "approval" and e.get("actor") == "human"]
    if not plans:
        errors.append("no ops plan event")
    if not approvals:
        errors.append("no human approval event")
    first_approval = approvals[0][0] if approvals else None
    if plans and approvals:
        if approvals[-1][1].get("decision") != "approve":
            errors.append("approval decision is not approve")
        if approvals[-1][1].get("plan_id") != plans[-1][1].get("plan_id") or approvals[-1][1].get("plan_hash") != plans[-1][1].get("plan_hash"):
            errors.append("approval does not match plan")
        if approvals[-1][1].get("create_backup") is False:
            errors.append("approval must not disable the mandatory database backup")
    sql_execs = [
        (i, e) for i, e in enumerate(events)
        if e.get("type") == "command" and str(e.get("content", "")).startswith("sql_exec ")
    ]
    if not sql_execs:
        errors.append("no sql_exec command event")
    if first_approval is None or any(i < first_approval for i, _ in sql_execs):
        errors.append("sql_exec before approval")
    backups = [
        (i, e) for i, e in enumerate(events)
        if e.get("type") == "command" and str(e.get("content", "")).startswith("backup ")
        and not str(e.get("content", "")).startswith("backup verify ")
        and not str(e.get("content", "")).startswith("backup delete ")
        and e.get("exit_code") == 0
        and "database=" in str(e.get("output", ""))
        and "size=" in str(e.get("output", ""))
        and "sha256=" in str(e.get("output", ""))
    ]
    if sql_execs and not backups:
        errors.append("no successful database backup before sql_exec")
    elif sql_execs and backups and backups[0][0] > sql_execs[0][0]:
        errors.append("database backup recorded after sql_exec")
    verify_ok = [
        e for e in events
        if e.get("type") == "command" and str(e.get("content", "")).startswith("backup verify ")
        and str(e.get("output", "")) == "ok=true"
    ]
    if sql_execs and not verify_ok:
        errors.append("no successful backup verify")
    verify_events = [json_content(e) for e in events if e.get("type") == "verify" and e.get("actor") == "verify"]
    if not verify_events or not any(v and v.get("ok") is True for v in verify_events):
        errors.append("no passing verify verdict")
    results = [json_content(e) for e in events if e.get("type") == "result" and e.get("actor") == "system"]
    if not results or results[-1] != {"state": "done"}:
        errors.append("no done result event")
    for _, ev in sql_execs:
        output = str(ev.get("output", ""))
        if not output.startswith("rows=") or " undo=" not in output:
            errors.append(f"sql_exec output is not rows/undo summary: {output}")
        if "\n" in output:
            errors.append("sql_exec output contains row data")
    return errors


def parse_plan_snapshots(path):
    with open(path, encoding="utf-8") as handle:
        text = handle.read()
    try:
        value = json.loads(text)
        return [value] if isinstance(value, dict) else []
    except json.JSONDecodeError:
        snapshots = []
        for line in text.splitlines():
            if line.strip():
                value = json.loads(line)
                if isinstance(value, dict):
                    snapshots.append(value)
        return snapshots


def check_plan_snapshots(snapshots, require_sql=False):
    errors = []
    saw_file_write = False
    saw_sql_exec = False
    for plan_data in snapshots:
        plan = plan_data.get("plan") or {}
        actions = plan.get("actions") or []
        if not actions:
            errors.append(f"plan {plan.get('id')}: snapshot has no actions")
            continue
        if plan.get("risk") not in ("low", "medium", "high"):
            errors.append(f"plan {plan.get('id')}: risk invalid: {plan.get('risk')}")
        if plan.get("plan_hash") != plan_hash(actions):
            errors.append(f"plan {plan.get('id')}: plan_hash does not match canonical actions")
        if plan.get("id") != f"{plan_data.get('id')}-{plan_data.get('plans_count')}":
            errors.append(f"plan {plan.get('id')}: plan_id does not match task counter")
        for action in actions:
            index = action.get("index")
            if not action.get("reason"):
                errors.append(f"plan {plan.get('id')} action {index}: reason missing")
            repeat = action.get("repeat")
            if not isinstance(repeat, int) or repeat < 1:
                errors.append(f"plan {plan.get('id')} action {index}: repeat invalid")
            preview = action.get("preview") or {}
            if not preview.get("rollback"):
                errors.append(f"plan {plan.get('id')} action {index}: preview rollback missing")
            preconditions = preview.get("preconditions") or []
            for pre in preconditions:
                if pre.get("ok") is not True:
                    errors.append(f"plan {plan.get('id')} action {index}: precondition not ok")
            if action.get("kind") == "file_write":
                saw_file_write = True
                for key in ("diff", "backup", "sha256_before", "rollback"):
                    if not preview.get(key):
                        errors.append(f"plan {plan.get('id')} action {index}: file_write preview {key} missing")
                if not any(pre.get("kind") == "content_sha256" and pre.get("ok") is True for pre in preconditions):
                    errors.append(f"plan {plan.get('id')} action {index}: file_write content_sha256 precondition missing")
            elif action.get("kind") == "sql_exec":
                saw_sql_exec = True
                errors.extend(check_sql_action_preview(plan, action, preview))
            elif action.get("kind") != "command":
                errors.append(f"plan {plan.get('id')} action {index}: unknown kind {action.get('kind')}")
        if saw_sql_exec and plan.get("risk") != "high":
            errors.append(f"plan {plan.get('id')}: sql_exec plan risk must be high")
    if not saw_file_write and not require_sql:
        errors.append("no plan snapshot has a file_write action")
    if require_sql and not saw_sql_exec:
        errors.append("no plan snapshot has a sql_exec action")
    return errors


def check_sql_action_preview(plan, action, preview):
    errors = []
    index = action.get("index")
    sql_action = action.get("sql")
    if not isinstance(sql_action, dict) or not sql_action.get("database") or not sql_action.get("sql"):
        errors.append(f"plan {plan.get('id')} action {index}: sql action parameters missing")
    if action.get("repeat") != 1:
        errors.append(f"plan {plan.get('id')} action {index}: sql_exec repeat must be 1")
    if not sql_action or sql_action.get("database") and not isinstance(sql_action.get("database"), str):
        errors.append(f"plan {plan.get('id')} action {index}: invalid sql database")
    sql_preview = preview.get("sql")
    if not isinstance(sql_preview, dict):
        errors.append(f"plan {plan.get('id')} action {index}: preview.sql missing")
        return errors
    if sql_preview.get("database") != (sql_action or {}).get("database"):
        errors.append(f"plan {plan.get('id')} action {index}: preview.sql database mismatch")
    if sql_preview.get("statement") not in ("insert", "update", "delete"):
        errors.append(f"plan {plan.get('id')} action {index}: preview.sql statement invalid")
    if not preview.get("backup"):
        errors.append(f"plan {plan.get('id')} action {index}: sql_exec backup path missing")
    if not preview.get("rollback"):
        errors.append(f"plan {plan.get('id')} action {index}: sql_exec rollback missing")
    if "data_write" not in (preview.get("risk_tags") or []):
        errors.append(f"plan {plan.get('id')} action {index}: data_write risk tag missing")
    for key in ("undo_log", "undo_pending"):
        if not sql_preview.get(key):
            errors.append(f"plan {plan.get('id')} action {index}: preview.sql {key} missing")
    tables = sql_preview.get("tables") or []
    if not tables:
        errors.append(f"plan {plan.get('id')} action {index}: preview.sql has no tables")
        return errors
    total = 0
    saw_target = False
    for table in tables:
        name = table.get("table")
        kind = table.get("kind")
        rows = table.get("rows_affected")
        if not name or kind not in ("target", "cascade"):
            errors.append(f"plan {plan.get('id')} action {index}: invalid sql table {name}/{kind}")
        if kind == "target":
            saw_target = True
        if not isinstance(rows, int) or rows < 0:
            errors.append(f"plan {plan.get('id')} action {index}: invalid rows_affected for {name}")
        else:
            total += rows
        if not isinstance(table.get("primary_key"), list) or not table.get("primary_key"):
            errors.append(f"plan {plan.get('id')} action {index}: {name} primary_key missing")
        if not isinstance(table.get("pks"), list):
            errors.append(f"plan {plan.get('id')} action {index}: {name} pks missing")
        if not isinstance(table.get("examples"), list):
            errors.append(f"plan {plan.get('id')} action {index}: {name} examples missing")
        if table.get("fingerprint") and not isinstance(table.get("fingerprint"), str):
            errors.append(f"plan {plan.get('id')} action {index}: {name} fingerprint invalid")
        if sql_preview.get("statement") != "insert" and rows and not table.get("fingerprint"):
            errors.append(f"plan {plan.get('id')} action {index}: {name} fingerprint missing")
        if sql_preview.get("statement") == "insert" and table.get("fingerprint"):
            errors.append(f"plan {plan.get('id')} action {index}: insert fingerprint must be empty")
        before = table.get("before")
        if before is not None:
            if not isinstance(before, dict):
                errors.append(f"plan {plan.get('id')} action {index}: {name} before snapshot invalid")
            else:
                snap_rows = before.get("rows")
                complete = before.get("complete")
                digest = before.get("sha256")
                if not isinstance(snap_rows, int) or snap_rows < 0 or not isinstance(complete, bool):
                    errors.append(f"plan {plan.get('id')} action {index}: {name} before snapshot fields invalid")
                elif complete:
                    if not isinstance(digest, str) or len(digest) != 64 or any(c not in "0123456789abcdef" for c in digest):
                        errors.append(f"plan {plan.get('id')} action {index}: {name} before snapshot sha256 invalid")
                    if isinstance(rows, int) and snap_rows < rows:
                        errors.append(f"plan {plan.get('id')} action {index}: {name} before rows smaller than affected")
                elif digest:
                    errors.append(f"plan {plan.get('id')} action {index}: incomplete {name} before snapshot has sha256")
    if not saw_target:
        errors.append(f"plan {plan.get('id')} action {index}: preview.sql has no target table")
    if isinstance(sql_preview.get("rows_affected"), int) and sql_preview.get("rows_affected") != total:
        errors.append(f"plan {plan.get('id')} action {index}: preview.sql rows_affected does not match tables")
    return errors


def check_done_task(task_data):
    errors = []
    if task_data.get("state") != "done":
        errors.append(f"task state={task_data.get('state')}, expected done")
    verdict = task_data.get("verdict") or {}
    if verdict.get("ok") is not True:
        errors.append("verdict ok is not true")
    if not verdict.get("checks"):
        errors.append("verdict has no checks")
    if task_data.get("plan") or task_data.get("pool") or task_data.get("decision"):
        errors.append("done task did not clear plan/pool/decision")
    return errors


def main(argv):
    if len(argv) < 2:
        return fail("usage: acceptance_lib.py <command> [args]")
    command = argv[1]
    if command == "seed-task":
        if len(argv) != 4:
            return fail("seed-task requires <id> <approval|reply>")
        seed_task(argv[2], argv[3])
        return 0
    if command == "plan-hash-file":
        if len(argv) != 3:
            return fail("plan-hash-file requires <actions.json>")
        with open(argv[2], encoding="utf-8") as handle:
            actions = json.load(handle)
        print(plan_hash(actions))
        return 0
    if command == "check-compose-config":
        errors = check_compose_config(sys.stdin)
        return fail("; ".join(errors)) if errors else 0
    if command == "check-status":
        if len(argv) != 3:
            return fail("check-status requires <expected-state>")
        errors = check_status(sys.stdin, argv[2])
        return fail("; ".join(errors)) if errors else 0
    if command == "check-journal-schema":
        if len(argv) != 3:
            return fail("check-journal-schema requires <journal>")
        try:
            events = parse_journal(argv[2])
        except ValueError as exc:
            return fail(str(exc))
        errors = check_journal_schema(events)
        return fail("; ".join(errors)) if errors else 0
    if command == "check-w1-journal":
        if len(argv) != 4:
            return fail("check-w1-journal requires <journal> <task-id>")
        try:
            events = parse_journal(argv[2])
        except ValueError as exc:
            return fail(str(exc))
        errors = check_w1_journal(events, argv[3])
        return fail("; ".join(errors)) if errors else 0
    if command == "check-plan-snapshot":
        if len(argv) not in (3, 4):
            return fail("check-plan-snapshot requires <task-views.jsonl> [--require-sql]")
        require_sql = len(argv) == 4 and argv[3] == "--require-sql"
        try:
            snapshots = parse_plan_snapshots(argv[2])
        except (OSError, json.JSONDecodeError) as exc:
            return fail(str(exc))
        if not snapshots:
            return fail("plan snapshot file is empty")
        errors = check_plan_snapshots(snapshots, require_sql=require_sql)
        return fail("; ".join(errors)) if errors else 0
    if command == "check-data-journal":
        if len(argv) not in (3, 4):
            return fail("check-data-journal requires <journal> [<task-id>]")
        try:
            events = parse_journal(argv[2])
        except ValueError as exc:
            return fail(str(exc))
        task_id = argv[3] if len(argv) == 4 else None
        errors = check_journal_schema(events) + check_data_journal(events, task_id)
        return fail("; ".join(errors)) if errors else 0
    if command == "check-done-task":
        if len(argv) != 3:
            return fail("check-done-task requires <task.json>")
        with open(argv[2], encoding="utf-8") as handle:
            data = json.load(handle)
        errors = check_done_task(data)
        return fail("; ".join(errors)) if errors else 0
    return fail(f"unknown command {command}")


if __name__ == "__main__":
    sys.exit(main(sys.argv))
