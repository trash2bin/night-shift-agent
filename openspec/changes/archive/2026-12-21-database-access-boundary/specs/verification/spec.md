# verification Specification

## ADDED Requirements

### Requirement: Verify проверяет данные через db_query

SHALL Verify получает read-only `db_query`; вход содержит `sql_exec`, `SQLPreview` (таблицы/PKs/
fingerprint/примеры) и `ExecutionSQLFact`. Verify через `db_query` проверяет каждую таблицу плана
(включая cascade): DELETE — отсутствие строк, UPDATE — значения, INSERT — наличие PK/значений,
возвращает checks и пишет запросы в журнал с `actor: verify`.

#### Scenario: Проверка DELETE с cascade
- **WHEN** план удалил тестовых пользователей и их `bonus_ledger`-строки
- **THEN** verify проверяет отсутствие строк в обеих таблицах по PK и отмечает checks `pass` только при совпадении

#### Scenario: Проверка UPDATE
- **WHEN** план начислил бонусы и исполнитель отчитался об успехе
- **THEN** verify читает затронутые строки по PK через `db_query` и сверяет значения с планом

#### Scenario: Данные не изменились
- **WHEN** фактическое состояние БД не совпадает с одобренным планом
- **THEN** verify возвращает `failed` с проваленным check и замечаниями, задача возвращается ops

#### Scenario: Read-only
- **WHEN** verify пытается выполнить мутирующий SQL через `db_query`
- **THEN** запрос отклоняется `sql_refused:`/`BEGIN READ ONLY`, данные не меняются

### Requirement: Журнал verify-запросов к БД

SHALL Запросы verify к БД журналируются как `command` с `actor: verify`, SQL, сводкой `output`
(без строк данных) и `exit_code`; отказы `sqlguard` до исполнения не создают запись `command`, а
отражаются в результате тула.

#### Scenario: Успешный запрос verify
- **WHEN** verify выполнил `db_query` для проверки данных
- **THEN** в журнале есть `command/verify` с SQL, сводкой и `exit_code: 0`

#### Scenario: Отказ guard
- **WHEN** verify передал недопустимый SQL
- **THEN** запрос отклонён до psql, запись `command` не добавлена
