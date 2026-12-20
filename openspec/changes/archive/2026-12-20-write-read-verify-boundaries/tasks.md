# Tasks

## 1. Целостность целей записи и ссылки

- [x] 1.1 Добавить в `internal/domain` и `internal/target` виды предусловий `write_path` и `write_identity` и встроенный `//go:embed` скрипт проверки в `internal/target/scripts/`; проверить unit-тестами команд и разбора (`missing`, existing `type/dev:ino/nlink`, ошибка/таймаут fail-closed) и обновить `docs/contracts.md` по видам предусловий.
- [x] 1.2 Расширить `gate.WriteTarget` полями `LinkKind`/`Sources` и извлечение link-форм `ln`, `cp -l`/`-s` (флаги link-семантики в `writes.copy_like` политики); проверить табличными тестами `internal/gate` symlink/hardlink, `-T`, `-t`, несколько источников, динамический/неизвестный флаг и обычную ссылку; обновить `docs/contracts.md` по анализу argv.
- [x] 1.3 В `internal/planner` проверять источники ссылок по `ClassifyFileWritePath`, `exec_dirs`, известным путям и `sensitive_reads`; отклонять `ln`/link-формы с защищённым источником и pre-existing `nlink > 1`; проверить тестами planner (`forbidden_action:`/`script_action_required:`), неизменность черновика и обычную ссылку.
- [x] 1.4 В `internal/planner` добавлять `write_path`/`write_identity` для `command` и `file_write`, отклонять повторную запись/изменение прав пути, уже затронутого предыдущим действием того же плана, и `nlink > 1`; проверить тестами цепочку symlink, symlink в родителе, hardlink, `file_write` через симлинк, `missing`/`plan_stale`, обычную запись в существующий файл и обновить старые тесты ожидаемых предусловий; обновить `docs/contracts.md` и `README.md`.
- [x] 1.5 Убедиться, что `Executor` перепроверяет новые виды до действия и возвращает `plan_stale:` без записи; проверить executor-тестами (успех, расхождение path/identity/created, отсутствие записи и `WrittenPaths` при отказе).

## 2. Политика чтения чувствительных файлов

- [x] 2.1 Добавить в `internal/gate` раздел политики `sensitive_reads` (поля `rule`, `exact`, `prefixes`, `suffixes`, `basenames`, `mode`), валидацию и встроенные правила в `default_policy.jsonc`, а также метаданные `PathArgs` для читающих правил в `default_rules.jsonc`; проверить тестами валидацию, встроенный список, внешний `gate_policy` с `plan`/`forbid` и горячую перезагрузку/отказ битого файла; обновить `docs/contracts.md`.
- [x] 2.2 Реализовать в `gate` проверку статических операндов и входных редиректов после снятия обёрток, режимы `plan`/`forbid`, причину-путь и fail-closed `sensitive-read-dynamic`; проверить табличными тестами `cat .env`, `.env.local`, `*.env`, `/etc/shadow`, `/etc/passwd`, `/etc/sudoers`, `/root/...`, `/var/backups/...`, `sudo -n cat`, `cat < .env`, динамический путь и обычный `cat /etc/hosts`.
- [x] 2.3 Расширить `gate.AnalyzeCommand` возвратом `SensitiveReads`; в `planner` добавлять `secret_read` в `RiskTags`, считать риск плана `high`, заполнять `Preview.SensitiveReads` и отклонять `forbid`-правила с `forbidden_action:` в `add_actions`/`finish_plan`; проверить тестами planner, что содержимое `.env` не читается и не попадает в предпросмотр, а обычное чтение остаётся `read`.
- [x] 2.4 Проверить отказы `bash` ops/verify, `target_read` и моста `run_script` на чувствительное чтение с машинными префиксами и отсутствием записи `command` в журнале; добавить/обновить тесты `internal/agents/ops`, `internal/agents/verify` и `internal/agents/shared`; обновить `docs/contracts.md` при изменении ошибок/политики.
- [x] 2.5 Обновить веб-карточку плана и локализацию (`task.html`, `i18n.js`, `app.css`): тег `secret_read`, предупреждение и пути из `Preview.SensitiveReads` на RU/EN без содержимого секрета; проверить web-тестами HTML/локализации и обновить `docs/contracts.md` по `Preview.SensitiveReads`/риску.

## 3. Исходы verify

- [x] 3.1 Расширить `domain.Verdict` полем `Outcome` с `EffectiveOutcome()` и добавить причины `unachievable`/`refused` в `FailureReason`; проверить JSON-совместимость старых вердиктов, валидность значений и обновить `docs/contracts.md` по `Verdict`/причинам.
- [x] 3.2 Расширить `submit_verdict` необязательным `outcome` и валидацией комбинаций, обновить описание тула и `verify_system.tmpl` (включая различение `unachievable`/`refused` и чтение ops-сессии при необходимости); проверить тестами verify-тула (валидные/невалидные комбинации, повторный вердикт, старые вызовы) и тестами промптов.
- [x] 3.3 В `internal/orchestrator` обрабатывать терминальные исходы до лимита `verify_rounds`: `failed` с `unachievable`/`refused`, запись в `Verdict`/`VerdictHistory`, события `verify`/`result`, отсутствие возобновления ops; проверить тестами actor/service/scripted, обновить `journal` (`outcome` в `verify`) и `message`, а также `docs/contracts.md`.
- [x] 3.4 Обновить веб-интерфейс и live/trace (`task.html`, `list.html`, `live.html`, `app.js`, `trace.js`, `i18n.js`, `app.css`) для отдельных исходов `passed`/`failed`/`unachievable`/`refused`, старых вердиктов и причины `failed` на RU/EN; проверить web-тестами и обновить `docs/contracts.md`/README при необходимости.

## 4. Интеграционные проверки и документация

- [x] 4.1 Добавить scripted/компонентные проверки: symlink/hardlink-цепочка и отказ чтения `.env` через SSH; отдельные scripted-сценарии исходов verify `unachievable`/`refused` без возврата ops; подтвердить отсутствие сети/LLM в тестах по умолчанию; обновить `test-harness`-ожидания и `docs/contracts.md`.
- [x] 4.2 Обновить `README.md` (остаточные риски: pre-existing symlink-алиас, TOCTOU, `script`/БД, `privileged`-стенды, новые предусловия) и при необходимости `docs/core-behaviors.md`; убедиться, что старые внешние `gate_policy` без `sensitive_reads` описаны как полная замена без новых правил.
- [x] 4.3 Запустить `./scripts/check.sh`, `openspec validate write-read-verify-boundaries --strict` и компонентный `./test/component/run.sh run`; убедиться, что рабочее дерево содержит только относящиеся к change изменения, а тесты с `-race` зелёные.

## 5. Дополнительные фиксы по ревью

- [x] 5.1 Закрыть обход `sensitive_reads` через относительные пути с `..` без известного cwd: fail-closed `sensitive-read-dynamic` для аргументов и входных редиректов, резолв cwd через `pwd` в плане, тесты gate/planner/стенда.
- [x] 5.2 Проверять `file_write` в чувствительный путь (исходный и canonical) до чтения содержимого: `forbid` → `forbidden_action:` без чтения и журнала, `plan` → `secret_read`/`high`/`Preview.SensitiveReads`; скрыть старый контент из diff и журнала, оставить в бэкапе; `content_sha256` считать через `sha256sum -- <path>`; тесты planner/стенда.
- [x] 5.3 Добавить общую `domain.Verdict.Validate()` для `submit_verdict`, `ApplyVerdict` и `actor.verdictSelf`: сверять `ok`, `checks[].pass`, `outcome` и непустые `remarks` для терминальных исходов; уточнить критерии `refused`/`unachievable` в промптах и обновить тесты verify/orchestrator/prompts/стенда.
- [x] 5.4 Создавать каталоги бэкапа `0700` и файл `0600` (включая приведение существующего каталога действия); `state_dir` проверять на выделенный безопасный абсолютный путь (без общих/системных корней и конечных симлинков), принадлежность UID процесса, ровно `0700` и безопасную цепочку предков (владелец root/UID и отсутствие записи группе/остальным, кроме sticky `/tmp`), промежуточные симлинки канонизировать, повторно проверять конечный канонический каталог (тип/владелец/`0700`) и использовать канонический путь для всех файлов состояния; отсутствующий создавать `0700`, существующий не менять и завершать запуск ошибкой с подсказкой `chmod`/`chown`; покрыть тестами planner/config/`cmd/agent`, обновить `Dockerfile`, `docs/contracts.md`, `README.md`, `design.md`, `proposal.md` и delta-спеки.
- [x] 5.5 Перепроверить `./scripts/check.sh`, `openspec validate write-read-verify-boundaries --strict`, компонентный стенд и `test/stands/wrv-boundaries/run.sh run` после фиксов.

## Workflow follow-up

- После ревью и выполнения всех задач синхронизировать дельты в `openspec/specs/` и архивировать change.
- Не коммитить и не пушить без отдельного указания пользователя.
