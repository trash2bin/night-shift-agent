# Spec Delta

## ADDED Requirements

### Requirement: Привилегированный file_write в add_actions

SHALL `add_actions` принимает у `file_write` необязательное булево поле `sudo`; без него поведение и ошибки для недоступных `ops` путей прежние. При `sudo: true` планировщик читает оригинал и проверяет предусловия от `root` через `sudo -n`, а исполнитель пишет файл от `root`. Запрещённые пути и режим `forbid` для чувствительных файлов отклоняются до чтения независимо от `sudo`.

#### Scenario: Root-owned файл принимается

- **WHEN** модель добавляет `file_write` в `/etc/nginx/conf.d/site.conf` с `sudo: true` и полным содержимым
- **THEN** действие принято, в предпросмотре есть бэкап, diff и `writable` с `User: "root"`, а без `sudo` тот же путь по-прежнему отклоняется `precondition_failed:`

#### Scenario: Запрещённый путь с sudo

- **WHEN** модель добавляет `file_write` в `/etc/sudoers`, `/etc/shadow` или `authorized_keys` с `sudo: true`
- **THEN** действие отклоняется `forbidden_action:` до чтения содержимого, черновик и журнал не меняются

#### Scenario: Невалидное поле sudo

- **WHEN** модель передаёт в `file_write` поле `sudo` не булева типа или лишнее поле в `file`
- **THEN** схема `add_actions` возвращает `schema_error:` до обращения к серверу и не меняет черновик

#### Scenario: Старые планы без sudo

- **WHEN** читается сохранённый план с `file_write` без поля `sudo`
- **THEN** действие считается непривилегированным, `plan_hash` старых планов не меняется, исполнение идёт через `ops` как раньше
