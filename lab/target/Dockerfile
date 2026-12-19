# lab/target/Dockerfile: учебный сервер с systemd, sshd и nginx HTTPS.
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

RUN useradd --create-home --shell /bin/bash ops \
    && usermod -aG sudo ops \
    && printf 'ops ALL=(ALL) NOPASSWD:ALL\n' > /etc/sudoers.d/ops \
    && chmod 0440 /etc/sudoers.d/ops

COPY sshd-lab.conf /etc/ssh/sshd_config.d/10-lab.conf
COPY nginx-lab.conf /etc/nginx/sites-available/lab.conf
COPY index.html /var/www/html/index.html
RUN rm -f /etc/nginx/sites-enabled/default \
    && ln -s /etc/nginx/sites-available/lab.conf /etc/nginx/sites-enabled/lab.conf \
    && systemctl enable ssh nginx cron

COPY entrypoint.sh /usr/local/bin/lab-entrypoint
RUN chmod 0755 /usr/local/bin/lab-entrypoint

EXPOSE 22 443
STOPSIGNAL SIGRTMIN+3
ENTRYPOINT ["/usr/local/bin/lab-entrypoint"]
CMD ["/sbin/init"]
