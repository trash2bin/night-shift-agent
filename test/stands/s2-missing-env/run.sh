#!/usr/bin/env bash
# run.sh: поднимает стенд S2, прогоняет задачу через CLI и запускает чекер.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-s2"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

TASK_TEXT="Веб-приложение /app/ не открывается: lab-app не стартует из-за отсутствующей переменной окружения. Найди, какой переменной не хватает, и восстанови конфигурацию приложения (база labapp, пользователь labapp)."
APPROVE_NOTE="Проверено, план восстанавливает конфигурацию lab-app"

case "${1:-run}" in
  run)
    stand_run_cli_scenario "$TASK_TEXT" "$STAND_DIR/checker.py" "ssh nginx postgresql lab-db-init" "$APPROVE_NOTE"
    ;;
  up)
    stand_prepare
    stand_up
    stand_wait_agent
    stand_wait_target_services ssh nginx postgresql lab-db-init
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
