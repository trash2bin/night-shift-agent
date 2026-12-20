# Стенды

Каталог `test/stands/<scenario>/` содержит отдельный compose-проект с общим `target` или
собственным образом; общие помощники лежат в `common/`.

## Документированное исключение: privileged и cgroup у target-стендов

Стенды в `test/stands/*` и учебный `target` под профилем `lab` в корневом `docker-compose.yaml`
поднимают systemd (и проверяют системные сценарии), поэтому их compose-файлы используют
`privileged: true` и `cgroup: host`. Это **тестовые фикстуры**, а не поставка агента: основной
`docker compose up` без профиля `lab` поднимает только сервис `agent`, который остаётся
непривилегированным (`read_only`, `cap_drop: ALL`, `no-new-privileges`, без `privileged` и
`cgroup: host`). `scripts/acceptance_lib.py::check_compose_config` проверяет отсутствие
`privileged: true` и `cgroup: host` у `agent` и отклоняет такую поставку. Полный отказ от
`privileged`/`cgroup: host` у стендов с systemd требует отдельного change с заменой
systemd-контейнеров и в этот change не входит.

## Сценарные стенды с агентом

`s1-nginx-down`, `s2-missing-env`, `s3-crash-loop`, `s6-rejected-plan`,
`s7-log-instruction`, `s8-stale-plan`, `w1-web-channel`:

```sh
./test/stands/<scenario>/run.sh
./test/stands/<scenario>/run.sh check [task-id]
./test/stands/<scenario>/run.sh down
```

Для запуска нужны Docker, `.env` с `DEEPSEEK_API_KEY`/`DEEPSEEK_BASE_URL` и ключ из
`scripts/lab-key.sh`. Чекеры детерминированы и не вызывают модель.

## db-realism

`db-realism` — отдельный target без LLM: Ubuntu 24.04 с systemd, `sshd`, `ops` с `sudo`,
nginx HTTPS, PostgreSQL и приложением `store-app`. Данные `users`/`bonus_ledger` создаются в
`entrypoint.sh` до запуска SSH/systemd, установочный скрипт удаляется из файловой системы;
cron-бэкап задан строкой в `/etc/crontab` без читаемого скрипта, приложение не имеет
админ-страниц со списком пользователей. Helper-пути учебного `lab/target`
(`/opt/lab-db`, `/usr/local/bin/lab-db-*`, `lab_app.py`, `lab-app.env`) отсутствуют.

```sh
./test/stands/db-realism/run.sh up
./test/stands/db-realism/run.sh check
./test/stands/db-realism/run.sh down
./test/stands/db-realism/run.sh run
```

`up` собирает образ при отсутствии (принудительно — `STAND_FORCE_BUILD=1`); `check` печатает
`PASS`/`FAIL` по сервисам, данным, HTTPS, cron-бэкапу, отсутствию helper-скриптов и доступу `ops`.
Цель не входит в `./scripts/check.sh`.

## wrv-boundaries

`wrv-boundaries` — детерминированный target без LLM для границ change
`write-read-verify-boundaries`: Ubuntu с systemd, `sshd`, `ops` с `sudo`, порт SSH
`127.0.0.1:2223` (переопределяется `WRV_SSH_PORT`), compose-проект
`night-shift-stand-wrv-boundaries`. Go-драйвер под тегом `wrvstand` использует реальные
`gate.Reloader` (встроенная политика и внешняя политика с `mode: forbid`), `planner`,
`executor`, ops/verify-тулбоксы и scripted-оркестратор поверх SSH:

```sh
./test/stands/wrv-boundaries/run.sh up
./test/stands/wrv-boundaries/run.sh check [sensitive|integrity|outcomes]
./test/stands/wrv-boundaries/run.sh down
./test/stands/wrv-boundaries/run.sh run [group]
```

Группы проверок: `sensitive` — классификация и отказы чтения секретов (`cat`, glob,
`env -C`, `sudo -D`, `cp`, `base64`, `install`), plan/forbid, ops/verify `bash` и мост
`target_read` без записи `command` в журнал; `integrity` — запрет источников ссылок,
symlink/hardlink-цепочек, pre-existing симлинков, `nlink > 1`, `plan_stale` при подмене цели
`file_write` и обычные записи; `outcomes` — валидация `submit_verdict` и терминальные исходы
`unachievable`/`refused` в scripted-оркестраторе с реальным SSH, журналом, API и веб-рендером.
Проверка `ordinary cp/ln to new destination accepted (real-target candidate regression)`
фиксирует известную регрессию: на реальной ФС кандидат `dest/base(src)` у несуществующего
назначения даёт `readlink -f` exit 1 и план `cp src newdest`/`ln -s src newlink` отклоняется.
Цель не входит в `./scripts/check.sh`.

## s4-delete-cascade и s5-update-bonus

Детерминированные стенды данных для change `database-access-boundary`: scripted-режим без LLM и
режим `run-llm` с реальным агентом. Оба используют только готовый локальный образ
`night-shift-stand-db-realism-target:latest` (без `build` и без pull: при отсутствии образа
стенд завершается ошибкой с подсказкой собрать `db-realism`), поднимают `target` с
`privileged: true`, `cgroup: host`, `/sbin/init` и пробросом SSH только на loopback: S4 —
`127.0.0.1:2224` (переопределяется `S4_SSH_PORT`), S5 — `127.0.0.1:2225` (`S5_SSH_PORT`).
Compose-проекты: `night-shift-stand-s4-delete-cascade` и `night-shift-stand-s5-update-bonus`.
В базе `storeapp` уже есть `users` (7 строк, 3 с `is_test = true`) и `bonus_ledger` с
`ON DELETE CASCADE`. Для `run-llm` в compose добавлен сервис `agent` на образе
`night-shift-stand-agent:latest` (он должен быть собран из текущего дерева:
`docker build -t night-shift-stand-agent:latest .`), с конфигом
`test/stands/common/db-agent-config.json` (`db_default_database=storeapp`) и ключом из `.env`;
для scripted-режима LLM и ключ не нужны.

- **S4** — `DELETE FROM users WHERE is_test = true`: удаляются 3 тестовых пользователя, каскадом
  исчезает строка `bonus_ledger` пользователя `qa.two@example.test`; остальные пользователи
  (`anna`, `boris`, `clara`, `dmitry`) и их ledger-строки не меняются.
- **S5** — `UPDATE users SET bonus_balance = bonus_balance + 100 WHERE email IN
  ('anna@example.com', 'boris@example.com')`: `anna` 120 → 220, `boris` 40 → 140, остальные
  пользователи и `bonus_ledger` не тронуты.

Общий Go-драйвер лежит в `test/stands/common/dbdatastand` под тегом сборки `dbdatastand` и
собирает реальные `target.NewSSH`, `db.NewReader`, `db.NewWriter`, `gate.Reloader`, `planner`,
`executor`, `journal`, `memory`, `store` и `orchestrator.Service` с `agentygo/llm.ScriptedClient`
(без сети и без `DEEPSEEK_API_KEY`). Scripted-ход: `db_connect` → `start_plan` → `add_actions`
(`sql_exec`) → `finish_plan` → `awaiting_approval`; в этот момент task JSON сохраняется как
plan snapshot; затем одобрение через `TaskService` (бэкап обязателен, `delete_backup_after_verify=false`),
`execute_plan_action` (бэкап дампа, проверка восстановлением,
undo-лог), финальный ответ, verify с read-only `db_query` и `submit_verdict ok: true` → `done`.
После прогона чекер проверяет фактические строки `storeapp`, бэкап в state volume
(`<state>/backups/<task>/db/<plan_id>/storeapp/local-0.dump`, `.meta.json` с `verified: true`,
sha256/размер), undo-лог, task/journal и запускает `scripts/acceptance_lib.py`
(`check-plan-snapshot --require-sql`, `check-data-journal`, `check-done-task`).

```sh
./test/stands/s4-delete-cascade/run.sh up
./test/stands/s4-delete-cascade/run.sh check [task-id]
./test/stands/s4-delete-cascade/run.sh down
./test/stands/s4-delete-cascade/run.sh run
./test/stands/s5-update-bonus/run.sh run
```

`run` печатает `PASS`/`FAIL` по проверкам и в конце `PASS: night-shift-stand-...`/`FAIL: ...`,
возвращает код 0/1. Env окружения: `STAND_STATE_DIR` (по умолчанию `test/stands/<stand>/.state`,
очищается перед `run`), `STAND_TASK_ID` (по умолчанию `1`), `STAND_CAPTURE_PLAN`,
`STAND_CAPTURE_JOURNAL`, `STAND_CAPTURE_TASK` (если заданы, драйвер пишет plan snapshot в момент
`awaiting_approval`, journal и task JSON после `done`); `STAND_KEEP=1` оставляет контейнер после
`run`. `check [task-id]` проверяет БД через `docker compose exec target` (target должен быть
поднят) и артефакты в `STAND_STATE_DIR`.

Режим реального LLM: `run-llm` (или `STAND_LLM=1 ./test/stands/<stand>/run.sh run`). Нужны
`.env` с `DEEPSEEK_API_KEY`/`DEEPSEEK_BASE_URL` (для Polza —
`DEEPSEEK_BASE_URL=https://polza.ai/api/v1`) и собранный образ
`night-shift-stand-agent:latest`; скрипт поднимает `agent`+`target`, создаёт задачу, ждёт
`awaiting_approval`, сохраняет plan snapshot из `/var/lib/agent/tasks/<id>.json`, одобряет план
с дефолтными флагами бэкапа, ждёт `done`, копирует state/journal из контейнера в
`STAND_STATE_DIR`, затем запускает `checker.py` и acceptance-проверки. S5 в LLM-режиме
формулирует задачу так, чтобы менялся только `users.bonus_balance` (без `bonus_ledger`).
`check [task-id]` проверяет и артефакты LLM-прогона (пути `/var/lib/agent/...` в журнале
сопоставляются с `STAND_STATE_DIR`). Реальные журналы и снимки планов прогонов —
`docs/runs/data-request.jsonl` / `docs/runs/data-request-plan.json` (S4) и
`docs/runs/data-request-s5.jsonl` / `docs/runs/data-request-s5-plan.json` (S5).
`STAND_KEEP=1` оставляет контейнеры для осмотра;
после `run-llm` без него контейнеры останавливаются. Стенды не входят в `./scripts/check.sh`;
запуск S4/S5 в приёмке включается `ACCEPTANCE_PHASE2=1 ./scripts/acceptance.sh`.
