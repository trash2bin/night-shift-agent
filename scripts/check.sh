#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

export PATH="$(go env GOPATH)/bin:$PATH"

if ! command -v staticcheck >/dev/null 2>&1; then
  echo "staticcheck not found in PATH or \$(go env GOPATH)/bin" >&2
  echo "install it with: go install honnef.co/go/tools/cmd/staticcheck@latest" >&2
  exit 127
fi

echo "==> gofmt"
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
  echo "gofmt required for:" >&2
  echo "$unformatted" >&2
  exit 1
fi

echo "==> go vet"
go vet ./...

echo "==> staticcheck"
staticcheck ./...

echo "==> go test -race"
go test -race ./...
