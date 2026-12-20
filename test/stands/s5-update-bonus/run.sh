#!/usr/bin/env bash
# run.sh: поднимает target S5 (образ db-realism) и запускает Go-драйвер и чекер без LLM; run-llm — реальный агент с LLM.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-s5-update-bonus"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"
export STAND_TASK_ID="${STAND_TASK_ID:-1}"
export STAND_STATE_DIR="${STAND_STATE_DIR:-$STAND_DIR/.state}"
export S5_SSH_PORT="${S5_SSH_PORT:-2225}"
export S5_HOST="${S5_HOST:-s5-target}"
export S5_SSH_ADDR="${S5_SSH_ADDR:-127.0.0.1:${S5_SSH_PORT}}"
export S5_SSH_USER="${S5_SSH_USER:-ops}"
export S5_SSH_KEY="${S5_SSH_KEY:-$STAND_REPO_ROOT/secrets/lab_key}"

export DB_STAND_SSH_ADDR="$S5_SSH_ADDR"
export DB_STAND_HOST="$S5_HOST"
export DB_STAND_SSH_USER="$S5_SSH_USER"
export DB_STAND_SSH_KEY="$S5_SSH_KEY"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

wait_target() {
  local deadline=$(( $(date +%s) + ${DB_STAND_WAIT_TIMEOUT:-120} ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if stand_compose exec -T target systemctl is-active --quiet ssh >/dev/null 2>&1 \
      && stand_compose exec -T target systemctl is-active --quiet postgresql >/dev/null 2>&1 \
      && python3 -c "import socket; s=socket.create_connection(('127.0.0.1', ${S5_SSH_PORT}), timeout=1); s.close()" >/dev/null 2>&1 \
      && [ "$(stand_compose exec -T target sudo -n -u postgres psql -d storeapp -tAc 'SELECT 1' 2>/dev/null | tr -d '[:space:]')" = "1" ]; then
      return 0
    fi
    sleep 1
  done
  echo "stand: target SSH/PostgreSQL is not ready on port $S5_SSH_PORT" >&2
  return 1
}

up_target() {
  stand_prepare
  if ! docker image inspect night-shift-stand-db-realism-target:latest >/dev/null 2>&1; then
    echo "stand: image night-shift-stand-db-realism-target:latest is missing; build test/stands/db-realism first" >&2
    return 1
  fi
  stand_compose up -d target
  wait_target
}

down_target() {
  stand_prepare
  stand_compose down -v --remove-orphans
}

run_driver() {
  cd "$STAND_REPO_ROOT"
  go test -tags dbdatastand -count=1 -v -run '^TestDBDataStand$' ./test/stands/s5-update-bonus
}

acceptance_check() {
  local name="$1"
  shift
  if "$@"; then
    echo "PASS: $name"
  else
    echo "FAIL: $name"
    return 1
  fi
}

acceptance_checks() {
  local task_id="$1"
  local mode="${2:-state}"
  local lib="$STAND_REPO_ROOT/scripts/acceptance_lib.py"
  local plan="$STAND_STATE_DIR/plan-snapshot.json"
  local journal="$STAND_STATE_DIR/journal.jsonl"
  local task="$STAND_STATE_DIR/tasks/${task_id}.json"
  if [ "$mode" = "capture" ]; then
    plan="${STAND_CAPTURE_PLAN:-$plan}"
    journal="${STAND_CAPTURE_JOURNAL:-$journal}"
    task="${STAND_CAPTURE_TASK:-$task}"
  fi
  local status=0
  if [ ! -s "$plan" ]; then
    echo "FAIL: plan snapshot is missing: $plan"
    status=1
  else
    acceptance_check "plan snapshot passes check-plan-snapshot" \
      python3 "$lib" check-plan-snapshot "$plan" --require-sql || status=1
  fi
  if [ ! -s "$journal" ]; then
    echo "FAIL: journal is missing: $journal"
    status=1
  else
    acceptance_check "journal passes check-data-journal" \
      python3 "$lib" check-data-journal "$journal" "$task_id" || status=1
  fi
  if [ ! -s "$task" ]; then
    echo "FAIL: done task is missing: $task"
    status=1
  else
    acceptance_check "done task passes check-done-task" \
      python3 "$lib" check-done-task "$task" || status=1
  fi
  return "$status"
}

LLM_TASK_TEXT="${STAND_LLM_TASK_TEXT:-Начисли по 100 бонусов anna@example.com и boris@example.com в базе storeapp: измени только поле bonus_balance в таблице users, таблицу bonus_ledger не меняй}"

copy_agent_artifacts() {
  local task_id="$1"
  local cid
  cid="$(stand_compose ps -q agent)"
  if [ -z "$cid" ]; then
    echo "stand: agent container is missing; cannot copy state" >&2
    return 1
  fi
  docker cp "$cid:/var/lib/agent/." "$STAND_STATE_DIR/"
  stand_compose exec -T agent cat /var/log/agent/journal.jsonl >"$STAND_STATE_DIR/journal.jsonl"
  if [ ! -s "$STAND_STATE_DIR/plan-snapshot.json" ] \
    && stand_compose exec -T agent test -f "/var/lib/agent/tasks/${task_id}.json" >/dev/null 2>&1; then
    stand_compose exec -T agent cat "/var/lib/agent/tasks/${task_id}.json" >"$STAND_STATE_DIR/plan-snapshot.json"
  fi
}

run_llm() {
  local task_id status=0 snapshot state next_state deadline
  stand_prepare
  stand_compose down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$STAND_STATE_DIR"
  mkdir -p "$STAND_STATE_DIR"
  stand_up
  stand_wait_agent
  wait_target
  task_id="$(stand_create_task "$LLM_TASK_TEXT")"

  deadline=$(( $(date +%s) + ${STAND_APPROVAL_TIMEOUT:-600} ))
  while :; do
    snapshot="$(stand_task_snapshot "$task_id")"
    state="${snapshot%%|*}"
    case "$state" in
      awaiting_approval) break ;;
      done|failed|awaiting_reply)
        echo "stand: task $task_id reached $state before approval" >&2
        status=1
        break
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "stand: timeout waiting for awaiting_approval (state=$state)" >&2
      status=1
      break
    fi
    sleep 3
  done

  if [ "$state" = "awaiting_approval" ]; then
    stand_compose exec -T agent cat "/var/lib/agent/tasks/${task_id}.json" >"$STAND_STATE_DIR/plan-snapshot.json" || status=1
    if [ "$status" = "0" ]; then
      stand_compose exec -T agent agent approve "$task_id" "approved in ${STAND_NAME} stand (LLM)" || status=1
    fi
  fi

  if [ "$status" = "0" ]; then
    next_state="$(stand_wait_task_state "$task_id" "${STAND_RESULT_TIMEOUT:-600}" done)" || status=$?
    if [ "$status" = "0" ] && [ "$next_state" != "done" ]; then
      echo "stand: task $task_id finished in state $next_state" >&2
      status=1
    fi
  fi

  copy_agent_artifacts "$task_id" || status=$?
  python3 "$STAND_DIR/checker.py" "$task_id" || status=$?
  if [ "$status" = "0" ]; then
    acceptance_checks "$task_id" state || status=$?
  fi
  if [ "${STAND_KEEP:-0}" = "1" ]; then
    echo "stand: kept running (STAND_KEEP=1); stop with $0 down"
  else
    down_target >/dev/null 2>&1 || true
  fi
  finish_run "$status"
}

finish_run() {
  local status="$1"
  if [ "$status" = "0" ]; then
    echo "PASS: $STAND_NAME"
    exit 0
  fi
  echo "FAIL: $STAND_NAME"
  exit 1
}

case "${1:-run}" in
  run)
    if [ "${STAND_LLM:-0}" = "1" ]; then
      run_llm
    fi
    down_target >/dev/null 2>&1 || true
    rm -rf "$STAND_STATE_DIR"
    mkdir -p "$STAND_STATE_DIR"
    up_target
    status=0
    run_driver || status=$?
    if [ "$status" = "0" ]; then
      python3 "$STAND_DIR/checker.py" "$STAND_TASK_ID" || status=$?
    else
      echo "stand: driver failed; skipping checker" >&2
    fi
    if [ "$status" = "0" ]; then
      acceptance_checks "$STAND_TASK_ID" capture || status=$?
    fi
    if [ "${STAND_KEEP:-0}" = "1" ]; then
      echo "stand: kept running (STAND_KEEP=1); stop with $0 down"
    else
      down_target >/dev/null 2>&1 || true
    fi
    finish_run "$status"
    ;;
  run-llm|llm)
    run_llm
    ;;
  up)
    up_target
    ;;
  check)
    task_id="${2:-$STAND_TASK_ID}"
    status=0
    python3 "$STAND_DIR/checker.py" "$task_id" || status=$?
    if [ "$status" = "0" ]; then
      acceptance_checks "$task_id" state || status=$?
    fi
    finish_run "$status"
    ;;
  down)
    down_target
    ;;
  *)
    echo "usage: $0 [run|run-llm|up|check [task-id]|down]" >&2
    exit 2
    ;;
esac
