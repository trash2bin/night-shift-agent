#!/bin/sh
# entrypoint.sh: оборачивает штатный entrypoint образа db-realism и перед запуском systemd готовит базу filmoteka.
set -eu

exec /usr/local/bin/store-entrypoint /bin/sh /opt/s10/seed.sh "$@"
