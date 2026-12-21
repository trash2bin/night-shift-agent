#!/bin/sh
# seed.sh: создаёт на target отдельную базу filmoteka с seed-схемой из lab1 и запускает systemd.
set -eu

pg_ctlcluster 16 main start
for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
    if pg_isready -q -d postgres; then
        break
    fi
    sleep 1
done

su -s /bin/sh postgres -c "psql -X -q -v ON_ERROR_STOP=1 -d postgres -c 'DROP DATABASE IF EXISTS filmoteka'"
su -s /bin/sh postgres -c "createdb filmoteka"
su -s /bin/sh postgres -c "psql -X -q -v ON_ERROR_STOP=1 -d filmoteka" < /opt/s10/seed.sql

pg_ctlcluster 16 main stop

# Seed files are only needed during setup; hide them from the target session.
if command -v umount >/dev/null 2>&1; then
    umount -l /opt/s10/seed.sql /opt/s10/seed.sh /opt/s10/entrypoint.sh 2>/dev/null || true
fi

exec "$@"
