# database Specification

## ADDED Requirements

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
