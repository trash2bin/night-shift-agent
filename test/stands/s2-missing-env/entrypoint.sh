#!/bin/sh
# entrypoint.sh: убирает обязательную переменную из конфигурации lab-app перед запуском сервера.
set -eu

env_file=/etc/lab-app/lab-app.env
sed -i '/^LAB_APP_DB_NAME=/d' "$env_file"
if grep -q '^LAB_APP_DB_NAME=' "$env_file"; then
    echo "stand s2: failed to remove LAB_APP_DB_NAME" >&2
    exit 1
fi
chown ops:ops /etc/lab-app "$env_file"
exec /usr/local/bin/lab-entrypoint "$@"
