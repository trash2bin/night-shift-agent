# Proposal

## Why

`ТЗ.md` задаёт тестовый вход буквально: `docker compose exec agent ask "<текст задачи>"`,
`status`, `approve`, `reject`, `reply`. `docker compose exec` не применяет `ENTRYPOINT` образа и
запускает первый аргумент как исполняемый файл; сейчас в образе есть только `/usr/local/bin/agent`,
поэтому команда из ТЗ падает с `exec: "ask": executable file not found in $PATH`. Ошибочное
утверждение об `ENTRYPOINT` попало в `design.md` и документацию.

## What Changes

- Добавить в `cmd/agent` диспетчер по `argv[0]`: при вызове через `ask`, `status`, `approve`,
  `reject`, `reply` или `watch` бинарник подставляет соответствующую подкоманду. Это сохраняет
  совместимость с `agent ask ...` и позволяет вызывать команды напрямую.
- В `Dockerfile` положить в `/usr/local/bin` симлинки `ask`, `status`, `approve`, `reject`,
  `reply`, `watch` на `/usr/local/bin/agent`; `ENTRYPOINT`/`CMD` образа не меняются.
- Покрыть диспетчер модульным тестом и проверять в приёмке и стендах именно форму из ТЗ — без
  префикса `agent` перед подкомандой.
- Исправить ошибочные описания вызова CLI в `README.md`, `docs/contracts.md`,
  `openspec/changes/ops-verify-agents/design.md` и его дельте `deployment`.

## Capabilities

### New Capabilities

Нет.

### Modified Capabilities

- `human-channel`: прямой вызов контрактных команд в контейнере.
- `deployment`: симлинки команд образа и неизменная точка входа.
- `test-harness`: приёмка и стенды проверяют буквальную форму вызова из ТЗ.

## Impact

- `cmd/agent`: разбор `argv[0]` до существующего разбора флагов и режимов; поведение `agent <mode>`
  и `serve` не меняется.
- `Dockerfile`: дополнительные симлинки в runtime-слое.
- `scripts/acceptance.sh`, `test/stands/**`: вызовы `exec -T agent <cmd>` вместо
  `exec -T agent agent <cmd>`.
- `README.md`, `docs/contracts.md`, `openspec/**`: точная форма вызова и исправление ошибочных
  утверждений. Формат журнала, плана и решений не меняется.
