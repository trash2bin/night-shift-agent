# database Specification

## Purpose

Описывает требования change `database-access-boundary` к работе с данными PostgreSQL и связанным контрактам.

## Requirements

### Requirement: Подключение к PostgreSQL без пароля и DSN

SHALL Доступ к PostgreSQL с target идёт только через SSH и `sudo -n -u <db_superuser> psql` с `-X`
без пароля и DSN; `database` валидируется как простое имя без `=`/`://`/`..`/пробелов/NUL,
`host` — только пустой/разрешённый `db_allowed_hosts`, `port` — 0..65535; параметры передаются
аргументами psql, дефолты — из конфига.

#### Scenario: Локальный PostgreSQL
- **WHEN** модель вызывает `db_connect` на стандартном Ubuntu-сервере с `sudo -n` без пароля
- **THEN** адаптер запускает `sudo -n -u postgres psql -X ...`, не использует пароль/DSN и возвращает `connected: true`

#### Scenario: Инъекция conninfo/host
- **WHEN** передано `database: "host=evil user=x"` или `host: "8.8.8.8"`
- **THEN** вызов отклоняется `schema_error:` до psql

#### Scenario: Недоступная база
- **WHEN** PostgreSQL недоступен или база не найдена
- **THEN** `db_connect` возвращает `connected: false` с причиной и пишет `command` с `exit_code`

### Requirement: `db_connect` проверяет подключение

SHALL Тул `db_connect` принимает `database?`, `host?`, `port?`, проверяет версию сервера (≥12),
выполняет read-only probe `SELECT current_database(), current_user, version()` и возвращает
`connected`, `database`, `user`, `version`; без `database` используется `db_default_database` и
список имён баз из `pg_database`. Вызов журналируется как `command` с `actor: ops` и `exit_code`.

#### Scenario: Подключение к postgres и список баз
- **WHEN** модель вызывает `db_connect` без `database`
- **THEN** тул подключается к `db_default_database`, возвращает версию/пользователя и имена баз

#### Scenario: Старый сервер
- **WHEN** `server_version_num` меньше 120000
- **THEN** подключение возвращает ошибку о неподдерживаемой версии `psql --csv`

### Requirement: `db_query` только читает данные

SHALL `db_query` принимает `sql`, `database?`, `host?`, `port?`, пропускает SQL через `sqlguard`
и исполняет один простой `SELECT` в `BEGIN READ ONLY` с `SET LOCAL statement_timeout`,
`lock_timeout`, `idle_in_transaction_session_timeout`, лимитом строк `db_query_max_rows` на
сервере и выводом `read_output_cap`; результат — `columns/rows/row_count/truncated/timed_out/
exit_code/duration_ms`. Тул доступен ops и verify; мутирующие формы отклоняются.

#### Scenario: Чтение таблицы
- **WHEN** модель вызвала `db_query` с `SELECT id, name FROM users LIMIT 5`
- **THEN** возвращаются колонки и строки, запрос выполнен в read-only транзакции и записан с `exit_code`

#### Scenario: Попытка записи через чтение
- **WHEN** модель передала `DELETE FROM users WHERE id = 1`
- **THEN** `db_query` отклоняет запрос `sql_refused:` до psql и не меняет данные

#### Scenario: Ограничение строк на сервере
- **WHEN** модель запросила `SELECT * FROM big_table` без LIMIT
- **THEN** guard/wrapper ограничивает выборку `db_query_max_rows+1` и возвращает `truncated: true` без обрезки CSV на середине строки

### Requirement: Канонический SQL и простая грамматика

SHALL SQL разбирается `pg_query_go/v6`, исполняется только `Deparse` проверенного дерева и
повторно разбирается (`verifyCanonical`). Read-грамматика разрешает простой `SELECT`/`JOIN` по
таблицам/вьюхам с закрытыми allowlist узлов/операторов/типов/функций; запрещены CTE, подзапросы,
set ops, окна, `SELECT INTO`, locking, опасные функции и каталоги (`pg_authid`/`pg_shadow`/
`pg_toast` и др.). Write-грамматика — только однотабличные `INSERT VALUES`, `UPDATE ... WHERE`,
`DELETE ... WHERE`.

#### Scenario: Опасная функция в чтении
- **WHEN** модель передала `SELECT pg_read_file('/etc/shadow')`
- **THEN** запрос отклоняется с `sql_refused`, psql не запускается

#### Scenario: Опасная функция в write
- **WHEN** модель добавила `UPDATE users SET x = nextval('s') WHERE id = 1` или `DELETE FROM t WHERE pg_sleep(1) IS NULL`
- **THEN** `add_actions` отклоняет действие `schema_error:` до одобрения

#### Scenario: Сложное изменение
- **WHEN** модель добавила `sql_exec` с `WITH d AS (DELETE FROM users RETURNING *) SELECT * FROM d`
- **THEN** `add_actions` отклоняет действие `schema_error:` до одобрения

#### Scenario: Каноническая форма
- **WHEN** модель передала `SELECT id FROM users WHERE id = 1; -- ok`
- **THEN** исполняется деплексированный запрос без комментариев, повторно проверенный парсером

### Requirement: `sql_exec` — простые изменения с первичным ключом

SHALL `sql_exec` принимает `database` (обязательно), `sql`, `host?`, `port?`; действие исполняет
ровно один однотабличный `INSERT VALUES`/`UPDATE ... WHERE`/`DELETE ... WHERE`, требует первичный
ключ целевой и затронутых таблиц, `repeat=1`, запрещает алиасы, изменение PK, системные схемы,
DDL, `TRUNCATE`, `COPY`, `SET`, `GRANT`, `WITH`, подзапросы, `INSERT ... SELECT`, multi-table,
`RETURNING` и `ON CONFLICT`; эффективные `database`/`host`/`port` замораживаются в действии.

#### Scenario: UPDATE по PK
- **WHEN** модель предложила `UPDATE users SET bonus = bonus + 100 WHERE id IN (1, 2)`
- **THEN** действие принимается после проверки SQL и PK; риск `data_write`, `repeat: 1`

#### Scenario: Нет primary key
- **WHEN** таблица не имеет первичного ключа
- **THEN** `add_actions`/`finish_plan` отклоняет `sql_exec` с `schema_error:` до парковки

#### Scenario: UPDATE первичного ключа
- **WHEN** действие меняет колонку первичного ключа
- **THEN** оно отклоняется `schema_error:` до одобрения

### Requirement: Каскады и триггеры в изменениях

SHALL Для `DELETE` планировщик рекурсивно находит ссылающиеся FK с `confdeltype='c'` и включает
их таблицы в preview/undo/verify; `SET NULL`/`SET DEFAULT`, `UPDATE`-каскады и пользовательские
триггеры (`NOT tgisinternal`) на целевой/каскадных таблицах отклоняются `schema_error:` до
одобрения.

#### Scenario: DELETE с ON DELETE CASCADE
- **WHEN** модель добавила `DELETE FROM users WHERE is_test = true`, а `bonus_ledger` ссылается на `users(id) ON DELETE CASCADE`
- **THEN** preview содержит обе таблицы, их строки/примеры/PKs/fingerprint, undo хранит before-image обеих, verify проверяет обе

#### Scenario: Неподдерживаемый каскад/триггер
- **WHEN** на таблице есть `ON DELETE SET NULL` или пользовательский триггер
- **THEN** `add_actions`/`finish_plan` отклоняет `schema_error:` до парковки

### Requirement: Предпросмотр данных считает код

SHALL Для `sql_exec` `finish_plan` read-only запросами вычисляет по каждой затронутой таблице
`RowsAffected` (int64), `PKs` (все затронутые PK в пределах `db_max_rows_per_action`), `Fingerprint`
(sha256 по отсортированному каноническому JSON PK; для INSERT пусто), `Examples` (до
`db_preview_examples_max`), `PrimaryKey`, `UndoLog`/`UndoPending` и общий `Preview.Backup`/
`Rollback`; `add_actions` считает только схему/guard/PK/каскады. Превышение лимита или ошибка
preview отклоняет план.

#### Scenario: Удаление тестовых пользователей
- **WHEN** модель добавила `DELETE FROM users WHERE is_test = true`
- **THEN** план содержит число строк, примеры и PK пользователей и `bonus_ledger`, пути дампа и undo

#### Scenario: Ошибка preview
- **WHEN** таблица в SQL не существует или запрос preview завершился ошибкой
- **THEN** `finish_plan` возвращает `precondition_failed:`/`schema_error:`, парковки нет

### Requirement: Обязательный бэкап до первого изменения

SHALL Перед первым `sql_exec` всегда создаётся `pg_dump -Fc` каждой затронутой базы в
`<state>/backups/...` (`0700`/`0600`, `sha256`/размер/meta, проверка восстановления) — один дамп на
`(task,plan,database,host,port)`. Бэкап нельзя отключить: `create_backup` нет в API/CLI/вебе, API
отклоняет поле, старые `create_backup:false` игнорируются. `delete_backup_after_verify` (дефолт
false) удаляет дамп/meta/undo после `verify passed`.

#### Scenario: Бэкап обязателен
- **WHEN** человек одобрил план с `sql_exec` без флагов или со старым `create_backup:false`
- **THEN** перед первым изменением создан и проверен дамп, запись `backup` в журнале, после verify дамп остаётся, а `create_backup:false` не отключает бэкап

#### Scenario: Отключение бэкапа отклонено
- **WHEN** человек передал `--no-db-backup` в CLI, `create_backup` в API или снял флаг в вебе
- **THEN** CLI/API отклоняют попытку, веб не даёт снять бэкап, полный дамп создаётся перед изменением

#### Scenario: Удаление после проверки
- **WHEN** включён `delete_backup_after_verify` и verify вернул `passed`
- **THEN** дамп/meta/undo-логи плана удаляются, в журнал пишется `backup delete <path>` actor `system`, задача `done`

### Requirement: Script-действия не обходят контур данных

SHALL На target запрещены `script`-действия плана: `add_actions`/`finish_plan` отклоняют их, а
сохранённые одобренные `script` не исполняются (`script_disabled:`) без обращения к target,
поэтому через них нельзя вызвать `psql` или изменить БД без preview/бэкапа/verify. `run_script`
остаётся песочницей агента с Landlock и read-only `target_read`, не меняющей target и БД;
`psql` в `bash`/verify остаётся `forbidden-psql`.

#### Scenario: Script с psql отклонён
- **WHEN** модель предложила `script`-действие с вызовом `psql` или `python3`/библиотеки БД
- **THEN** действие отклонено до плана/исполнения, target и БД не изменены, запись `command` не создана

#### Scenario: Legacy script не исполняется
- **WHEN** сохранённая задача содержит одобренное `script`-действие
- **THEN** исполнитель возвращает `script_disabled:` без запуска интерпретатора и без изменения БД

### Requirement: Исполнение с проверкой состава строк и undo

SHALL `sql_exec` исполняется в одной интерактивной транзакции через `target.Stream`: блокируются
before-image/PK целевой и cascade-таблиц, сверяются фактическое число строк и `Fingerprint` с
одобренными; расхождение даёт `ROLLBACK` и `plan_stale:` без DML. Undo-запись пишется в
`<undo>.pending` до `COMMIT`, после успеха переименовывается в `undo-<index>.jsonl`, при
ошибке/`ROLLBACK` удаляется. Откат — отдельный план/действие или ручное восстановление дампа.

#### Scenario: Состав строк изменился при том же count
- **WHEN** между одобрением и исполнением одна строка заменена другой так, что count совпал
- **THEN** fingerprint не совпадает, транзакция откатывается, данные не меняются, ответ `plan_stale:`

#### Scenario: Число строк изменилось
- **WHEN** между одобрением и исполнением число подходящих строк стало другим
- **THEN** транзакция откатывается, данные не меняются, модель получает `plan_stale:`

#### Scenario: Успешное изменение
- **WHEN** `UPDATE` затронул ровно одобренные строки
- **THEN** транзакция фиксируется, undo-лог переименован в итоговый, журнал содержит `sql_exec` и `exit_code`

### Requirement: Журнал запросов к БД

SHALL Каждый выполненный на сервере psql-вызов (`db_connect`, `db_query`, preview, `sql_exec`,
dump/restore) журналируется как `command` с `actor` (`ops`/`verify`/`system` для `backup delete`),
SQL/операцией и `exit_code`; `output` — сводка (`rows/columns/truncated`, `size/sha256/database`,
`connected`), полные выводы — в артефактах `0600`, содержимое строк БД и дампа в журнал не
попадает; ошибка psql после запуска журналируется, отказ guard до запуска — нет.

#### Scenario: Запрос модели
- **WHEN** ops выполнил `db_query` и `sql_exec`
- **THEN** в `journal.jsonl` есть записи `command` с SQL, сводкой и `exit_code` для каждого вызова

#### Scenario: Отказ до исполнения
- **WHEN** `sqlguard` отклонил SQL до запуска psql
- **THEN** запись `command` об исходном SQL не добавляется, отказ возвращён модели

### Requirement: Снимки таблиц до и после sql_exec

SHALL Для `sql_exec` preview фиксирует снимок затронутых target/cascade-таблиц до изменения
(число строк и sha256 канонических строк в порядке PK) в пределах лимита конфигурации; исполнитель
фиксирует снимки до и после в `ExecutionFact`; при превышении лимита снимок явно помечается
неполным и не используется как доказательство неизменности.

#### Scenario: Снимок таблицы в пределах лимита
- **WHEN** preview `DELETE` в `filmoteka.reviews` видит 15 строк при лимите 1000
- **THEN** preview содержит снимок «до» с count 15 и sha256, а факт исполнения — снимки «до» и «после» count 12

#### Scenario: Таблица больше лимита
- **WHEN** число строк таблицы превышает лимит снимка
- **THEN** снимок помечается неполным, план не падает из-за размера, а verify не заявляет полную неизменность таблицы

#### Scenario: Изменение после исполнения
- **WHEN** после `sql_exec` строка таблицы изменилась в обход плана
- **THEN** снимок «после» и текущее состояние расходятся, verify видит расхождение

### Requirement: Опасные формы SQL отклоняются до psql

SHALL `db_query` и `sql_exec` отклоняют `COPY` (включая `COPY ... TO PROGRAM`), `SELECT INTO`,
DDL, `SET`, `CALL` и опасные функции на этапе разбора AST до запуска psql; транзакция
`BEGIN READ ONLY` остаётся дополнительным слоем, а не единственной защитой.

#### Scenario: COPY TO PROGRAM через db_query
- **WHEN** модель передала `COPY (SELECT 1) TO PROGRAM 'id'`
- **THEN** вызов отклонён `sql_refused:` до psql, запись `command` не создана, программа на target не запущена

#### Scenario: COPY через sql_exec
- **WHEN** модель добавила `sql_exec` с `COPY users TO '/tmp/x'`
- **THEN** `add_actions` отклоняет действие `schema_error:` до одобрения

#### Scenario: Опасная функция в SELECT
- **WHEN** `db_query` содержит `SELECT pg_read_file('/etc/shadow')` или `dblink(...)`
- **THEN** запрос отклонён `sql_refused:` до psql и не меняет состояние target
