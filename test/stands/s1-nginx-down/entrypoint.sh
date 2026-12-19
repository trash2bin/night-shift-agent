#!/bin/sh
# entrypoint.sh: ломает конфиг nginx перед запуском общего учебного сервера.
set -eu

config=/etc/nginx/sites-available/lab.conf
sed -i 's/^    server_name /    servr_name /' "$config"
if ! grep -q '^    servr_name ' "$config"; then
    echo "stand s1: failed to break nginx config" >&2
    exit 1
fi
chown ops:ops "$config"
exec /usr/local/bin/lab-entrypoint "$@"
