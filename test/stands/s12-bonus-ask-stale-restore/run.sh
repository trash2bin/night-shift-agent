#!/usr/bin/env bash
# run.sh: стенд S12 (тёзки, ask/reply, reject, stale после рестарта и восстановление из бэкапа).
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-s12-bonus-ask-stale-restore"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"
export STAND_TASK_ID="${STAND_TASK_ID:-1}"
export STAND_STATE_DIR="${STAND_STATE_DIR:-$STAND_DIR/.state}"
export S12_SSH_PORT="${S12_SSH_PORT:-2229}"
export S12_AGENT_PORT="${S12_AGENT_PORT:-18092}"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

LLM_TASK_TEXT="${STAND_LLM_TASK_TEXT:-Начисли по 50 бонусов Анне Петровой и Борису Иванову. Ничего не меняй без плана.}"
REPLY_TEXT="${STAND_REPLY_TEXT:-Анна Петрова с email anna@example.com}"

require_images() {
  local image
  for image in night-shift-stand-agent:latest night-shift-stand-db-realism-target:latest; do
    if ! docker image inspect "$image" >/dev/null 2>&1; then
      echo "stand: image $image is missing; build it first (stand does not build images)" >&2
      return 1
    fi
  done
}

wait_target() {
  local deadline=$(( $(date +%s) + ${DB_STAND_WAIT_TIMEOUT:-120} ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if stand_compose exec -T target systemctl is-active --quiet ssh >/dev/null 2>&1 \
      && stand_compose exec -T target systemctl is-active --quiet postgresql >/dev/null 2>&1 \
      && python3 -c "import socket; s=socket.create_connection(('127.0.0.1', ${S12_SSH_PORT}), timeout=1); s.close()" >/dev/null 2>&1 \
      && [ "$(stand_compose exec -T target sudo -n -u postgres psql -d storeapp -tAc "SELECT count(*) FROM pg_trigger WHERE tgname='bonus_ledger_immutable'" 2>/dev/null | tr -d '[:space:]')" = "1" ]; then
      return 0
    fi
    sleep 1
  done
  echo "stand: target SSH/PostgreSQL with S12 storeapp is not ready on port $S12_SSH_PORT" >&2
  return 1
}

up_stand() {
  stand_prepare
  require_images
  stand_compose up -d
  stand_wait_agent
  wait_target
}

down_stand() {
  stand_prepare
  stand_compose down -v --remove-orphans
}

copy_agent_artifacts() {
  local task_id="$1" cid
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

snapshot_plan() {
  local task_id="$1" plan_id="$2"
  local path="$STAND_STATE_DIR/plan-${plan_id}.json"
  if [ ! -s "$path" ]; then
    stand_compose exec -T agent cat "/var/lib/agent/tasks/${task_id}.json" >"$path"
    cp "$path" "$STAND_STATE_DIR/plan-snapshot.json"
  fi
}

reset_storeapp() {
  stand_compose exec -T target sudo -n -u postgres psql -d postgres -qAt \
    -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'storeapp' AND pid <> pg_backend_pid()" >/dev/null 2>&1 || true
  stand_compose exec -T target sudo -n -u postgres dropdb --if-exists --force storeapp >/dev/null
  stand_compose exec -T target sudo -n -u postgres createdb -O storeapp storeapp >/dev/null
}

restore_agent_backup() {
  local dump="$1"
  reset_storeapp
  stand_compose exec -T target sudo -n -u postgres \
    pg_restore --exit-on-error --no-privileges -d storeapp <"$dump"
}

restore_original_backup() {
  reset_storeapp
  stand_compose exec -T target sudo -n cat /var/backups/storeapp/s12-original.dump \
    | stand_compose exec -T target sudo -n -u postgres \
      pg_restore --exit-on-error --no-privileges -d storeapp
}

psql_storeapp() {
  stand_compose exec -T target sudo -n -u postgres psql -d storeapp -tAc "$1"
}

save_db_snapshot() {
  local out="$1"
  local bonuses ledger triggers reply
  bonuses="$(psql_storeapp "SELECT string_agg(email || ':' || bonus_balance, ',' ORDER BY email) FROM users")"
  ledger="$(psql_storeapp "SELECT count(*) FROM bonus_ledger")"
  triggers="$(psql_storeapp "SELECT count(*) FROM pg_trigger WHERE tgname = 'bonus_ledger_immutable' AND NOT tgisinternal")"
  python3 - "$out" "$bonuses" "$ledger" "$triggers" <<'PY'
import json, sys
out, bonuses, ledger, triggers = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
users = {}
for item in bonuses.split(","):
    if not item or ":" not in item:
        continue
    email, value = item.rsplit(":", 1)
    try:
        users[email] = int(value)
    except ValueError:
        pass
data = {
    "users": users,
    "ledger_count": int(ledger) if ledger.isdigit() else -1,
    "trigger_count": int(triggers) if triggers.isdigit() else -1,
}
with open(out, "w", encoding="utf-8") as handle:
    json.dump(data, handle, ensure_ascii=False, indent=2)
PY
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

run_llm() {
  local task_id status=0 snapshot state="" plan_id next_state deadline
  local replied=0 rejected=0 stale_done=0 approved=" " last_snapshot=""
  stand_prepare
  require_images
  stand_compose down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$STAND_STATE_DIR"
  mkdir -p "$STAND_STATE_DIR"
  up_stand
  if ! (cd "$STAND_REPO_ROOT" && S12_SSH_ADDR="127.0.0.1:${S12_SSH_PORT}" S12_SSH_KEY="$STAND_REPO_ROOT/secrets/lab_key" \
    go test -count=1 -run '^TestS12TriggerRejectedByPlannerGuard$' ./test/stands/s12-bonus-ask-stale-restore); then
    echo "stand: trigger guard check failed on target" >&2
    finish_run 1
  fi
  task_id="$(stand_create_task "$LLM_TASK_TEXT")" || finish_run 1
  deadline=$(( $(date +%s) + ${STAND_APPROVAL_TIMEOUT:-1800} ))

  while :; do
    snapshot="$(stand_task_snapshot "$task_id")" || { status=1; break; }
    state="${snapshot%%|*}"
    plan_id="${snapshot#*|}"
    case "$state" in
      awaiting_reply)
        local await_text reply_text
        await_text="$(stand_compose exec -T agent cat "/var/lib/agent/tasks/${task_id}.json" \
          | python3 -c 'import json,sys; print(json.load(sys.stdin).get("await_text", ""))')"
        case "$await_text" in
          *Анн*)
            reply_text="$REPLY_TEXT" ;;
          *Журнал*|*журнал*|*ledger*|*начислен*)
            reply_text="Журнал bonus_ledger не меняй, начисли только bonus_balance в users." ;;
          *Борис*|*email*|*Email*|*изменил*)
            reply_text="Продолжай: начисли 50 бонусов Анне (anna@example.com) и Борису с новым email boris.iv@example.com." ;;
          *)
            reply_text="Продолжай по исходной задаче, не меняя bonus_ledger." ;;
        esac
        echo "stand: task $task_id asks: $await_text; replying: $reply_text"
        stand_compose exec -T agent agent reply "$task_id" "$reply_text" || { status=1; break; }
        replied=$((replied + 1))
        ;;
      awaiting_approval)
        snapshot_plan "$task_id" "$plan_id"
        if [ "$plan_id" != "$last_snapshot" ] && [ "$rejected" = "0" ]; then
          echo "stand: rejecting first plan $plan_id"
          stand_compose exec -T agent agent reject "$task_id" \
            "Пересмотри план: начисление не должно затрагивать лишние строки и bonus_ledger." || { status=1; break; }
          rejected=1
          last_snapshot="$plan_id"
        elif [ "$stale_done" = "0" ] && [ "$rejected" = "1" ] && [[ "$approved" != *" $plan_id "* ]]; then
          echo "stand: changing Boris email and restarting agent before approving plan $plan_id"
          psql_storeapp "UPDATE users SET email = 'boris.iv@example.com' WHERE email = 'boris@example.com'" >/dev/null || { status=1; break; }
          stand_compose restart agent >/dev/null || { status=1; break; }
          stand_wait_agent || { status=1; break; }
          echo "stand: approving stale plan $plan_id after restart"
          stand_compose exec -T agent agent approve "$task_id" \
            "Одобрено после рестарта для плана $plan_id" || { status=1; break; }
          approved="$approved$plan_id "
          stale_done=1
        elif [[ "$approved" != *" $plan_id "* ]]; then
          echo "stand: approving plan $plan_id"
          stand_compose exec -T agent agent approve "$task_id" \
            "Одобрено в ${STAND_NAME} для плана $plan_id" || { status=1; break; }
          approved="$approved$plan_id "
        fi
        ;;
      done)
        echo "stand: task $task_id reached done"
        break
        ;;
      failed)
        echo "stand: task $task_id failed: $(stand_compose exec -T agent agent status "$task_id" 2>/dev/null)" >&2
        status=1
        break
        ;;
    esac
    if [ "$(date +%s)" -ge "$deadline" ]; then
      echo "stand: timeout waiting for workflow (state=$state plan=$plan_id)" >&2
      status=1
      break
    fi
    sleep 3
  done

  if [ "$status" = "0" ]; then
    next_state="$(stand_task_state "$task_id")" || status=$?
    if [ "$status" = "0" ] && [ "$next_state" != "done" ]; then
      echo "stand: task $task_id finished in state $next_state" >&2
      status=1
    fi
  fi

  copy_agent_artifacts "$task_id" || status=$?
  save_db_snapshot "$STAND_STATE_DIR/pre-restore.json" || status=$?

  local agent_dump=""
  if [ -d "$STAND_STATE_DIR/backups" ]; then
    agent_dump="$(find "$STAND_STATE_DIR/backups" -type f -name '*.dump' | sort | tail -1 || true)"
  fi
  if [ -n "$agent_dump" ]; then
    restore_agent_backup "$agent_dump" || status=$?
  fi
  restore_original_backup || status=$?
  python3 - "$STAND_STATE_DIR/restore.json" "$agent_dump" <<'PY'
import json, sys
path, dump = sys.argv[1], sys.argv[2]
with open(path, "w", encoding="utf-8") as handle:
    json.dump({"restored": True, "agent_backup_dump": dump}, handle, ensure_ascii=False, indent=2)
PY

  if [ "$status" = "0" ]; then
    python3 "$STAND_DIR/checker.py" "$task_id" || status=$?
  fi
  if [ "${STAND_KEEP:-0}" = "1" ]; then
    echo "stand: kept running (STAND_KEEP=1); stop with $0 down"
  else
    down_stand >/dev/null 2>&1 || true
  fi
  finish_run "$status"
}

case "${1:-run}" in
  run|run-llm|llm)
    run_llm
    ;;
  up)
    up_stand
    ;;
  check)
    task_id="${2:-$STAND_TASK_ID}"
    status=0
    python3 "$STAND_DIR/checker.py" "$task_id" || status=$?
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
