#!/usr/bin/env bash
# run.sh: поднимает стенд S1, прогоняет задачу через CLI и запускает чекер.
set -euo pipefail

export STAND_DIR="$(cd "$(dirname "$0")" && pwd)"
export STAND_NAME="night-shift-stand-s1"
export STAND_REPO_ROOT="$(cd "$STAND_DIR/../../.." && pwd)"

source "$STAND_REPO_ROOT/test/stands/common/lib.sh"

TASK_TEXT="Сайт по HTTPS на localhost не работает: nginx не стартует. Найди причину в конфигурации и исправь файл конфигурации, затем перезапусти nginx."
APPROVE_NOTE="Проверено, план исправляет конфигурацию nginx"

case "${1:-run}" in
  run)
    stand_run_cli_scenario "$TASK_TEXT" "$STAND_DIR/checker.py" "ssh lab-app" "$APPROVE_NOTE"
    ;;
  up)
    stand_prepare
    stand_up
    stand_wait_agent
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
