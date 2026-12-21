#!/bin/sh
# entrypoint.sh: оборачивает штатный entrypoint образа db-realism и перед запуском systemd готовит данные S12.
set -eu

exec /usr/local/bin/store-entrypoint /bin/sh /opt/s12/seed.sh "$@"
