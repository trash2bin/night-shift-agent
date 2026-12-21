# Spec Delta

## ADDED Requirements

### Requirement: Команды образа по имени без префикса

SHALL Runtime-образ содержит в `/usr/local/bin` исполняемые команды `ask`, `status`, `approve`,
`reject`, `reply`, `watch`, ведущие к тому же бинарнику `agent`; `ENTRYPOINT` остаётся
`["/usr/local/bin/agent"]`, `CMD` — `["serve"]`. Запуск контейнера без аргументов по-прежнему
поднимает демон, а `docker compose exec agent <cmd>` работает без обёртки `agent`.

#### Scenario: Команды доступны в образе

- **WHEN** проверяющий выполняет `docker compose exec agent sh -c 'command -v ask status approve reject reply watch'`
- **THEN** каждая команда находится в `PATH` и указывает на общий бинарник агента

#### Scenario: Точка входа не изменилась

- **WHEN** проверяющий смотрит метаданные образа
- **THEN** `ENTRYPOINT` равен `["/usr/local/bin/agent"]`, `CMD` равен `["serve"]`, и запуск контейнера без аргументов поднимает демон
