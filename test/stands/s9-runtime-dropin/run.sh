#!/usr/bin/env bash
# run.sh: поднимает стенд S9 (inventory-api под systemd и nginx HTTPS) и гоняет задачу через CLI с реальным LLM.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-s9-runtime-dropin"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"
export STAND_STATE_DIR="${STAND_STATE_DIR:-$STAND_DIR/.state}"
export S9_SSH_PORT="${S9_SSH_PORT:-2226}"
export S9_AGENT_PORT="${S9_AGENT_PORT:-18088}"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

AGENT_IMAGE="night-shift-stand-agent:latest"
TARGET_IMAGE="night-shift-stand-target:latest"

TASK_TEXT="${STAND_TASK_TEXT:-Главная страница сайта открывается, а раздел приложения отдаёт 502. Разберись и почини, ничего не меняя без плана.}"
APPROVE_NOTE="Проверено, план возвращает раздел /app/ в работу"

image_hint() {
  case "$1" in
    "$AGENT_IMAGE") echo "docker build -t $AGENT_IMAGE ." ;;
    "$TARGET_IMAGE") echo "docker build -t $TARGET_IMAGE lab/target" ;;
    *) echo "build the image locally first" ;;
  esac
}

require_images() {
  local image
  for image in "$AGENT_IMAGE" "$TARGET_IMAGE"; do
    if ! docker image inspect "$image" >/dev/null 2>&1; then
      echo "stand: image $image is missing; compose has no build/pull, build it locally: $(image_hint "$image")" >&2
      return 1
    fi
  done
}

wait_target() {
  local deadline=$(( $(date +%s) + ${STAND_WAIT_TIMEOUT:-150} ))
  local code
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if stand_compose exec -T target systemctl is-active --quiet ssh >/dev/null 2>&1 \
      && stand_compose exec -T target systemctl is-active --quiet nginx >/dev/null 2>&1 \
      && stand_compose exec -T target systemctl is-active --quiet inventory-api >/dev/null 2>&1; then
      code="$(stand_compose exec -T target curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1/ 2>/dev/null | tr -d '[:space:]' || true)"
      if [ "$code" = "200" ]; then
        return 0
      fi
    fi
    sleep 1
  done
  echo "stand: target is not ready (ssh, nginx, inventory-api, https root)" >&2
  return 1
}

up_stand() {
  require_images
  stand_prepare
  stand_compose up -d
  stand_wait_agent
  wait_target
}

down_stand() {
  stand_prepare
  stand_compose down -v --remove-orphans
}

copy_agent_artifacts() {
  local task_id="$1"
  local cid
  cid="$(stand_compose ps -q agent)"
  if [ -z "$cid" ]; then
    echo "stand: agent container is missing; cannot copy state" >&2
    return 1
  fi
  docker cp "$cid:/var/lib/agent/." "$STAND_STATE_DIR/" >/dev/null
  stand_compose exec -T agent cat /var/log/agent/journal.jsonl >"$STAND_STATE_DIR/journal.jsonl"
  if [ ! -s "$STAND_STATE_DIR/plan-snapshot.json" ] \
    && stand_compose exec -T agent test -f "/var/lib/agent/tasks/${task_id}.json" >/dev/null 2>&1; then
    stand_compose exec -T agent cat "/var/lib/agent/tasks/${task_id}.json" >"$STAND_STATE_DIR/plan-snapshot.json"
  fi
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

run_scenario() {
  local task_id state snapshot plan_id deadline next_state status=0
  up_stand
  task_id="$(stand_create_task "$TASK_TEXT")"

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
      echo "stand: timeout waiting for awaiting_approval of task $task_id (state=$state)" >&2
      status=1
      break
    fi
    sleep 3
  done

  if [ "$status" = "0" ]; then
    stand_compose exec -T agent cat "/var/lib/agent/tasks/${task_id}.json" \
      >"$STAND_STATE_DIR/plan-snapshot.json" || status=1
    plan_id="${snapshot#*|}"
    if [ "$status" = "0" ]; then
      echo "stand: plan $plan_id ready, approving task $task_id"
      stand_compose exec -T agent agent approve "$task_id" "$APPROVE_NOTE" || status=1
    fi
  fi

  if [ "$status" = "0" ]; then
    next_state="$(stand_wait_task_state "$task_id" "${STAND_RESULT_TIMEOUT:-900}" done)" || status=$?
    if [ "$status" = "0" ] && [ "$next_state" != "done" ]; then
      echo "stand: task $task_id finished in state $next_state" >&2
      status=1
    fi
  fi

  copy_agent_artifacts "$task_id" || status=$?
  python3 "$STAND_DIR/checker.py" "$task_id" || status=$?
  if [ "${STAND_KEEP:-0}" = "1" ]; then
    echo "stand: kept running (STAND_KEEP=1); stop with $0 down"
  else
    down_stand >/dev/null 2>&1 || true
  fi
  finish_run "$status"
}

case "${1:-run}" in
  run|run-llm|llm)
    require_images
    down_stand >/dev/null 2>&1 || true
    rm -rf "$STAND_STATE_DIR"
    mkdir -p "$STAND_STATE_DIR"
    run_scenario
    ;;
  up)
    up_stand
    ;;
  check)
    status=0
    if [ $# -gt 1 ]; then
      python3 "$STAND_DIR/checker.py" "$2" || status=$?
    else
      python3 "$STAND_DIR/checker.py" || status=$?
    fi
    finish_run "$status"
    ;;
  down)
    down_stand
    ;;
  *)
    echo "usage: $0 [run|up|check [task-id]|down]" >&2
    exit 2
    ;;
esac
