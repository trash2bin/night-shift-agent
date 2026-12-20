# deployment Specification

## Purpose

Фиксирует границу между поставкой агента и тестовыми systemd-стендами: `agent` неprivileged,
а `privileged`/`cgroup: host` допустимы только у target-фикстур с явной документацией.

## Requirements

### Requirement: Поставка agent неprivileged

SHALL Основной `docker-compose.yaml` без профиля `lab` поднимает только `agent` с `read_only: true`,
`cap_drop: ["ALL"]`, `no-new-privileges:true` и без `privileged`/`cgroup: host`. Проверка
`scripts/acceptance_lib.py::check_compose_config` отклоняет конфиг с `privileged: true` или
`cgroup: host` у `agent`.

#### Scenario: Поставка без профиля lab

- **WHEN** проверяющий смотрит `docker compose config --services` без профиля
- **THEN** сервис один — `agent`; у `agent` нет `privileged` и `cgroup: host`, а при попытке их добавить проверка приёмки падает

### Requirement: Target-стенды — документированное исключение

SHALL `target` под профилем `lab` и `test/stands/*/compose.yaml` могут использовать
`privileged: true` и `cgroup: host` только потому, что поднимают systemd и являются тестовыми
фикстурами; это явно написано в `README.md` и `test/stands/README.md`, а отказ от такого
исключения вынесен в отдельный change с заменой systemd-контейнеров.

#### Scenario: Документация исключения

- **WHEN** читатель открывает `README.md` или `test/stands/README.md`
- **THEN** он видит, что `docker compose up` без профиля `lab` не поднимает target и не содержит privileged-сервисов, а systemd-стенды — тестовые фикстуры
