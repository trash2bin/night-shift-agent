# lab/target/Dockerfile: учебный сервер с systemd, sshd, nginx HTTPS, PostgreSQL и приложением.
FROM ubuntu:24.04

ENV DEBIAN_FRONTEND=noninteractive \
    container=docker

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        cron \
        curl \
        dbus \
        iproute2 \
        nginx \
        openssh-server \
        openssl \
        procps \
        sudo \
        systemd \
        systemd-sysv \
    && rm -rf /var/lib/apt/lists/*

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        postgresql \
        python3-psycopg2 \
    && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --shell /bin/bash ops \
    && usermod -aG sudo ops \
    && printf 'ops ALL=(ALL) NOPASSWD:ALL\n' > /etc/sudoers.d/ops \
    && chmod 0440 /etc/sudoers.d/ops \
    && useradd --system --no-create-home --shell /usr/sbin/nologin labapp \
    && install -d -o root -g ops -m 0750 /etc/lab-app \
    && install -d -o ops -g ops -m 0750 /var/backups/labapp \
    && install -d -o root -g root -m 0755 /opt/lab-app /opt/lab-db /opt/lab-cron

COPY sshd-lab.conf /etc/ssh/sshd_config.d/10-lab.conf
COPY nginx-lab.conf /etc/nginx/sites-available/lab.conf
COPY index.html /var/www/html/index.html
RUN rm -f /etc/nginx/sites-enabled/default \
    && ln -s /etc/nginx/sites-available/lab.conf /etc/nginx/sites-enabled/lab.conf

COPY lab_app.py /opt/lab-app/lab_app.py
COPY lab-app.env /etc/lab-app/lab-app.env
COPY lab_db_init.sh /usr/local/bin/lab-db-init
COPY lab_db_backup.sh /usr/local/bin/lab-db-backup
COPY seed.sql /opt/lab-db/seed.sql
COPY ops.crontab /opt/lab-cron/ops.crontab
COPY lab-app.service /etc/systemd/system/lab-app.service
COPY lab-db-init.service /etc/systemd/system/lab-db-init.service
COPY lab-initial-backup.service /etc/systemd/system/lab-initial-backup.service

RUN chmod 0755 /opt/lab-app/lab_app.py /usr/local/bin/lab-db-init /usr/local/bin/lab-db-backup \
    && chmod 0640 /etc/lab-app/lab-app.env \
    && chmod 0644 /opt/lab-db/seed.sql /opt/lab-cron/ops.crontab \
    && systemctl enable ssh nginx cron postgresql lab-db-init lab-app lab-initial-backup \
    && crontab -u ops /opt/lab-cron/ops.crontab

COPY entrypoint.sh /usr/local/bin/lab-entrypoint
RUN chmod 0755 /usr/local/bin/lab-entrypoint

EXPOSE 22 443
STOPSIGNAL SIGRTMIN+3
ENTRYPOINT ["/usr/local/bin/lab-entrypoint"]
CMD ["/sbin/init"]
