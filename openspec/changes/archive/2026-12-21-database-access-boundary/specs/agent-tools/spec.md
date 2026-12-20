# agent-tools Specification

## ADDED Requirements

### Requirement: Наборы тулов с доступом к базе

SHALL Ops-сессия видит 10 тулов: прежние восемь плюс `db_connect` и `db_query` (при
`disable_ask_user: true` — девять, без `ask_user`); verify-сессия видит 5 тулов: `bash`,
`read_ops_session`, `run_script`, `submit_verdict`, `db_query`. Схемы аргументов строгие, лишние
поля — ошибка до исполнения; `db_connect` доступен только ops, `db_query` — ops и verify.

#### Scenario: Набор ops
- **WHEN** ops-сессия запрашивает провайдер тулов
- **THEN** в наборе есть `db_connect` и `db_query`, а также прежние восемь имён

#### Scenario: Набор verify
- **WHEN** verify-сессия запрашивает провайдер тулов
- **THEN** в наборе ровно пять тулов, включая read-only `db_query`, и нет `db_connect`/`ask_user`/ops-тулов

### Requirement: `db_connect` проверяет подключение и список баз

SHALL `db_connect` принимает `{"database"?, "host"?, "port"?}` с валидацией значений и возвращает
`connected`, `database`, `user`, `version`, при отсутствии `database` — `databases`; ошибка
подключения возвращается как `connected: false` с причиной и журналируется `command` с
`actor: ops` и `exit_code`; ошибка валидации — `schema_error:` до psql.

#### Scenario: Успешное подключение
- **WHEN** модель вызывает `db_connect` без аргументов
- **THEN** тул возвращает `connected: true`, версию PostgreSQL и имена баз

#### Scenario: Недопустимый host/database
- **WHEN** модель передала `host: "8.8.8.8"` или `database: "postgresql://..."`
- **THEN** вызов отклонён `schema_error:` без запуска psql

### Requirement: `db_query` читает данные под read-only

SHALL `db_query` принимает `{"sql", "database"?, "host"?, "port"?}`, пропускает SQL через
`sqlguard`, исполняет один простой SELECT в `BEGIN READ ONLY` с лимитами и возвращает `exit_code`,
`columns`, `rows`, `row_count`, `truncated`, `timed_out`, `stdout`, `stderr`, `duration_ms`.
Отказы guard возвращаются `sql_refused:` до psql; выполненные вызовы журналируются со сводкой.

#### Scenario: Успешный SELECT
- **WHEN** модель вызвала `db_query` с простым SELECT
- **THEN** результат содержит колонки/строки и `exit_code`, а журнал — запись `command` с SQL и сводкой

#### Scenario: Запись через db_query
- **WHEN** модель передала INSERT/UPDATE/DELETE/DDL
- **THEN** вызов отклонён `sql_refused:` без запуска psql и без записи в журнал

### Requirement: `sql_exec` в add_actions и execute_plan_action

SHALL `add_actions` принимает `{"kind":"sql_exec","sql":{"database","sql","host"?,"port"?},
"reason"?}`; результат `execute_plan_action`/`ExecutionResult` для SQL содержит `action.sql`,
`rows_affected` и обычные `exit_code/stdout/stderr/duration_ms/executions_used/limit`; факт
исполнения `domain.ExecutionFact` получает SQL-таблицы/PKs/undo для verify.

#### Scenario: Ответ execute_plan_action
- **WHEN** модель исполнила одобренный `sql_exec`
- **THEN** результат содержит `kind: sql_exec`, `action.sql`, `rows_affected` и `exit_code`

#### Scenario: Неверный repeat
- **WHEN** модель передала `repeat: 2` для `sql_exec`
- **THEN** `add_actions` отклоняет `schema_error:` до любых чтений и парковки
