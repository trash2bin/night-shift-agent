#!/bin/sh
# entrypoint.sh: готовит ключи и сертификат, инициализирует БД и запускает systemd.
set -eu

ssh-keygen -A

if [ -s /run/secrets/lab_authorized_key ]; then
    install -d -m 0700 -o ops -g ops /home/ops/.ssh
    install -m 0600 -o ops -g ops /run/secrets/lab_authorized_key /home/ops/.ssh/authorized_keys
fi

if [ ! -s /etc/ssl/store/store.key ] || [ ! -s /etc/ssl/store/store.crt ]; then
    install -d -m 0755 /etc/ssl/store
    openssl req -x509 -nodes -newkey rsa:2048 -days 3650 \
        -keyout /etc/ssl/store/store.key \
        -out /etc/ssl/store/store.crt \
        -subj "/CN=target" \
        -addext "subjectAltName=DNS:target,IP:127.0.0.1" >/dev/null 2>&1
    chmod 0600 /etc/ssl/store/store.key
fi

if [ ! -s /etc/machine-id ]; then
    systemd-machine-id-setup
fi
mkdir -p /run/sshd

if [ -x /usr/local/bin/store-setup ]; then
    /usr/local/bin/store-setup
    rm -f /usr/local/bin/store-setup
fi

exec "$@"
