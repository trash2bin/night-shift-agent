# Spec Delta

## Purpose

Фиксирует наблюдаемое поведение тулов плана при новой границе `command`: отказы до одобрения,
устаревшие предусловия при исполнении и внутренний учёт нескольких записанных путей без изменения
схем.

## ADDED Requirements

### Requirement: add_actions и finish_plan отклоняют нарушения границы

SHALL `add_actions` и `finish_plan` возвращают модели короткую ошибку с машинным префиксом:
`script_action_required:` для shell-имён, интерпретаторов/загрузчиков, непрозрачных писателей,
запуска/записи скрипта, PATH-каталогов и исполнения известного пути; `schema_error:` для NUL в
`stdin`; `precondition_failed:` для невыполненного `writable`. При отказе черновик, счётчик
планов, пул и журнал мутаций не меняются, парковки нет.

#### Scenario: add_actions отклоняет цепочку

- **WHEN** модель вызывает `add_actions` с `tee /usr/local/bin/cleanup` и текстом скрипта в `stdin`
- **THEN** результат — ошибка `script_action_required:`, `Task.Draft` не изменился, в журнале нет новой мутации

#### Scenario: finish_plan видит WrittenPaths

- **WHEN** задача уже записала `/tmp/tool` прошлым планом, а в черновике есть `command` с `/tmp/tool`
- **THEN** `finish_plan` отклоняет план с `script_action_required:`, черновик остаётся открытым, счётчик планов не растёт

#### Scenario: Ошибка writable без парковки

- **WHEN** модель добавляет `file_write` в каталог, недоступный `ops` для записи
- **THEN** результат — `precondition_failed:`, задача не переходит в `awaiting_approval`, черновик не изменён

### Requirement: execute_plan_action проверяет закреплённый command

SHALL `execute_plan_action` для `command` запускает `Preview.ResolvedArgv`, перепроверяет все
предусловия (`binary_*`, `writable`, `unit`, `dir`, `file`, `content_sha256`) до запуска и при
расхождении возвращает `plan_stale:` без исполнения. Схема аргументов и результата тула не
меняется; внутренние несколько записанных путей сохраняются в `Task.WrittenPaths`.

#### Scenario: Бинарник подменён после одобрения

- **WHEN** план с `command` одобрен, а файл бинарника изменён до вызова `execute_plan_action`
- **THEN** тул возвращает `plan_stale:`, команда не запущена, счётчик исполнений не увеличен

#### Scenario: Успешное исполнение и пути

- **WHEN** одобрен `command` `tee /tmp/a /tmp/b`, оба каталога доступны, а затем `execute_plan_action` вызван для действия
- **THEN** результат имеет прежнюю схему, оба пути добавлены в `Task.WrittenPaths`, повторный `finish_plan` с запуском `/tmp/a` отклоняет план
