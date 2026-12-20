# deployment Specification

## ADDED Requirements

### Requirement: Сборка с pg_query_go/v6

SHALL Сборка агента включает `pg_query_go/v6` через cgo: в build-стадии устанавливаются
`gcc`/`libc6-dev` и `CGO_ENABLED=1`, runtime-образ остаётся `debian:bookworm-slim`; новых
сервисов, сетевых зависимостей и привилегий в compose не добавляется. Бинарник может быть
динамически связан с libc; это документируется в README/стеке. `psql` в образ агента не
добавляется, версия PostgreSQL на target — 12+ (ограничение `--csv`).

#### Scenario: Сборка образа
- **WHEN** собирается `Dockerfile`
- **THEN** бинарник собирается с cgo и `pg_query_go/v6`, runtime-образ не содержит компилятора и psql

#### Scenario: Compose
- **WHEN** выполняется `docker compose config`
- **THEN** сервис `agent` остаётся non-root/без privileged/без новых сервисов, а изменения касаются только build-стадии
