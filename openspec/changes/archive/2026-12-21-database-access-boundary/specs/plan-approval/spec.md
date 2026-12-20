# plan-approval Specification

## ADDED Requirements

### Requirement: Действие `sql_exec` и его хэш

SHALL `add_actions` принимает `{"kind":"sql_exec","sql":{"database","sql","host"?,"port"?},
"reason"?}`, `repeat` фиксирован равным 1; эффективные `database`/`host`/`port` замораживаются в
`SQLAction`, а `SQLAction` входит в `hashAction` после `script` (порядок `index,kind,command,file,
script,sql,reason,repeat`). Действие проходит `sqlguard`, проверку PK/каскадов и получает риск
`data_write` уровня `high`; старые планы без `sql` читаются как раньше.

#### Scenario: Добавление sql_exec
- **WHEN** модель добавила простое `UPDATE ... WHERE` в черновик
- **THEN** действие принято с `repeat: 1`, риск плана `high`, `SQLAction` содержит эффективные параметры

#### Scenario: Неверный repeat
- **WHEN** модель передала `repeat: 2` для `sql_exec`
- **THEN** `add_actions` отклоняет `schema_error:` до любых чтений и парковки

### Requirement: Предпросмотр и бэкап `sql_exec`

SHALL `Preview.SQL` содержит `Database`, `Statement`, `Tables` (каждая с `Table`, `Kind`,
`PrimaryKey`, `RowsAffected`, полными `PKs`, `Fingerprint` и `Examples`), общий `RowsAffected`,
`UndoLog`/`UndoPending`; канонические `Preview.Backup`/`Rollback` содержат путь дампа, undo и
предупреждения. `Preview.SQL`, `Backup`, `UndoLog`, `Rollback` в `plan_hash` не входят;
`add_actions` считает только схему/guard/PK/каскады, `finish_plan` — count/examples/PKs/
fingerprint/пути/rollback.

#### Scenario: Предпросмотр DELETE с cascade
- **WHEN** модель добавила `DELETE FROM users WHERE is_test = true`
- **THEN** `Preview.SQL.Tables` содержит `users` и `bonus_ledger`, их PKs/fingerprint/примеры, `Preview.Backup` и `Preview.Rollback` заполнены

#### Scenario: Изменение SQL после одобрения
- **WHEN** SQL в плане изменён после одобрения
- **THEN** проверка `plan_hash` отклоняет исполнение `plan_stale:` без запроса к БД

#### Scenario: Старый план без SQLPreview
- **WHEN** у сохранённого `sql_exec` нет `Preview.SQL`
- **THEN** исполнитель возвращает `plan_stale:` без паники и без psql

### Requirement: Обязательный бэкап и флаг удаления после verify

SHALL Бэкап БД перед первым `sql_exec` обязателен и не отключается решением человека. `approve`
принимает только необязательный `delete_backup_after_verify` (дефолт false); для планов без
`sql_exec` флаг игнорируется. Флаг сохраняется в задаче, `Reply.Payload` и журнале `approval`
(`omitempty`; не в rejection). CLI, API и веб не принимают `create_backup`; старые решения с
`create_backup: false` читаются без права отключить бэкап.

#### Scenario: Дефолтное одобрение
- **WHEN** человек одобрил план с `sql_exec` без флагов
- **THEN** решение не содержит `create_backup`, `delete_backup_after_verify=false`, а исполнитель всё равно создаёт и проверяет дамп

#### Scenario: Отключение бэкапа невозможно
- **WHEN** человек передал `create_backup: false` в API или `--no-db-backup` в CLI
- **THEN** API отвечает 400, CLI отклоняет неизвестный флаг, веб не показывает такой опции; старые решения с `create_backup: false` игнорируют его при исполнении

#### Scenario: Старое решение
- **WHEN** загружено сохранённое решение без поля `delete_backup_after_verify`
- **THEN** оно читается как `delete_backup_after_verify=false`, бэкап обязателен

### Requirement: Исполнение `sql_exec` и `plan_stale`

SHALL Исполнитель для `sql_exec` под замком проверяет предусловия, всегда создаёт и проверяет
дамп до первого изменения, затем `db.Writer.Execute` в одной транзакции сверяет
count/fingerprint PK до DML и пишет undo `.pending` до `COMMIT`. Расхождение даёт `ROLLBACK` и
`plan_stale:` без инкремента `executions_used`. После `passed` с флагом удаления дамп/meta/undo
удаляются до очистки плана; ошибка удаления не отменяет `done`.

#### Scenario: Бэкап не удался
- **WHEN** `pg_dump` или проверка восстановления завершились ошибкой
- **THEN** `sql_exec` не исполняется, данные не меняются, модель получает ошибку/`precondition_failed:`

#### Scenario: Число или состав строк изменились
- **WHEN** фактическое число строк или fingerprint PK не равны одобренным
- **THEN** транзакция откатывается, данные не меняются, ответ `plan_stale:`

#### Scenario: Успешный UPDATE
- **WHEN** count и fingerprint совпали, DML выполнен
- **THEN** транзакция зафиксирована, undo переименован, запись `sql_exec` в журнале с `exit_code` и сводкой

### Requirement: Очистка бэкапа после verify

SHALL После вердикта `passed` при `delete_backup_after_verify=true` удаляются дамп, meta и
undo-логи плана; событие `backup delete <path>` пишется как `command` с actor `system`; при
`false` или `failed`/`unachievable`/`refused` файлы остаются. Ошибка удаления логируется и не
меняет `done`.

#### Scenario: Удаление после passed
- **WHEN** verify вернул `passed`, а флаг удаления включён
- **THEN** файлы плана удалены, задача `done`, в журнале есть `backup delete <path>` actor `system`

#### Scenario: Сохранение после failed
- **WHEN** verify вернул `failed`, флаг удаления включён
- **THEN** бэкап и undo-логи остаются для разбора и отката
