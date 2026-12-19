#!/bin/sh
# lab_db_backup.sh: снимает бинарный дамп учебной базы и пишет строку в journald.
set -eu

if [ -r /etc/lab-app/lab-app.env ]; then
    set -a
    . /etc/lab-app/lab-app.env
    set +a
fi

DB_NAME="${LAB_APP_DB_NAME:-labapp}"
BACKUP_DIR="/var/backups/labapp"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
TARGET="${BACKUP_DIR}/labapp-${STAMP}.dump"

log() {
    if command -v systemd-cat >/dev/null 2>&1; then
        printf '%s\n' "$*" | systemd-cat -t lab-backup
    else
        logger -t lab-backup -- "$*"
    fi
}

umask 027
mkdir -p "$BACKUP_DIR"
if ! sudo -n -u postgres pg_dump -Fc -d "$DB_NAME" >"$TARGET"; then
    rm -f "$TARGET"
    log "backup failed for database $DB_NAME"
    exit 1
fi

SIZE="$(stat -c%s "$TARGET")"
log "backup ok $TARGET bytes=$SIZE"
