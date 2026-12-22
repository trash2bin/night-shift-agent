# Design

## Context

См. `proposal.md` — Why. Сейчас `internal/planner/preview.go` создаёт бэкап и diff только в
`previewFileWrite`; `previewCommand` собирает `WritePaths`, `ResolvedArgv`, `writable` и
`write_path`/`write_identity`, но не читает оригиналы и не сохраняет их. `file_write` в
`executor.executeFileWrite` пишет через `/bin/bash -c 'cat > "$1"'` от `ops`, поэтому
root-owned конфиги structural-путём недоступны. `Plan`/`Action` — данные, `Preview` считается
кодом и не входит в `plan_hash`; одобрение привязано к `plan_hash`, исполнитель перепроверяет
все `Preview.Preconditions` под замком.

## Goals / Non-Goals

**Goals:**

- Закрыть ТЗ «перед первым изменением данных есть резервная копия» для файловых изменений, а не
  только для `sql_exec` и непривилегированного `file_write`.
- Дать модели структурный путь для правки root-owned конфигов (`file_write` + `sudo: true`),
  чтобы ей не приходилось выбирать `command` только из-за прав.
- Для `command`, меняющих содержимое существующих файлов, гарантировать бэкап, предпросмотр и
  обнаружение расхождения до исполнения.

**Non-Goals:**

- Автоматический откат произвольных команд или выполнение команды на этапе планирования ради
  diff.
- Поддержка произвольного пользователя в `file_write` (кроме root), новые СУБД/стенды и
  изменение контура одобрения/verify.
- Обновление корневого `README.md` (по решению владельца); контракт и спеки обновляются.

## Decisions

### D1. `file_write` получает явный `sudo: true`

В `FileInput`/`FileAction` добавляется `Sudo bool` (`json:"sudo,omitempty"`). `true` означает
запись от `root` через `sudo -n` (в ТЗ у `ops` sudo без пароля); произвольный пользователь не
вводится, чтобы не расширять поверхность без необходимости. Поле входит в `Action`/`plan_hash`;
старые планы без поля читаются как `sudo: false` и сохраняют прежний хэш.

Планировщик:
- по-прежнему проверяет `ClassifyFileWritePath` и `SensitiveReadPath` до любого чтения;
  `sudo: true` не снимает `forbidden` (`sudoers`, `authorized_hosts`, `/etc/shadow`,
  `sshd_config` и т. п.);
- читает `stat`/`cat` через `sudo -n -u root` (для чувствительных — через `readRedacted`,
  старое содержимое не попадает в журнал и diff), сохраняет бэкап существующего файла тем же
  `writeBackup`/`backupPath`, что и сейчас, и заполняет `Preview.Backup`/`Diff`/`Rollback`;
- ставит предусловия `dir`/`file`/`content_sha256`/`writable`/`write_path`/`write_identity` с
  `User: "root"`, чтобы проверка шла от того же пользователя, что и запись.

Исполнитель:
- резолвит путь и проверяет предусловия от `root` (существующий `PreconditionCommand` уже
  оборачивает проверку в `sudo -n -u root`);
- пишет содержимое фиксированным argv через `sudo -n` (in-place writer вроде `tee`/фиксированный
  helper), сохраняя владельца/режим существующего файла; содержимое передаётся только stdin, не
  подставляется в shell-строку;
- при ошибке `sudo -n`/недоступном чтении на этапе планирования возвращает
  `precondition_failed:`, при расхождении после одобрения — `plan_stale:` без записи.

Отвергнуто: разрешать `sudo` только в `command` (нет структурного diff/бэкапа) и делать
`file_write` автоматически root при ошибке доступа (скрытое повышение прав; модель и человек
должны видеть режим в плане и `writable`/`secret_read` рисках).

### D2. Обязательные бэкапы для файловых `command`

В `previewCommand` (при `Finish`, до одобрения) для каждого `command` определяются цели
содержимого по уже существующему `analysis.Targets`: `isContentOp(op)` (всё, кроме
`chmod`/`chown`/`chgrp`), включая строгие цели и существующие кандидаты `cp`/`mv`/`install`.
Новые/отсутствующие цели бэкапа не требуют. Существующий симлинк для операций над записью
каталога (`rm`/`unlink`, `mv`/`move-src`/`move`, `ln` и link-формы `cp`/`install`) не является
regular-файлом и content-бэкапа не требует — цель пропускается (риск потери данных нулевой);
для `tee`/`cp`/`install`/`dd`/`sort`/`truncate`/`shred`, пишущих сквозь симлинк, проверяется и
бэкапится regular-цель через `stat -L`/`cat` (битый симлинк или нерегулярная цель — fail-closed).
Для существующей regular-цели:

1. Канонизировать путь и определить существование/тип (`stat -c %F`) от эффективного
   пользователя команды (`sudo`-контекст анализа уже есть; используем ту же конвенцию
   `sudo -n -u <user>`, что и предусловия).
2. Если цель — не regular-файл (каталог, устройство, симлинк-цепочка сверх уже проверяемых
   предусловий) или чтение вернуло ошибку/таймаут/`Truncated` — отказ
   `precondition_failed: backup <target>: ...` до одобрения. Нельзя сохранить частичный бэкап.
3. Прочитать содержимое (для `sensitive_reads` в режиме `plan` — redacted, без записи stdout в
   журнал), посчитать sha256 и вызвать существующий `writeBackup`. Если обычное чтение вернуло
   `Truncated` (файл больше `read_output_cap`), планировщик читает оригинал потоково через
   `target.Streamer` (`cat -- <path>`) в пределах `file_backup_max_bytes` (конфиг, по умолчанию
   16 МиБ): буфер ограничен, лишние байты отбрасываются с признаком превышения; потоковое чтение
   журналируется preflight `command` с `actor: ops`, для sensitive stdout/stderr не пишутся.
   Превышение лимита, ошибка или отсутствие `Streamer` — `precondition_failed: backup <target>: ...`
   до одобрения; частичный бэкап не создаётся. в
   `<state>/backups/<task>/<plan_seq>/<action_index>/<target_index>/original` (`0600`, каталоги
   `0700`); `writeBackup` уже пишет `backup` в журнал и проверяет чтение после записи.
4. Добавить в `Preview.Backups` запись `{target, backup, size_before, sha256_before}` и
   предусловие `content_sha256` для цели (с тем же `User`), чтобы исполнитель под замком
   обнаружил изменение содержимого до запуска команды. Существующие
   `write_path`/`write_identity`/`writable` сохраняются.

Порядок/лимиты: бэкапы создаются атомарно в рамках `Finish`; ошибка отменяет план (как сейчас
с бэкапом `file_write`), черновик и счётчик планов не меняются. Для `mv` резервируются источник
и существующая цель назначения; для `rm` — удаляемый regular-файл; `chmod`/`chown`/`chgrp` и
новые файлы бэкап не требуют. `Repeat > 1` для пишущей команды уже запрещён существующей
проверкой.

Отвергнуто: пытаться исполнять команду на этапе планирования или универсально воспроизводить
`sed`/`patch`, чтобы получить точный новый файл (это исполнение мутации до одобрения); вместо
этого — бэкап, хэш и явная пометка о недоступности diff, когда новое содержимое не выводится
статически.

### D3. Предпросмотр и откат command

В `domain.Preview` добавляется `Backups []BackupPreview` (`json:"backups,omitempty"`); старые
`Backup`/`Diff`/`Rollback` остаются для совместимости (`Backup` — по-прежнему один путь для
`file_write`/SQL, для command основной список — `Backups`). `Preview.Diff` для command
агрегирует unified diff по целям, где новое содержимое выводится без запуска команды:
- `tee` — из `stdin` (для чувствительной цели `redactedDiff`);
- `rm` — удаление старого содержимого;
- простой `cp` из читаемого regular-источника — если источник удалось прочитать;
- иначе diff пуст, а `Preview.Rollback` явно содержит `diff unavailable without executing the
  command; restore <target> from backup <backup>`.

Для существующих целей `Preview.Rollback` перечисляет `restore <target> from backup <backup>`
(и `remove created file <path>` для новых content-целей, если они известны); общие побочные
эффекты command по-прежнему не отменяются автоматически — это отдельный план. Для старых
планов без `Backups` поведение и рендер прежние; `Preview` не входит в `plan_hash`.

### D4. Веб-карточка и контракт

Шаблон `task.html` показывает `Preview.Backups` (цель + путь бэкапа) для command, сохраняя
прежний вывод `Preview.Backup`/`Preview.Diff`/`Preview.Rollback`; подписи используют
существующие локализованные ключи `action.backup`/отката, пути и diff не переводятся. В
`docs/contracts.md` фиксируются `file_write.sudo`, `Preview.Backups`, правила бэкапа command,
`content_sha256` и ошибки; корневой `README.md` не трогается.

### D5. Тесты и совместимость

Добавляются unit-тесты планировщика/исполнителя с `target.Scripted` и существующими
`newTestPlanner`/fake executor (без сети и LLM):
- `file_write` с `sudo: true`: scripted-ответы `sudo -n -u root ...`, бэкап/дифф/`writable`,
  запись через sudo-helper, сохранение режима, отказ без sudo/sudo error/forbidden, `plan_stale`;
- `command`-бэкапы: `tee`, `sed -i`, `cp`, `mv`, `rm`, несколько целей, новые файлы/`chmod`,
  запись `backup` в журнал, содержимое и режим `0600`, rollback/diff, fail-closed на
  каталоге/ошибке/truncated, `plan_stale` после изменения файла;
- web-тест рендера `Preview.Backups`/rollback и отсутствия старого секрета.

## Risks / Trade-offs

- `[Big/root-only target]` → не пытаться сохранить частичный бэкап: `content_sha256` и чтение
  идут через тот же эффективный контекст; ошибка даёт fail-closed до одобрения. Файлы больше
  `read_output_cap` читаются потоково до `file_backup_max_bytes`; выше лимита — fail-closed,
  модель может предложить `file_write`/другой план. Расход памяти ограничен лимитом.
- `[Secret leakage]` → `sensitive_reads` и redacted-чтение/бэкап `0600`/`0700`; старый секрет не
  попадает в diff/журнал; запрещённые пути отклоняются до любого sudo-чтения.
- `[TOCTOU]` → существующие `write_path`/`write_identity` плюс новый `content_sha256`
  перепроверяются исполнителем под замком; расхождение — `plan_stale:` без запуска.
- `[Diff unavailable]` → явно указывается в `Preview.Rollback`; бэкап и restore-пути всё равно
  обязательны, обещать автоматический откат произвольной команды нельзя.
- `[Backup cleanup]` → файловые бэкапы, как и прежние `file_write`, остаются в state volume; новые
  правила очистки не вводятся, чтобы не менять контракт удаления DB-бэкапов.
- `[Breaking contract for consumers]` → поля аддитивны (`omitempty`), старые планы и JSON
  читаются без ошибок; `plan_hash` меняется только у новых действий с `sudo: true`.

## Migration Plan

1. Добавить поля/структуры в `domain` и сериализацию с `omitempty`; старые планы не меняют
   хэш.
2. Реализовать `sudo`-ветку `file_write` в планировщике/исполнителе и обновить описания тулов
   без изменения набора тулов.
3. Добавить сбор оригиналов, бэкапы, `content_sha256`, diff/rollback для command-мутаций;
   обновить `Preview`/шаблон карточки/`docs/contracts.md`.
4. Покрыть тестами, прогнать `./scripts/check.sh` и `openspec validate --all --strict`.

Откат — реверт кода и дельт; ранее созданные планы с `sudo`/`Backups` остаются читаемыми, а
бэкапы — в state volume. Миграция данных/конфига не требуется.
