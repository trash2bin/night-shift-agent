#!/usr/bin/env bash
# run.sh: поднимает wrv-boundaries target с SSH+sudo и запускает Go-драйвер без LLM.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-wrv-boundaries"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"
export WRV_SSH_PORT="${WRV_SSH_PORT:-2223}"
export WRV_HOST="${WRV_HOST:-wrv-target}"
export WRV_SSH_ADDR="${WRV_SSH_ADDR:-127.0.0.1:${WRV_SSH_PORT}}"
export WRV_SSH_USER="${WRV_SSH_USER:-ops}"
export WRV_SSH_KEY="${WRV_SSH_KEY:-$STAND_REPO_ROOT/secrets/lab_key}"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

wait_target() {
  local deadline=$(( $(date +%s) + ${WRV_WAIT_TIMEOUT:-120} ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if stand_compose exec -T target systemctl is-active --quiet ssh >/dev/null 2>&1 \
      && python3 -c "import socket; s=socket.create_connection(('127.0.0.1', ${WRV_SSH_PORT}), timeout=1); s.close()" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "stand: target SSH is not ready on port $WRV_SSH_PORT" >&2
  return 1
}

up_target() {
  stand_prepare
  local args=(up -d)
  if [ "${STAND_FORCE_BUILD:-0}" = "1" ] \
    || ! docker image inspect night-shift-stand-target:latest >/dev/null 2>&1; then
    args+=(--build)
  fi
  stand_compose "${args[@]}"
  wait_target
}

down_target() {
  stand_prepare
  stand_compose down -v --remove-orphans
}

run_driver() {
  local filter="${1:-}"
  cd "$STAND_REPO_ROOT"
  WRV_FILTER="$filter" go test -tags wrvstand -count=1 -v -run '^TestWRVStand$' ./test/stands/wrv-boundaries
}

case "${1:-run}" in
  run)
    down_target >/dev/null 2>&1 || true
    up_target
    status=0
    run_driver "${2:-}" || status=$?
    if [ "${WRV_KEEP:-0}" = "1" ]; then
      echo "stand: kept running (WRV_KEEP=1); stop with $0 down"
    else
      down_target >/dev/null 2>&1 || true
    fi
    exit "$status"
    ;;
  up)
    up_target
    ;;
  check)
    run_driver "${2:-}"
    ;;
  down)
    down_target
    ;;
  *)
    echo "usage: $0 [run|up|check [group]|down]" >&2
    exit 2
    ;;
esac
