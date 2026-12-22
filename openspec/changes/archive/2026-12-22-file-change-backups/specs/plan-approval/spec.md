# Spec Delta

## ADDED Requirements

### Requirement: Привилегированный file_write с бэкапом

SHALL `file_write` с `sudo: true` читает оригинал и проверяет предусловия от `root`, сохраняет бэкап (`0600` в `0700`-каталогах state volume), `Preview.Backup`, diff (для чувствительного — redacted), `content_sha256`, `write_path`/`write_identity` и `restore`-откат, а исполнитель пишет файл от `root`, сохраняя владельца и права существующего файла. Для нового файла бэкапа нет, откат — `remove created file`.

#### Scenario: Root-owned конфиг обновляется через file_write

- **WHEN** план содержит `file_write` в существующий root-owned `/etc/nginx/conf.d/site.conf` с `sudo: true`
- **THEN** план принят, `Preview.Backup` читается в state volume со старым содержимым, diff показывает изменение, `writable` имеет `User: "root"`, а исполнение меняет файл от `root` без потери владельца и режима

#### Scenario: Новый root-файл

- **WHEN** модель добавляет `file_write` в отсутствующий `/etc/nginx/conf.d/new.conf` с `sudo: true`
- **THEN** бэкап не создаётся, `Preview.Rollback` равен `remove created file /etc/nginx/conf.d/new.conf`, а исполнение создаёт файл от `root`

#### Scenario: Sudo недоступен

- **WHEN** для `file_write` с `sudo: true` команда `sudo -n` не может прочитать оригинал или проверить `writable`
- **THEN** планировщик возвращает ошибку `precondition_failed:`, план не паркуется и target не изменяется

#### Scenario: Изменение после одобрения

- **WHEN** план с привилегированным `file_write` одобрен, но содержимое или путь файла изменились до исполнения
- **THEN** исполнитель возвращает `plan_stale:` без записи, бэкап остаётся прежним

### Requirement: Обязательный бэкап файловых мутаций command

SHALL До одобрения планировщик сохраняет бэкап каждого существующего regular-файла, чьё содержимое меняет `command` (`tee`, `cp`, `mv`, `install`, `sed -i`, `rm`, `dd of=`, `sort -o`, `patch`): `0600` в `0700`-каталогах state volume, запись `backup` в журнал, `Preview.Backups` и `restore` в `Preview.Rollback`. Новые файлы, `chmod`/`chown`/`chgrp` и симлинки при `rm`/`mv`/`ln`/link-формах не требуют бэкапа; нерегулярная цель записи содержимого и бэкапа отклоняет план.

#### Scenario: Tee перезаписывает существующий конфиг

- **WHEN** план содержит `command` `["sudo","-n","tee","/etc/nginx/conf.d/site.conf"]` с новым `stdin` и файл уже существует
- **THEN** до одобрения создан бэкап со старым содержимым и режимом `0600`, в журнале есть `backup`, `Preview.Backups` содержит цель и путь, `Preview.Rollback` содержит `restore ... from backup ...`, план принят

#### Scenario: Удаление файла получает бэкап

- **WHEN** план содержит `command` `["rm","-f","old.conf"]` в cwd `/etc/nginx/conf.d` и файл существует
- **THEN** до одобрения создан бэкап с исходным содержимым, после одобрения и исполнения `rm` бэкап продолжает содержать исходное содержимое

#### Scenario: Несколько целей в одной команде

- **WHEN** план содержит `command` `["sudo","-n","tee","/etc/a","/etc/b"]` и оба файла существуют
- **THEN** создаются два разных бэкапа в state volume, оба входят в `Preview.Backups` и оба имеют отдельные `restore`-пути в `Preview.Rollback`

#### Scenario: Новый файл и смена прав

- **WHEN** план содержит `tee /tmp/new` или `chmod 0644 /etc/nginx/nginx.conf`
- **THEN** бэкап содержимого не требуется и не создаётся; действие принимается по прежним правилам риска/предусловий

#### Scenario: Симлинк при ln -sf и rm

- **WHEN** план содержит `ln -sf /etc/hosts /etc/nginx/sites-enabled/foo` или `rm -f foo` в cwd `/etc/nginx/sites-enabled`, где `foo` — существующий симлинк
- **THEN** план принимается без content-бэкапа для симлинка, `Preview.Backups` пуст, обычные regular-цели других действий по-прежнему бэкапятся

#### Scenario: Запись сквозь симлинк

- **WHEN** план пишет содержимое через существующий симлинк на regular-файл (`tee`/`cp`/`install`)
- **THEN** бэкап содержит содержимое цели симлинка, `content_sha256` и `Preview.Diff` относятся к этому содержимому, план принят

#### Scenario: Нечитаемая или нерегулярная цель

- **WHEN** цель записи содержимого `command` — каталог без кандидата, спецфайл, битый симлинк, чтение оригинала вернуло ошибку или превысило лимит
- **THEN** план отклоняется до одобрения с `precondition_failed:` и понятной причиной, черновик и target не меняются

### Requirement: Потоковый бэкап больших файлов

SHALL Если обычное чтение оригинала обрезано `read_output_cap`, планировщик читает существующий regular-файл потоково через `target.Streamer` в пределах `file_backup_max_bytes` и сохраняет бэкап, `content_sha256` и diff как при обычном чтении. Превышение лимита, отсутствие потокового адаптера или ошибка чтения отклоняют план `precondition_failed: backup <target>: ...` до одобрения. Потоковое чтение журналируется preflight `command` (`actor: ops`); для sensitive stdout/stderr не пишутся.

#### Scenario: Большой файл больше read_output_cap

- **WHEN** оригинал цели `command` больше `read_output_cap`, но не больше `file_backup_max_bytes` и адаптер поддерживает `target.Streamer`
- **THEN** план принят, бэкап байт-в-байт равен оригиналу и имеет режим `0600`, `Preview.Backups`/`content_sha256`/diff заполнены, обычное чтение с `Truncated` не блокирует план

#### Scenario: Превышение file_backup_max_bytes

- **WHEN** оригинал цели `command` больше `file_backup_max_bytes`
- **THEN** план отклоняется `precondition_failed: backup <target>: ...` до одобрения, файл бэкапа не создаётся, команда не исполняется

#### Scenario: Большой sensitive-файл

- **WHEN** цель `command` — чувствительный файл больше `read_output_cap`, читаемый потоково
- **THEN** бэкап сохраняется с режимом `0600`, старый секрет отсутствует в diff и журнале (включая артефакты потокового чтения)

#### Scenario: Потоковый адаптер недоступен

- **WHEN** чтение оригинала обрезано, а `target.Reader` не реализует `target.Streamer` или потоковый вызов завершился ошибкой
- **THEN** план отклоняется `precondition_failed: backup <target>: ...` до одобрения без частичного бэкапа

### Requirement: Предпросмотр и целостность command-бэкапов

SHALL `command` с существующей целью содержимого получает `content_sha256`; исполнитель перепроверяет его и при расхождении даёт `plan_stale:` без запуска. `Preview.Diff` содержит unified diff, если новое содержимое известно без исполнения (`tee` с `stdin`, `rm`, читаемый `cp`); иначе diff пуст, а `Preview.Rollback` указывает restore из бэкапа. В режиме `plan` старый секрет скрыт из diff и журнала, бэкап `0600`.

#### Scenario: Diff для tee известен до исполнения

- **WHEN** план перезаписывает существующий файл через `tee` с известным `stdin`
- **THEN** `Preview.Diff` содержит unified diff старого и нового содержимого, а `Preview.Rollback` — путь восстановления из бэкапа

#### Scenario: Diff недоступен без исполнения

- **WHEN** план содержит `sed -i` по существующему файлу с неизвестным заранее результатом
- **THEN** `Preview.Backups` содержит бэкап, `Preview.Rollback` содержит `restore`-путь и пометку о недоступности diff без исполнения, а команда не исполняется при планировании

#### Scenario: Содержимое изменилось после одобрения

- **WHEN** план с `command`, меняющей существующий файл, одобрен, но до `execute_plan_action` содержимое файла изменилось
- **THEN** исполнитель возвращает `plan_stale:`, команда не запускается, `executions_used` не растёт

#### Scenario: Секретная цель command

- **WHEN** план в режиме `plan` перезаписывает `.env` через `sudo tee` и получает `secret_read`
- **THEN** `Preview.Backups` содержит путь бэкапа, `Preview.SensitiveReads` — `.env`, старый секрет отсутствует в diff и журнале, бэкап имеет режим `0600`
