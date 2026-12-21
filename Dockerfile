# Dockerfile: бинарник агента с cgo (pg_query_go) и минимальный Python для песочницы.
FROM golang:1.27.5-bookworm AS build

WORKDIR /src
ENV GOWORK=off CGO_ENABLED=1

RUN apt-get update \
    && apt-get install -y --no-install-recommends gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/agent ./cmd/agent

FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates python3 \
    && rm -rf /var/lib/apt/lists/*

RUN useradd --system --uid 10001 --home-dir /var/lib/agent --shell /usr/sbin/nologin agent \
    && mkdir -p /etc/agent /var/lib/agent /var/log/agent \
    && chmod 0700 /var/lib/agent \
    && chown -R 10001:10001 /var/lib/agent /var/log/agent

COPY --from=build /out/agent /usr/local/bin/agent
RUN for command in ask status approve reject reply watch; do \
        ln -s /usr/local/bin/agent "/usr/local/bin/$command"; \
    done
COPY config.example.json /etc/agent/config.json
COPY models.json /etc/agent/models.json
RUN chmod 0644 /etc/agent/config.json /etc/agent/models.json

USER 10001:10001
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/agent"]
CMD ["serve"]
