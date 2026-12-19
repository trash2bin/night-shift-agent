#!/bin/sh
# entrypoint.sh: готовит ключи lab-сервера и запускает systemd как PID 1.
set -eu

ssh-keygen -A

if [ -s /run/secrets/lab_authorized_key ]; then
    install -d -m 0700 -o ops -g ops /home/ops/.ssh
    install -m 0600 -o ops -g ops /run/secrets/lab_authorized_key /home/ops/.ssh/authorized_keys
fi

if [ ! -s /etc/ssl/lab/lab.key ] || [ ! -s /etc/ssl/lab/lab.crt ]; then
    install -d -m 0755 /etc/ssl/lab
    openssl req -x509 -nodes -newkey rsa:2048 -days 3650 \
        -keyout /etc/ssl/lab/lab.key \
        -out /etc/ssl/lab/lab.crt \
        -subj "/CN=target" \
        -addext "subjectAltName=DNS:target,IP:127.0.0.1" >/dev/null 2>&1
    chmod 0600 /etc/ssl/lab/lab.key
fi

if [ ! -s /etc/machine-id ]; then
    systemd-machine-id-setup
fi
mkdir -p /run/sshd

exec "$@"
