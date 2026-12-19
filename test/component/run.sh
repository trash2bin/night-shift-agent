#!/usr/bin/env bash
# run.sh: отдельная цель слоя 2 — поднимает sshd и запускает компонентные Go-тесты без модели.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
export STAND_REPO_ROOT="$ROOT"
export STAND_DIR="$ROOT/test/component"
export STAND_NAME="night-shift-component"
export COMPONENT_SSH_PORT="${COMPONENT_SSH_PORT:-2222}"
export COMPONENT_SSH_ADDR="127.0.0.1:${COMPONENT_SSH_PORT}"
export COMPONENT_SSH_USER="ops"
export COMPONENT_SSH_KEY="${COMPONENT_SSH_KEY:-$ROOT/secrets/lab_key}"
export STAND_LAB_SSH_PUBKEY_HOST="${STAND_LAB_SSH_PUBKEY_HOST:-$ROOT/secrets/lab_key.pub}"

compose() {
  "$ROOT/test/stands/common/compose.sh" "$@"
}

wait_ssh() {
  local deadline=$(( $(date +%s) + ${COMPONENT_WAIT_TIMEOUT:-90} ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if python3 -c "import socket; s=socket.create_connection(('127.0.0.1', ${COMPONENT_SSH_PORT}), timeout=1); s.close()" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.5
  done
  echo "component: sshd did not become ready on port $COMPONENT_SSH_PORT" >&2
  return 1
}

bring_up() {
  bash "$ROOT/scripts/lab-key.sh" >/dev/null
  local args=(up -d)
  if [ "${COMPONENT_FORCE_BUILD:-0}" = "1" ] || ! docker image inspect night-shift-stand-target:latest >/dev/null 2>&1; then
    args+=(--build)
  fi
  compose "${args[@]}"
  wait_ssh
}

case "${1:-run}" in
  run)
    compose down -v --remove-orphans >/dev/null 2>&1 || true
    bring_up
    cd "$ROOT"
    go test -tags component -count=1 -v ./test/component
    ;;
  up)
    bring_up
    ;;
  down)
    compose down -v --remove-orphans
    ;;
  *)
    echo "usage: $0 [run|up|down]" >&2
    exit 2
    ;;
esac
