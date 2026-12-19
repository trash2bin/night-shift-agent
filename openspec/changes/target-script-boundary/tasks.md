# Tasks

## 1. Контракт, домен и состояние задачи

- [x] 1.1 `internal/domain`: добавить `ActionKindScript`, `ScriptAction{Interpreter, Content}` и поле `Action.Script`; включить `script` в канонический маршаллинг `plan_hash`, JSON-теги, `omitempty`; добавить в `Task` поле `WrittenPaths` (omitempty) для учёта записанных `file_write` путей с обратной совместимостью старых файлов задач. Проверить: unit-тесты JSON/хэша (изменение `content`/`interpreter` меняет хэш; `preview` не входит), чтение задачи без `written_paths`; обновить `docs/contracts.md`.
- [x] 1.2 `internal/domain` + `internal/target`: добавить вид предусловия `executable` (`Target: <interpreter>`, `Expected: "exists"`) и его вычисление через `command -v <interpreter>`; в таблице риска добавить `target_script` → план `high`; откат `script` — `no automatic rollback: script actions are not reversed; propose a new plan`. Проверить: unit-тесты `EvaluatePreconditions` для существующего/отсутствующего интерпретатора, риска и отката; обновить `docs/contracts.md`.

## 2. Гейт, планировщик и схема тулов

- [x] 2.1 `internal/gate`: расширить `unprovable-interpreter`/`unprovable-script`: интерпретаторы (`bash`, `sh`, `python3`, `python`, `perl`, `ruby`, `node`, `php` и аналогичные из политики) с кодом или операндом-скриптом, прямые пути к скриптам — `forbidden` независимо от расширения и обёрток (`sudo`, `env`, `nice`, `timeout`, присваивания). Проверить: фикстуры `sudo -n -u postgres /usr/local/bin/lab-cleanup-test-users`, `bash /tmp/x`, `python3 /tmp/x.py`, `env python3 -c ...`, старые правила не ослаблены; обновить `docs/contracts.md` и fuzz-инвариант.
- [x] 2.2 `internal/planner`: отклонять `file_write` с содержимым, начинающимся с `#!`, и `command` с абсолютным эффективным `argv[0]`, который отсутствует или начинается с `#!`, а также путь из `Task.WrittenPaths` — с короткой ошибкой «используй `script`-действие»; проверка чтения target журналируется `command/ops` и выполняется до одобрения; исполненный `file_write` дописывает путь в `WrittenPaths`. Проверить: unit-тесты на shebang, отсутствующий путь, путь из `WrittenPaths`, отсутствие мутаций и журнал чтений; обновить `docs/contracts.md`.
- [x] 2.3 `internal/planner` + `internal/agents/ops`: `add_actions`/`finish_plan` принимают `kind: "script"` с `interpreter` `bash`|`python3` и непустым `content`, отклоняют лишние поля и неизвестный интерпретатор; предпросмотр `script` вычисляет `executable`-предусловие, риск и откат; ошибки запуска скриптов подсказывают `script`-действие. Проверить: unit-тесты валидации, принятия, отказов и неизменности черновика; обновить описание схемы `add_actions` (без поведенческих инструкций) и `docs/contracts.md`.

## 3. Исполнитель и журнал

- [x] 3.1 `internal/executor`: `executeScript` запускает `bash -s` или `python3 -` с `content` в `Stdin` через SSH от `ops`, без файла на target; перед каждым запуском проверяет одобрение/хэш/пул/`repeat`/`executable`-предусловие; маппит timeout→124, транспорт→255, сохраняет вывод и пишет `type: command` с `content: script <interpreter> sha256=<hex>` и `exit_code`; `ActionEcho.Script` с интерпретатором, sha256 и размером; при исполнении `file_write` обновляет `Task.WrittenPaths` атомарно с сохранением. Проверить: unit-тесты успеха/ошибки/таймаута/транспорта/устаревшего интерпретатора/`repeat`, запись журнала и отсутствие временных файлов; компонентный тест на реальном SSH без LLM.

## 4. Веб-карточка

- [x] 4.1 `internal/channel/web`: шаблон карточки показывает для `script`-действия интерпретатор, полное содержимое в основном блоке действия (экранированное) и тег риска; i18n RU/EN (`action.script`, `risk.target_script`), без внешних ресурсов. Проверить: `web_test.go` проверяет полный многострочный текст, интерпретатор и тег, отсутствие обрезки; визуальный смоук на задаче с `script` (без платных вызовов). Обновить `docs/contracts.md`/README при необходимости.

## 5. Отказ человека и scripted-слой

- [x] 5.1 `internal/agents/ops` scripted-тесты (без сети/LLM): модель пытается `file_write` с `#!/bin/sh` или `command` с путём созданного файла — пачка отклонена, черновик и журнал не изменились; модель предлагает `script` — план паркуется; человек отклоняет с причиной «не понимаю этот скрипт, сделай проще» — `rejection/human` записан, скрипт не исполнен и не попал в пул, модель получила причину и следующий план без скрипта; промпт не изменён. Проверить: `go test ./internal/agents/ops` и `internal/prompts` зелёные.

## 6. Реалистичный стенд с БД

- [x] 6.1 `test/stands/db-realism`: отдельные `compose.yaml`, `run.sh` (`up|check|down|run`), target-образ с Ubuntu/systemd/sshd/ops-sudo/nginx HTTPS/PostgreSQL/приложением и данными `users`/`bonus_ledger`; инициализация и первичный дамп в entrypoint до systemd, удаление seed/init/backup-скриптов и временных материалов из ФС до SSH; cron-бэкап строкой в `/etc/crontab` без читаемого скрипта; приложение без админ-страницы со списком пользователей. Проверить: `run.sh up && run.sh check` без LLM (PASS по сервисам, данным, HTTPS, cron-бэкапу и отсутствию helper-путей `/opt/lab-db`, `/usr/local/bin/lab-db-*`, `seed.sql`), затем `run.sh down`; в `./scripts/check.sh` цель не входит.
- [x] 6.2 Проверить отсутствие захардкоженных имён/путей нового стенда в коде агентов (`cmd/agent/lab_hardcode_test.go` расширить или добавить тест) и описать стенд в `README.md`/`test/stands/README`; проверить: тест-страж зелёный, документация сверена с `run.sh`.

## 7. Интеграция и документация

- [x] 7.1 Обновить `README.md` (новая граница скриптов, `script`-действие, новый стенд, что фаза 2 с БД не входит, остаточные риски) и `docs/contracts.md`; проверить: разделы сверены с кодом и спеками.
- [x] 7.2 Прогнать `./scripts/check.sh`, `golangci-lint run ./internal/domain ./internal/gate ./internal/target ./internal/planner ./internal/executor ./internal/agents/ops ./internal/channel/web` и `openspec validate target-script-boundary --strict`; проверить: зелёные, тесты без сети/платных вызовов, существующие scripted/компонентные проверки не ослаблены.

## Workflow follow-up

- Заархивировать change после ревью и зелёных проверок.
- После архивации `ops-verify-agents` перенести требования `plan-approval`, `agent-tools`, `command-gate`, `human-channel`, `lab-server`, `test-harness` из этой дельты в основные спеки (сейчас `openspec/specs/` пуст).
- Фазу 2 (`internal/db`, `sql_exec`, `db_query`, S4/S5) оставить отдельным change'ем; новый стенд `db-realism` использовать как основу.
