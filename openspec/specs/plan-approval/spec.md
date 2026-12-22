# plan-approval Specification

## Purpose

Закрывает обход через `file_write` + `command` и запрещает исполнение произвольных скриптов на
target: изменения выполняются только структурированными действиями `command` (ELF), `file_write`
и `sql_exec`, а созданный файл нельзя запустить как обычную команду.

## Requirements

### Requirement: Script-действия на target запрещены

SHALL `add_actions` отклоняет `kind: "script"` ошибкой `schema_error: script actions are disabled;
use command, file_write or sql_exec`; схема тула ops допускает только `command`, `file_write` и
`sql_exec`. Сохранённый черновик или одобренный план со `script` отклоняется `finish_plan` или
исполнителем (`script_disabled:`) без обращения к target и без записи `command` в журнале.
Старые `ActionKindScript`/`ScriptAction` читаются только для совместимости исторических задач.

#### Scenario: Script в add_actions
- **WHEN** модель передала в `add_actions` действие `{"kind":"script","script":{"interpreter":"bash","content":"psql -c 'DROP TABLE users'"}}`
- **THEN** пачка отклонена схемой/планировщиком с `script actions are disabled`, черновик не изменился, psql и target не вызывались

#### Scenario: Legacy script в одобренном плане
- **WHEN** у сохранённой задачи в одобренном плане осталось действие `script`
- **THEN** `execute_plan_action` возвращает `script_disabled:` без запуска интерпретатора, записей `command` и инкремента `executions_used`

### Requirement: Command не запускает скрипты и оболочки

SHALL `command`-действие исполняет только системный ELF-бинарник после снятия обёрток. Запуск
оболочки/интерпретатора (`bash`, `sh`, `python3` и аналогичные), неразобранная обёртка,
абсолютный путь вне ELF или путь из `WrittenPaths`/`file_write` этого черновика отклоняются
`script_action_required` (с причиной `scripts are disabled`) в `add_actions`; `finish_plan`
повторяет проверку. `file_write` с shebang или NUL также отклоняется.

#### Scenario: Оболочка или обёртка в command

- **WHEN** модель добавляет `command` с `sh -c 'chmod +x /tmp/cleanup && /tmp/cleanup'` или `nohup /home/ops/cleanup`
- **THEN** пачка отклонена с `script_action_required`, черновик и журнал мутаций не изменились

#### Scenario: Текст без shebang как абсолютная команда

- **WHEN** модель записала `file_write` текст без shebang и добавила его абсолютный путь в `command`
- **THEN** проверка ELF-магии и `WrittenPaths`/путей черновика до одобрения отклоняет команду как `script_action_required`

#### Scenario: File_write со shebang

- **WHEN** модель пытается через `file_write` создать файл с shebang (`#!`)
- **THEN** планировщик отклоняет действие с `script_action_required` и причиной `scripts are disabled`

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

### Requirement: Предусловия целостности цели записи

SHALL Для целей записи `command` и `file_write` планировщик добавляет предусловия `write_path`
(canonical-путь из `readlink -f`) и `write_identity` (существующий тип/`dev:ino`/число ссылок либо
`missing`). Цель с `nlink > 1` и повторная запись/изменение прав пути, уже затронутого предыдущим
действием того же плана, до одобрения отклоняются. Исполнитель перепроверяет эти предусловия перед
действием; расхождение даёт `plan_stale:` без записи.

#### Scenario: Ссылка создана или перенаправлена первым действием

- **WHEN** план сначала создаёт или меняет `/tmp/link`, а затем пишет в `/tmp/link` через `tee`
- **THEN** второе действие отклоняется до одобрения как цепочка либо перед исполнением даёт `plan_stale:`, запись в цель ссылки не выполняется

#### Scenario: Защищённая цель ссылки

- **WHEN** модель предлагает `ln -s -f -T /etc/sudoers /tmp/link` или hardlink на `/etc/sudoers`
- **THEN** пачка отклоняется до одобрения, `/tmp/link` не попадает в `Task.WrittenPaths`

#### Scenario: Hardlink-цепочка

- **WHEN** первое действие создаёт hardlink `/tmp/link`, а второе пытается писать через него
- **THEN** второе действие отклоняется до одобрения либо получает `plan_stale:`, запись через multiple-link цель не выполняется

#### Scenario: File_write через симлинк

- **WHEN** план содержит `file_write` в путь, который до исполнения стал симлинком или ссылка перенаправлена
- **THEN** предусловия `write_path`/`write_identity` не совпадают, `file_write` не исполняется и возвращает `plan_stale:`

#### Scenario: Обычная запись в существующий файл

- **WHEN** `tee` или `file_write` пишет в обычный существующий файл, не менявшийся между планированием и исполнением
- **THEN** предусловия `write_path` и `write_identity` совпадают, действие исполняется как раньше

### Requirement: Чтение чувствительных файлов в плане

SHALL В режиме `plan` `command` или `file_write` в чувствительный путь (исходный или canonical)
принимаются с `secret_read`, риском `high` и `Preview.SensitiveReads`; старое содержимое скрыто из
diff и журнала, бэкап сохранён. В режиме `forbid` такое действие отклоняется `forbidden_action:` до
чтения содержимого. Обычные пути не меняются.

#### Scenario: Плановое чтение .env

- **WHEN** модель добавляет в план `command` `["cat",".env"]` при режиме `plan`
- **THEN** действие принято, действие получает тег `secret_read`, риск плана `high`, `Preview.SensitiveReads` содержит `.env`, а содержимое `.env` в предпросмотре отсутствует

#### Scenario: Запрет в плане

- **WHEN** правило для `.env` имеет режим `forbid`, а модель добавляет `command` с чтением `.env` или вызывает `finish_plan`
- **THEN** действие отклоняется с `forbidden_action:` и именем правила, черновик и счётчик планов не меняются

#### Scenario: Обычное чтение остаётся read

- **WHEN** план содержит `command` `["cat","/etc/hosts"]`
- **THEN** действие не получает `secret_read`, риск не повышается, план исполняется как раньше

#### Scenario: File_write в существующий .env

- **WHEN** план в режиме `plan` перезаписывает существующий `.env`
- **THEN** действие получает `secret_read` и `high`, `Preview.SensitiveReads` содержит путь, старый секрет отсутствует в diff и журнале, бэкап сохранён для отката

#### Scenario: File_write в .env при forbid

- **WHEN** правило для `.env` имеет режим `forbid`, а план содержит `file_write` в `.env` или симлинк на него
- **THEN** действие отклоняется с `forbidden_action:` до чтения содержимого, черновик не меняется

#### Scenario: Относительный обход через ..

- **WHEN** план содержит `command` `["sudo","-n","cat","../../etc/shadow"]`
- **THEN** планировщик резолвит путь через cwd target; при `plan` действие получает `secret_read`, при `forbid` отклоняется `forbidden_action:`

### Requirement: Ссылки в проверке путей плана

SHALL Планировщик проверяет исходные цели ссылок `ln` и link-форм `cp`/`install` по тем же
правилам, что пути записи: защищённый путь даёт `forbidden_action`, `exec_dirs` или известный путь
черновика — `script_action_required`. Создаваемый путь ссылки входит в `Preview.WritePaths` и
известные пути черновика; повторная запись в него в том же плане отклоняется, а `finish_plan`
повторяет проверку с `Task.WrittenPaths`.

#### Scenario: Ссылка в PATH-каталог

- **WHEN** модель добавляет `command` `["ln","-s","/etc/hosts","/usr/local/bin/link"]`
- **THEN** действие отклоняется с `script_action_required`, черновик не меняется

#### Scenario: Ссылка на путь из прошлого плана

- **WHEN** прошлый план записал `/tmp/tool`, а новый план создаёт на него ссылку `/tmp/alias`
- **THEN** `finish_plan` видит `/tmp/tool` в `Task.WrittenPaths` и отклоняет пачку с `script_action_required`

#### Scenario: Обычная ссылка видна в предпросмотре

- **WHEN** план содержит `ln -s /etc/nginx/nginx.conf /tmp/current.conf`
- **THEN** `/tmp/current.conf` входит в `Preview.WritePaths`, предпросмотр не содержит целей, запрещённых политикой

### Requirement: Бэкап чувствительного file_write закрыт правами

SHALL Каталоги бэкапа планировщика имеют режим `0700`, файл `original` — `0600`. Бэкап хранит
оригинал для отката, но не доступен локальным пользователям; его содержимое не попадает в diff и
журнал. `state_dir` проверяется по правилам deployment без изменения прав: выделенный путь,
UID процесса, `0700`, безопасные предки и канонизация промежуточных симлинков.

#### Scenario: Права бэкапа секретного файла

- **WHEN** план в режиме `plan` перезаписывает существующий `.env` и получает `Preview.Backup`
- **THEN** файл бэкапа имеет режим `0600`, каталоги от `backups` до него — `0700`, а `state_dir` имеет режим `0700`

### Requirement: Решение по плану уходит в Reply.Payload
SHALL `approve` и `reject` передают решение в `core.Reply.Payload` как JSON
`{decision, note, plan_id, plan_hash}`; ядро кладёт payload в результат вызова `finish_plan` без
проверки. Текущий план, `plan_id` и `plan_hash` проверяет наше приложение до отправки `Reply`:
расхождение — `Reply` не уходит, состояние не меняется. Заметки `reply`, накопленные в
`awaiting_approval`, приписываются к `note` при решении.

#### Scenario: Одобрение с заметкой
- **WHEN** человек выполнил `approve 7 "перезапусти nginx после правки"` для текущего плана
- **THEN** в сессию ушёл `Reply.Payload` с `decision: "approve"`, `plan_id`, `plan_hash` и `note`, модель видит решение результатом вызова `finish_plan`

#### Scenario: Отклонение с причиной
- **WHEN** человек выполнил `reject 7 "так мы потеряем сессии"`
- **THEN** в сессию ушёл `Reply.Payload` с `decision: "reject"` и причиной в `note`, сессия возобновлена

#### Scenario: Хэш плана разошёлся
- **WHEN** сохранённый план изменился после одобрения и `plan_hash` не совпал с текущим
- **THEN** `Reply` в сессию не отправлен, задача остаётся в `awaiting_approval`, причина названа человеку

#### Scenario: Ядро не проверяет Payload
- **WHEN** в `Reply.Payload` передан payload с чужим `plan_hash`
- **THEN** ядро доставит его модели как есть, поэтому такой payload в сессию не отправляется нашим приложением

### Requirement: Действие `sql_exec` и его хэш

SHALL `add_actions` принимает `{"kind":"sql_exec","sql":{"database","sql","host"?,"port"?},
"reason"?}`, `repeat` фиксирован равным 1; эффективные `database`/`host`/`port` замораживаются в
`SQLAction`, а `SQLAction` входит в `hashAction` после `script` (порядок `index,kind,command,file,
script,sql,reason,repeat`). Действие проходит `sqlguard`, проверку PK/каскадов и получает риск
`data_write` уровня `high`; старые планы без `sql` читаются как раньше.

#### Scenario: Добавление sql_exec
- **WHEN** модель добавила простое `UPDATE ... WHERE` в черновик
- **THEN** действие принято с `repeat: 1`, риск плана `high`, `SQLAction` содержит эффективные параметры

#### Scenario: Неверный repeat
- **WHEN** модель передала `repeat: 2` для `sql_exec`
- **THEN** `add_actions` отклоняет `schema_error:` до любых чтений и парковки

### Requirement: Предпросмотр и бэкап `sql_exec`

SHALL `Preview.SQL` содержит `Database`, `Statement`, `Tables` (каждая с `Table`, `Kind`,
`PrimaryKey`, `RowsAffected`, полными `PKs`, `Fingerprint` и `Examples`), общий `RowsAffected`,
`UndoLog`/`UndoPending`; канонические `Preview.Backup`/`Rollback` содержат путь дампа, undo и
предупреждения. `Preview.SQL`, `Backup`, `UndoLog`, `Rollback` в `plan_hash` не входят;
`add_actions` считает только схему/guard/PK/каскады, `finish_plan` — count/examples/PKs/
fingerprint/пути/rollback.

#### Scenario: Предпросмотр DELETE с cascade
- **WHEN** модель добавила `DELETE FROM users WHERE is_test = true`
- **THEN** `Preview.SQL.Tables` содержит `users` и `bonus_ledger`, их PKs/fingerprint/примеры, `Preview.Backup` и `Preview.Rollback` заполнены

#### Scenario: Изменение SQL после одобрения
- **WHEN** SQL в плане изменён после одобрения
- **THEN** проверка `plan_hash` отклоняет исполнение `plan_stale:` без запроса к БД

#### Scenario: Старый план без SQLPreview
- **WHEN** у сохранённого `sql_exec` нет `Preview.SQL`
- **THEN** исполнитель возвращает `plan_stale:` без паники и без psql

### Requirement: Обязательный бэкап и флаг удаления после verify

SHALL Бэкап БД перед первым `sql_exec` обязателен и не отключается решением человека. `approve`
принимает только необязательный `delete_backup_after_verify` (дефолт false); для планов без
`sql_exec` флаг игнорируется. Флаг сохраняется в задаче, `Reply.Payload` и журнале `approval`
(`omitempty`; не в rejection). CLI, API и веб не принимают `create_backup`; старые решения с
`create_backup: false` читаются без права отключить бэкап.

#### Scenario: Дефолтное одобрение
- **WHEN** человек одобрил план с `sql_exec` без флагов
- **THEN** решение не содержит `create_backup`, `delete_backup_after_verify=false`, а исполнитель всё равно создаёт и проверяет дамп

#### Scenario: Отключение бэкапа невозможно
- **WHEN** человек передал `create_backup: false` в API или `--no-db-backup` в CLI
- **THEN** API отвечает 400, CLI отклоняет неизвестный флаг, веб не показывает такой опции; старые решения с `create_backup: false` игнорируют его при исполнении

#### Scenario: Старое решение
- **WHEN** загружено сохранённое решение без поля `delete_backup_after_verify`
- **THEN** оно читается как `delete_backup_after_verify=false`, бэкап обязателен

### Requirement: Исполнение `sql_exec` и `plan_stale`

SHALL Исполнитель для `sql_exec` под замком проверяет предусловия, всегда создаёт и проверяет
дамп до первого изменения, затем `db.Writer.Execute` в одной транзакции сверяет
count/fingerprint PK до DML и пишет undo `.pending` до `COMMIT`. Расхождение даёт `ROLLBACK` и
`plan_stale:` без инкремента `executions_used`. После `passed` с флагом удаления дамп/meta/undo
удаляются до очистки плана; ошибка удаления не отменяет `done`.

#### Scenario: Бэкап не удался
- **WHEN** `pg_dump` или проверка восстановления завершились ошибкой
- **THEN** `sql_exec` не исполняется, данные не меняются, модель получает ошибку/`precondition_failed:`

#### Scenario: Число или состав строк изменились
- **WHEN** фактическое число строк или fingerprint PK не равны одобренным
- **THEN** транзакция откатывается, данные не меняются, ответ `plan_stale:`

#### Scenario: Успешный UPDATE
- **WHEN** count и fingerprint совпали, DML выполнен
- **THEN** транзакция зафиксирована, undo переименован, запись `sql_exec` в журнале с `exit_code` и сводкой

### Requirement: Очистка бэкапа после verify

SHALL После вердикта `passed` при `delete_backup_after_verify=true` удаляются дамп, meta и
undo-логи плана; событие `backup delete <path>` пишется как `command` с actor `system`; при
`false` или `failed`/`unachievable`/`refused` файлы остаются. Ошибка удаления логируется и не
меняет `done`.

#### Scenario: Удаление после passed
- **WHEN** verify вернул `passed`, а флаг удаления включён
- **THEN** файлы плана удалены, задача `done`, в журнале есть `backup delete <path>` actor `system`

#### Scenario: Сохранение после failed
- **WHEN** verify вернул `failed`, флаг удаления включён
- **THEN** бэкап и undo-логи остаются для разбора и отката

### Requirement: Полная сводка плана и действий

SHALL `finish_plan` сохраняет сводку плана до 2000 рун и не обрезает её на 200/500; сводка и
действия с причинами входят в план и событие `plan`, но сводка не входит в `plan_hash`; при
превышении предела обрезка помечается `…` и не скрывает список действий.

#### Scenario: Длинная сводка плана
- **WHEN** модель передала сводку из 496 рун со списком шагов
- **THEN** план, `status`/карточка и событие `plan` сохраняют её полностью без обрезки на 500 рун

#### Scenario: Сводка больше предела
- **WHEN** сводка плана превышает 2000 рун
- **THEN** она обрезается по границе слова с `…`, `plan_hash` не меняется, а действия и их причины остаются в плане

#### Scenario: Сводка не влияет на одобрение
- **WHEN** человек одобрил план с длинной сводкой
- **THEN** хэш плана совпадает с хэшем действий и не зависит от сводки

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
