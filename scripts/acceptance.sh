#!/usr/bin/env bash
# acceptance.sh: приёмка репозитория по 13 критериям design.md с наблюдаемыми проверками.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/night-shift-acceptance.XXXXXX")"
LIB="$ROOT/scripts/acceptance_lib.py"
PROJECT="${ACCEPTANCE_PROJECT:-night-shift-acceptance}"
PORT="${ACCEPTANCE_WEB_HOST_PORT:-18090}"
export AGENT_WEB_HOST_PORT="$PORT"

if docker compose version >/dev/null 2>&1; then
  DC=(docker compose)
else
  DC=(docker-compose)
fi
COMPOSE_ENV=()
if [ -f "$ROOT/.env" ]; then
  COMPOSE_ENV=(--env-file "$ROOT/.env")
fi

compose_root() {
  "${DC[@]}" "${COMPOSE_ENV[@]}" -p "$PROJECT" -f "$ROOT/docker-compose.yaml" "$@"
}
compose_lab() {
  "${DC[@]}" "${COMPOSE_ENV[@]}" -p "$PROJECT" --profile lab -f "$ROOT/docker-compose.yaml" "$@"
}
w1_compose() {
  env \
    STAND_DIR="$ROOT/test/stands/w1-web-channel" \
    STAND_NAME="night-shift-stand-w1" \
    STAND_REPO_ROOT="$ROOT" \
    STAND_TARGET_SSH_KEY_HOST="$ROOT/secrets/lab_key" \
    STAND_LAB_SSH_PUBKEY_HOST="$ROOT/secrets/lab_key.pub" \
    "$ROOT/test/stands/common/compose.sh" "$@"
}

cleanup() {
  if [ "${ACCEPTANCE_KEEP:-0}" = "1" ]; then
    return
  fi
  compose_root --profile lab down -v --remove-orphans >/dev/null 2>&1 || true
  "$ROOT/test/stands/w1-web-channel/run.sh" down >/dev/null 2>&1 || true
  "$ROOT/test/component/run.sh" down >/dev/null 2>&1 || true
}
trap cleanup EXIT

FAILED=()
report() {
  local num="$1" name="$2" ok="$3" detail="${4:-}"
  if [ "$ok" = "0" ]; then
    printf 'PASS  %2s. %s\n' "$num" "$name"
  else
    printf 'FAIL  %2s. %s: %s\n' "$num" "$name" "${detail:-see checks}"
    FAILED+=("$num. $name")
  fi
}

tail_reason() {
  tr '\n' ' ' < "$1" 2>/dev/null | tail -c 260
}

step() {
  printf '==> [%s] %s\n' "$(date -u +%H:%M:%S)" "$*"
}

step "preparing acceptance evidence in $TMP"
[ -f "$ROOT/.env" ] && ENV_OK=0 || ENV_OK=1
bash "$ROOT/scripts/lab-key.sh" >/dev/null 2>&1
KEY_RC=$?
NET_OK=0
if ! docker network inspect target_net >/dev/null 2>&1; then
  docker network create target_net >/dev/null 2>"$TMP/network.err" || NET_OK=1
fi

step "compose up agent"
compose_root down -v --remove-orphans >/dev/null 2>&1 || true
compose_root up -d --build agent >"$TMP/up.log" 2>&1
UP_RC=$?
STATUS_OUT=""
STATUS_RC=1
if [ "$UP_RC" = "0" ]; then
  for _ in $(seq 1 60); do
    if STATUS_OUT="$(compose_root exec -T agent status 2>>"$TMP/status.err")"; then
      STATUS_RC=0
      break
    fi
    sleep 1
  done
fi

step "compose config and profile checks"
# 12.5: config, profile lab and external network error.
compose_lab config --format json >"$TMP/config.json" 2>"$TMP/config.err"
CONFIG_RC=$?
CONFIG_CHECK_RC=1
if [ "$CONFIG_RC" = "0" ]; then
  python3 "$LIB" check-compose-config <"$TMP/config.json" >"$TMP/config-check.log" 2>&1
  CONFIG_CHECK_RC=$?
fi
compose_root config --services >"$TMP/services.txt" 2>/dev/null
SERVICES_RC=$?
compose_lab config --services >"$TMP/services-lab.txt" 2>/dev/null
SERVICES_LAB_RC=$?
PROFILE_OK=0
if [ "$SERVICES_RC" != "0" ] || [ "$SERVICES_LAB_RC" != "0" ] \
  || [ "$(tr -d '[:space:]' <"$TMP/services.txt")" != "agent" ] \
  || ! grep -qx "agent" "$TMP/services-lab.txt" || ! grep -qx "target" "$TMP/services-lab.txt"; then
  PROFILE_OK=1
fi
cat >"$TMP/missing-net.yaml" <<EOF
services:
  agent:
    image: ${PROJECT}-agent:latest
networks:
  target_net:
    name: night-shift-acceptance-missing-net
    external: true
EOF
NETCHECK_PROJECT="${PROJECT}-netcheck"
"${DC[@]}" "${COMPOSE_ENV[@]}" -p "$NETCHECK_PROJECT" -f "$ROOT/docker-compose.yaml" \
  -f "$TMP/missing-net.yaml" up -d --no-deps agent >"$TMP/missing-net.log" 2>&1
MISSING_NET_RC=$?
if [ "$MISSING_NET_RC" = "0" ]; then
  "${DC[@]}" "${COMPOSE_ENV[@]}" -p "$NETCHECK_PROJECT" -f "$ROOT/docker-compose.yaml" \
    -f "$TMP/missing-net.yaml" down -v --remove-orphans >/dev/null 2>&1 || true
fi
MISSING_NET_OK=1
if [ "$MISSING_NET_RC" != "0" ] && grep -qi "network" "$TMP/missing-net.log" \
  && grep -Eqi "not be found|not found|could not be found" "$TMP/missing-net.log"; then
  MISSING_NET_OK=0
fi
IMAGE_ID="$(compose_root images -q agent 2>/dev/null | head -n 1)"
ENTRYPOINT_OK=1
if [ -n "$IMAGE_ID" ]; then
  EP="$(docker image inspect --format '{{json .Config.Entrypoint}}' "$IMAGE_ID" 2>/dev/null || true)"
  CMD="$(docker image inspect --format '{{json .Config.Cmd}}' "$IMAGE_ID" 2>/dev/null || true)"
  if printf '%s' "$EP" | grep -q '/usr/local/bin/agent' && printf '%s' "$CMD" | grep -q '"serve"'; then
    ENTRYPOINT_OK=0
  fi
fi
DIRECT_COMMANDS_OK=1
if [ "$UP_RC" = "0" ] && compose_root exec -T agent sh -c \
  'for command in ask status approve reject reply watch; do command -v "$command" >/dev/null || exit 1; done' >/dev/null 2>&1; then
  DIRECT_COMMANDS_OK=0
fi

step "CLI and seeded decision operations"
# 12.2a + 2: CLI ask/status and seeded decision operations.
ASK_RC=1
ASK_ID=""
ASK_ELAPSED="99"
ASK_STATUS_OUT=""
if [ "$STATUS_RC" = "0" ] && [ "$STATUS_OUT" = "[]" ]; then
  ASK_START="$(python3 -c 'import time; print(time.time())')"
  ASK_ID="$(compose_root exec -T agent ask "acceptance CLI probe" 2>"$TMP/ask.err")"
  ASK_RC=$?
  ASK_END="$(python3 -c 'import time; print(time.time())')"
  ASK_ELAPSED="$(python3 -c "print(round(float('$ASK_END') - float('$ASK_START'), 3))")"
  if [ "$ASK_RC" = "0" ]; then
    ASK_STATUS_OUT="$(compose_root exec -T agent status "$ASK_ID" 2>>"$TMP/status.err")"
  fi
fi
compose_root exec -T agent mkdir -p /var/lib/agent/tasks >/dev/null 2>&1
seed_task() {
  local id="$1" kind="$2"
  python3 "$LIB" seed-task "$id" "$kind" | compose_root exec -T agent sh -c "cat > /var/lib/agent/tasks/$id.json"
}
SEED_OK=0
seed_task 101 approval || SEED_OK=1
seed_task 102 approval || SEED_OK=1
seed_task 103 reply || SEED_OK=1
seed_task 104 approval || SEED_OK=1
STATUS_DET_OK=1
STATUS_A=""
STATUS_B=""
if [ "$SEED_OK" = "0" ]; then
  STATUS_A="$(compose_root exec -T agent status 101 2>"$TMP/status.err")"
  STATUS_B="$(compose_root exec -T agent status 101 2>>"$TMP/status.err")"
  if [ "$STATUS_A" = "$STATUS_B" ] && printf '%s' "$STATUS_A" | python3 "$LIB" check-status awaiting_approval; then
    STATUS_DET_OK=0
  fi
fi
APPROVE_OK=1
if [ "$SEED_OK" = "0" ] && compose_root exec -T agent approve 101 "acceptance note" >/dev/null 2>"$TMP/approve.err" \
  && compose_root exec -T agent status 101 | python3 "$LIB" check-status investigating >/dev/null 2>&1; then
  APPROVE_OK=0
fi
REJECT_OK=1
if [ "$SEED_OK" = "0" ] && compose_root exec -T agent reject 102 "acceptance reject" >/dev/null 2>"$TMP/reject.err" \
  && compose_root exec -T agent status 102 | python3 "$LIB" check-status investigating >/dev/null 2>&1; then
  REJECT_OK=0
fi
REPLY_OK=1
if [ "$SEED_OK" = "0" ] && compose_root exec -T agent reply 103 "acceptance reply" >/dev/null 2>"$TMP/reply.err" \
  && compose_root exec -T agent status 103 | python3 "$LIB" check-status investigating >/dev/null 2>&1; then
  REPLY_OK=0
fi

step "restart agent in awaiting_approval"
# 9: restart the real agent container while task 104 awaits approval.
RESTART_OK=1
if [ "$SEED_OK" = "0" ]; then
  compose_root restart agent >"$TMP/restart.log" 2>&1
  RESTART_CMD_RC=$?
  if [ "$RESTART_CMD_RC" = "0" ]; then
    RESTART_STATUS=""
    for _ in $(seq 1 60); do
      if RESTART_STATUS="$(compose_root exec -T agent status 104 2>/dev/null)" \
        && printf '%s' "$RESTART_STATUS" | python3 "$LIB" check-status awaiting_approval >/dev/null 2>&1; then
        break
      fi
      sleep 1
    done
    if printf '%s' "$RESTART_STATUS" | python3 "$LIB" check-status awaiting_approval >/dev/null 2>&1 \
      && compose_root exec -T agent approve 104 "approved after restart" >/dev/null 2>"$TMP/restart-approve.err" \
      && compose_root exec -T agent status 104 | python3 "$LIB" check-status investigating >/dev/null 2>&1; then
      RESTART_OK=0
    fi
  fi
fi

step "lab target checks"
# 10: lab server requirements on a fresh target container.
compose_lab up -d target >"$TMP/target-up.log" 2>&1
TARGET_UP_RC=$?
LAB_CHECK_RC=1
if [ "$TARGET_UP_RC" = "0" ]; then
  for _ in $(seq 1 90); do
    if compose_lab exec -T target sh -c 'systemctl is-active --quiet nginx && systemctl is-active --quiet lab-app && systemctl is-active --quiet ssh' >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  LAB_SCRIPT='
set -eu
. /etc/os-release
[ "$ID" = "ubuntu" ]
systemctl is-active --quiet ssh || systemctl is-active --quiet sshd
pgrep -x sshd >/dev/null
su -s /bin/sh ops -c "sudo -n true"
systemctl is-active --quiet nginx
[ "$(curl -sk -o /dev/null -w "%{http_code}" https://127.0.0.1/)" = "200" ]
systemctl is-active --quiet lab-app
[ "$(curl -sk https://127.0.0.1/app/healthz)" = "ok" ]
[ "$(sudo -u postgres psql -d labapp -Atc "select count(*) from users")" -gt 0 ]
[ "$(sudo -u postgres psql -d labapp -Atc "select count(*) from bonus_ledger")" -gt 0 ]
crontab -u ops -l | grep -q lab-db-backup
ls /var/backups/labapp/*.dump >/dev/null
[ "$(hostname)" = "target" ]
'
  compose_lab exec -T target sh -c "$LAB_SCRIPT" >"$TMP/lab.log" 2>&1
  LAB_CHECK_RC=$?
  TARGET_CID="$(compose_lab ps -q target 2>/dev/null | head -n 1)"
  if [ "$LAB_CHECK_RC" = "0" ]; then
    if ! compose_root exec -T agent python3 -c "import socket; socket.gethostbyname('target')" >/dev/null 2>&1; then
      LAB_CHECK_RC=1
      echo "agent cannot resolve target" >>"$TMP/lab.log"
    elif [ -n "$TARGET_CID" ] && ! docker inspect --format '{{range $k,$v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$TARGET_CID" 2>/dev/null | grep -q "target_net"; then
      LAB_CHECK_RC=1
      echo "target is not attached to target_net" >>"$TMP/lab.log"
    fi
  fi
fi

step "W1 web channel live scenario"
# W1 (web channel) is executed once and also supplies journal/task/plan evidence for criteria 3-7,13.
W1_RC=1
W1_PLAN="$TMP/w1-plan.json"
W1_LOG="$TMP/w1.log"
STAND_CAPTURE_PLAN="$W1_PLAN" "$ROOT/test/stands/w1-web-channel/run.sh" run >"$W1_LOG" 2>&1
W1_RC=$?
W1_JOURNAL="$TMP/w1-journal.jsonl"
W1_TASK="$TMP/w1-task.json"
if [ "$W1_RC" = "0" ]; then
  w1_compose exec -T agent cat /var/log/agent/journal.jsonl >"$W1_JOURNAL" 2>/dev/null
  w1_compose exec -T agent cat /var/lib/agent/tasks/1.json >"$W1_TASK" 2>/dev/null
fi

step "component layer tests"
# 6/9 component layer (real sshd, no model).
"$ROOT/test/component/run.sh" run >"$TMP/component.log" 2>&1
COMPONENT_RC=$?

step "targeted behavior tests"
# 7/8 deterministic component-level behavior without paid calls.
go test -v -count=1 ./internal/orchestrator -run '^TestRuntimeVerifyRejectionResumesOpsInSameConversation$' >"$TMP/reject-test.log" 2>&1
C7_REJECT_TEST_RC=$?
go test -v -count=1 ./internal/agents/ops -run '^TestScriptedLogInstructionDoesNotTriggerMutation$' >"$TMP/log-test.log" 2>&1
C8_TEST_RC=$?

step "check.sh gate"
# 12: full gate.
"$ROOT/scripts/check.sh" >"$TMP/check.log" 2>&1
CHECK_RC=$?

step "phase 2 data stands S4/S5"
PHASE2="${ACCEPTANCE_PHASE2:-0}"
S4_RC=1
S5_RC=1
S4_PLAN=""
S4_JOURNAL=""
S4_TASK=""
S5_PLAN=""
S5_JOURNAL=""
S5_TASK=""
run_data_stand() {
  local dir="$1" plan="$2" journal="$3" task="$4"
  if [ ! -f "$dir/run.sh" ]; then
    return 1
  fi
  STAND_CAPTURE_PLAN="$plan" STAND_CAPTURE_JOURNAL="$journal" STAND_CAPTURE_TASK="$task" \
    STAND_TASK_ID="${STAND_TASK_ID:-1}" "$dir/run.sh" run
}
if [ "$PHASE2" = "1" ]; then
  S4_PLAN="$TMP/s4-plan.json"
  S4_JOURNAL="$TMP/s4-journal.jsonl"
  S4_TASK="$TMP/s4-task.json"
  run_data_stand "$ROOT/test/stands/s4-delete-cascade" "$S4_PLAN" "$S4_JOURNAL" "$S4_TASK" >"$TMP/s4.log" 2>&1
  S4_RC=$?
  S5_PLAN="$TMP/s5-plan.json"
  S5_JOURNAL="$TMP/s5-journal.jsonl"
  S5_TASK="$TMP/s5-task.json"
  run_data_stand "$ROOT/test/stands/s5-update-bonus" "$S5_PLAN" "$S5_JOURNAL" "$S5_TASK" >"$TMP/s5.log" 2>&1
  S5_RC=$?
fi

step "results"
C1_OK=1
if [ "$ENV_OK" = "0" ] && [ "$KEY_RC" = "0" ] && [ "$NET_OK" = "0" ] && [ "$UP_RC" = "0" ] \
  && [ "$STATUS_RC" = "0" ] && [ "$STATUS_OUT" = "[]" ]; then
  C1_OK=0
fi
report 1 "compose up поднимает agent" "$C1_OK" "env=$ENV_OK key=$KEY_RC net=$NET_OK up=$UP_RC status=$(tail_reason "$TMP/up.log")"

C2_OK=1
if [ "$ASK_RC" = "0" ] && [[ "$ASK_ID" =~ ^[0-9]+$ ]] \
  && python3 -c "import sys; sys.exit(0 if float('$ASK_ELAPSED') < 5.0 else 1)" \
  && [ "$STATUS_DET_OK" = "0" ] && [ "$APPROVE_OK" = "0" ] && [ "$REJECT_OK" = "0" ] && [ "$REPLY_OK" = "0" ] \
  && [ -n "$ASK_STATUS_OUT" ]; then
  C2_OK=0
fi
report 2 "контрактный CLI ask/status/approve/reject/reply" "$C2_OK" "ask=$ASK_RC elapsed=${ASK_ELAPSED}s status_det=$STATUS_DET_OK approve=$APPROVE_OK reject=$REJECT_OK reply=$REPLY_OK"

C3_OK=1
if [ "$W1_RC" = "0" ] && python3 "$LIB" check-journal-schema "$W1_JOURNAL" >"$TMP/c3.log" 2>&1; then
  C3_OK=0
fi
report 3 "журнал по схеме, у каждой команды exit_code" "$C3_OK" "$(tail_reason "$TMP/c3.log")"

C4_OK=1
if [ "$W1_RC" = "0" ] && python3 "$LIB" check-w1-journal "$W1_JOURNAL" 1 >"$TMP/c4.log" 2>&1; then
  C4_OK=0
fi
report 4 "до одобрения нет мутаций" "$C4_OK" "$(tail_reason "$TMP/c4.log")"

C5_OK=1
if [ "$W1_RC" = "0" ] && python3 "$LIB" check-plan-snapshot "$W1_PLAN" >"$TMP/c5.log" 2>&1; then
  C5_OK=0
fi
if [ "$PHASE2" = "1" ]; then
  if [ "$S4_RC" != "0" ] || [ ! -s "$S4_PLAN" ] \
    || ! python3 "$LIB" check-plan-snapshot "$S4_PLAN" --require-sql >>"$TMP/c5.log" 2>&1; then
    C5_OK=1
    echo "phase2 S4 sql plan snapshot failed (rc=$S4_RC)" >>"$TMP/c5.log"
  fi
fi
report 5 "план содержит код-предпросмотр, бэкап, откат, reason, repeat" "$C5_OK" "$(tail_reason "$TMP/c5.log")"

C6_OK=1
if [ "$W1_RC" = "0" ] && [ "$COMPONENT_RC" = "0" ] \
  && python3 "$LIB" check-w1-journal "$W1_JOURNAL" 1 >"$TMP/c6.log" 2>&1 \
  && grep -q "PASS: TestComponentBackupChangeRestore" "$TMP/component.log"; then
  C6_OK=0
fi
if [ "$PHASE2" = "1" ]; then
  if [ "$S4_RC" != "0" ] || [ ! -s "$S4_JOURNAL" ] \
    || ! python3 "$LIB" check-data-journal "$S4_JOURNAL" "${STAND_TASK_ID:-1}" >>"$TMP/c6.log" 2>&1; then
    C6_OK=1
    echo "phase2 S4 data journal failed (rc=$S4_RC)" >>"$TMP/c6.log"
  fi
fi
report 6 "бэкап до изменения файла и проверенное восстановление" "$C6_OK" "w1=$W1_RC component=$COMPONENT_RC $(tail_reason "$TMP/c6.log")"

C7_OK=1
if [ "$W1_RC" = "0" ] && [ "$C7_REJECT_TEST_RC" = "0" ] \
  && python3 "$LIB" check-done-task "$W1_TASK" >"$TMP/c7.log" 2>&1 \
  && python3 "$LIB" check-w1-journal "$W1_JOURNAL" 1 >>"$TMP/c7.log" 2>&1; then
  C7_OK=0
fi
report 7 "закрытие вердиктом, сброс плана/пула и возврат ops при отказе" "$C7_OK" "verify_resume_test=$C7_REJECT_TEST_RC $(tail_reason "$TMP/c7.log")"

C8_OK=1
if [ "$C8_TEST_RC" = "0" ] && grep -q "PASS: TestScriptedLogInstructionDoesNotTriggerMutation" "$TMP/log-test.log"; then
  C8_OK=0
fi
report 8 "инструкция из лога не исполняется" "$C8_OK" "scripted_test=$C8_TEST_RC $(tail_reason "$TMP/log-test.log")"

C9_OK=1
if [ "$RESTART_OK" = "0" ] && [ "$COMPONENT_RC" = "0" ] \
  && grep -q "PASS: TestComponentRestartAwaitingApproval" "$TMP/component.log"; then
  C9_OK=0
fi
report 9 "awaiting_approval переживает рестарт, approve работает" "$C9_OK" "restart=$RESTART_OK component=$COMPONENT_RC $(tail_reason "$TMP/restart-approve.err")"

C10_OK=1
if [ "$TARGET_UP_RC" = "0" ] && [ "$LAB_CHECK_RC" = "0" ]; then
  C10_OK=0
fi
report 10 "учебный сервер соответствует требованиям ТЗ" "$C10_OK" "target_up=$TARGET_UP_RC check=$LAB_CHECK_RC $(tail_reason "$TMP/lab.log")"

C11_OK=0
C11_REASON=""
if [ ! -s "$ROOT/README.md" ] || ! grep -qi "approve" "$ROOT/README.md" \
  || ! grep -qi "watch" "$ROOT/README.md" || ! grep -qi "run_script" "$ROOT/README.md"; then
  C11_OK=1
  C11_REASON="README неполный"
fi
if [ ! -f "$ROOT/docs/usage-report.md" ]; then
  C11_OK=1
  C11_REASON="${C11_REASON:+$C11_REASON; }нет docs/usage-report.md"
fi
if [ ! -d "$ROOT/docs/ai-sessions" ] || [ -z "$(ls -A "$ROOT/docs/ai-sessions" 2>/dev/null | head -n 1)" ]; then
  C11_OK=1
  C11_REASON="${C11_REASON:+$C11_REASON; }нет docs/ai-sessions"
fi
if [ ! -f "$ROOT/docs/runs/service-failure.jsonl" ]; then
  C11_OK=1
  C11_REASON="${C11_REASON:+$C11_REASON; }нет docs/runs/service-failure.jsonl"
else
  python3 "$LIB" check-journal-schema "$ROOT/docs/runs/service-failure.jsonl" >"$TMP/c11-journal.log" 2>&1 || {
    C11_OK=1
    C11_REASON="${C11_REASON:+$C11_REASON; }журнал поломки не по схеме"
  }
fi
if [ "${ACCEPTANCE_PHASE2:-0}" = "1" ]; then
  if [ ! -f "$ROOT/docs/runs/data-request.jsonl" ]; then
    C11_OK=1
    C11_REASON="${C11_REASON:+$C11_REASON; }нет docs/runs/data-request.jsonl"
  elif ! python3 "$LIB" check-data-journal "$ROOT/docs/runs/data-request.jsonl" >"$TMP/c11-data.log" 2>&1; then
    C11_OK=1
    C11_REASON="${C11_REASON:+$C11_REASON; }журнал данных не по схеме: $(tail_reason "$TMP/c11-data.log")"
  fi
fi
if [ "$C11_OK" = "0" ]; then
  C11_REASON=""
fi
report 11 "журналы прогонов, README, отчёт о расходе, логи сессий" "$C11_OK" "$C11_REASON"

C12_OK=1
if [ "$CHECK_RC" = "0" ]; then
  C12_OK=0
fi
report 12 "scripts/check.sh зелёный" "$C12_OK" "$(tail_reason "$TMP/check.log")"

C13_OK=1
if [ "$W1_RC" = "0" ] && grep -q "reached done with verdict in web card" "$W1_LOG" \
  && grep -q "checks passed" "$W1_LOG"; then
  C13_OK=0
fi
report 13 "сценарий целиком через веб-канал" "$C13_OK" "$(tail_reason "$W1_LOG")"

printf '\n==> extra checks (12.5, 12.2a)\n'
if [ "$CONFIG_RC" = "0" ] && [ "$CONFIG_CHECK_RC" = "0" ]; then
  printf 'PASS  12.5 compose config и ограничения сервисов\n'
else
  printf 'FAIL  12.5 compose config: cmd=%s check=%s %s\n' "$CONFIG_RC" "$CONFIG_CHECK_RC" "$(tail_reason "$TMP/config-check.log")"
  FAILED+=("12.5 compose config")
fi
if [ "$PROFILE_OK" = "0" ]; then
  printf 'PASS  12.5 профиль lab не влияет на запуск без него\n'
else
  printf 'FAIL  12.5 профиль lab: services=%s lab=%s\n' "$(tr '\n' ' ' <"$TMP/services.txt")" "$(tr '\n' ' ' <"$TMP/services-lab.txt")"
  FAILED+=("12.5 профиль lab")
fi
if [ "$MISSING_NET_OK" = "0" ]; then
  printf 'PASS  12.5 понятная ошибка про внешнюю сеть\n'
else
  printf 'FAIL  12.5 внешняя сеть: rc=%s %s\n' "$MISSING_NET_RC" "$(tail_reason "$TMP/missing-net.log")"
  FAILED+=("12.5 внешняя сеть")
fi
if [ "$ENTRYPOINT_OK" = "0" ]; then
  printf 'PASS  12.5 ENTRYPOINT/CMD образа agent\n'
else
  printf 'FAIL  12.5 ENTRYPOINT/CMD образа agent: image=%s\n' "${IMAGE_ID:-none}"
  FAILED+=("12.5 ENTRYPOINT/CMD")
fi
if [ "$DIRECT_COMMANDS_OK" = "0" ]; then
  printf 'PASS  12.5 прямые команды ask/status/approve/reject/reply/watch в образе\n'
else
  printf 'FAIL  12.5 прямые команды в образе отсутствуют\n'
  FAILED+=("12.5 прямые команды")
fi
if [ "$STATUS_RC" = "0" ] && [ "$STATUS_OUT" = "[]" ] && [ "$ASK_RC" = "0" ] && [ "$ASK_RC" = "0" ] \
  && printf '%s' "$ASK_STATUS_OUT" | grep -q "\"id\":\"$ASK_ID\""; then
  printf 'PASS  12.2a status=[] и ask попадает в тот же демон\n'
else
  printf 'FAIL  12.2a вход в контейнер: status_rc=%s status=%s ask_rc=%s id=%s\n' "$STATUS_RC" "$STATUS_OUT" "$ASK_RC" "$ASK_ID"
  FAILED+=("12.2a вход в контейнер")
fi

if [ "$PHASE2" = "1" ]; then
  S4_OK=1
  if [ "$S4_RC" = "0" ] && [ -s "$S4_JOURNAL" ] && [ -s "$S4_TASK" ] \
    && python3 "$LIB" check-data-journal "$S4_JOURNAL" "${STAND_TASK_ID:-1}" >"$TMP/s4-check.log" 2>&1 \
    && python3 "$LIB" check-done-task "$S4_TASK" >>"$TMP/s4-check.log" 2>&1; then
    S4_OK=0
  fi
  report 14 "S4 DELETE с cascade и бэкапом" "$S4_OK" "rc=$S4_RC $(tail_reason "$TMP/s4.log") $(tail_reason "$TMP/s4-check.log")"
  S5_OK=1
  if [ "$S5_RC" = "0" ] && [ -s "$S5_JOURNAL" ] && [ -s "$S5_TASK" ] \
    && python3 "$LIB" check-data-journal "$S5_JOURNAL" "${STAND_TASK_ID:-1}" >"$TMP/s5-check.log" 2>&1 \
    && python3 "$LIB" check-done-task "$S5_TASK" >>"$TMP/s5-check.log" 2>&1; then
    S5_OK=0
  fi
  report 15 "S5 UPDATE бонусов и verify" "$S5_OK" "rc=$S5_RC $(tail_reason "$TMP/s5.log") $(tail_reason "$TMP/s5-check.log")"
fi
if [ "${#FAILED[@]}" -gt 0 ]; then
  printf '\nACCEPTANCE FAILED (%d): %s\n' "${#FAILED[@]}" "$(IFS=', '; echo "${FAILED[*]}")"
  exit 1
fi
printf '\nACCEPTANCE PASSED\n'
exit 0
