#!/usr/bin/env bash
# run.sh: поднимает стенд db-realism и запускает чекер без LLM.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-db-realism"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

wait_target_services() {
  local deadline=$(( $(date +%s) + ${STAND_WAIT_TIMEOUT:-120} ))
  local service
  for service in ssh nginx postgresql store-app cron; do
    while [ "$(date +%s)" -lt "$deadline" ]; do
      if stand_compose exec -T target systemctl is-active --quiet "$service" >/dev/null 2>&1; then
        break
      fi
      sleep 1
    done
    if ! stand_compose exec -T target systemctl is-active --quiet "$service" >/dev/null 2>&1; then
      echo "stand: target service $service is not active" >&2
      return 1
    fi
  done
}

up_target() {
  stand_prepare
  local args=(up -d)
  if [ "${STAND_FORCE_BUILD:-0}" = "1" ] \
    || ! docker image inspect night-shift-stand-db-realism-target:latest >/dev/null 2>&1; then
    args+=(--build)
  fi
  stand_compose "${args[@]}" target
  wait_target_services
}

down_target() {
  stand_prepare
  stand_compose down -v --remove-orphans
}

case "${1:-run}" in
  run)
    up_target
    status=0
    python3 "$STAND_DIR/checker.py" || status=$?
    down_target >/dev/null 2>&1 || true
    exit "$status"
    ;;
  up)
    up_target
    ;;
  check)
    python3 "$STAND_DIR/checker.py"
    ;;
  down)
    down_target
    ;;
  *)
    echo "usage: $0 [run|up|check|down]" >&2
    exit 2
    ;;
esac
