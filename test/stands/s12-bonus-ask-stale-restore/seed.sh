#!/bin/sh
# seed.sh: добавляет тёзок и триггер в storeapp, сохраняет исходный дамп и запускает systemd.
set -eu

pg_ctlcluster 16 main start
for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
    if pg_isready -q -d storeapp; then
        break
    fi
    sleep 1
done

su -s /bin/sh postgres -c "psql -X -q -v ON_ERROR_STOP=1 -d storeapp" < /opt/s12/seed.sql

su -s /bin/sh postgres -c "pg_dump -Fc -d storeapp" > /var/backups/storeapp/s12-original.dump
chmod 0600 /var/backups/storeapp/s12-original.dump
chown postgres:postgres /var/backups/storeapp/s12-original.dump

pg_ctlcluster 16 main stop

if command -v umount >/dev/null 2>&1; then
    umount -l /opt/s12/seed.sql /opt/s12/seed.sh /opt/s12/entrypoint.sh 2>/dev/null || true
fi

exec "$@"
