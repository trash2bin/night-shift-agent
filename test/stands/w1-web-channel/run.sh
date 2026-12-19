#!/usr/bin/env bash
# run.sh: поднимает стенд W1 и проходит постановку, одобрение и вердикт через веб-канал.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-w1"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"
export STAND_AGENT_PORT="${STAND_AGENT_PORT:-18087}"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

wait_web() {
  local deadline=$(( $(date +%s) + ${STAND_WAIT_TIMEOUT:-90} ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if python3 -c "import urllib.request; urllib.request.urlopen('http://127.0.0.1:${STAND_AGENT_PORT}/', timeout=2)" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "stand: web channel did not become ready on port $STAND_AGENT_PORT" >&2
  return 1
}

case "${1:-run}" in
  run)
    stand_prepare
    stand_compose down -v --remove-orphans >/dev/null 2>&1 || true
    stand_up
    wait_web
    stand_wait_target_services ssh lab-app
    task_id="$(python3 "$STAND_DIR/web_driver.py")"
    echo "stand: task $task_id finished via web channel"
    python3 "$STAND_DIR/checker.py" "$task_id"
    ;;
  up)
    stand_prepare
    stand_up
    wait_web
    stand_wait_target_services ssh lab-app
    ;;
  check)
    if [ $# -gt 1 ]; then
      python3 "$STAND_DIR/checker.py" "$2"
    else
      python3 "$STAND_DIR/checker.py"
    fi
    ;;
  down)
    stand_prepare
    stand_compose down -v --remove-orphans
    ;;
  *)
    echo "usage: $0 [run|up|check [task-id]|down]" >&2
    exit 2
    ;;
esac
