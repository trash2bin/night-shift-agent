# plan-approval Specification

## Purpose

Дополняет план явным действием `script` и закрывает обход через `file_write` + `command`: любой
скрипт, который агент хочет исполнить на target, виден человеку как отдельное действие плана с
полным содержимым и риском, а созданный файл нельзя запустить как обычную команду.

## Requirements

### Requirement: Скрипт на target — явное действие плана

SHALL План поддерживает действие вида `script` с полями `interpreter` (`bash` или `python3`) и
`content`. Содержимое и интерпретатор входят в `plan_hash`. Скрипты на target исполняются только
как одобренное `script`-действие; `file_write` не создаёт исполняемые скрипты, а `command` не
запускает созданные агентом файлы.

#### Scenario: Скрипт в плане

- **WHEN** модель добавляет действие `{"kind":"script","script":{"interpreter":"bash","content":"uptime\n"}}`
- **THEN** `add_actions` принимает действие, план получает отдельный `script`-элемент с полным содержимым, а `plan_hash` меняется при изменении `content` или `interpreter`

#### Scenario: Запуск созданного скрипта как команды

- **WHEN** модель записала скрипт через `file_write` и добавила `command` с запуском этого файла
- **THEN** планировщик отклоняет пачку с ошибкой, указывающей использовать `script`-действие, черновик не меняется

#### Scenario: Скрипт-содержимое в file_write

- **WHEN** модель пытается через `file_write` создать файл с shebang (`#!`)
- **THEN** планировщик отклоняет действие как попытку создать скрипт и требует `script`-действие

### Requirement: Command не запускает скрипты и оболочки

SHALL `command`-действие исполняет только системный ELF-бинарник после снятия обёрток. Запуск
оболочки/интерпретатора (`bash`, `sh`, `python3` и аналогичные), неразобранная обёртка,
абсолютный путь вне ELF или путь из `WrittenPaths`/`file_write` этого черновика (включая
basename и разрешённый симлинк) отклоняются `script_action_required` в `add_actions`; `finish_plan`
повторяет проверку. `file_write` с shebang после ведущих пробелов/BOM или NUL также отклоняется.

#### Scenario: Оболочка или обёртка в command

- **WHEN** модель добавляет `command` с `sh -c 'chmod +x /tmp/cleanup && /tmp/cleanup'` или `nohup /home/ops/cleanup`
- **THEN** пачка отклонена с `script_action_required`, черновик и журнал мутаций не изменились

#### Scenario: Текст без shebang как абсолютная команда

- **WHEN** модель записала `file_write` текст без shebang и добавила его абсолютный путь в `command`
- **THEN** проверка ELF-магии и `WrittenPaths`/путей черновика до одобрения отклоняет команду как `script_action_required`

### Requirement: Предпросмотр, риск и откат script-действия

SHALL `script`-действие получает тег риска `target_script`, уровень риска плана `high` и описание
отката `no automatic rollback: script actions are not reversed; propose a new plan`. Предпросмотр
проверяет наличие интерпретатора на target; если его нет или он изменился, план отклоняется или
признаётся устаревшим.

#### Scenario: Риск и откат скрипта

- **WHEN** план содержит только `script`-действие
- **THEN** тег `target_script`, риск `high`, откат — явное `no automatic rollback`, а предусловие интерпретатора записано в предпросмотр

#### Scenario: Интерпретатор исчез после одобрения

- **WHEN** план с `python3` одобрен, а перед исполнением интерпретатор удалён с target
- **THEN** исполнитель отказывает с `plan_stale:` и не запускает скрипт

### Requirement: Отклонение плана со скриптом

SHALL Отклонение плана со `script`-действием записывается как `rejection/human` с `plan_id`,
`plan_hash`, `decision: "reject"` и причиной; скрипт не исполняется, в пул не попадает. Модель
получает причину в результате `finish_plan` и может предложить новый план без скрипта.

#### Scenario: Человек не понял скрипт

- **WHEN** человек отклонил план со скриптом с причиной «не понимаю этот скрипт, сделай проще»
- **THEN** скрипт не исполняется и не попадает в пул, модель видит причину и может предложить план без скрипта

### Requirement: Пути записи всех действий собираются заранее

SHALL До проверки любого действия планировщик собирает пути всех `file_write`, всех пишущих
`command` черновика/пачки и `Task.WrittenPaths`, включая кандидаты назначения `cp`/`mv`/`install`,
источники `mv`, ссылки `ln` и цели `rm`/`chmod`/`sed -i`/`dd of=`/`sort -o`. `finish_plan`
повторяет проверку с переданными `Task.WrittenPaths`; порядок действий в плане не даёт обхода.

#### Scenario: Цепочка в одной пачке

- **WHEN** модель добавляет в одну пачку `tee /tmp/payload`, `chmod +x /tmp/payload` и `command` с `/tmp/payload`
- **THEN** все три действия видят путь `/tmp/payload` в известных путях, пачка отклоняется с `script_action_required`, черновик не меняется

#### Scenario: Путь из прошлого плана

- **WHEN** прошлый одобренный план записал `/tmp/tool`, а новый `finish_plan` содержит `command` с запуском `/tmp/tool`
- **THEN** `finish_plan` передаёт `Task.WrittenPaths` в проверку и отклоняет план как `script_action_required`

#### Scenario: Кандидат каталога и mv-источник

- **WHEN** план содержит `cp /tmp/s /tmp/d` или `mv /tmp/s /tmp/d`, а затем запуск `/tmp/d/s` или `/tmp/s`
- **THEN** проверка учитывает оба кандидата назначения и источник `mv`, а не только буквальный последний аргумент

### Requirement: Резолв и ELF-идентичность бинарника command

SHALL Планировщик резолвит каждый исполняемый слот цепочки обёрток в точном контексте исполнения
(`ops` PATH, `sudo`/`sudo -u` secure_path, `env -i`/`command -p` default PATH, `sudo -D`/`env -C`
cwd); неоднозначный PATH и динамические формы отклоняются. Бинарник должен быть существующим
регулярным ELF с exec-битом; в предпросмотр пишутся `binary_path`, `binary_sha256`,
`binary_inode`, `binary_mode`, а `Preview.ResolvedArgv` заменяет исполняемые слоты абсолютными
путями.

#### Scenario: Относительное имя после tee

- **WHEN** план пишет `sudo tee /tmp/cleanup` и затем запускает `sudo -u postgres cleanup` с `cleanup` в PATH
- **THEN** резолв находит путь (под `secure_path`) и отклоняет команду как `script_action_required`, потому что путь записан планом

#### Scenario: Неоднозначный PATH

- **WHEN** команда использует `env -u PATH tee /tmp/x` или `sudo PATH=/tmp /bin/true`
- **THEN** анализ даёт fail-closed причину, пачка отклонена до чтения/исполнения, черновик не изменился

#### Scenario: Подмена после одобрения

- **WHEN** план с абсолютным `/usr/bin/tool` одобрен, но до исполнения файл заменён, стал симлинком, изменён его режим или исчез
- **THEN** исполнитель перепроверяет `binary_path`/`binary_sha256`/`binary_inode`/`binary_mode` и отказывает с `plan_stale:` без запуска

### Requirement: Граница записи command и Task.WrittenPaths

SHALL Запись `command` в PATH-каталоги из `writes.exec_dirs`, `stdin` пишущей команды с shebang,
`chmod` с exec-битом на известном пути и исполнение любого известного/касающегося пути
отклоняются `script_action_required`. NUL в `stdin` command даёт `schema_error`. Успешно
исполненная пишущая команда добавляет все свои цели в `Task.WrittenPaths`.

#### Scenario: Запись в PATH-каталог

- **WHEN** модель добавляет `command` `["sudo","tee","/usr/local/bin/cleanup"]` с текстом в `stdin`
- **THEN** пачка отклонена с `script_action_required`, черновик не изменился

#### Scenario: Shebang и NUL в stdin

- **WHEN** модель передаёт `tee /tmp/x` с `stdin: "#!/bin/sh\nid\n"` или `stdin` с `\u0000`
- **THEN** первый случай отклоняется как `script_action_required`, второй — как `schema_error`

#### Scenario: Исполнение записанного файла

- **WHEN** одобренный план сначала исполнил `cp /tmp/scriptless /tmp/tool`, а затем `command` с `/tmp/tool`
- **THEN** после первого исполнения `/tmp/tool` попал в `Task.WrittenPaths`, второй вызов отклонён как `script_action_required` даже при отсутствии shebang

### Requirement: Право записи file_write и пишущих команд

SHALL Предпросмотр добавляет предусловие `writable` (`Expected: "writable"`, `User` для
эффективного пользователя) для `file_write` и целей пишущих команд; проверка под эффективным
пользователем выполняется через `Reader` до одобрения, при отказе план не паркуется
(`precondition_failed:`), а исполнитель перепроверяет `writable` перед действием (`plan_stale:`).

#### Scenario: Нет права записи у file_write

- **WHEN** модель добавляет `file_write` в `/usr/local/bin/x` или в защищённый каталог, куда `ops` не может писать
- **THEN** предпросмотр получает `writable: not-writable` и возвращает `precondition_failed:`, черновик остаётся открытым, парковки нет

#### Scenario: Нет права записи у sudo -u

- **WHEN** модель добавляет `command` `["sudo","-u","postgres","tee","/usr/local/bin/x"]`
- **THEN** `writable` проверяется от `postgres`, не выполняется, план отклоняется до одобрения

#### Scenario: Права изменились после одобрения

- **WHEN** план с `file_write` или пишущей `command` одобрен, но каталог стал недоступен для записи
- **THEN** исполнитель перепроверяет `writable` и возвращает `plan_stale:` без записи

### Requirement: Риск и предпросмотр записывающих команд

SHALL Пишущие `command` получают теги риска `new_file`/`file_overwrite` по существованию цели,
`config_write` для корней конфигурации и `executable_write` при создании/пометке исполняемого
файла (`install` с exec-битом, `chmod +x`/числовой режим с exec-битом). `executable_write` даёт
уровень плана `high`; новые поля предпросмотра (`ResolvedArgv`, `WritePaths`) считаются кодом и
не входят в `plan_hash`.

#### Scenario: install создаёт исполняемый файл

- **WHEN** план содержит `install -m 755 /tmp/data /tmp/tool`
- **THEN** действие получает тег `executable_write`, риск плана `high`, путь `/tmp/tool` в `WritePaths` и `writable`-предусловие

#### Scenario: Запись в конфиг

- **WHEN** план содержит `tee /etc/nginx/conf.d/site.conf` с обычным текстом в `stdin`
- **THEN** действие получает `config_write` (и `new_file`/`file_overwrite` по цели), риск не ниже `medium`, путь учтён в `WritePaths`

### Requirement: Исполнение закреплённого command и запись путей

SHALL `Executor` для `command` исполняет `Preview.ResolvedArgv`; отсутствие `ResolvedArgv` у
`command` — `plan_stale:`. После транспортно завершённого исполнения (включая ненулевой код и
таймаут) все `Preview.WritePaths` добавляются в `Task.WrittenPaths`; `file_write` добавляет свой
путь как раньше. Исходный `Action.Command.Argv` остаётся в плане, хэше, эхе и журнале.

#### Scenario: Исполнение по разрешённому пути

- **WHEN** одобрен `command` с bare-именем `true`, разрешённым в `/usr/bin/true`
- **THEN** в журнале и результате виден исходный argv, а на target исполняется `/usr/bin/true`

#### Scenario: Частичная запись при ошибке

- **WHEN** одобренный `command` `tee /tmp/out` завершился ненулевым кодом после частичной записи
- **THEN** `/tmp/out` добавляется в `Task.WrittenPaths`; при транспортной ошибке пути не добавляются
