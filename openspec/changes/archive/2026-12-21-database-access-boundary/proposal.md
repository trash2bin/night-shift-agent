# Proposal

## Why

Первая поставка закрывает чтение файлов, сервисные команды, планы, verify и песочницу, но не
закрывает требования ТЗ по данным PostgreSQL: `psql` в `bash` запрещён, тулов для чтения и
изменения данных нет, план не показывает число затрагиваемых строк, примеры записей и откат для
данных, а проверяемого бэкапа базы перед первым изменением данных нет. Из-за этого сценарии S4/S5
и журнал просьбы по данным (`13.3`, `15.x`) остаются незакрытыми.

## What Changes

- **Подключение к PostgreSQL на неизвестном сервере.** Новый read-only тул `db_connect` проверяет
  подключение через SSH (`sudo -n -u <db_superuser> psql`, без DSN и пароля), валидирует
  `database`/`host`/`port` и сообщает, удалось ли подключиться, версию сервера и доступные базы.
  `psql` в `bash` остаётся запрещён.
- **Чтение данных.** Новый тул `db_query` (десятый тул ops и пятый тул verify) исполняет один
  простой `SELECT` под `BEGIN READ ONLY` с таймаутами, лимитом строк и каноническим SQL после
  разбора `pg_query_go/v6`; результат ограничивается на сервере через `LIMIT max+1`.
- **Изменение данных.** Новое действие плана `sql_exec` — однотабличные `INSERT ... VALUES`,
  `UPDATE ... WHERE`, `DELETE ... WHERE` с обязательным первичным ключом. Поддерживается
  `DELETE` с `ON DELETE CASCADE` (cascade-таблицы входят в preview, undo и verify); `SET NULL`/
  `SET DEFAULT`, пользовательские триггеры, изменение PK, multi-table, CTE, подзапросы,
  `INSERT ... SELECT`, DDL, `TRUNCATE`, `COPY`, `SET` в первом срезе отклоняются.
- **Предпросмотр, отпечаток и бэкап.** Код считает число строк, примеры, primary key, полный
  отпечаток затронутых PK (fingerprint), пути бэкапа и undo; риск `data_write` — `high`.
  Бэкап базы (`pg_dump -Fc`) создаётся в state volume перед первым изменением данных **всегда** и
  проверяется восстановлением во временную БД; отключить его нельзя ни одним каналом, остаётся
  чекбокс «Удалить бэкап после успешной проверки» (по умолчанию выключен). Script-действия на
  target запрещены, чтобы `psql`/произвольный скрипт не обходили SQL-контур.
- **Исполнение и откат.** `sql_exec` исполняется в одной интерактивной транзакции через
  `target.Stream`: before-image/PK блокируются, fingerprint и число строк сверяются с одобренными,
  расхождение даёт `plan_stale:` и `ROLLBACK`; undo-запись (`*.pending`) пишется до `COMMIT`,
  после успеха атомарно переименовывается. Все запросы и команды к БД попадают в `journal.jsonl`
  с `exit_code`; содержимое строк БД в журнал не дублируется.
- **Verify и стенды.** Verify получает read-only `db_query`, полный список PK/таблиц из плана и
  факты исполнения; проверяет все затронутые таблицы, включая cascade. Добавляются стенды S4/S5 на
  существующих локальных образах, чекеры и журнал `docs/runs/data-request.jsonl`.
- **`psql`-микрофайл.** Запрет `psql` вынесен в отдельный Go-файл `internal/gate/psql.go` с
  правилом `forbidden-psql` и подсказкой использовать `db_connect`/`db_query`/план `sql_exec`;
  отдельного тестового режима с отключением правила нет.
- **Запрет script-действий.** `add_actions`/`finish_plan` отклоняют `kind:"script"`, схема тула
  содержит только `command`/`file_write`/`sql_exec`; legacy-одобренные `script` не исполняются
  (`script_disabled:`), `run_script` остаётся песочницей агента с read-only мостом.

## Capabilities

### New Capabilities

- `database`: подключение, read/write SQL guard, каскады, fingerprint, предпросмотр, бэкап,
  исполнение, undo, журнал и ограничения работы с PostgreSQL.

### Modified Capabilities

- `agent-tools`: `db_connect`, `db_query` в ops/verify, `sql_exec` в `add_actions` и
  `execute_plan_action`, новые промпты/схемы.
- `command-gate`: отдельное правило `forbidden-psql` и сообщение об использовании тулов.
- `plan-approval`: действие `sql_exec`, его хэш, риск, предпросмотр, fingerprint, бэкап, undo,
  решение по бэкапу и исполнение.
- `human-channel`: карточка SQL-плана, примеры/числа/бэкап/откат, обязательный бэкап и один
  чекбокс удаления после verify в вебе/API/CLI.
- `verification`: read-only `db_query` у verify и проверка всех затронутых данных по плану и фактам.
- `test-harness`: unit/scripted-тесты SQL guard/DB-адаптера/транспорта, стенды S4/S5, чекеры,
  обновление acceptance.
- `deployment`: сборка с `pg_query_go/v6` (cgo/gcc только в build-стадии), runtime-образ без
  новых сервисов.

## Impact

- Код: `internal/db` (без вложенного подпакета), `internal/gate`, `internal/domain`,
  `internal/planner`, `internal/executor`, `internal/agents/{ops,verify}`, `internal/orchestrator`,
  `internal/channel/{cli,web}`, `internal/journal`, `internal/config`, `internal/target`,
  `internal/prompts`, `cmd/agent`.
- Контракты/документация: `docs/contracts.md`, `docs/stack.md`, `README.md`, `openspec/specs/*`,
  `scripts/acceptance_lib.py`/`scripts/acceptance.sh`, `docs/runs/README.md`.
- Зависимость: `pg_query_go/v6` (cgo); `Dockerfile` переводится на `CGO_ENABLED=1` и C-тулчейн в
  build-стадии, runtime остаётся `debian:bookworm-slim`; новых сервисов/образов не добавляется.
- Вне рамок: watcher `15.6`, Telegram, другие СУБД, автоматический откат по кнопке, сложные
  write-формы SQL; `script`-обход закрыт запретом target-скриптов.
