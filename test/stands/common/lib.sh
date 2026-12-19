# lib.sh: общие функции e2e-стендов: compose, ключ, ожидание готовности и CLI-сценарий.
stand_compose() {
  "$STAND_REPO_ROOT/test/stands/common/compose.sh" "$@"
}

stand_prepare() {
  export STAND_TARGET_SSH_KEY_HOST="${STAND_TARGET_SSH_KEY_HOST:-$STAND_REPO_ROOT/secrets/lab_key}"
  export STAND_LAB_SSH_PUBKEY_HOST="${STAND_LAB_SSH_PUBKEY_HOST:-$STAND_REPO_ROOT/secrets/lab_key.pub}"
  bash "$STAND_REPO_ROOT/scripts/lab-key.sh" >/dev/null
}

stand_up() {
  local args=(up -d)
  if [ "${STAND_FORCE_BUILD:-0}" = "1" ]; then
    args+=(--build)
  elif ! docker image inspect night-shift-stand-agent:latest >/dev/null 2>&1 \
    || ! docker image inspect night-shift-stand-target:latest >/dev/null 2>&1; then
    args+=(--build)
  fi
  stand_compose "${args[@]}"
}

stand_wait_agent() {
  local deadline=$(( $(date +%s) + ${STAND_WAIT_TIMEOUT:-90} ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if stand_compose exec -T agent agent status >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "stand: agent did not become ready" >&2
  return 1
}

stand_wait_target_services() {
  local svc deadline=$(( $(date +%s) + ${STAND_WAIT_TIMEOUT:-120} ))
  for svc in "$@"; do
    while [ "$(date +%s)" -lt "$deadline" ]; do
      if stand_compose exec -T target systemctl is-active --quiet "$svc" >/dev/null 2>&1; then
        break
      fi
      sleep 1
    done
    if ! stand_compose exec -T target systemctl is-active --quiet "$svc" >/dev/null 2>&1; then
      echo "stand: target service $svc is not active" >&2
      return 1
    fi
  done
}

stand_task_state() {
  local task_id="$1"
  stand_compose exec -T agent agent status "$task_id" | python3 -c '
import json
import sys

data = json.load(sys.stdin)
print(data[0].get("state", "") if data else "")
'
}

stand_task_snapshot() {
  local task_id="$1"
  stand_compose exec -T agent agent status "$task_id" | python3 -c '
import json
import sys

data = json.load(sys.stdin)
row = data[0] if data else {}
print(str(row.get("state", "")) + "|" + str(row.get("plan_id", "")))
'
}

stand_bring_up() {
  local target_services="$1"
  stand_prepare
  stand_compose down -v --remove-orphans >/dev/null 2>&1 || true
  stand_up
  stand_wait_agent
  # shellcheck disable=SC2086
  stand_wait_target_services $target_services
}

stand_create_task() {
  local task_text="$1"
  local task_id
  task_id="$(stand_compose exec -T agent agent ask "$task_text" | tr -d '\r\n')"
  if [ -z "$task_id" ]; then
    echo "stand: agent ask returned an empty task id" >&2
    return 1
  fi
  echo "stand: task $task_id created" >&2
  printf '%s\n' "$task_id"
}

stand_wait_next_step() {
  local task_id="$1"
  local timeout="$2"
  local old_plan="$3"
  local deadline=$(( $(date +%s) + timeout ))
  local snapshot state plan_id
  while :; do
    snapshot="$(stand_task_snapshot "$task_id")"
    state="${snapshot%%|*}"
    plan_id="${snapshot#*|}"
    case "$state" in
      done|failed|awaiting_reply)
        printf '%s\n' "$state"
        return 0
        ;;
      awaiting_approval)
        if [ -n "$plan_id" ] && [ "$plan_id" != "$old_plan" ]; then
          printf '%s\n' "$state"
          return 0
        fi
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "stand: timeout waiting for next step of task $task_id (state=$state)" >&2
      return 1
    fi
    sleep 2
  done
}

stand_wait_task_state() {
  local task_id="$1"
  local timeout="$2"
  shift 2
  local deadline=$(( $(date +%s) + timeout ))
  local state
  state="$(stand_task_state "$task_id")"
  while :; do
    local expected
    for expected in "$@"; do
      if [ "$state" = "$expected" ]; then
        printf '%s\n' "$state"
        return 0
      fi
    done
    if [ "$state" = "failed" ] || [ "$state" = "awaiting_reply" ]; then
      printf '%s\n' "$state"
      return 0
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "stand: timeout waiting for task $task_id (state=$state)" >&2
      return 1
    fi
    sleep 3
    state="$(stand_task_state "$task_id")"
  done
}

stand_run_cli_scenario() {
  local task_text="$1"
  local checker="$2"
  local target_services="$3"
  local approve_note="$4"
  stand_bring_up "$target_services"

  local task_id
  task_id="$(stand_create_task "$task_text")"

  local deadline=$(( $(date +%s) + ${STAND_APPROVAL_TIMEOUT:-600} ))
  local approved_plan=""
  local snapshot state plan_id
  while :; do
    snapshot="$(stand_task_snapshot "$task_id")"
    state="${snapshot%%|*}"
    plan_id="${snapshot#*|}"
    case "$state" in
      awaiting_approval)
        if [ "$plan_id" != "$approved_plan" ]; then
          echo "stand: plan $plan_id ready, approving task $task_id"
          stand_compose exec -T agent agent approve "$task_id" "$approve_note"
          approved_plan="$plan_id"
          deadline=$(( $(date +%s) + ${STAND_RESULT_TIMEOUT:-600} ))
        fi
        ;;
      done|failed)
        break
        ;;
      awaiting_reply)
        echo "stand: task $task_id is awaiting reply, expected a plan" >&2
        python3 "$checker" "$task_id" || true
        return 1
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "stand: timeout waiting for task $task_id (state=$state)" >&2
      return 1
    fi
    sleep 3
  done
  echo "stand: task $task_id finished in state $state"
  python3 "$checker" "$task_id"
}
