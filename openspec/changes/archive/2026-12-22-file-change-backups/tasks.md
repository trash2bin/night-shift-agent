# Tasks

## 1. Контракт действий и предпросмотра

- [x] 1.1 Добавить в `internal/domain` необязательное `Sudo bool` (`json:"sudo,omitempty"`) в `FileAction` и вход `add_actions`, а также `BackupPreview` с полями `target`/`backup`/`size_before`/`sha256_before` и `Preview.Backups` (`json:"backups,omitempty"`); проверить `go test ./internal/domain`, что старые JSON-планы без полей читаются с `sudo=false`/пустым `Backups`, их `plan_hash` не меняется, а новые поля сериализуются с `omitempty`.
- [x] 1.2 Обновить `docs/contracts.md`: схема `add_actions` с `file.sudo?`, поля `Preview.Backups`, правила бэкапа/`content_sha256`/rollback для command и `precondition_failed:`/`plan_stale:`; проверить, что описание совпадает с JSON-тегами `internal/domain` и новыми тестами планировщика/исполнителя.

## 2. Привилегированный file_write

- [x] 2.1 В `internal/planner` реализовать `file_write` с `sudo: true`: проверять запреты/чувствительные пути до чтения, читать оригинал (`stat`/`cat`, для sensitive — redacted) и проверять `dir`/`file`/`content_sha256`/`writable`/`write_path`/`write_identity` от `root` через `sudo -n -u root`, сохранять бэкап и diff/rollback; покрыть тестами `internal/planner`: root-owned существующий файл (бэкап читаем, diff, `writable.User=root`), новый файл (`remove created file`), ошибка `sudo -n`, запрещённые пути и `plan_stale` при изменении после одобрения.
- [x] 2.2 В `internal/executor` реализовать исполнение `file_write` с `sudo: true`: резолв/предусловия от `root`, запись через фиксированный `sudo -n` helper с сохранением владельца и режима существующего файла, ошибки `precondition_failed:`/`plan_stale:` и эхо результата; покрыть unit- и scripted-тестами `internal/executor`/`internal/agents/ops` без сети и LLM.
- [x] 2.3 Обновить схему/описание `add_actions` и шаблон `internal/prompts/add_actions_description.tmpl` для `file_write` с `sudo`, не меняя набор тулов и не добавляя `sudo` в verify/watcher; проверить тестами `internal/agents/ops` (невалидный тип `sudo` даёт `schema_error:`, лишние поля отклоняются, verify/watcher наборы тулов не изменились).

## 3. Бэкапы и предпросмотр файловых command

- [x] 3.1 В `internal/planner` для `command` собирать цели содержимого из существующего анализа (включая кандидаты `cp`/`mv`/`install`, источник `mv`, цели `rm`/`sed -i`/`dd of=`/`sort -o`/`patch`), читать существующие regular-файлы от эффективного пользователя и сохранять бэкапы в state volume (`0600`, каталоги `0700`) через `writeBackup` с записью `backup` в журнал; для новых файлов и `chmod`/`chown`/`chgrp` бэкап не создавать; отказывать `precondition_failed: backup ...` при нечитаемой, обрезанной или нерегулярной цели до одобрения. Покрыть тестами planner: `tee`, известные писатели (`sed -i`, `cp`, `mv`, `rm`), несколько целей, новые файлы/`chmod`, fail-closed и отсутствие исполнения команды при планировании.
- [x] 3.2 Добавить для command-бэкапов `Preview.Diff` (для `tee` из `stdin`, `rm`, читаемого простого `cp`; для sensitive — redacted), `Preview.Rollback` с `restore <target> from backup <backup>` и явной пометкой о недоступном diff, а также предусловие `content_sha256` для существующих целей содержимого с эффективным `User`; проверить тестами planner/executor, что исполнитель перепроверяет `content_sha256` под замком и при изменении файла возвращает `plan_stale:` без запуска и без роста `executions_used`.
- [x] 3.3 Покрыть тестами чувствительные command-мутации в режиме `plan`: старый секрет отсутствует в diff/журнале/HTML-предпросмотре, бэкап `0600`, `Preview.SensitiveReads` содержит путь, режим `forbid` отклоняет до чтения; проверить `go test ./internal/planner ./internal/executor ./internal/agents/ops`.

- [x] 3.4 Разрешить существующие симлинки как цели `command`: для `rm`/`unlink`, `mv`/`move-src`/`move`, `ln` и link-форм `cp`/`install` не требовать content-бэкап (пропускать с `stat` без `-L`), а для `tee`/`cp`/`install`/`dd`/`sort`/`truncate`/`shred` проверять и бэкапить regular-цель через `stat -L`/`cat`; битый симлинк и нерегулярная цель — fail-closed. Покрыть тестами planner (`ln -sf` и `rm -f` существующего симлинка принимаются без `Preview.Backups`; запись сквозь симлинк бэкапит цель) и обновить `docs/contracts.md`.
- [x] 3.5 Добавить `file_backup_max_bytes` (конфиг, default 16 МиБ, валидация > 0, `config.example.json`, `docs/contracts.md`, проводка в `planner.Options`) и потоковое чтение оригинала через `target.Streamer` при `Truncated` от обычного `cat` (`cat -- <path>`, ограниченный буфер, preflight `command` с `actor: ops`, redaction sensitive stdout/stderr); превышение лимита, ошибка или отсутствие `Streamer` — `precondition_failed: backup ...` без частичного бэкапа. Покрыть тестами planner: файл > `read_output_cap` успешно бэкапится, > `file_backup_max_bytes` отклоняется, sensitive не течёт в журнал/diff, отсутствие streamer/ошибка fail-closed; обновить `cmd/agent/serve.go` и тестовые конструкторы `planner.New`.

## 4. Карточка плана и контракт

- [x] 4.1 Обновить `internal/channel/web/templates/task.html` (при необходимости `web.go`/CSS): показывать все `Preview.Backups` (цель и путь) наряду с существующими `Preview.Diff`/`Preview.Rollback`/`Preview.Backup`, локализовать подписи существующими RU/EN ключами и не выводить старый секрет; покрыть web-тестами HTML для `tee`-плана, sensitive `.env` и переключения языка.
- [x] 4.2 Синхронизировать `docs/contracts.md` с фактическим рендером и тестами карточки (поля `Preview.Backups`, подписи, rollback/diff, отсутствие секрета); проверить, что `README.md` не изменён, а `go test ./internal/channel/web` зелёный.

## 5. Интеграционная проверка

- [x] 5.1 Прогнать `./scripts/check.sh` (gofmt/vet/staticcheck/`go test -race ./...`) и `openspec validate --all --strict`; убедиться, что прежние тесты границ/sensitive_reads/SQL-бэкапа/verify зелёные, а `git diff -- README.md` пуст.

## Workflow follow-up

- Архивировать change после ревью и синхронизировать дельты в основные спеки.
