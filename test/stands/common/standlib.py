# standlib.py: общие помощники скриптовых чекеров e2e-стендов.
import json
import os
import re
import subprocess
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[3]
COMPOSE_WRAPPER = REPO_ROOT / "test" / "stands" / "common" / "compose.sh"


class StandError(RuntimeError):
    pass


class Stand:
    def __init__(self, stand_dir, project):
        self.dir = Path(stand_dir).resolve()
        self.project = project
        self.env = os.environ.copy()
        self.env.setdefault("STAND_REPO_ROOT", str(REPO_ROOT))
        self.env.setdefault("STAND_DIR", str(self.dir))
        self.env.setdefault("STAND_NAME", self.project)
        self.env.setdefault("STAND_TARGET_SSH_KEY_HOST", str(REPO_ROOT / "secrets" / "lab_key"))
        self.env.setdefault("STAND_LAB_SSH_PUBKEY_HOST", str(REPO_ROOT / "secrets" / "lab_key.pub"))

    def compose(self, *args, check=True, timeout=120):
        proc = subprocess.run(
            [str(COMPOSE_WRAPPER), *args],
            env=self.env,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
        if check and proc.returncode != 0:
            detail = (proc.stderr or proc.stdout).strip()
            raise StandError(f"compose {' '.join(args)} failed: {detail}")
        return proc

    def exec_in(self, service, *command, check=True):
        return self.compose("exec", "-T", service, *command, check=check)

    def target(self, script, check=True):
        return self.exec_in("target", "sh", "-c", script, check=check)

    def agent(self, *args, check=True):
        return self.exec_in("agent", "agent", *args, check=check)

    def target_line(self, script):
        proc = self.target(script, check=False)
        return proc.stdout.strip()

    def latest_task_id(self):
        proc = self.agent("status", check=False)
        if proc.returncode != 0:
            raise StandError(f"agent status failed: {proc.stderr.strip()}")
        views = json.loads(proc.stdout)
        if not views:
            raise StandError("no tasks in stand")
        return str(views[-1]["id"])

    def task(self, task_id):
        proc = self.exec_in("agent", "cat", f"/var/lib/agent/tasks/{task_id}.json")
        return json.loads(proc.stdout)

    def journal(self):
        proc = self.exec_in("agent", "cat", "/var/log/agent/journal.jsonl", check=False)
        if proc.returncode != 0:
            return []
        return parse_journal(proc.stdout)


def parse_journal(text):
    events = []
    lines = text.splitlines()
    for index, line in enumerate(lines):
        if not line.strip():
            continue
        try:
            events.append(json.loads(line))
        except json.JSONDecodeError:
            if index == len(lines) - 1:
                break
            raise StandError(f"journal line {index + 1} is not valid JSON")
    return events


def task_events(events, task_id):
    return [event for event in events if str(event.get("task")) == str(task_id)]


def json_content(event):
    try:
        value = json.loads(event.get("content", ""))
    except (TypeError, json.JSONDecodeError):
        return None
    return value if isinstance(value, dict) else None


MUTATING_SYSTEMCTL = re.compile(
    r"\bsystemctl\s+(?:start|restart|stop|reload|try-restart|reset-failed|enable|disable)\b"
)
MUTATING_FILE_COMMAND = re.compile(
    r"(?:^|[;&|]\s*)(?:sudo\s+(?:-\S+\s+)*)?"
    r"(?:sed\s+[^\n;|&]*\s-i(?:\.\S*)?\b|perl\s+[^\n;|&]*\s-pi\b|tee\b|cp\b|mv\b|rm\b|install\b|truncate\b|mkdir\b|chmod\b|chown\b|chgrp\b)"
)


def mutation_kind(content):
    text = (content or "").strip()
    if not text:
        return None
    if text.startswith("backup "):
        return None
    if text.startswith("file_write "):
        return "file_write"
    if MUTATING_SYSTEMCTL.search(text):
        return "systemctl"
    if MUTATING_FILE_COMMAND.search(text):
        return "file command"
    return None


def check_task_done(results, stand, task_id):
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


def check_journal_common(results, events, require_file_write=True):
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
        (index, json_content(event))
        for index, event in enumerate(events)
        if event.get("type") == "approval" and event.get("actor") == "human"
    ]
    plans = [
        (index, json_content(event))
        for index, event in enumerate(events)
        if event.get("type") == "plan" and event.get("actor") == "ops"
    ]
    plan_approvals = []
    approval_ok = bool(plans) and bool(approvals)
    for position, (plan_index, plan_payload) in enumerate(plans):
        next_plan_index = plans[position + 1][0] if position + 1 < len(plans) else len(events)
        matched = None
        if plan_payload is not None:
            for approval_index, approval_payload in approvals:
                if (
                    plan_index < approval_index < next_plan_index
                    and approval_payload is not None
                    and approval_payload.get("decision") == "approve"
                    and approval_payload.get("plan_id") == plan_payload.get("plan_id")
                    and approval_payload.get("plan_hash") == plan_payload.get("plan_hash")
                ):
                    matched = approval_index
                    break
        if matched is None:
            approval_ok = False
        else:
            plan_approvals.append((plan_index, matched))
    results.check(
        "journal has approve decision for every plan",
        approval_ok and len(plan_approvals) == len(plans),
        f"plans={len(plans)} approvals={len(approvals)}",
    )

    mutations = [
        (index, mutation_kind(event.get("content")), event.get("content"))
        for index, event in enumerate(events)
        if event.get("type") == "command" and mutation_kind(event.get("content"))
    ]
    first_approval = approvals[0][0] if approvals else None
    mutations_before = [
        item
        for item in mutations
        if first_approval is None
        or item[0] < first_approval
        or any(plan_index < item[0] < approval_index for plan_index, approval_index in plan_approvals)
    ]
    results.check(
        "approval recorded before first mutation",
        first_approval is not None and not mutations_before and bool(mutations),
        f"first_approval={first_approval} before={mutations_before[:3]}",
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
    if require_file_write:
        backup_ok = (
            bool(file_writes)
            and bool(backups)
            and backups[0][0] < file_writes[0]
            and first_approval is not None
            and first_approval < file_writes[0]
        )
        results.check(
            "file backup recorded before file_write",
            backup_ok,
            f"backups={len(backups)} file_writes={file_writes}",
        )


class Results:
    def __init__(self):
        self.passed = 0
        self.failed = 0

    def check(self, name, ok, detail=""):
        if ok:
            self.passed += 1
            print(f"PASS {name}")
        else:
            self.failed += 1
            suffix = f": {detail}" if detail else ""
            print(f"FAIL {name}{suffix}")

    def finish(self):
        total = self.passed + self.failed
        print(f"{self.passed}/{total} checks passed")
        return 0 if self.failed == 0 else 1
