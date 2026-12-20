# Spec Delta

## ADDED Requirements

### Requirement: Read-only инструменты не читают чувствительные файлы

SHALL `bash` ops- и verify-сессий, `target_read` ops/verify и мост `run_script` вызывают
классификатор с политикой `sensitive_reads`: при режиме `plan` чтение даёт отказ `command requires
a plan: <rule>: <cause>`, при `forbid` — `command is forbidden by rule <rule>: <cause>`. Команда не
исполняется, запись `type: command` в журнал не добавляется, вывод не возвращается модели.

#### Scenario: Ops читает .env вне плана

- **WHEN** ops-модель вызвала `bash` с `sudo -n cat /etc/store-app/store-app.env` или `cat .env`
- **THEN** команда не исполнена, модель получила отказ с правилом чувствительного чтения и путём, в журнале нет новой записи `command`

#### Scenario: Verify и мост target_read

- **WHEN** verify-сессия вызывает `bash` с `cat .env` или `run_script` делает `target_read("cat .env")`
- **THEN** оба вызова отклонены до исполнения, команда не попала в журнал, мост не вернул содержимое

#### Scenario: Правило forbid

- **WHEN** правило для `.env` имеет режим `forbid`
- **THEN** `bash` и `target_read` возвращают отказ с `command is forbidden by rule <rule>` и не исполняют команду

#### Scenario: Относительный выход через ..

- **WHEN** `bash` или `target_read` получает `sudo -n cat ../../etc/shadow` без известного cwd
- **THEN** команда отклонена с `sensitive-read-dynamic` до исполнения и не попала в журнал

### Requirement: submit_verdict принимает исход проверки

SHALL `submit_verdict` принимает необязательное `outcome` (`passed`, `failed`, `unachievable`,
`refused`); пустое значение выводится из `ok`. Противоречивые `ok`/`checks`/`outcome` и неизвестный
исход отклоняются без сохранения вердикта; набор verify-тулов и однократность вызова не меняются.

#### Scenario: Отказ модели

- **WHEN** verify передал `{"ok":false,"outcome":"refused","checks":[],"remarks":"ops refused to execute"}`
- **THEN** тул вернул `accepted: true`, вердикт содержит `outcome: "refused"` и замечание, задача получает исход refused

#### Scenario: Некорректный исход

- **WHEN** verify передал `outcome: "unachievable"` с `ok: true`, пустыми `remarks`, или `ok: true` с `checks[].pass: false`
- **THEN** тул вернул ошибку, вердикт не сохранён, повторный валидный вызов в этой сессии ещё возможен

#### Scenario: Старые вызовы не ломаются

- **WHEN** вызов `submit_verdict` не содержит `outcome`
- **THEN** он валиден по прежней схеме, а сохранённый вердикт выводит `passed` или `failed` из `ok`
