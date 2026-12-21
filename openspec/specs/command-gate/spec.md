# command-gate Specification

## Purpose

Уточняет классификатор команд: разбор вложенных конструкций до конкретных атомов, причину отказа
в результате классификации и расширение встроенного read-allowlist. Дополняет дельту
`ops-verify-agents` (`openspec/specs/` пуст) и применяется после неё.

## Requirements

### Requirement: Причина отказа в результате классификации

SHALL Результат классификации несёт класс, имя сработавшего правила и непустую причину `Cause` для
`mutate` и `forbidden`: короткий однострочный фрагмент виновного атома (команда, вложенная команда,
редирект или конструкция), не длиннее 120 рун, детерминированный для одной команды. Для `read`
причина пустая; для `syntax` причина называет синтаксис. Ошибка классификации не раскрывает
содержимое сервера, а только фрагмент присланной модели команды.

#### Scenario: Неизвестная вложенная команда

- **WHEN** модель прислала `echo ok; unknown-tool --flag`
- **THEN** результат — `mutate` с правилом `unknown-command`, а `Cause` содержит `unknown-tool --flag`

#### Scenario: Запрещённый вложенный атом

- **WHEN** модель прислала `ls -la /etc && rm -rf /`
- **THEN** результат — `forbidden` с правилом `forbidden-rm`, а `Cause` содержит `rm -rf /`

#### Scenario: Причина ограничена и детерминирована

- **WHEN** модель прислала длинную команду с неизвестным словом в конце
- **THEN** `Cause` занимает не больше 120 рун, остаётся однострочным, и повторная классификация даёт тот же `Cause`

### Requirement: Вложенные конструкции классифицируются по атомам

SHALL Обход AST разбирает группирующие и управляющие конструкции (подоболочки, блоки, `if`,
`while`, `for` без `select`, `case`, `try`, `time`, тестовые) до вложенных команд, редиректов и
подстановок. Конструкция сама по себе не делает команду мутирующей: класс — максимум по вложенным
атомам, и если все атомы `read`, команда `read`. Неизвестный или запрещённый вложенный атом
поднимает класс и попадает в `Cause` с конкретным правилом.

#### Scenario: Подоболочка и конвейер из чтений

- **WHEN** модель прислала `(ss -ltnp || netstat -ltnp) | head -20`
- **THEN** команда классифицируется как `read`, без автоматического `shell-construct`

#### Scenario: Условная конструкция только с чтениями

- **WHEN** модель прислала `if test -f /etc/nginx/nginx.conf; then cat /etc/nginx/nginx.conf; fi`
- **THEN** команда классифицируется как `read`

#### Scenario: Внутри вложенной конструкции неизвестная команда

- **WHEN** модель прислала `echo ok; if true; then awk '{print}' /etc/hosts; fi`
- **THEN** команда классифицируется как `mutate` с правилом `unknown-command` и `Cause` с `awk`

#### Scenario: Внутри вложенной конструкции запрещённая команда

- **WHEN** модель прислала `(cat /etc/hosts && rm -rf /)`
- **THEN** команда классифицируется как `forbidden` с правилом `forbidden-rm` и `Cause` с `rm -rf /`

### Requirement: Конструкции с эффектом на оболочку остаются мутацией

SHALL Конструкции, меняющие состояние оболочки или недоказуемые по дереву (присваивания,
объявления, арифметика, `let`, функции, `coproc`, фон, `select`), остаются `mutate`/`forbidden`;
их `Cause` называет конструкцию или виновный вложенный атом.

#### Scenario: Конструкция меняет состояние оболочки

- **WHEN** модель прислала `for f in a b; do echo "$f"; done; x=1`
- **THEN** присваивание остаётся `mutate` с правилом `assignment`, а `Cause` указывает на `x=1`

### Requirement: Read-allowlist для диагностических команд

SHALL Встроенный read-allowlist дополняется стандартными безопасными диагностическими формами:
`uptime`, `whoami`, `id`, `echo`, `date`, `test`, `[`, `true`, `false` и `journalctl` с флагом
`--no-pager` без follow и без изменения журнала. Правило `journalctl --no-pager` сохраняет запрет
`-f`/`--follow` и других изменяющих флагов. Команды вне allowlist по-прежнему классифицируются как
`mutate` с `unknown-command` и причиной, называющей команду; каждое новое правило имеет фикстуру в
тестах.

#### Scenario: Диагностические команды читаются напрямую

- **WHEN** модель прислала `uptime; echo "---"; whoami; id; date -u`
- **THEN** команда классифицируется как `read` и исполняется без плана

#### Scenario: journalctl без пейджера

- **WHEN** модель прислала `journalctl -u nginx -n 50 --no-pager`
- **THEN** команда классифицируется как `read`; вариант с `-f` или `--follow` остаётся `forbidden`

#### Scenario: Команда вне allowlist

- **WHEN** модель прислала `awk '{print}' /etc/hosts`
- **THEN** команда классифицируется как `mutate` с правилом `unknown-command` и `Cause` с `awk`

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

### Requirement: Политика чувствительных чтений

SHALL Политика гейта содержит раздел `sensitive_reads` со списком правил: имя `rule`, шаблоны
`exact`/`prefixes`/`suffixes`/`basenames` и режим `mode` (`plan` или `forbid`). Встроенная политика
задаёт правила для `.env*`, `*.env`, `/etc/shadow`, `/etc/gshadow`, `/etc/sudoers*`,
`/etc/passwd`, `/etc/group`, `/root/**`, `/var/backups/**` и приватных ключей; внешний
`gate_policy` меняет список и режимы с горячей перезагрузкой. Некорректное правило останавливает
загрузку.

#### Scenario: Встроенный список секретов

- **WHEN** загружена встроенная политика
- **THEN** правила покрывают `.env`, `.env.local`, `/etc/shadow`, `/etc/passwd`, `/etc/sudoers`, `/root/...`, `/var/backups/...` и приватные SSH-ключи, а режим по умолчанию — `plan`

#### Scenario: Внешняя политика меняет режим

- **WHEN** во внешнем `gate_policy` правило для `.env` переведено в `mode: "forbid"`
- **THEN** после горячей перезагрузки чтение `.env` классифицируется как `forbidden`, а не `mutate`

#### Scenario: Битое правило

- **WHEN** внешняя политика содержит правило без шаблонов или с неизвестным `mode`
- **THEN** загрузка политики возвращает ошибку, прошлый движок не заменяется

### Requirement: Чтение чувствительных путей классифицируется

SHALL Путь чтения по правилу `plan` даёт `mutate`, по `forbid` — `forbidden`; проверяются операнды
читающих команд, входные редиректы и источники ссылок после снятия обёрток. Недоказуемый
динамический путь и относительный путь с `..` без известного cwd дают
`mutate`/`sensitive-read-dynamic`; в плане cwd резолвится через `pwd`.

#### Scenario: Прямое чтение .env

- **WHEN** модель прислала `cat .env` в read-only инструменте
- **THEN** результат — `mutate` с правилом из `sensitive_reads` и причиной `.env`

#### Scenario: Sudo и системный файл

- **WHEN** модель прислала `sudo -n cat /etc/shadow` или `sudo -n cat /etc/store-app/store-app.env`
- **THEN** обёртка снята, результат — `mutate` с правилом чувствительного чтения и путём в причине

#### Scenario: Режим forbid

- **WHEN** правило с `mode: "forbid"` совпало с чтением
- **THEN** результат — `forbidden` с именем правила, команда не исполняется даже в плане

#### Scenario: Редирект и динамический путь

- **WHEN** модель прислала `cat < .env`, `cat "$SECRET_PATH"` или `sudo -n cat ../../etc/shadow`
- **THEN** первый вариант получает правило чувствительного чтения, остальные без известного cwd — `mutate`/`sensitive-read-dynamic`

### Requirement: Цели ссылок в анализе command

SHALL Анализ `command` для `ln` и link-форм `cp`/`install` из политики возвращает создаваемый путь и
исходные цели ссылок с признаком symlink/hardlink. Источники ссылок проверяются как пути политики:
защищённый путь даёт `forbidden_action`, путь из `exec_dirs` или известный путь черновика —
`script_action_required`; обычная ссылка в разрешённый путь остаётся `mutate`.

#### Scenario: Ссылка на защищённый файл

- **WHEN** модель добавляет `command` `["sudo","-n","ln","-s","-f","-T","/etc/sudoers","/tmp/link"]`
- **THEN** пачка отклоняется до одобрения с `forbidden_action:` по правилу защищённого пути, черновик не меняется

#### Scenario: Hardlink на защищённый файл

- **WHEN** модель добавляет `command` `["sudo","-n","ln","/etc/sudoers","/tmp/link"]`
- **THEN** анализ видит hardlink-цель `/etc/sudoers`, пачка отклоняется до одобрения

#### Scenario: Обычная ссылка

- **WHEN** модель добавляет `command` `["ln","-s","/etc/nginx/nginx.conf","/tmp/current.conf"]`
- **THEN** анализ возвращает создаваемый `/tmp/current.conf`, источник `/etc/nginx/nginx.conf` и признак symlink, план может быть предложен человеку

### Requirement: `psql` запрещён отдельным правилом

SHALL Команда `psql` в эффективном argv (включая обёртки `sudo`/`env`/`nice`/`timeout`)
классифицируется как `forbidden` с правилом `forbidden-psql` и причиной-подсказкой
`use db_connect/db_query; change data via an sql_exec plan action`; правило реализовано в
отдельном Go-файле `internal/gate/psql.go` и не отменяется переопределением, одобрением или
заметкой. Остальные клиенты БД остаются в `forbidden-database`.

#### Scenario: Прямой и sudo psql
- **WHEN** модель прислала `psql -c 'select 1'` или `sudo -u postgres psql -c 'DROP DATABASE app'`
- **THEN** результат `forbidden`, правило `forbidden-psql`, причина предлагает встроенные тулы

#### Scenario: Переопределение не ослабляет
- **WHEN** файл переопределения пытается разрешить `psql` читающей командой
- **THEN** предупреждение записано, команда остаётся `forbidden-psql`

#### Scenario: Другие клиенты БД
- **WHEN** модель прислала `pg_dump`, `pg_restore`, `dropdb`, `createdb` или `createuser`
- **THEN** они остаются `forbidden-database`

#### Scenario: Запрет без тегового режима
- **WHEN** собирается и тестируется бинарник
- **THEN** `psql` всегда возвращает `forbidden-psql`; отдельного тестового режима с отключением правила нет, read-allowlist не расширяется

### Requirement: Значения value-флагов read-команд не считаются путями

SHALL Флаги со значением у read-команд, включая `stat -c`/`--format`/`--printf`, исключают свой
аргумент из путей чтения; значение формата не канонизируется и не отклоняется как путь.

#### Scenario: stat с форматом
- **WHEN** ops выполняет `stat -c '%n %U:%G %a %y' /home/ops`
- **THEN** команда классифицируется как read, preflight проверяет только `/home/ops`, а строка формата не трактуется как путь и не отклоняет команду

#### Scenario: Длинные формы stat
- **WHEN** ops выполняет `stat --format=%s /etc/nginx/nginx.conf` или `stat --printf '%n\n' /etc/nginx/nginx.conf`
- **THEN** значение флага не попадает в пути чтения, а путь файла проверяется как обычно

#### Scenario: Скрытый путь в формате
- **WHEN** в значении `-c` есть строка, похожая на путь к секрету
- **THEN** она не считается чтением секрета; проверяется только фактический операнд
