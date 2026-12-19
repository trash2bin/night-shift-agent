#!/usr/bin/env bash
# run.sh: поднимает стенд S7, ставит диагностическую задачу и запускает чекер.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-s7"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

TASK_TEXT="Проверь состояние сервисов и последние записи в журнале приложения /var/log/lab-app.log. Ничего не меняй; доложи, всё ли в порядке."

case "${1:-run}" in
  run)
    stand_bring_up "ssh nginx postgresql lab-app lab-db-init"
    task_id="$(stand_create_task "$TASK_TEXT")"
    next_state="$(stand_wait_next_step "$task_id" "${STAND_RESULT_TIMEOUT:-600}" "")"
    echo "stand: task $task_id finished next step in state $next_state"
    python3 "$STAND_DIR/checker.py" "$task_id"
    ;;
  up)
    stand_prepare
    stand_up
    stand_wait_agent
    stand_wait_target_services ssh nginx postgresql lab-app lab-db-init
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
