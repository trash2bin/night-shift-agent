# Spec Delta

## Purpose

Расширяет политику гейта и даёт планировщику доказательный разбор `command`-argv: контекст
обёрток, цели записи известных команд и fail-closed причины для непрозрачных форм, без обратного
парсинга shell-строки.

## ADDED Requirements

### Requirement: Извлечение целей записи из argv по политике

SHALL `internal/gate` предоставляет анализ `command`-argv, который снимает обёртки с контекстом и
возвращает цели записи по таблицам `writes` для `tee`, `cp`/`mv`/`install`/`ln`, `dd of=`,
`sed -i`/`w`, `patch -o`, `simple_writers`, `sort -o`, `rm` и `chmod`/`chown`/`chgrp`.
Неизвестный флаг, динамический аргумент, непрозрачный писатель и неподдерживаемая форма дают
fail-closed причину.

#### Scenario: tee и stdin

- **WHEN** разбирается argv `["sudo","tee","-a","/tmp/a","/tmp/b"]`
- **THEN** анализ возвращает эффективный argv `tee -a /tmp/a /tmp/b`, безопасно снятую обёртку и цели `/tmp/a` и `/tmp/b` с признаком чтения stdin

#### Scenario: Копирование и перемещение

- **WHEN** разбирается argv `["cp","-t","/etc/nginx","/tmp/a.conf"]` или `["mv","/tmp/payload","/usr/local/bin/tool"]`
- **THEN** цели включают `/etc/nginx/a.conf` для `cp` и назначение вместе с источником для `mv`; при неизвестном типе каталога добавляются оба кандидата назначения

#### Scenario: patch -b и dd of=

- **WHEN** разбирается argv `["patch","-b","-o","/tmp/out","-i","/tmp/fix.diff"]` или `["dd","if=/tmp/a","of=/tmp/b"]`
- **THEN** `-b` не съедает `/tmp/out`, цель `patch` — `/tmp/out` (без `of=` дополнительных целей нет), `dd of=` даёт `/tmp/b`

#### Scenario: Непрозрачная запись

- **WHEN** разбирается argv `["awk","BEGIN{system(\"id\")}"]`, `["sed","-e","w /tmp/x","/tmp/in"]` или `["patch","-p1","-i","/tmp/fix.diff"]`
- **THEN** анализ возвращает fail-closed причину, а не пустой список целей

### Requirement: Запрет shell-имён и непрозрачных интерпретаторов

SHALL `command` с bare-именем из списка shell builtins/keywords (`let`, `declare`, `printf -v`,
`time`, `command`, `exec`, `builtin` и аналогичные из политики), с интерпретатором/загрузчиком
(`awk`, `gawk`, `ld.so`, `ld-linux*`) или с непрозрачным исполнением/записью (`sed e`/`-f`,
`tar -x`/`--to-command`, `xargs`, `find -exec`, output-флаги `curl`/`wget`) отклоняется
планировщиком как `script_action_required`; гейт не пропускает их как обычный `mutate`.

#### Scenario: Арифметическая подстановка builtin

- **WHEN** модель добавляет `command` с argv `["let","x[$(id)]=1"]`, `["declare","-a","a[$(id)]=1"]` или `["printf","-v","a[$(id)]","x"]`
- **THEN** пачка отклонена с `script_action_required`, команда не исполняется и в журнале нет мутации

#### Scenario: sed и awk с исполнением кода

- **WHEN** модель добавляет `["sed","-e","1e id","/etc/hosts"]` или `["awk","BEGIN{system(\"id\")}"]`
- **THEN** команда отклонена до одобрения, черновик не изменился

#### Scenario: Загрузчик и bare-обёртка

- **WHEN** модель добавляет `["/lib64/ld-linux-x86-64.so.2","/tmp/payload"]` или `["time","-o","/tmp/x","/bin/true"]`
- **THEN** загрузчик и bare shell-имя отклоняются как `script_action_required`; абсолютный путь к внешнему ELF-инструменту не подменяется shell builtin

### Requirement: Транспорт command и квотирование argv

SHALL Контракт `target` честно фиксирует, что sshd исполняет квотированную строку `CommandLine(argv)`
через login shell. Планировщик и исполнитель не допускают попадания пользовательского `argv[0]`
в позицию shell builtin/keyword: исполняется только абсолютный путь из `Preview.ResolvedArgv`.
`CommandLine` обязан сохранять все аргументы как данные; тесты проверяют это на метасимволах и
зарезервированных словах.

#### Scenario: Маркер встроенной команды не исполняется

- **WHEN** проверяется `bash -c` со строкой `target.CommandLine` для argv с `let`/`declare`/`printf -v`
- **THEN** безопасные маркеры не появляются, потому что такие argv отклонены планировщиком; квотирование `CommandLine` возвращает исходный argv для остальных аргументов

#### Scenario: Абсолютный путь в транспорте

- **WHEN** одобрен `command` с разрешённым `/usr/bin/true` и аргументом с пробелом, `;` и `$HOME`
- **THEN** исполнитель передаёт `/usr/bin/true` первым словом, а аргумент приходит буквально, без раскрытия shell
