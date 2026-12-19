#!/bin/sh
# lab_db_init.sh: создаёт роль, базу и наполняет учебные данные PostgreSQL.
set -eu

DB_NAME="${LAB_APP_DB_NAME:-labapp}"
DB_USER="${LAB_APP_DB_USER:-labapp}"

if ! psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='${DB_USER}'" | grep -q 1; then
    createuser --login "${DB_USER}"
fi

if ! psql -tAc "SELECT 1 FROM pg_database WHERE datname='${DB_NAME}'" | grep -q 1; then
    createdb -O "${DB_USER}" "${DB_NAME}"
fi

psql -v ON_ERROR_STOP=1 -v db_user="${DB_USER}" -d "${DB_NAME}" -f /opt/lab-db/seed.sql
