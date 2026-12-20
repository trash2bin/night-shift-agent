# Tasks

## 1. Контракты, конфигурация, зависимости и проводка

- [x] 1.1 `docs/contracts.md`: зафиксировать `db.Reader`/`db.Writer` и `target.Streamer`, `db_connect`/`db_query`/`sql_exec`, `SQLAction`/`SQLPreview`/`SQLTablePreview`, `ExecuteResult`, `ExecutionSQLFact`, поле `delete_backup_after_verify` и обязательный бэкап, journal-строки и акторы (`system` для `backup delete`), точные правила хэша/`plan_hash`, лимиты/дефолты `db_*`, `forbidden-psql`; убрать устаревший `SET LOCAL ROLE` и `Adapter` как единственный интерфейс.
- [x] 1.2 `internal/config`: добавить и провалидировать `db_default_host`, `db_default_port`, `db_default_database`, `db_superuser`, `db_allowed_hosts`, `db_query_max_rows`, `db_preview_examples_max`, `db_max_rows_per_action`, `db_statement_timeout`, `db_lock_timeout`, `db_idle_in_transaction_timeout`, `db_query_timeout`, `db_exec_timeout`, `db_dump_timeout`, `db_restore_timeout`, `db_dump_lock_timeout`; обновить `config.example.json` и тесты дефолтов/ошибок (невалидные database/superuser/port/host/отрицательные лимиты).
- [x] 1.3 `go.mod`/`go.sum`: добавить `github.com/pganalyze/pg_query_go/v6` и protobuf (версия из стека/манифеста, без дублирования в коде); `GOWORK=off go mod tidy`; `go build ./...`.
- [x] 1.4 `Dockerfile`: build-стадия `CGO_ENABLED=1` + `gcc`/`libc6-dev`, runtime `debian:bookworm-slim`; обновить `README.md`/`docs/stack.md` о динамической libc, отсутствии новых сервисов/образов.
- [x] 1.5 `cmd/agent/importrules_test.go`: `internal/db` без вложенных подпакетов; `db` может импортировать `domain`/`config`/`target`/`pg_query_go`/`protobuf`; `planner`/`executor`/`agents/*` могут импортировать `db`; `db` не импортирует `executor`/`agents`/`orchestrator`. Обновить тест и негативные примеры.
- [x] 1.6 `internal/prompts`: новые шаблоны описаний `db_connect`/`db_query`/`sql_exec`, обновить `ops_system.tmpl`, `verify_system.tmpl`, `add_actions_description.tmpl`, `execute_plan_action_description.tmpl`, `prompts.go`; `literals_test.go` зелёный, короткие ошибки тулов — литералы ≤150 рун.
- [x] 1.7 Проводка: `cmd/agent/serve.go`, `internal/orchestrator/runtime.go`, `ops.Limits`/`verify.Limits`, создание `db.Reader` для тулов/verify/planner и `db.Writer` только для executor, передача `target.Streamer`; тесты сборки зависимостей/запуска.

## 2. SQL guard (`internal/db`, без подпакета)

- [x] 2.1 `internal/db/sqlguard*.go`: разбор `pg_query_go/v6` (protobuf-рефлексия по образцу `../safe-text2sql/internal/sqlguard`), один оператор, `Deparse` + повторный разбор `verifyCanonical`, закрытые allowlist узлов/операторов/типов/функций для read.
- [x] 2.2 `CheckRead(sql, maxRows)`: простой `SELECT` без CTE/подзапросов/set ops/окон/locking/`SELECT INTO`; запрет `pg_authid`/`pg_shadow`/`pg_user_mappings`/`pg_largeobject`/`pg_toast` (включая неквалифицированные имена) и опасных функций; обёртка `SELECT * FROM (<canonical>) AS agent_query LIMIT max+1`, повторный разбор, `truncated` по max+1.
- [x] 2.3 `CheckWrite`: однотабличные `INSERT VALUES` (явный список колонок, константы/арифметика без функций), `UPDATE ... WHERE`, `DELETE ... WHERE`; запрет системных схем, алиасов, CTE/подзапросов/`RETURNING`/`ON CONFLICT`/`FROM`/`USING`, функций во всех write-выражениях, UPDATE PK; пустой WHERE отклоняется; возврат метаданных `{Kind,Table,Schema,WhereSQL,Columns,Values,PrimaryKey}`.
- [x] 2.4 Тесты фикстур атак: многооператорные, `WITH d AS (DELETE ...)`, `EXPLAIN ANALYZE DELETE`, `SELECT INTO`, `FOR UPDATE`, `pg_read_file`/`dblink`/`nextval`/`pg_sleep` в SELECT и в UPDATE SET/WHERE/DELETE WHERE, `pg_authid`/`pg_shadow` неквалифицированно и с `pg_catalog`, `COPY`, `SET`, DDL, `INSERT ... SELECT`, `UPDATE ... FROM`, `DELETE ... USING`, алиасы, UPDATE PK, системные схемы; проверить, что исполняется только deparse-строка.
- [x] 2.5 Fuzz/инварианты: никакой write не проходит `CheckRead`, `CheckWrite` не пропускает опасные функции/системные схемы, ошибки короткие и детерминированные.

## 3. `psql`-микрофайл в гейте

- [x] 3.1 `internal/gate/psql.go`: распознавание `psql` в эффективном argv после снятия обёрток (`sudo`/`env`/…), правило `forbidden-psql`, подсказка `use db_connect/db_query; change data via an sql_exec plan action`; убрать `psql` из `forbidden-database` в `default_policy.jsonc`.
- [x] 3.2 Тест-режим: отдельного тестового режима с отключением правила нет; `psql` всегда даёт `forbidden-psql`, не входит в read-allowlist, override/пайплайн/`sudo -u postgres psql` не ослабляют.
- [x] 3.3 Обновить тесты `gate`/`override`/`fuzz` под `forbidden-psql`; `dropdb`/`createdb`/`createuser`/`pg_dump`/`pg_restore` остаются `forbidden-database`; проверить, что сообщение не называет `sql_exec` тулом.
- [x] 3.4 Зафиксировать в `openspec/changes/ops-verify-agents/{design.md,tasks.md}`: спайк 15.0/15.0a не блокирует этот change (объём фазы 2 зафиксирован research + этим change; тег используется только в тестовой сборке); исправить устаревшее «девятый тул»/фаза 2.

## 4. Транспорт, DB adapter и тулы

- [x] 4.1 `internal/target`: отдельный опциональный `Streamer` (`Stream(ctx, Command, stdin io.Reader, stdout, stderr io.Writer) (Result,error)`); `SSH.Stream` через один сеанс с pipe-потоками и контекстом; фейк в `scriptedTarget`; `Reader`/`Executor` не расширяются, существующие фейки не ломаются; тесты на поток/таймаут/ошибку.
- [x] 4.2 `internal/db`: `Reader` (`Discover/Query/Preview`) поверх `target.Reader`, `Writer` (`Execute/Dump/Restore`) поверх `target.Executor`+`target.Streamer`; валидация database/host/port/superuser, `sudo -n -u <db_superuser> psql`, дефолты из конфига; `fakeReader`/`fakeWriter`.
- [x] 4.3 `Reader.Query`: one-shot `psql -X -q -w -v ON_ERROR_STOP=1 --csv -d <db> [-h/-p]` со stdin-скриптом `BEGIN READ ONLY; SET LOCAL statement_timeout/lock_timeout/idle_in_transaction_session_timeout; <canonical>; COMMIT;`, проверка `server_version_num` ≥ 120000, `--csv` + `encoding/csv` (`NULL`→пустая строка, дубли колонок, обрыв последней строки при truncation), лимит строк `db_query_max_rows`/вывода `read_output_cap`, ошибки psql как результат с `exit_code/stderr`.
- [x] 4.4 `Reader.Discover`: probe `current_database/current_user/version`, список баз `pg_database WHERE NOT datistemplate`; `db_connect` возвращает `connected=true|false`; неудачное подключение логируется как `command` с `exit_code`, отказ валидации — `schema_error:` до psql.
- [x] 4.5 `Writer.Dump`/`Restore`: `pg_dump -Fc -Z1 --no-owner --no-privileges --lock-wait-timeout=<config> -d <db> [-h/-p]` через `Stream` в temp+rename state volume (`0700`/`0600`, `sha256`/размер, meta.json с verified), отдельный контекст `db_dump_timeout`/`db_restore_timeout`; `Restore` — `createdb --template=template0`, `pg_restore --no-owner --no-privileges --exit-on-error --dbname <tempdb>` с дампом на stdin, `dropdb --if-exists` в defer; тесты на фейке.
- [x] 4.6 `Writer.Execute`: интерактивный `psql` через `target.Stream`, `BEGIN; SET LOCAL...;`, блокировка/чтение before-image/PK (target+cascade), JSON-ответы по маркерам, сверка fingerprint/count, DML, `RETURNING` PK для INSERT, `.pending` undo до COMMIT, rename после COMMIT/удаление при ROLLBACK, `ErrPlanStale` без DML; `ExecuteResult` с `RowsAffected`/таблицами/путями undo.
- [x] 4.7 Тулы `db_connect`/`db_query` у ops (10 тулов; при `disable_ask_user` 9) и `db_query` у verify (5 тулов); строгие JSON-схемы, лимиты, журнал `command` с `actor`/`exit_code`/сводкой output, артефакт `0600`, без строк данных в `journal.jsonl`; тесты scripted без сети/LLM.

## 5. Домен, планировщик, каскады и fingerprint

- [x] 5.1 `internal/domain`: `SQLAction` (database/sql/host/port), `Action.SQL`, `SQLPreview`/`SQLTablePreview` (Tables с PKs/Fingerprint/Examples/RowsAffected/UndoLog/UndoPending), `ExecutionSQLFact`/`ExecutionSQLTable`, `ActionEcho`/`ExecutionResult` SQL-поля; `hashAction` с полем `sql` после `script`, порядок/omitempty; сериализация/тесты JSON/хэша; обновить `planRisk` (`data_write` high) и комментарии.
- [x] 5.2 `internal/planner`: `sql_exec` в `add_actions` (schema/`repeat=1`/`sqlguard.CheckWrite`/резолв эффективных database+host+port/PK/каскады/триггеры/лимит строк); отказ `schema_error:` до парковки; `add_actions` не делает count/examples.
- [x] 5.3 `internal/planner.Finish`: для каждого `sql_exec` читает каталог/PK, для DELETE строит рекурсивный список FK `ON DELETE CASCADE`, отклоняет SET NULL/DEFAULT, UPDATE-каскады и пользовательские триггеры; считает `RowsAffected`/Examples/PKs/Fingerprint (sha256 по отсортированному JSON PK, для INSERT пусто) read-only запросами через `db.Reader`; формирует пути дампа/undo (с учётом host/port/database sanitize и action index), `Preview.Rollback`; ошибка — `precondition_failed:`/`schema_error:`, парковки нет.
- [x] 5.4 Тесты планировщика на фейке: S4 DELETE с cascade `bonus_ledger`, S5 UPDATE, несколько SQL-действий/таблиц, INSERT, отсутствие PK, превышение лимита, триггеры/SET NULL/UPDATE cascade, UPDATE PK, системные схемы, SQL-ошибка preview, старые планы без SQL.
- [x] 5.5 `internal/agents/ops`: `add_actions` принимает `sql_exec`, `finish_plan` паркует SQLPreview, `execute_plan_action` возвращает SQL-результат/факт; тесты scripted.

## 6. Решение по бэкапу и канал

- [x] 6.1 `domain.Decision`/`DecisionPayload`: только `DeleteBackupAfterVerify bool` (`omitempty`); `create_backup` удалён (старое поле игнорируется, бэкап всегда обязателен); сохранить флаг в задаче/`Reply.Payload`/`decisionContent` (`approval`, не `rejection`); обновить `journal/events.go` и тесты.
- [x] 6.2 CLI `approve <id> [--delete-db-backup-after-verify] [<note>]` (`--no-db-backup` отклоняется); API `POST /tasks/{id}/approve` принимает только `delete_backup_after_verify`, `create_backup` отклоняется 400; `TaskService.Approve`/оркестратор пробрасывают флаг; тесты.
- [x] 6.3 Веб: карточка плана `sql_exec` показывает SQL/базу/таблицу/вид/rows/examples/PK/бэкап/откат/риск `data_write`; форма одобрения показывает подпись об обязательном бэкапе и один чекбокс удаления после verify (unchecked) только для SQL-планов; RU/EN-подписи в `i18n.js`.
- [x] 6.4 Тесты web/API/CLI: одинаковые журнал/решение, дефолты, отказ `create_backup`/`--no-db-backup`, `--delete-db-backup-after-verify`, рендер примеров/cascade-таблиц/отката, отсутствие флагов у rejection.

## 7. Исполнение, бэкап, undo и очистка

- [x] 7.1 `internal/executor`: для `sql_exec` под замком — предусловия, `Preview.SQL` обязателен (иначе `plan_stale:`), всегда `Dump`+`Restore` проверка до первого изменения (флаг отключения не принимается) (один дамп на `(task,plan,database,host,port)`, reuse по meta), ошибка останавливает действие; отдельный контекст `db_dump_timeout`/`db_restore_timeout`; журнал `backup <path>`/`backup verify <path>`.
- [x] 7.2 `internal/executor`: `db.Writer.Execute` для `sql_exec`, сверка count+fingerprint, `ErrPlanStale` → `plan_stale:` без инкремента `executions_used`, успешный — `ExecutionResult` с `rows_affected`/`action.sql`/`SQL`-фактом, `ExecutionFact` сохраняет таблицы/PKs/undo; журнал `sql_exec <db>: <sql>` с `output rows=<n> undo=<path>`; ошибка psql/таймаут с `exit_code` 124/255.
- [x] 7.3 Undo-протокол: `.pending` до `COMMIT`, rename в `undo-<index>.jsonl` после, удаление при rollback; несколько SQL-действий не перезаписывают друг друга; `Preview.Rollback` содержит дамп/undo/предупреждения (sequence, cascade, ручное восстановление); тесты сбоя COMMIT/рестарта/нескольких action.
- [x] 7.4 Очистка после verify: при `delete_backup_after_verify=true` и `passed` удалить дамп/meta/undo-логи плана **до** очистки плана/пула в оркестраторе; журнал `command` actor `system` `backup delete <path>`; ошибка удаления не отменяет `done`; при false/failed/unachievable/refused файлы остаются; тесты рестарта.
- [x] 7.5 Журнал/артефакты: точные строки D10, `actor: system` для command разрешён и проверен (`journal/event.go` + тесты), полные DB-выводы в артефактах `0600` (не в `journal.jsonl`), `backup` output с database/size/sha256; обновить `acceptance_lib.py` (`check_journal_schema`/`check_w1_journal`).

## 8. Verify, документация и остаточные риски

- [x] 8.1 `internal/agents/verify`: `db_query` пятым тулом (только чтение), вход verify содержит `SQLAction`/`SQLPreview`/`ExecutionSQLFact` с таблицами/PKs/fingerprint; проверка каждой таблицы (DELETE — отсутствие, UPDATE — значения, INSERT — наличие PK/значений), включая cascade; журнал `actor: verify`; тесты scripted без сети/LLM.
- [x] 8.2 `internal/prompts` verify/ops: описания тулов и правила проверки данных; тесты literals.
- [x] 8.3 README/docs: модель `sudo postgres`/RLS, обязательный бэкап без отключения, отсутствие автоотката/доступа к state volume, sequence/cascade/триггеры, ограничение PG12+/CSV, запрет approved `script` (`script_disabled:`), TOCTOU/ручное восстановление; обновить `docs/runs/README.md` позже.
- [x] 8.4 Проверить, что `psql` в `bash`/verify/bash остаётся `forbidden-psql` и не пишет `command`, approved `script` не исполняется (`script_disabled:`); тесты.

## 9. Стенды S4/S5, данные, приёмка и синхронизация

- [x] 9.1 Стенды S4 (DELETE тестовых пользователей с cascade на `bonus_ledger`) и S5 (UPDATE бонусов) в `test/stands/` на существующем образе `night-shift-stand-db-realism-target:latest` (sshd/ops/Postgres уже есть; при отсутствии — существующий Dockerfile, без новых тяжёлых образов); scripted-режим без LLM + чекеры, сверяющие все затронутые таблицы (counts/PKs/бэкап/verify).
- [x] 9.2 Реальный прогон S4 или S5 при наличии ключа; сохранить `docs/runs/data-request.jsonl`, обновить `docs/runs/README.md`; при отсутствии ключа зафиксировать scripted-прогон и не выдумывать данные.
- [x] 9.3 `scripts/acceptance_lib.py`/`acceptance.sh`: `plan_hash` с `script`/`sql` (порядок hashAction), `check_plan_snapshots` для `sql_exec`/cascade, `mutation_kind`, phase-2 C5/C6/C11 и S4/S5, `check_w1_journal` новые content/actors; тесты.
- [x] 9.4 Синхронизация спек/задач: обновить `openspec/changes/ops-verify-agents/{design.md,tasks.md,specs}` (тулы 10/5, `sql_exec`, S4/S5, 15.0/15.0a, `13.3`, `15.5`), `openspec/specs/*` после реализации; `openspec validate --all --strict`, `./scripts/check.sh`, `git diff --check`.
- [x] 9.5 Финальная проверка: `./test/component/run.sh run`, `./test/stands/wrv-boundaries/run.sh run`, S4/S5 и `./scripts/acceptance.sh` (с `ACCEPTANCE_PHASE2=1`); при нехватке памяти/диска остановиться и ничего не менять.

## 10. Устранение блокеров ревью по ТЗ

- [x] 10.1 Бэкап БД перед первым `sql_exec` обязателен: убрать `create_backup` из решений, API, CLI, веба и оркестратора; `executor.ensureBackup` вызывается всегда; старые `create_backup:false` игнорируются; обновить тесты, спек/контракты и стенды.
- [x] 10.2 Закрыть обход SQL-контура через `script`: `add_actions`/`finish_plan` отклоняют `kind:"script"` (`script actions are disabled`), схема тула содержит только `command`/`file_write`/`sql_exec`; исполнитель отказывает legacy-скриптам (`script_disabled:`) без target и журнала; обновить промпты, тесты, спеки и README.
- [x] 10.3 Устранить ложный `readlink -f` verify в S4: промпт verify указывает, что дампы/undo лежат в state volume агента, а не на target; данные проверяются через `db_query`.
- [x] 10.4 Обновить контракт/спеки/design/proposal: обязательный бэкап, один флаг удаления после verify, запрет script-действий, `script_disabled:`, актуализированные задачи и формулировки; `openspec validate --all --strict`.
- [x] 10.5 Пересохранить реальные журналы/снимки плана S4/S5 после исправлений и закрыть 9.5: component (12 PASS), WRV (48/48), S4/S5 scripted (20/20, 19/19), S4/S5 LLM (26/26 + plan snapshot), `ACCEPTANCE_PHASE2=1 ./scripts/acceptance.sh` — 15/15 PASS.
