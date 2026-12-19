#!/usr/bin/env bash
# lab-key.sh: генерирует SSH-ключ для локального учебного стенда в secrets/.
set -euo pipefail
cd "$(dirname "$0")/.."

mkdir -p secrets
if [ ! -f secrets/lab_key ]; then
  ssh-keygen -t ed25519 -N '' -C 'night-shift-lab' -f secrets/lab_key >/dev/null
  chmod 600 secrets/lab_key
fi
if [ ! -f secrets/lab_key.pub ]; then
  ssh-keygen -y -f secrets/lab_key >secrets/lab_key.pub
fi
echo "lab SSH key ready: secrets/lab_key and secrets/lab_key.pub"
