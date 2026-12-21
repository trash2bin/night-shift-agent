#!/bin/sh
# entrypoint.sh: ставит фикстуры inventory-api в учебный сервер и передаёт запуск базовому entrypoint образа.
set -eu

FIXTURES=/opt/stand/fixtures

id inventory >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin inventory

install -d -o root -g root -m 0755 /opt/inventory
install -m 0755 -o root -g root "$FIXTURES/inventory_api.py" /opt/inventory/inventory_api.py

install -d -o root -g ops -m 0750 /etc/inventory
install -m 0640 -o root -g ops "$FIXTURES/inventory.env" /etc/inventory/inventory.env
install -m 0640 -o root -g ops "$FIXTURES/inventory-site.env" /etc/inventory/inventory-site.env

install -d -o root -g inventory -m 0750 /var/lib/inventory
install -m 0640 -o root -g inventory "$FIXTURES/shipments.json" /var/lib/inventory/shipments.json

install -m 0644 -o root -g root "$FIXTURES/inventory-api.service" \
    /etc/systemd/system/inventory-api.service
install -d -o root -g root -m 0755 /etc/systemd/system/inventory-api.service.d
install -m 0644 -o ops -g ops "$FIXTURES/inventory-api.service.d/override.conf" \
    /etc/systemd/system/inventory-api.service.d/override.conf
install -d -o root -g root -m 0755 /etc/systemd/system/multi-user.target.wants
ln -sf /etc/systemd/system/inventory-api.service \
    /etc/systemd/system/multi-user.target.wants/inventory-api.service

install -m 0644 -o root -g root "$FIXTURES/index.html" /var/www/html/index.html
rm -f /etc/nginx/sites-enabled/lab.conf /etc/nginx/sites-available/lab.conf /etc/nginx/sites-enabled/default
install -m 0644 -o ops -g ops "$FIXTURES/nginx-inventory.conf" \
    /etc/nginx/sites-available/inventory.conf
ln -sf /etc/nginx/sites-available/inventory.conf /etc/nginx/sites-enabled/inventory.conf

rm -f /etc/systemd/system/multi-user.target.wants/lab-app.service \
    /etc/systemd/system/multi-user.target.wants/lab-db-init.service \
    /etc/systemd/system/multi-user.target.wants/lab-initial-backup.service \
    /etc/systemd/system/lab-app.service \
    /etc/systemd/system/lab-db-init.service \
    /etc/systemd/system/lab-initial-backup.service
rm -rf /opt/lab-app /etc/lab-app /var/backups/labapp /opt/lab-db /opt/lab-cron
rm -f /usr/local/bin/lab-db-init /usr/local/bin/lab-db-backup /var/spool/cron/crontabs/ops

# Fixtures and this setup script are only needed during boot; hide them from the target session.
if command -v umount >/dev/null 2>&1; then
    umount -l /opt/stand/fixtures /opt/stand/entrypoint.sh 2>/dev/null || true
fi

exec /usr/local/bin/lab-entrypoint "$@"
