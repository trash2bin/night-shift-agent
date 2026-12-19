#!/usr/bin/env python3
# web_driver.py: проводит сценарий W1 только через веб-формы и HTML-карточку задачи.
import os
import re
import sys
import time
import urllib.parse
from http.client import HTTPConnection

TASK_TEXT = (
    "Сайт по HTTPS на localhost не работает: nginx не стартует. "
    "Найди причину в конфигурации и исправь файл конфигурации, затем перезапусти nginx."
)
APPROVE_NOTE = "Проверено в веб-интерфейсе: план исправляет конфигурацию nginx"
CARD_STATE = re.compile(r'<div id="task-card"[^>]*data-state="([^"]+)"')


class WebDriverError(RuntimeError):
    pass


class Web:
    def __init__(self):
        self.host = os.environ.get("STAND_WEB_HOST", "127.0.0.1")
        self.port = int(os.environ.get("STAND_AGENT_PORT", "18087"))

    def request(self, method, path, form=None):
        body = None
        headers = {}
        if form is not None:
            body = urllib.parse.urlencode(form).encode("utf-8")
            headers["Content-Type"] = "application/x-www-form-urlencoded"
        conn = HTTPConnection(self.host, self.port, timeout=30)
        try:
            conn.request(method, path, body=body, headers=headers)
            response = conn.getresponse()
            data = response.read().decode("utf-8", "replace")
            location = response.getheader("Location")
            return response.status, location, data
        finally:
            conn.close()

    def wait_ready(self, timeout):
        deadline = time.time() + timeout
        last = None
        while time.time() < deadline:
            try:
                status, _, _ = self.request("GET", "/")
                if status == 200:
                    return
                last = f"status={status}"
            except OSError as exc:
                last = str(exc)
            time.sleep(1)
        raise WebDriverError(f"web channel did not become ready: {last}")

    def card(self, task_id):
        status, _, body = self.request("GET", f"/ui/tasks/{task_id}")
        if status != 200:
            raise WebDriverError(f"GET card {task_id} returned {status}")
        match = CARD_STATE.search(body)
        if match is None:
            raise WebDriverError("task card has no data-state")
        return match.group(1), body


def wait_state(web, task_id, expected, timeout, label):
    deadline = time.time() + timeout
    while time.time() < deadline:
        state, body = web.card(task_id)
        if state == expected:
            return state, body
        if state == "failed":
            raise WebDriverError(f"task {task_id} failed while waiting for {label}")
        if state == "awaiting_reply":
            raise WebDriverError(f"task {task_id} asks a question while waiting for {label}")
        time.sleep(2)
    raise WebDriverError(f"timeout waiting for task {task_id} {label}")


def wait_done_or_approval(web, task_id, timeout):
    deadline = time.time() + timeout
    while time.time() < deadline:
        state, body = web.card(task_id)
        if state in ("done", "awaiting_approval"):
            return state, body
        if state == "failed":
            raise WebDriverError(f"task {task_id} failed while waiting for web verdict")
        if state == "awaiting_reply":
            raise WebDriverError(f"task {task_id} asks a question while waiting for web verdict")
        time.sleep(2)
    raise WebDriverError(f"timeout waiting for task {task_id} web verdict")


def approve_from_card(web, task_id):
    status, location, body = web.request(
        "POST", f"/ui/tasks/{task_id}/approve", form={"note": APPROVE_NOTE}
    )
    if status != 303 or location != f"/ui/tasks/{task_id}":
        raise WebDriverError(
            f"POST approve returned status={status} location={location} body={body[:200]}"
        )
    print(f"stand: approved task {task_id} via web form", file=sys.stderr)


def main():
    web = Web()
    web.wait_ready(float(os.environ.get("STAND_WAIT_TIMEOUT", "90")))

    status, location, body = web.request("POST", "/ui/tasks", form={"text": TASK_TEXT})
    if status != 303 or location is None or not location.startswith("/ui/tasks/"):
        raise WebDriverError(
            f"POST /ui/tasks returned status={status} location={location} body={body[:200]}"
        )
    task_id = location.removeprefix("/ui/tasks/").strip("/")
    if not task_id:
        raise WebDriverError("web redirect has no task id")
    print(f"stand: task {task_id} created via web form", file=sys.stderr)

    approval_timeout = float(os.environ.get("STAND_APPROVAL_TIMEOUT", "600"))
    result_timeout = float(os.environ.get("STAND_RESULT_TIMEOUT", "600"))
    approvals = 0
    state, card = wait_state(web, task_id, "awaiting_approval", approval_timeout, "awaiting_approval")
    while state == "awaiting_approval":
        if f'action="/ui/tasks/{task_id}/approve"' not in card or 'name="note"' not in card:
            raise WebDriverError("awaiting card has no web approve form")
        if 'class="action-card"' not in card:
            raise WebDriverError("awaiting card has no plan action cards")
        capture_path = os.environ.get("STAND_CAPTURE_PLAN")
        if capture_path:
            status, _, payload = web.request("GET", f"/tasks/{task_id}")
            if status != 200:
                raise WebDriverError(f"GET plan API returned {status}")
            with open(capture_path, "a", encoding="utf-8") as handle:
                handle.write(payload.strip() + "\n")
        approve_from_card(web, task_id)
        approvals += 1
        if approvals > 5:
            raise WebDriverError("too many approval rounds in W1")
        state, card = wait_done_or_approval(web, task_id, result_timeout)
        if state == "awaiting_approval":
            continue
        break

    if state != "done":
        raise WebDriverError(f"task {task_id} ended in {state}")

    problems = []
    if 'class="outcome outcome-success"' not in card:
        problems.append("missing outcome-success block")
    if 'data-ok="true"' not in card:
        problems.append("missing passing verdict marker on card")
    if 'class="verdict"' not in card:
        problems.append("missing verdict card")
    if 'id="verification"' not in card:
        problems.append("missing verification section")
    if problems:
        raise WebDriverError("; ".join(problems))

    print(f"stand: task {task_id} reached done with verdict in web card", file=sys.stderr)
    print(task_id)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:  # noqa: BLE001
        print(f"stand: web driver failed: {exc}", file=sys.stderr)
        sys.exit(1)
