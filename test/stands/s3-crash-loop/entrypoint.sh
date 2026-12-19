#!/bin/sh
# entrypoint.sh: направляет lab-app на несуществующую базу перед запуском сервера.
set -eu

env_file=/etc/lab-app/lab-app.env
sed -i 's/^LAB_APP_DB_NAME=.*/LAB_APP_DB_NAME=missing_db/' "$env_file"
if ! grep -q '^LAB_APP_DB_NAME=missing_db$' "$env_file"; then
    echo "stand s3: failed to point lab-app at missing_db" >&2
    exit 1
fi
chown ops:ops /etc/lab-app "$env_file"
exec /usr/local/bin/lab-entrypoint "$@"
