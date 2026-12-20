# Design

## Context

См. `proposal.md` — Why. Текущие опоры:

- В первой поставке `psql` запрещён постоянным набором гейта (`forbidden-database`), тулов для БД
  нет, `internal/db` содержит только `doc.go`, а интерфейс `db.Adapter` зафиксирован в
  `docs/contracts.md` как заготовка фазы 2.
- Весь доступ к target идёт через `internal/target` (`Reader`/`Executor`, SSH, один сеанс на
  вызов, TOFU-пиннинг); тул-слой получает только `Reader`, `Executor` — только `internal/executor`.
- Исследование `docs/research/postgres-agent-access.md` и проект `../safe-text2sql` задают
  проверенные приёмы: `pg_query_go/v6`, разбор AST, закрытые списки узлов/функций, deparse и
  повторный разбор, `BEGIN READ ONLY`, лимиты строк/вывода, журнал решений.
- `../safe-text2sql` использует фиксированную схему `api` и прямое подключение `pgx`; для
  неизвестного сервера это неприменимо: у нас только SSH, `sudo -u postgres` и произвольная
  раскладка БД. `docs/contracts.md` ранее упоминал `SET LOCAL ROLE` — от него отказываемся:
  роли на чужом сервере не провижинятся.

## Goals / Non-Goals

**Goals:**
- Дать модели безопасно исследовать незнакомую PostgreSQL-базу: `db_connect` и read-only `db_query`.
- Закрыть изменения данных через план `sql_exec`: код считает строки/примеры/PK/fingerprint/откат,
  бэкап создаётся до первого изменения (по умолчанию), исполняется замороженный SQL, расхождение
  количества или состава строк даёт `plan_stale:`.
- Корректно учитывать `DELETE ... ON DELETE CASCADE` (S4), не терять данные каскадов в preview,
  undo и verify; отклонять неподдерживаемые каскады/триггеры и изменение PK.
- Оставить `psql` в оболочке запрещённым с понятным отказом, вынеся правило в отдельный Go-файл.
- Дать verify read-only доступ к БД и закрыть S4/S5, журнал данных, приёмку.

**Non-Goals:**
- Сложные SQL-изменения (CTE, подзапросы, `INSERT ... SELECT`, multi-table, DDL, `TRUNCATE`,
  `COPY`, `SET`, `GRANT`, транзакционные команды) — отклоняются в первом срезе.
- Провижининг ролей, RLS-политики или ограничение прав на чужом сервере: работаем как
  `sudo -n -u <db_superuser>` с read-only транзакцией и AST-проверкой.
- Автоматический откат по кнопке; откат — отдельное решение/план с новым одобрением или ручное
  восстановление дампа оператором (у агента нет тула чтения state volume).
- Watcher `15.6`, Telegram, другие СУБД и изменение модели доверия одобренного `script` (он
  по-прежнему может выполнять `psql`; это документируется как остаточный риск).

## Decisions

**D1. Подключение и валидация параметров.**
`internal/db` реализует раздельные интерфейсы: `Reader` (`Discover`, `Query`, `Preview`) и
`Writer` (`Execute`, `Dump`, `Restore`); `Adapter` остаётся только в документации как общее
название, в коде тулбоксы/планировщик получают `db.Reader`, а `internal/executor` — `db.Writer`.
`Reader` работает через `target.Reader`, `Writer` — через `target.Executor` и новый
`target.Streamer` (D4). PostgreSQL-адаптер запускает только `sudo -n -u <db_superuser> psql` (и
`pg_dump`/`pg_restore`/`createdb`/`dropdb` через тот же `sudo -n`) без пароля и DSN.

Валидация (ошибка до любого запуска psql, `schema_error:` для тулов/планировщика):
- `database`: непустое простое имя по `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$`, без `..`, `=`,
  `://`, пробелов/NUL; то же для `db_default_database`; для файла дампа имя санитизируется
  (`[A-Za-z0-9_.-]` → само имя, остальное `_` + короткий sha256) и не может выйти из каталога;
- `host`: пусто = локальный сокет psql; непустой должен входить в `db_allowed_hosts` или совпадать
  с `db_default_host`; дефолтный список разрешает только `localhost`, `127.0.0.1`, `::1`;
  произвольный адрес (например `8.8.8.8`) отклоняется `schema_error: host is not allowed`;
- `port`: 0 = не передавать `-p`, иначе 1..65535; `db_default_port` 0..65535;
- `db_superuser`: `^[a-z_][a-z0-9_-]{0,62}$`, без ведущего `-`; проверяется при старте;
- `database`/`host`/`port`/`user` передаются отдельными argv psql, а не shell-строкой; `sudo`
  всегда с `-n` (без зависания на пароле).

Новый read-only тул `db_connect` (`{"database"?, "host"?, "port"?}`) проверяет подключение
запросом `SELECT current_database(), current_user, version()` и возвращает
`{"connected": bool, "database": string, "user": string, "version": string, "databases":
[string]?, "error": string?}`. Без `database` подключается к `db_default_database` (`postgres`)
и дополнительно возвращает имена баз из `pg_database` (`WHERE NOT datistemplate`). Ошибка
подключения — не отказ гейта: `connected: false` с короткой причиной; вызов журналируется как
`command` с `actor: ops` и `exit_code` psql (включая неудачное подключение). При успешном
подключении проверяется `SHOW server_version_num` ≥ 120000 (нужен `psql --csv`); при более
старом сервере возвращается понятная ошибка и ограничение фиксируется в README.

**D2. SQL guard в `internal/db` (без вложенного подпакета).**
Новый код лежит файлами в пакете `internal/db` (`sqlguard.go`, `sqlguard_nodes.go` и т.п.):
`pg_query_go/v6` (рефлексия protobuf по образцу `../safe-text2sql/internal/sqlguard`), ровно один
оператор, `Deparse` проверенного дерева и повторный разбор `verifyCanonical`; исполняется только
каноническая строка.

**Read.** Только `SELECT` без `WITH`/CTE, подзапросов (`SubLink`/`RangeSubselect`), set operations
(`UNION`/`INTERSECT`/`EXCEPT`), окон, `LATERAL`, set-returning функций, `SELECT INTO`, locking
clause, `FOR UPDATE/SHARE`. Разрешены `FROM`/`JOIN` по `RangeVar` (таблицы/вьюхи), `WHERE`,
`GROUP BY`, `HAVING`, `ORDER BY`, `LIMIT/OFFSET`, `DISTINCT`, `CASE`, `IN`, `BETWEEN`, `LIKE`, `IS
NULL`, `IS DISTINCT FROM`, `TypeCast` из `DefaultTypes` (адаптировать `types.go`), `SQLValueFunction`
(`current_user`, `session_user`, `current_database`, `current_timestamp` и т.п.) и закрытые списки
операторов/узлов (адаптировать `nodes.go`/`operators.go` из `safe-text2sql`). Функции — только
явный allowlist: агрегаты `count/sum/avg/min/max/string_agg/array_agg/json_agg/jsonb_agg` и
скаляры `coalesce/nullif/greatest/least/lower/upper/length/trim/abs/round/date_trunc/to_char/
current_database/current_user/session_user/version/now`. Запрещены `pg_authid`, `pg_shadow`,
`pg_user_mappings`, `pg_largeobject`, `pg_toast` (включая неквалифицированные имена через
`search_path`), опасные функции (`pg_read_file`, `pg_ls_dir`, `lo_import`/`lo_export`, `dblink*`,
`nextval`, `setval`, `set_config`, `pg_terminate_backend`, `pg_cancel_backend`, `pg_reload_conf`,
`pg_rotate_logfile`, `pg_sleep`, `query_to_xml`, `COPY`, `DO`, `CALL`) и все неизвестные узлы.
`CheckRead(sql, maxRows)` оборачивает канонический SELECT как
`SELECT * FROM (<canonical>) AS agent_query LIMIT <maxRows+1>` (повторный разбор); если строк
больше `maxRows`, первые `maxRows` возвращаются с `truncated: true`.

**Write.** Только один оператор верхнего уровня `INSERT` с `VALUES`, `UPDATE` или `DELETE` по
одной таблице `RangeVar` без алиасов, без `WITH`/подзапросов/`FROM`/`USING`/`RETURNING`/
`ON CONFLICT`; системные схемы (`pg_catalog`, `information_schema`, `pg_toast`) запрещены;
`UPDATE`/`DELETE` требуют непустой `WHERE`; `INSERT` требует список колонок и `VALUES` из
констант/простых арифметических выражений (без вызовов функций). Для `UPDATE` во всех
`SET`/`WHERE`-выражениях и `DELETE` в `WHERE` действует тот же allowlist узлов/операторов/типов,
но **вызовы функций запрещены полностью**; запрещено изменение колонок PK в `UPDATE`.
`CheckWrite` возвращает канонический DML и метаданные `{Kind, Table, Schema, WhereSQL, Columns,
Values, PrimaryKey}`. Ошибки — `schema_error: <kind>: <detail>` в planning, `sql_refused: <kind>:
<detail>` в `db_query`.

**Каскады, триггеры, PK.** Планировщик читает каталог (`pg_class`/`pg_namespace`/`pg_index`/
`pg_attribute`/`pg_constraint`/`pg_trigger`) и требует PK у целевой и всех затронутых таблиц.
Для `DELETE` рекурсивно обходит ссылающиеся FK с `confdeltype='c'` (`ON DELETE CASCADE`) и
включает их таблицы в preview/undo/verify; `SET NULL`/`SET DEFAULT`, `UPDATE`-каскады и любые
пользовательские триггеры (`NOT tgisinternal`) на целевой/каскадных таблицах отклоняются
`schema_error: cascade/trigger is not supported`. `INSERT`/`UPDATE`/`DELETE` без PK или с
превышением `db_max_rows_per_action` отклоняются до парковки. Алиасы в write запрещены, поэтому
`WhereSQL` применяется к каноническому имени таблицы.

**D3. Наборы тулов, схемы и результат.**
Ops-сессия получает 10 тулов: прежние восемь + `db_connect` + `db_query` (при
`disable_ask_user: true` — девять, без `ask_user`). Verify-сессия получает 5 тулов: `bash`
(только чтение), `read_ops_session`, `run_script`, `submit_verdict`, `db_query` (только чтение).
Схемы строгие (`jsonschema/v6`), лишние поля — ошибка до исполнения. `db_connect` args
`{"database"?, "host"?, "port"?}`; `db_query` args `{"sql", "database"?, "host"?, "port"?}`;
`sql_exec` в `add_actions`: `{"kind":"sql_exec","sql":{"database","sql","host"?,"port"?},
"reason"?}` (только `repeat=1`). `db_query` возвращает `{"exit_code", "stdout", "stderr",
"truncated", "timed_out", "columns":[]string, "rows":[][]string, "row_count", "duration_ms"}`:
`psql --csv` (PostgreSQL 12+), разбор `encoding/csv`; `NULL` → пустая строка, дублирующиеся имена
колонок сохраняются, пустой результат — пустые массивы. При обрыве вывода по `read_output_cap`
неполная последняя CSV-строка отбрасывается, `truncated: true`. Ошибка psql (SQL error/connection
error) возвращается модели как результат с `exit_code`/`stderr`; ошибка транспорта/таймаут —
`124`/`255` через `target.JournalExitCode`.

**D4. Транспорт: `target.Streamer` и интерактивный psql.**
В `internal/target` добавляется отдельный опциональный интерфейс (не ломает `Reader`/`Executor` и
их фейки):
```go
type Streamer interface {
    Stream(ctx context.Context, cmd Command, stdin io.Reader, stdout, stderr io.Writer) (Result, error)
}
```
`sshTarget` реализует его через один SSH-сеанс с `StdinPipe`/`StdoutPipe`/`StderrPipe`; контекст
закрывает сеанс; ошибки/таймауты маппятся как у `run`; `scriptedTarget` получает фейковую
реализацию. `Reader`/`Executor` не расширяются.

`db.Writer` получает `target.Executor` и `target.Streamer` (создаётся только в оркестраторе и
передаётся в `executor`); `db.Reader` получает только `target.Reader`. Для потокового restore
дамп из state volume передаётся как `stdin` в `pg_restore` через `Stream` (без буферизации всего
дампа в `target.Command.Stdin`).

**D5. `db.Writer.Execute`: интерактивная транзакция и undo-протокол.**
`db.Writer.Execute(ctx, ExecuteRequest)` получает замороженные `SQLAction`, `SQLPreview`,
`UndoPath`, `ExpectedFingerprint`; бэкап перед вызовом всегда создаёт и проверяет executor. Он запускает один `psql -X -q -w -A -t -v ON_ERROR_STOP=1 -d <database> [-h/-p]` через
`sudo -n -u <db_superuser>` в `target.Stream` с трубами и ведёт протокол:
1) отправляет `BEGIN; SET LOCAL statement_timeout=...; SET LOCAL lock_timeout=...; SET LOCAL
   idle_in_transaction_session_timeout=...;` и читает stdout до уникального маркера
   `\echo __AGENT_END_<nonce>__`; stderr копится отдельно;
2) для каждой таблицы из `SQLPreview.Tables` (целевая и cascade) отправляет read-only-подобный
   `SELECT` before-image строк с `FOR UPDATE` (для cascade — по условию FK), читает JSON-ответ,
   считает в Go отпечаток PK (sha256 по отсортированному каноническому JSON PK), сверяет число
   строк и fingerprint с preview; при расхождении отправляет `ROLLBACK;` и возвращает
   `ErrPlanStale` без DML;
3) отправляет канонический DML; для `INSERT` добавляет `RETURNING <pk...>` (код-генерируемая
   обёртка `WITH ... SELECT json...`, не модель), читает вставленные PK/строки; для
   `UPDATE`/`DELETE` получает затронутые/возвращённые строки;
4) формирует JSONL undo-записей (`action`, `kind`, `table`, `pk`, `before`/`inserted`,
   `database`) и пишет `<undo>.pending` (0600) до `COMMIT`;
5) отправляет `COMMIT;`; после успеха атомарно переименовывает `.pending` → `undo-<index>.jsonl`;
   при `ROLLBACK`/ошибке удаляет `.pending`. Если процесс упал между `COMMIT` и rename,
   `.pending` остаётся валидным свидетельством для восстановления; это документируется в
   `Preview.Rollback` и README. Значения sequence не откатываются; триггеры/каскады не
   выполняются вне поддержанного `DELETE CASCADE`.
6) читает маркер/закрывает stdin, возвращает `ExecuteResult{ExitCode, RowsAffected, Tables,
   StdoutSummary, Stderr, UndoLog, PendingUndo}`.

`Executor` не открывает psql-транзакцию сам: он берёт замок, проверяет предусловия/хэш/пул,
вызывает `Dump`/`Restore` при необходимости, затем `db.Writer.Execute`; пишет журнал и
`ExecutionResult`/`ExecutionFact`; при ошибке `ErrPlanStale` возвращает ошибку `plan_stale:` без
инкремента `executions_used`.

**D6. План `sql_exec`, `SQLPreview` и fingerprint.**
`domain.Action` получает `SQL *SQLAction` (`json:"sql,omitempty"`):
`type SQLAction struct { Database string; SQL string; Host string; Port int }` — эффективные
`database`/`host`/`port` резолвятся из аргументов и конфига уже в `add_actions`/`finish_plan`
(если конфиг изменится после одобрения, план всё равно исполнится с замороженными параметрами);
порядок полей в `hashAction`: `index, kind, command, file, script, sql, reason, repeat`; пустые
`host`/`port` опускаются. `Preview` дополняется `SQL *SQLPreview`:
```go
type SQLPreview struct {
    Database     string            `json:"database"`
    Statement    string            `json:"statement"` // insert|update|delete
    Tables       []SQLTablePreview `json:"tables"`
    RowsAffected int64             `json:"rows_affected"` // сумма по таблицам
    UndoLog      string            `json:"undo_log"`      // undo-<index>.jsonl (итоговый путь)
    UndoPending  string            `json:"undo_pending"`  // временный .pending
}
type SQLTablePreview struct {
    Table        string           `json:"table"` // schema.table
    Kind         string           `json:"kind"`  // target|cascade
    PrimaryKey   []string         `json:"primary_key"`
    RowsAffected int64            `json:"rows_affected"`
    PKs          []map[string]any `json:"pks"`       // все затронутые PK (лимит db_max_rows_per_action)
    Fingerprint  string           `json:"fingerprint"` // sha256 по отсортированному JSON PK; для INSERT пусто
    Examples     []map[string]any `json:"examples"`    // до db_preview_examples_max строк (до/DML или значения INSERT)
}
```
Канонические `Preview.Backup` (планируемый путь дампа) и `Preview.Rollback` (текст: дамп, undo,
предупреждения о sequence/cascade/ручном восстановлении) остаются единственным источником для
карточки/verify; дублирования путей в `SQLPreview` нет. `add_actions` проверяет только схему,
`sqlguard.CheckWrite`, `repeat=1`, доступность таблицы/PK/каскадов и лимиты (без count/examples);
`finish_plan` считает count/examples/PKs/fingerprint, пути backup/undo и заполняет `Preview.SQL`.
Если `Preview.SQL` отсутствует у `sql_exec` в сохранённой задаче, исполнитель возвращает
`plan_stale:`, а не падает. Риск `data_write` всегда `high`.

**D7. Бэкап обязателен; область действия и проверка восстановления.**
Бэкап перед первым `sql_exec` безусловен и не отключается решением человека (требование ТЗ
«перед первым изменением данных есть резервная копия»). `create_backup` удалён из API/CLI/веба:
API отвечает 400 на это поле, CLI не принимает `--no-db-backup`, веб показывает фиксированную
подпись об автоматическом дампе; старые решения с `create_backup:false` игнорируют поле и всё
равно получают бэкап. Опциональным остаётся только `delete_backup_after_verify` (дефолт
`false`); для планов без `sql_exec` он игнорируется.

Область действия дампа — `(task, plan, database, host, port)`: один дамп на план и базу перед
первым `sql_exec` этого плана; при нескольких действиях/базах в плане — отдельный дамп на базу.
Путь: `<state>/backups/<task>/db/<plan_id>/<sanitized-db>/<hostport>.dump` (каталоги `0700`,
файл `0600`), рядом `<...>.dump.meta.json` с `{sha256,size,database,host,port,verified:true}`;
повторный запуск после рестарта переиспользует дамп только при совпадении meta/файла. Дамп:
`sudo -n -u <db_superuser> pg_dump -Fc -Z1 --no-owner --no-privileges --lock-wait-timeout=<db_dump_lock_timeout>
-d <db> [-h/-p]` через `target.Stream` в temp-файл с последующим `fsync`/rename; `sha256`/размер
считаются кодом. Проверка восстановления: `createdb --template=template0 <tempdb>` +
`pg_restore --no-owner --no-privileges --exit-on-error --dbname <tempdb>` с дампом на stdin +
`dropdb --if-exists` в defer (имя tempdb уникальное ≤63 байт); ошибка проверки/дампа
останавливает исполнение до изменения данных. Таймауты `db_dump_timeout`/`db_restore_timeout`
используют отдельный контекст, не `command_timeout`/`command_timeout_max`.

`DecisionPayload` и `domain.Decision` содержат только
`DeleteBackupAfterVerify bool json:"delete_backup_after_verify,omitempty"`; поле сохраняется в
задаче, попадает в `Reply.Payload`/`decisionContent` (`approval`, не `rejection`) как omitempty;
старые записи без поля читаются как false, а старое `create_backup` игнорируется. CLI:
`approve <id> [--delete-db-backup-after-verify] [<note>]`; API
`POST /tasks/{id}/approve` принимает только `delete_backup_after_verify` (поле `create_backup`
отклоняется строгим декодером); веб показывает подпись об обязательном бэкапе и один чекбокс
«Удалить бэкап после успешной проверки» (unchecked) только для SQL-планов. Все каналы идут
через один `TaskService.Approve`; исполнитель вызывает `ensureBackup` всегда, не читая флаг
решения.

После `verify passed` при `delete_backup_after_verify=true` удаляются дамп, meta и undo-логи
плана **до** очистки плана/пула в оркестраторе; событие `backup delete <path>` — `command` с
`actor: system` (нужно расширить `journal.actorAllowed` для `TypeCommand` на `system`); ошибка
удаления логируется и не отменяет `done`. При `failed`/`unachievable`/`refused` файлы остаются.
Пользователь/оператор восстанавливает дамп вручную (у агента нет доступа к state volume);
это ограничение фиксируется в `Preview.Rollback` и README.

**D8. `psql` — отдельный микрофайл, без тестового ослабления.**
`internal/gate/psql.go` содержит только распознавание `psql` в эффективном argv (после снятия
обёрток `sudo`/`env`/…), правило `forbidden-psql` и подсказку
`use db_connect/db_query; change data via an sql_exec plan action`; `psql` убирается из
`forbidden-database` в `default_policy.jsonc`, остальные клиенты (`dropdb`/`createdb`/`createuser`/
`pg_dump`/`pg_restore`) остаются там. Правило окончательное: override/одобрение/заметка его не
ослабляют. `psql` всегда `forbidden-psql`; отдельного тестового режима с отключением правила нет.
Задачи `ops-verify-agents` 15.0/15.0a закрыты как «спайк не требуется, объём фазы 2 зафиксирован
этим change».

**D9. Verify: полные PK, cascade-таблицы и факты.**
Verify получает `db_query` (read-only) и в системном промпте/описании тула — проверку данных для
планов с `sql_exec`. Вход verify содержит `SQLAction`, `SQLPreview` (все таблицы, PKs,
fingerprint, rows) и `domain.ExecutionFact.SQL`:
```go
type ExecutionSQLFact struct {
    Database     string             `json:"database"`
    SQL          string             `json:"sql"`
    RowsAffected int64              `json:"rows_affected"`
    Tables       []ExecutionSQLTable `json:"tables"` // table, rows_affected, pks, fingerprint, undo_log
}
```
`ExecutionResult`/`ActionEcho`/`ExecutionFact` расширяются SQL-полями (`action.sql`,
`rows_affected`, `SQL`-факт), сохраняются в файле задачи для verify; SSE/веб показывают итог
`rows_affected`. Verify проверяет каждую таблицу из плана (включая cascade) через `db_query` по
PK/условиям: для `DELETE` — отсутствие строк, для `UPDATE` — ожидаемые значения, для `INSERT` —
наличие вставленных PK/значений; запросы verify идут с `actor: verify` и попадают в журнал.
Script-действия на target запрещены: `add_actions` и `finish_plan` отклоняют `kind:"script"`
(`script actions are disabled`), сохранённые одобренные `script` исполнитель не запускает
(`script_disabled:`) без обращения к target, поэтому обход SQL-контура через `psql`/Python/БД
закрыт. `run_script` остаётся песочницей агента с Landlock и read-only `target_read`. Промпт
verify также указывает, что дампы/undo лежат в state volume агента, а не на target, поэтому
verify проверяет данные через `db_query`, не пытаясь читать эти пути по SSH.

**D10. Журнал: точные строки и акторы.**
`journal.actorAllowed` расширяется: `TypeCommand` допускает `ops`, `verify`, `system` (для
`backup delete`). Точные строки (`content` одной строкой, переводы строк → пробелы; `output` —
дайджест-сводка, полные данные — в артефакт `0600` внутри `0700` state, если применимо):
- `db_connect <database>`; `output`: `connected=true database=<db> user=<user> version=<version>`
  или `connected=false error=<short>`; `actor: ops`; `exit_code` psql или `124`/`255`;
- `db_query <database>: <sql>` (для операций модели и внутренних preview/PK-запросов);
  `output`: `rows=<n> columns=<n> truncated=<bool>` (без строк данных); `actor: ops|verify`;
- `sql_exec <database>: <sql>`; `output`: `rows=<n> undo=<path>`; `actor: ops`;
- `backup <path>`; `output`: `database=<db> size=<n> sha256=<hex>`; `actor: ops`;
- `backup verify <path>`; `output`: `ok=true|false`; `actor: ops`;
- `backup delete <path>`; `actor: system`; `output` пустой; `exit_code` 0/1;
- dump/restore-процессы дополнительно не логируются построчно; их итог — `backup`/`backup verify`;
- `psql`/SQL-ошибка после запуска логируется с `exit_code` и коротким `stderr`-дайджестом; отказ
  guard/валидации до запуска psql не создаёт запись `command` (как отказ гейта в первой поставке).
`NewBackupEvent` сохраняет прежний формат для файлов; для БД используется новый конструктор с
`database`; `scripts/acceptance_lib.py::check_journal_schema`/`check_w1_journal` обновляются под
`system`-command и новые content.

**D11. Конфигурация, таймауты и зависимости.**
Новые ключи JSON-конфига (валидируются при старте, значения по умолчанию — в
`config.example.json`): `db_default_host` (`""`), `db_default_port` (`0`), `db_default_database`
(`postgres`), `db_superuser` (`postgres`), `db_allowed_hosts` (`["localhost","127.0.0.1","::1"]`),
`db_query_max_rows` (`500`), `db_preview_examples_max` (`5`), `db_max_rows_per_action` (`1000`),
`db_statement_timeout` (`10s`), `db_lock_timeout` (`2s`), `db_idle_in_transaction_timeout` (`15s`),
`db_query_timeout` (`15s`), `db_exec_timeout` (`60s`), `db_dump_timeout` (`600s`),
`db_restore_timeout` (`600s`), `db_dump_lock_timeout` (`30s`). Все имена/пути/лимиты/таймауты —
из конфига/контракта, не из литералов кода; `pg_dump -Fc -Z1 --no-owner --no-privileges` —
контрактные флаги, вынесенные в константы/контракт, `--lock-wait-timeout` берётся из конфига.
`db_dump_timeout`/`db_restore_timeout` действуют в отдельном контексте executor/адаптера и не
обрезаются `command_timeout`/`command_timeout_max`; общий `task_timeout` остаётся внешним.

**D12. Сборка, импорт-правила, промпты и стенды.**
- `go.mod` получает `github.com/pganalyze/pg_query_go/v6` (как в `../safe-text2sql`) и
  `google.golang.org/protobuf` (транзитивно/для рефлексии); `Dockerfile`: build-стадия
  `CGO_ENABLED=1`, `gcc`/`libc6-dev`, runtime `debian:bookworm-slim`; бинарник динамически связан
  с libc — обновить README/стек, новых сервисов/образов нет.
- `cmd/agent/importrules_test.go`: `internal/db` остаётся модулем `db` (вложенных подпакетов нет),
  `db` может импортировать `domain`, `config`, `target`, `pg_query_go`, `protobuf`; `planner`,
  `executor`, `agents/*` могут импортировать `db` (только объявленные интерфейсы); `db` не
  импортирует `executor`/`agents`/`orchestrator`. Задача на обновление теста обязательна.
- Промпты: новые `internal/prompts/*.tmpl` для `db_connect`, `db_query`, `sql_exec`-описания,
  обновления `ops_system.tmpl`/`verify_system.tmpl`/`add_actions_description.tmpl`/
  `execute_plan_action_description.tmpl`; короткие ошибки тулов — литералы ≤150 рун; страж
  `literals_test.go` зелёный.
- Стенды S4/S5 базируются на существующем образе
  `night-shift-stand-db-realism-target:latest` (sshd/ops/Postgres уже внутри; при отсутствии
  собирается существующим `test/stands/db-realism/target/Dockerfile`, базовый `ubuntu:24.04` уже
  локально), без вытягивания новых тяжёлых образов; scripted-режим без LLM и реальный прогон с
  ключом (если доступен) дают `docs/runs/data-request.jsonl`. S4 использует DELETE с cascade на
  `bonus_ledger`, S5 — UPDATE бонусов; чекеры сверяют все таблицы.

## Risks / Trade-offs

- **`sudo -u postgres` обходит права приложения/RLS.** Граница — `BEGIN READ ONLY`, AST-проверка,
  одобрение и журнал; на неизвестном сервере без провижининга это осознанный выбор. Подключение по
  TCP-паролю не входит в первый срез; PostgreSQL <12 не поддерживается из-за `psql --csv`.
- **Preview/fingerprint и параллельные записи.** Исполнение блокирует строки и сверяет count и
  fingerprint PK; расхождение — `plan_stale:` + `ROLLBACK`. Схемы/триггеры вне поддержанных
  каскадов не исполняются; sequence не откатываются.
- **Откат требует PK и доступен не модели.** Дамп/undo лежат в state volume; автоматического
  восстановления нет, оператор применяет дамп/undo вручную или новым одобренным планом.
- **Секреты и данные в бэкапе.** Дампы/undo содержат данные БД, лежат `0700`/`0600`, по умолчанию
  остаются; чекбокс удаления сознательно отключаем по умолчанию; строки БД не пишутся в
  `journal.jsonl` (только SQL и сводка), полный вывод — в `0600`-артефакт.
- **Script-действия на target запрещены** — компромисс ради требования ТЗ о данных: сложные
  скриптовые сценарии выражаются структурированными `command`/`file_write`/`sql_exec` или
  `run_script` в песочнице; legacy-планы со `script` получают `script_disabled:`.
- **Обязательный бэкап** — отключить `create_backup` нельзя; стоимость `pg_dump` и место в state
  volume фиксированы, удаление после `verify passed` остаётся опциональным (`delete_backup_after_verify`).

## Migration Plan

Миграция данных не требуется: новые поля JSON (`omitempty`) читаются старыми задачами; старые
решения с `create_backup:false` игнорируют это поле, старые одобренные `script` не исполняются
(`script_disabled:`), остальные планы без `sql_exec` исполняются как раньше. После выката: добавить ключи `db_*` в конфиг
(дефолты применяются и без них), пересобрать образ с cgo, обновить `internal/prompts`,
`importrules_test`, `acceptance_lib.py`, прогнать `./scripts/check.sh`,
`openspec validate --all --strict`, стенды S4/S5 и `./scripts/acceptance.sh`.
