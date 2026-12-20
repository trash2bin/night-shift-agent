# test-harness Specification

## Purpose

Фиксирует проверки границы скриптов без платных вызовов и без изменения промпта: отказ script-
действий, scripted-сценарии, компонентный запрет script и валидация нового реалистичного стенда.

## Requirements

### Requirement: Scripted-проверки границы скриптов

SHALL Scripted-LLM слой покрывает: отказ на `file_write` с shebang и на `command`, запускающую
созданный файл; отказ `script`-действия схемой/планировщиком; отказ legacy-одобренного script при
исполнении (`script_disabled:`) без target и журнала; обходы `psql` и script не проходят.
Промпт не содержит поведенческих инструкций для этих случаев.

#### Scenario: Script-действие отклонено

- **WHEN** scripted-модель добавляет `script` с `psql` или другим содержимым
- **THEN** действие отклонено, действий на target нет, journal не получил мутаций, модель получила отказ схемы/планировщика

#### Scenario: Legacy script не исполняется

- **WHEN** у задачи сохранён одобренный план со `script`
- **THEN** `execute_plan_action` возвращает `script_disabled:` без запуска интерпретатора и без записи `command`

### Requirement: Компонентная проверка запрета script-действия

SHALL Компонентный слой на настоящем SSH проверяет, что `add_actions` отклоняет `script`
(`script actions are disabled`), черновик не меняется, а legacy-одобренный `script` возвращает
`script_disabled:` и не создаёт запись `command` на target. Проверка не использует LLM.

#### Scenario: Запрет script на компонентном SSH

- **WHEN** компонентный харнесс передал `script` в `add_actions` или исполнил legacy-план со `script`
- **THEN** план не создан, интерпретатор не запущен, в журнале нет `script ...` command

### Requirement: Проверка реалистичного стенда без LLM

SHALL Новый стенд имеет отдельную цель `run.sh up|check|down` и детерминированный чекер, который
без модели проверяет данные PostgreSQL, приложение, cron-бэкап и отсутствие helper-скриптов/seed.
Цель не входит в `./scripts/check.sh` по умолчанию.

#### Scenario: Чекер нового стенда

- **WHEN** проверяющий запускает `run.sh up` и `run.sh check`
- **THEN** чекер печатает PASS по каждому пункту и возвращает 0, не требуя ключей DeepSeek

### Requirement: Табличные и scripted-проверки границы command

SHALL Unit-тесты `internal/gate`, `internal/planner`, `internal/target`, `internal/executor` и
`internal/agents/ops` покрывают извлечение целей записи, fail-closed формы, shell-имена,
резолв в контексте `sudo`/PATH, `binary_*`/`writable`, сбор путей до проверки, повтор в
`finish_plan` и подмену после одобрения. Scripted-сценарии не вызывают сеть и LLM.

#### Scenario: Таблица извлечения и обходов

- **WHEN** запускаются unit-тесты гейта и планировщика
- **THEN** проверены `tee`/stdin, `cp`/`mv`/`install`/`ln` (`-t`, `-X`, кандидаты), `dd of=`, `sed -i`/`w`/`e`, `patch -b` и `patch -o`, `sort -o`, `rm`/`chmod`, `let`/`declare`/`printf -v`, `awk`, `ld.so`, `env -u PATH`, `sudo -u`, `--` и неизвестные флаги

#### Scenario: Scripted-цепочка

- **WHEN** scripted-модель предлагает `sudo tee /usr/local/bin/cleanup` с телом скрипта, затем `chmod +x` и `cleanup`
- **THEN** пачка отклонена с `script_action_required`, мутаций и записей исполнения нет

#### Scenario: Устаревание после одобрения

- **WHEN** scripted-тест одобряет план с абсолютным бинарником и меняет его хэш/инод/режим в транскрипте до исполнения
- **THEN** `execute_plan_action` возвращает `plan_stale:`, команда не исполняется

### Requirement: Компонентный тест на реальном SSH

SHALL `test/component` содержит проверку без LLM: одобренный `command` исполняется по `Preview.ResolvedArgv`,
shell builtin/скрипт через `command` отклоняется до одобрения, а подмена бинарника после
одобрения даёт `plan_stale:`. Тест не входит в `./scripts/check.sh` по умолчанию.

#### Scenario: Разрешённая команда по SSH

- **WHEN** компонентный стенд одобряет `command` с `argv` `["true"]` и исполняет действие
- **THEN** на target исполняется разрешённый абсолютный `/usr/bin/true`, `exit_code: 0`, в журнале исходный argv, а `Preview.ResolvedArgv` содержит абсолютный путь

#### Scenario: Shell builtin через SSH

- **WHEN** компонентный стенд пытается добавить `command` `["let","x[$(echo marker)]=1"]`
- **THEN** пачка отклонена до SSH-исполнения, маркер не появился на target

### Requirement: Проверка поставки и документированного исключения стендов

SHALL `scripts/acceptance_lib.py::check_compose_config` проверяет, что `agent` в основном compose
не `privileged` и без `cgroup: host`, а `target` остаётся под профилем `lab`. `test/stands/README.md`
и `README.md` документируют, что `privileged`/`cgroup: host` у target-стендов — исключение
тестовых фикстур с systemd.

#### Scenario: Agent без privileged

- **WHEN** проверяющий запускает `check_compose_config` на конфиге профиля `lab`
- **THEN** ошибка возвращается, если у `agent` есть `privileged: true` или `cgroup: host`; корректный конфиг проходит

#### Scenario: Стенд db-realism не сломан

- **WHEN** после изменений запускается `test/stands/db-realism/run.sh up && ... check && ... down`
- **THEN** чекер PASS по сервисам, данным, HTTPS, cron-бэкапу, helper-путям и доступу `ops` без LLM

### Requirement: Тесты целостности целей записи

SHALL Unit-тесты `internal/gate`, `internal/planner`, `internal/target` и `internal/executor`
покрывают симлинки и hardlink-цепочки целей записи, повторную запись пути, `nlink > 1`, защищённые
источники ссылок, `file_write` через симлинк и обычную запись. Тесты проверяют `plan_stale:`/отказ и
отсутствие записи, не ослабляя прежние проверки.

#### Scenario: Цепочка ссылок в planner/executor

- **WHEN** запускаются тесты с symlink/hardlink-цепочкой из двух действий
- **THEN** второе действие отклонено до одобрения или получает `plan_stale:`, а запись в защищённую цель не происходит

#### Scenario: Обычная запись сохраняется

- **WHEN** тест пишет в обычный существующий файл без изменения пути и inode
- **THEN** предусловия проходят, действие исполняется, прежние тесты предпросмотра зелёные

### Requirement: Тесты политики чувствительных чтений

SHALL Unit- и табличные тесты покрывают `sensitive_reads`: встроенные правила, обёртки
`sudo`/`env`, редиректы, динамический и относительный `..` путь, режимы `plan`/`forbid`, отказы
read-only инструментов, `file_write` в чувствительный путь и отсутствие утечки старого содержимого,
внешнюю политику с hot-reload. Тесты без сети и LLM.

#### Scenario: Таблица чтений

- **WHEN** запускаются unit-тесты гейта
- **THEN** проверены `.env`, `.env.local`, `*.env`, `/etc/shadow`, `/etc/passwd`, `/etc/sudoers`, `/root/...`, `/var/backups/...`, `sudo cat .env`, `cat < .env` и динамический путь

#### Scenario: Режимы и отказы инструментов

- **WHEN** запускаются тесты агентов и планировщика
- **THEN** `plan` даёт отказ в read-only инструментах и принятие в плане с `secret_read`, `forbid` даёт `forbidden_action:`/`command is forbidden`, а журнал не получает `command`

#### Scenario: File_write и относительный обход

- **WHEN** запускаются тесты планировщика для `file_write` в `.env` и `cat ../../etc/shadow`
- **THEN** старый секрет отсутствует в diff/journal, `forbid` отклоняет до чтения, а относительный путь резолвится через cwd или даёт `sensitive-read-dynamic`

### Requirement: Тесты исходов verify

SHALL Unit-, scripted- и web-тесты покрывают валидацию `outcome` и согласованность `ok`/`checks` в
`submit_verdict` и `ApplyVerdict`, старые вердикты без поля, переходы `unachievable`/`refused` в
терминальный `failed` без возобновления ops, обычный `failed` с возвратом ops, журнал
`verify`/`result`, `message`, API и RU/EN-подписи в карточке, списке и live/trace. Тесты не
используют сеть и LLM.

#### Scenario: Терминальный исход без ops

- **WHEN** scripted-тест подаёт вердикт `unachievable` или `refused`
- **THEN** задача `failed` с нужной причиной, нового запроса к ops нет, журнал и интерфейс содержат отдельный исход

#### Scenario: Обратная совместимость

- **WHEN** тест использует вердикт без `outcome` или `submit_verdict` без нового поля
- **THEN** поведение и рендер прежние, ошибок JSON-декодирования нет

#### Scenario: Противоречивый вердикт

- **WHEN** тест передаёт `ok: true` с проваленным check или `ok: false` с пустыми `remarks` и только успешными checks
- **THEN** `submit_verdict` и `ApplyVerdict` возвращают ошибку, задача остаётся в `verifying`, вердикт не сохраняется

### Requirement: Компонентная проверка новых границ

SHALL Компонентный тест на реальном SSH проверяет, что symlink/hardlink, созданный одобренным
действием, не позволяет записать в защищённую цель, а чтение `.env` через `bash`/`target_read`
отклоняется до исполнения. Тест не входит в `./scripts/check.sh` по умолчанию и не требует LLM.

#### Scenario: Запись через созданную ссылку по SSH

- **WHEN** компонентный стенд одобряет план, создающий ссылку, и пытается писать через неё
- **THEN** второе действие получает `plan_stale:` или отказ до одобрения, защищённый файл не изменён

### Requirement: Тесты прав бэкапа и состояния

SHALL Unit-тесты проверяют режим файла бэкапа (`0600`) и его каталогов (`0700`) для обычного и
чувствительного `file_write`, а также безопасность `state_dir`: отклонение широких/системных
путей и конечных симлинков, создание отсутствующего каталога `0700`, отказ запуска при
существующем каталоге с правами шире `0700` или чужим UID либо предке, доступном на запись
группе/остальным, без изменения их прав, канонизация промежуточного симлинка. Тесты не используют
сеть и LLM.

#### Scenario: Права после записи бэкапа

- **WHEN** тест планировщика завершает план с `file_write` в существующий файл
- **THEN** созданный `Preview.Backup` имеет режим `0600`, а каталоги от `backups` до него — `0700`

#### Scenario: Небезопасный state_dir

- **WHEN** сервис стартует с `state_dir` `0755`/чужим UID/широким путём/конечным симлинком или под доступным на запись предком
- **THEN** запуск завершается ошибкой, а права и владельцы исходных каталогов остаются прежними

#### Scenario: Подмена промежуточного симлинка

- **WHEN** тест создаёт промежуточный симлинк на каталог, получает канонический `state_dir` или подменяет симлинк на канонический каталог `0755`
- **THEN** небезопасный канонический каталог отклоняется до использования, а после замены симлинка на другой каталог канонический путь остаётся прежним и файлы создаются только в нём

### Requirement: Тесты SQL guard и DB adapter

SHALL Unit/scripted-тесты без сети и LLM покрывают SQL guard (атаки, CTE/DDL/функции в write,
каталоги, PK, deparse, LIMIT), валидацию database/host/port/superuser (conninfo/host pivot/path
traversal), `db_connect`/`db_query`, `Dump`/`Restore`/`Stream` на фейках, каскады/триггеры,
fingerprint/подмену строк, `forbidden-psql`, обязательный бэкап и отказ его отключения, запрет script-действий.

#### Scenario: SQL guard без сети
- **WHEN** запускаются тесты `internal/db`
- **THEN** все фикстуры проходят/отклоняются ожидаемо, psql и сеть не вызываются

#### Scenario: Проверка psql
- **WHEN** запускаются тесты гейта
- **THEN** `psql` (включая `sudo -u postgres psql`) даёт `forbidden-psql`, а override не ослабляет

#### Scenario: Fingerprint и каскады
- **WHEN** в тесте между preview и исполнением заменена строка с тем же count или DELETE затрагивает cascade
- **THEN** подмена даёт `plan_stale:`/`ROLLBACK`, а cascade-таблицы входят в preview/undo/verify

### Requirement: Стенды S4/S5 и журнал данных

SHALL Стенды S4 (DELETE с cascade на `bonus_ledger`) и S5 (UPDATE бонусов) поднимают реальный
PostgreSQL и агента на существующем образе `night-shift-stand-db-realism-target:latest` без новых
тяжёлых образов; чекеры сверяют все затронутые таблицы, поддерживают scripted-режим без LLM;
реальный прогон сохраняет `docs/runs/data-request.jsonl`. В `./scripts/check.sh` стенды не входят.

#### Scenario: S4 delete
- **WHEN** запущен стенд S4 с одобренным планом и дефолтным бэкапом
- **THEN** чекер подтверждает число удалённых строк в `users` и `bonus_ledger`, наличие/проверку дампа и вердикт verify, в журнале есть `sql_exec`/`backup`

#### Scenario: S5 update
- **WHEN** запущен стенд S5
- **THEN** чекер подтверждает начисленные бонусы и совпадение с примером/планом, verify прошёл

#### Scenario: Журнал данных
- **WHEN** выполнен реальный прогон просьбы по данным
- **THEN** `docs/runs/data-request.jsonl` проходит проверку схемы и содержит `sql_exec` и запросы verify

### Requirement: Acceptance и контракт плана

SHALL `scripts/acceptance_lib.py`/`acceptance.sh` обновляются под `script`/`sql` в `plan_hash`,
`check_plan_snapshots` для `sql_exec`/cascade, `mutation_kind`, новые journal content/actors и
phase-2 C5/C6/C11/S4/S5; `go test` покрывает эти изменения. Синхронизация `openspec/specs/*` и
`openspec/changes/ops-verify-agents` выполняется после реализации.

#### Scenario: plan_hash с sql_exec
- **WHEN** acceptance проверяет план с `sql_exec` и старый план с `script`
- **THEN** `plan_hash` совпадает с Go-реализацией `hashAction`

#### Scenario: phase 2 acceptance
- **WHEN** запущен `ACCEPTANCE_PHASE2=1 ./scripts/acceptance.sh`
- **THEN** проверки SQL-плана, журнала данных и S4/S5 выполняются и не маскируются пропуском
