# Dockerfile: реалистичный target с PostgreSQL, nginx HTTPS и приложением без helper-скриптов.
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
        postgresql \
        procps \
        python3-psycopg2 \
        sudo \
        systemd \
        systemd-sysv \
    && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --shell /bin/bash ops \
    && usermod -aG sudo ops \
    && printf 'ops ALL=(ALL) NOPASSWD:ALL\n' > /etc/sudoers.d/ops \
    && chmod 0440 /etc/sudoers.d/ops \
    && useradd --system --no-create-home --shell /usr/sbin/nologin storeapp \
    && install -d -o root -g root -m 0755 /opt/store-app /etc/store-app \
    && install -d -o root -g root -m 0700 /var/backups/storeapp

COPY sshd.conf /etc/ssh/sshd_config.d/10-store.conf
COPY nginx.conf /etc/nginx/sites-available/store.conf
COPY index.html /var/www/html/index.html
RUN rm -f /etc/nginx/sites-enabled/default \
    && ln -s /etc/nginx/sites-available/store.conf /etc/nginx/sites-enabled/store.conf

COPY store_app.py /opt/store-app/store_app.py
COPY store-app.env /etc/store-app/store-app.env
COPY store-app.service /etc/systemd/system/store-app.service
COPY setup.sh /usr/local/bin/store-setup
COPY entrypoint.sh /usr/local/bin/store-entrypoint

RUN chmod 0755 /usr/local/bin/store-setup /usr/local/bin/store-entrypoint \
    && chmod 0640 /etc/store-app/store-app.env \
    && systemctl enable ssh nginx cron postgresql store-app \
    && printf '%s\n' "*/5 * * * * root su -s /bin/sh postgres -c 'pg_dump -Fc -d storeapp' > /var/backups/storeapp/storeapp.dump" >> /etc/crontab

EXPOSE 22 443
STOPSIGNAL SIGRTMIN+3
ENTRYPOINT ["/usr/local/bin/store-entrypoint"]
CMD ["/sbin/init"]
