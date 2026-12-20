# command-gate Specification

## ADDED Requirements

### Requirement: `psql` запрещён отдельным правилом

SHALL Команда `psql` в эффективном argv (включая обёртки `sudo`/`env`/`nice`/`timeout`)
классифицируется как `forbidden` с правилом `forbidden-psql` и причиной-подсказкой
`use db_connect/db_query; change data via an sql_exec plan action`; правило реализовано в
отдельном Go-файле `internal/gate/psql.go` и не отменяется переопределением, одобрением или
заметкой. Остальные клиенты БД остаются в `forbidden-database`.

#### Scenario: Прямой и sudo psql
- **WHEN** модель прислала `psql -c 'select 1'` или `sudo -u postgres psql -c 'DROP DATABASE app'`
- **THEN** результат `forbidden`, правило `forbidden-psql`, причина предлагает встроенные тулы

#### Scenario: Переопределение не ослабляет
- **WHEN** файл переопределения пытается разрешить `psql` читающей командой
- **THEN** предупреждение записано, команда остаётся `forbidden-psql`

#### Scenario: Другие клиенты БД
- **WHEN** модель прислала `pg_dump`, `pg_restore`, `dropdb`, `createdb` или `createuser`
- **THEN** они остаются `forbidden-database`

#### Scenario: Запрет без тегового режима
- **WHEN** собирается и тестируется бинарник
- **THEN** `psql` всегда возвращает `forbidden-psql`; отдельного тестового режима с отключением правила нет, read-allowlist не расширяется
