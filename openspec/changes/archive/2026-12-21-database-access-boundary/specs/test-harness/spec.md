# test-harness Specification

## ADDED Requirements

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
