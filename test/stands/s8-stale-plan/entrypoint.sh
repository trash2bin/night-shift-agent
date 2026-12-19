#!/bin/sh
# entrypoint.sh: проверяет сломанный конфиг lab-app из bind-mount стенда S8 и запускает сервер.
set -eu

env_file=/etc/lab-app/lab-app.env
if grep -q '^LAB_APP_DB_NAME=' "$env_file"; then
    echo "stand s8: mounted env file must not define LAB_APP_DB_NAME" >&2
    exit 1
fi
exec /usr/local/bin/lab-entrypoint "$@"
