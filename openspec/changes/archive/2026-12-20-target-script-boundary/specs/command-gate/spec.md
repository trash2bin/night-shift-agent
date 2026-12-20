# Spec Delta

## Purpose

Расширяет постоянный запретный набор формами запуска скриптов и интерпретаторов независимо от
расширения имени файла, обёрток и способа вызова.

## ADDED Requirements

### Requirement: Интерпретаторы и скрипты запрещены в оболочке

SHALL Вызовы интерпретаторов (`bash`, `sh`, `python3`, `python`, `perl`, `ruby`, `node`, `php` и
аналогичные из политики) с кодом или путём скрипта, запуск оболочки без `-c` и прямые пути с
расширением скрипта дают `forbidden` с правилом `unprovable-interpreter`,
`unprovable-shell-script` или `unprovable-script`. Расширение имени, `sudo`, `env` и другие
обёртки результат не меняют; абсолютное разрешение по-прежнему не отменяется.

#### Scenario: Скрипт без расширения

- **WHEN** модель вызывает `bash` с `sudo -n -u postgres bash /usr/local/bin/lab-cleanup-test-users`
- **THEN** команда классифицируется как `forbidden` (`wrapper-sudo-shell`/`unprovable-shell-script`) и не исполняется

#### Scenario: Прямой абсолютный путь без расширения

- **WHEN** модель вызывает `bash` с `sudo -n -u postgres /usr/local/bin/lab-cleanup-test-users`
- **THEN** гейт без чтения ФС даёт `mutate`/`unknown-command`, поэтому вне плана команда не исполняется, а в плане планировщик читает файл и отклоняет shebang/скрипт как `script_action_required`

#### Scenario: Интерпретатор с кодом

- **WHEN** модель вызывает `bash` с `python3 -c 'import psycopg2'`
- **THEN** команда классифицируется как `forbidden` с `unprovable-interpreter` и причиной `python3 -c 'import psycopg2'`

### Requirement: Абсолютный путь к скрипту не легализует запуск

SHALL `command`-действие плана с абсолютным путём исполняемого файла, который отсутствует,
не является регулярным ELF-файлом (shebang/текст без shebang) или ведёт на путь из
`WrittenPaths`/`file_write` черновика, отклоняется планировщиком с `script_action_required`.
Запуск оболочки/интерпретатора и неразобранная обёртка в `command` тоже отклоняются; неизвестная
команда без пути остаётся `mutate` по политике гейта.

#### Scenario: Созданный или существующий скрипт как command

- **WHEN** модель добавляет `command` с argv `["sudo","-u","postgres","/usr/local/bin/lab-cleanup-test-users"]`
- **THEN** `add_actions` отклоняет пачку и требует `script`-действие, команда не исполняется даже после одобрения
