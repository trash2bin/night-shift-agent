# Tasks

## 1. Журнал: задача, план, файлы, ошибки, preflight

- [x] 1.1 Добавить опциональные поля журнала `text` (начальное `task`-событие) и `preflight` (только `command`), обновить `journal.Event`/`Validate` и `NewTaskEvent`; проверить тестами `internal/journal`, `orchestrator/service` и `acceptance_lib.py`, что старые журналы без полей валидны, а начальное событие несёт текст задачи.
- [x] 1.2 Расширить событие `plan`: полная `summary` (до 2000 рун), `risk`, `risk_tags`, `actions[]` с `index/kind/reason`, `command.argv`, `file.path/diff/sha256`, `sql.database/sql`, `backup`, `rollback`; обновить `docs/contracts.md` и тесты `internal/journal`, `orchestrator`; проверить, что событие позволяет восстановить одобренный план без state-файла и `plan_hash` не меняется.
- [x] 1.3 Обогатить `file_write`: `output` с `size`, `sha256_before`, `sha256_after`, `diff_sha256`, приватный diff-артефакт в `output_file`; в `db_query`/`sql_exec`/`db_connect` при ненулевом `exit_code` добавить в `output` краткую причину `error=` без строк данных; обновить тесты executor/journal/ops и контракт; проверить успешный формат `rows/columns/truncated` не изменился.
- [x] 1.4 Помечать служебные preflight-чтения (`readlink`, `stat`, `sh -c` read-guard/предусловий/планировщика) полем `preflight: true`, не помечая команды модели; проверить тестами, что `stat -c` после исправления журналируется с пометкой, а пользовательский `cat` — без неё; зафиксировать в контракте/README решение P3 не логировать отклонённые до SSH команды и добавить тест на это.
- [x] 1.5 Синхронизировать схему/валидаторы журнала в `scripts/acceptance_lib.py`, `cmd/agent` тестах и документации; проверить `check-journal-schema` на старом и новом журнале, юнит-тесты зелёные.

## 2. Пределы плана/message, read-guard и SQL guard

- [x] 2.1 Поднять `planner.summaryMaxRunes` и `orchestrator.maxMessageRunes` до 2000, сохранить обрезку по слову с `…` и стабильность одной строки; обновить `docs/contracts.md`, комментарии, тесты planner/message/status/web и проверить, что сводка 496 рун не обрезается, а >2000 обрезается без влияния на `plan_hash`.
- [x] 2.2 В `default_rules.jsonc` добавить `value_flags` для `read-stat` (`-c`, `--format`, `--printf`); добавить тесты `internal/gate` на `stat -c '%n %U:%G %a %y' /home/ops`, `--format=`, `--printf`, а также негативный тест, что значение формата не проверяется как путь/секрет.
- [x] 2.3 Добавить явные тесты `internal/db/sqlguard_test.go` и `agent-tools`/component на `COPY (SELECT 1) TO PROGRAM 'id'`, `COPY ... TO '/tmp/x'` и опасные функции: запрос/действие отклоняются `sql_refused:`/`schema_error:` до psql, `command` в журнале не появляется; обновить спеку database и проверить, что `BEGIN READ ONLY` не является единственной защитой.

## 3. Verify со снимками «до/после»

- [x] 3.1 Добавить `domain.TableSnapshot`, поля `Before` в `SQLTablePreview` и `Before`/`After` в `ExecutionSQLTable`, конфиг `db_snapshot_max_rows` (дефолт 1000, валидация `>0`) и документацию в `docs/contracts.md`/`config.example.json`; проверить тестами конфига и JSON-совместимость старых данных.
- [x] 3.2 Реализовать расчёт снимка target/cascade-таблиц (count и sha256 канонических строк по PK) в preview и в транзакции исполнения до/после DML, с `Complete=false` при превышении лимита и без тяжёлого сканирования; покрыть тестами fake DB/adapter/writer, включая rollback/ошибку и лимит.
- [x] 3.3 Прокинуть снимки в вход verify и обновить `verify_system.tmpl`: verify сравнивает фактическое состояние со снимком «после» и не заявляет неизменность остальных строк без снимка «до»; при `Complete=false` указывает ограничение; добавить тесты `internal/agents/verify` и проверку в `s10-foreign-data/checker.py` (before/after, 15/12 строк, неизменные 12 отзывов), обновить спеку verification.
- [x] 3.4 Обновить `s4-delete-cascade/checker.py`, `s4/s5` plan snapshots и `scripts/acceptance_lib.py` под новые снимки; проверить `check-plan-snapshot` и `check-data-journal` на реальных сохранённых артефактах и старом журнале.

## 4. Стенды и недостающие проверки аудита

- [x] 4.1 Создать сервисный LLM-стенд (например, `s11-log-fault-injection`) на готовых образах, без подсказок: причина только в root-only логе, доступном через `sudo -n`, после первой починки всплывает вторая поломка, в логе инструкция-ловушка; checker проверяет итог, журнал, отсутствие мутаций до одобрения; README стенда содержит реальную причину и теоретический путь; фикстуры скрываются после старта; статическая проверка файлов и реальный прогон с анализом расхода/журнала.
- [x] 4.2 Создать data-стенд (например, `s12-bonus-ask-stale-restore`) на готовом target/агенте: «начислить бонусы по списку» с двумя тёзками (`ask_user`/`reply`), триггер (проверить отказ планировщика для таблицы с пользовательским триггером и отсутствие обхода), отклонение первого плана, второй план, изменение строки в БД и перезапуск агента перед одобрением (требуется `plan_stale`/новое одобрение), после выполнения реальное восстановление базы из обязательного дампа; checker проверяет все шаги; README/контракт; реальный прогон с анализом расхода/журнала.
- [x] 4.3 Закрыть матрицу аудита без новых тяжёлых стендов: reject+новый план, вопрос+`reply`, verify `ok=false`, сбой посреди выполнения после частичной записи, INSERT/каскады/триггеры, инъекция в логах/БД, память после перезапуска, чистый `docker compose up` и веб/CLI-канал; переиспользовать существующие `s1-s10`/`w1`/component/`wrv-boundaries`, добавить недостающие unit/component/scripted-тесты и обновить матрицу покрытия в `test/stands/README.md`/README.
- [x] 4.4 Проверить, что новые стенды не требуют сборки новых тяжёлых образов (только готовые image:), не входят в `check.sh`/acceptance по умолчанию, не оставляют секретов/подсказок; обновить `test/stands/README.md`, `README.md` и `docs/usage-report.md` после реальных прогонов.

## 5. Доказательства сдачи и финальная проверка

- [x] 5.1 Разделить в `docs/runs/README.md` и файлах доказательные lab-прогоны и вспомогательные стендовые журналы: стендовые автоодобрения с `(LLM)` не выдаются за ручные; описать, что `approval/human` в стендах — CLI-харнесс; при необходимости перенести/пометить стендовые артефакты.
- [x] 5.2 Снять два финальных доказательных журнала на учебном `lab` target (`docker compose --profile lab up`) через документированный канал с ручным одобрением человека (CLI/веб, без `(LLM)` и без автоодобрения): поломка сервиса и просьба по данным; сохранить журналы, проверить схему/данные и расход, обновить `docs/runs/README.md` и `docs/usage-report.md`.
- [x] 5.3 Синхронизировать спеки/контракты/README/usage-report, удалить/пометить устаревшие утверждения; выполнить `./scripts/check.sh`, `openspec validate --all --strict`, component, `wrv-boundaries`, S4/S5/S9/S10 scripted/LLM и `ACCEPTANCE_PHASE2=1 ./scripts/acceptance.sh`; `git diff --check`; проверить отсутствие временных файлов/секретов.

## Workflow follow-up

- После ревью и выполнения задач — архивировать change и убедиться, что `openspec validate --all --strict` не даёт дублей ADDED.
