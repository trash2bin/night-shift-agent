#!/usr/bin/env bash
# compose.sh: запускает compose для e2e-стенда из STAND_DIR с проектом STAND_NAME.
set -euo pipefail

: "${STAND_DIR:?STAND_DIR is required}"
: "${STAND_NAME:?STAND_NAME is required}"
: "${STAND_REPO_ROOT:?STAND_REPO_ROOT is required}"

env_args=()
if [ -f "$STAND_REPO_ROOT/.env" ]; then
  env_args=(--env-file "$STAND_REPO_ROOT/.env")
fi

if docker compose version >/dev/null 2>&1; then
  exec docker compose "${env_args[@]}" -p "$STAND_NAME" -f "$STAND_DIR/compose.yaml" "$@"
fi
exec docker-compose "${env_args[@]}" -p "$STAND_NAME" -f "$STAND_DIR/compose.yaml" "$@"
