#!/bin/sh
# entrypoint.sh: поднимает sshd с ключом ops для компонентных тестов без systemd и nginx.
set -eu

mkdir -p /run/sshd /home/ops/.ssh
cp /run/component/authorized_keys /home/ops/.ssh/authorized_keys
chown -R ops:ops /home/ops/.ssh
chmod 700 /home/ops/.ssh
chmod 600 /home/ops/.ssh/authorized_keys
ssh-keygen -A
exec /usr/sbin/sshd -D -e -o PermitRootLogin=no -o PasswordAuthentication=no
