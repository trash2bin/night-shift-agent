# agent-tools Specification

## Purpose

Уточняет отказы тулов при классификации: модель видит конкретное правило и виновный вложенный атом,
сохраняя машинные префиксы отказов. Read-действия внутри плана не запрещаются.

## Requirements

### Requirement: Отказы bash называют правило и виновный атом

SHALL Отказы `bash` в ops- и verify-сессиях содержат прежний машинный префикс и конкретную причину
классификатора: для `mutate` — `command requires a plan: <rule>: <cause>`, для `forbidden` —
`command is forbidden by rule <rule>: <cause>`. Причина — однострочная, не длиннее 120 рун; для
правил без причины допускается только имя правила. Команда при отказе не исполняется, записей
`type: command` о ней в журнале нет; отказ не зависит от состояния задачи и одобрения.

#### Scenario: Мутирующая вложенная команда через bash

- **WHEN** модель вызвала `bash` с `echo ok; unknown-tool`
- **THEN** команда не исполнена, модель получила отказ с `command requires a plan`, правилом `unknown-command` и причиной `unknown-tool`

#### Scenario: Запрещённая вложенная команда через bash

- **WHEN** модель вызвала `bash` с `ls -la /etc && rm -rf /`
- **THEN** команда не исполнена, модель получила отказ с `command is forbidden by rule forbidden-rm` и причиной `rm -rf /`

#### Scenario: Чтение verify с вложенной мутацией

- **WHEN** модель verify вызвала `bash` с `cat /etc/hosts; x=1`
- **THEN** команда не исполнена, модель получила отказ с `command requires a plan`, правилом `assignment` и причиной `x=1`

### Requirement: Отказы add_actions и finish_plan называют вложенную причину

SHALL Отклонение действия плана гейтом возвращает модели ошибку с прежним префиксом
`forbidden_action:` и причиной: `forbidden_action: <subject> denied by rule <rule>: <cause>`.
Причина относится к конкретному вложенному атому, если запрет сработал внутри составной команды.
Пачка и черновик при отказе не меняются, сессия не паркуется.

#### Scenario: Вложенный запрет в добавляемом действии

- **WHEN** модель передала в `add_actions` команду `ls -la /var/www && rm -rf /`
- **THEN** пачка отклонена, в черновик ничего не попало, модель получила `forbidden_action:`, правило `forbidden-rm` и причину `rm -rf /`

#### Scenario: Вложенный запрет при финализации плана

- **WHEN** в черновике оказалось действие с запрещённой вложенной командой и модель вызвала `finish_plan`
- **THEN** план не сохранён и не запаркован, ошибка содержит `forbidden_action:`, имя правила и конкретную причину

### Requirement: Read-действия внутри плана не запрещаются

SHALL `add_actions` и `finish_plan` не отклоняют действия, классифицированные как `command` с
классом `read`; запрет распространяется только на `forbidden`. План с такими действиями по-прежнему
требует одобрения человеком, а `bash`-чтения вне плана исполняются сразу.

#### Scenario: Plan с диагностическим действием

- **WHEN** модель добавила в черновик команду `ls -la /var/www` и вызвала `finish_plan`
- **THEN** действие принято в план, сессия запаркована в `awaiting_approval`

### Requirement: add_actions отклоняет script-действие

SHALL Схема `add_actions` принимает только `kind` из `command`, `file_write`, `sql_exec`;
`kind: "script"` отклоняется схемой или планировщиком ошибкой `schema_error: script actions are
disabled; use command, file_write or sql_exec`. Черновик и счётчики не меняются, target не
вызывается; сохранённый черновик/одобренный план со `script` отклоняется на `finish_plan` или
исполнителем (`script_disabled:`).

#### Scenario: Script отклонён

- **WHEN** модель вызывает `add_actions` с `kind: "script"`
- **THEN** вызов отклонён схемой/планировщиком с `script actions are disabled`, черновик не изменился, target не вызывался

#### Scenario: Поле script у другого действия

- **WHEN** модель добавила поле `script` к `command` или `file_write`
- **THEN** пачка отклонена `schema_error:`, черновик не изменился

### Requirement: Отказы на запуск скриптов и интерпретаторов

SHALL `bash`, `verify.bash` и `add_actions` отклоняют вызов интерпретатора с кодом или скриптом и
запуск созданного агентом файла с машинным префиксом и причиной; при отказе команда не
исполняется, записи `command` в журнале нет. Script-действия на target отключены: отказ
указывает использовать `command`, `file_write` или `sql_exec`, а не script.

#### Scenario: bash запускает скрипт

- **WHEN** модель вызвала `bash` с `sudo -u postgres /home/ops/cleanup`
- **THEN** команда не исполнена, модель получила отказ с `script_action_required` и причиной `scripts are disabled; ...`

#### Scenario: add_actions с python3

- **WHEN** модель добавила в план `command` с `python3 /tmp/x.py`
- **THEN** пачка отклонена, черновик не изменился, в журнале нет новой записи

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

### Requirement: Read-only инструменты не читают чувствительные файлы

SHALL `bash` ops- и verify-сессий, `target_read` ops/verify и мост `run_script` вызывают
классификатор с политикой `sensitive_reads`: при режиме `plan` чтение даёт отказ `command requires
a plan: <rule>: <cause>`, при `forbid` — `command is forbidden by rule <rule>: <cause>`. Команда не
исполняется, запись `type: command` о самой команде в журнал не добавляется, вывод не возвращается
модели.

#### Scenario: Ops читает .env вне плана

- **WHEN** ops-модель вызвала `bash` с `sudo -n cat /etc/store-app/store-app.env` или `cat .env`
- **THEN** команда не исполнена, модель получила отказ с правилом чувствительного чтения и путём, в журнале нет записи об исходной команде

#### Scenario: Verify и мост target_read

- **WHEN** verify-сессия вызывает `bash` с `cat .env` или `run_script` делает `target_read("cat .env")`
- **THEN** оба вызова отклонены до исполнения, исходная команда не попала в журнал, мост не вернул содержимое

#### Scenario: Правило forbid

- **WHEN** правило для `.env` имеет режим `forbid`
- **THEN** `bash` и `target_read` возвращают отказ с `command is forbidden by rule <rule>` и не исполняют команду

#### Scenario: Относительный выход через ..

- **WHEN** `bash` или `target_read` получает `sudo -n cat ../../etc/shadow` без известного cwd
- **THEN** команда отклонена с `sensitive-read-dynamic` до исполнения и не попала в журнал как исполненная

### Requirement: Preflight-проверка путей чтения

SHALL Перед read-only `bash`/`target_read` статические пути чтения проверяются на target:
`readlink -f --` канонизирует путь от эффективного пользователя, `stat -L` отклоняет regular file
с `nlink > 1`; динамические и неразрешимые пути дают отказ fail-closed. Служебные
preflight-чтения (`readlink`, `stat`, `pwd`) пишутся в журнал как `command` с actor сессии и
`exit_code`; исходная команда при отказе не исполняется, её вывод не возвращается, запись
`command` о ней не добавляется.

#### Scenario: Симлинк-алиас на секрет

- **WHEN** `bash` получил `cat /tmp/alias`, а `readlink -f -- /tmp/alias` вернул `/etc/shadow`
- **THEN** команда отклонена `sensitive-read-system`, в журнале есть preflight `readlink`, записи `cat /tmp/alias` нет

#### Scenario: Hardlink-алиас

- **WHEN** read-путь указывает на regular file с `nlink > 1`
- **THEN** команда отклонена `sensitive-read-hardlink`, исходная команда не исполнена и не записана

#### Scenario: Рекурсивный grep

- **WHEN** `bash` получил `grep -R . /home/ops` или `grep -r ...`
- **THEN** команда отклонена как не-read до обращения к target, рекурсивный поиск по каталогу не исполняется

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

### Requirement: Ответ на ask_user — по правилу одного исхода Reply
SHALL Ответ на встроенный `ask_user` уходит по правилу одного исхода `Reply`: при единственном вопросе свободного текста без выбора — `core.Reply{Text: "<текст>"}` (ядро само подставляет `QuestionID`); при вопросе с выбором или нескольких вопросах — `core.Reply{Answers}`, собранный из `PendingInput.FreeText`/`Choices` после `ErrInvalidReply`. Отказ — только `Declined: true`; контрактный CLI команды отказа не имеет.

#### Scenario: Единственный вопрос свободного текста
- **WHEN** `ask_user` задал один вопрос свободного текста без выбора, а человек выполнил `reply`
- **THEN** приложение отправило `core.Reply{Text: "<текст>"}`, ядро подставило `QuestionID` вопроса, закрыло вызов ответом и возобновило сессию

#### Scenario: Вопрос с выбором или несколько вопросов
- **WHEN** в опроснике есть вопрос с выбором или несколько вопросов, а человек выполнил `reply`
- **THEN** первый `Reply{Text}` отклонён `ErrInvalidReply` без изменения состояния, приложение прочитало `PendingInput` через `agent.State` и отправило `Reply{Answers}` с `QuestionID` каждого вопроса и тем же текстом

#### Scenario: Отказ от ответа
- **WHEN** канал прислал `core.Reply{Declined: true}` (с необязательным `Text`)
- **THEN** ядро закрывает вызов результатом-отказом, а `Text` дописывает сообщением пользователя; контрактный CLI такой команды не имеет

#### Scenario: Смешение исходов, пустой Reply и Payload на опросник
- **WHEN** в `Reply` смешаны исходы (например `Declined` с `Answers`), не задан ни один исход или передан только `Payload` при опроснике
- **THEN** ядро отвечает `ErrInvalidReply` до изменения состояния, вызов остаётся ожидающим

#### Scenario: Неизвестный id вопроса
- **WHEN** в `Answers` передан `QuestionID`, которого нет среди `PendingInput.FreeText`/`Choices` (например `PendingInput.ID`)
- **THEN** ядро отклоняет ответ ошибкой `ErrInvalidReply`, сессия остаётся запаркованной

#### Scenario: Обязательный вопрос без ответа
- **WHEN** в `PendingInput` есть обязательный вопрос, а `Answers` его не содержит
- **THEN** ядро отклоняет ответ ошибкой `ErrInvalidReply`, сессия остаётся запаркованной

### Requirement: Наборы тулов с доступом к базе

SHALL Ops-сессия видит 10 тулов: прежние восемь плюс `db_connect` и `db_query` (при
`disable_ask_user: true` — девять, без `ask_user`); verify-сессия видит 5 тулов: `bash`,
`read_ops_session`, `run_script`, `submit_verdict`, `db_query`. Схемы аргументов строгие, лишние
поля — ошибка до исполнения; `db_connect` доступен только ops, `db_query` — ops и verify.

#### Scenario: Набор ops
- **WHEN** ops-сессия запрашивает провайдер тулов
- **THEN** в наборе есть `db_connect` и `db_query`, а также прежние восемь имён

#### Scenario: Набор verify
- **WHEN** verify-сессия запрашивает провайдер тулов
- **THEN** в наборе ровно пять тулов, включая read-only `db_query`, и нет `db_connect`/`ask_user`/ops-тулов

### Requirement: `db_connect` проверяет подключение и список баз

SHALL `db_connect` принимает `{"database"?, "host"?, "port"?}` с валидацией значений и возвращает
`connected`, `database`, `user`, `version`, при отсутствии `database` — `databases`; ошибка
подключения возвращается как `connected: false` с причиной и журналируется `command` с
`actor: ops` и `exit_code`; ошибка валидации — `schema_error:` до psql.

#### Scenario: Успешное подключение
- **WHEN** модель вызывает `db_connect` без аргументов
- **THEN** тул возвращает `connected: true`, версию PostgreSQL и имена баз

#### Scenario: Недопустимый host/database
- **WHEN** модель передала `host: "8.8.8.8"` или `database: "postgresql://..."`
- **THEN** вызов отклонён `schema_error:` без запуска psql

### Requirement: `db_query` читает данные под read-only

SHALL `db_query` принимает `{"sql", "database"?, "host"?, "port"?}`, пропускает SQL через
`sqlguard`, исполняет один простой SELECT в `BEGIN READ ONLY` с лимитами и возвращает `exit_code`,
`columns`, `rows`, `row_count`, `truncated`, `timed_out`, `stdout`, `stderr`, `duration_ms`.
Отказы guard возвращаются `sql_refused:` до psql; выполненные вызовы журналируются со сводкой.

#### Scenario: Успешный SELECT
- **WHEN** модель вызвала `db_query` с простым SELECT
- **THEN** результат содержит колонки/строки и `exit_code`, а журнал — запись `command` с SQL и сводкой

#### Scenario: Запись через db_query
- **WHEN** модель передала INSERT/UPDATE/DELETE/DDL
- **THEN** вызов отклонён `sql_refused:` без запуска psql и без записи в журнал

### Requirement: `sql_exec` в add_actions и execute_plan_action

SHALL `add_actions` принимает `{"kind":"sql_exec","sql":{"database","sql","host"?,"port"?},
"reason"?}`; результат `execute_plan_action`/`ExecutionResult` для SQL содержит `action.sql`,
`rows_affected` и обычные `exit_code/stdout/stderr/duration_ms/executions_used/limit`; факт
исполнения `domain.ExecutionFact` получает SQL-таблицы/PKs/undo для verify.

#### Scenario: Ответ execute_plan_action
- **WHEN** модель исполнила одобренный `sql_exec`
- **THEN** результат содержит `kind: sql_exec`, `action.sql`, `rows_affected` и `exit_code`

#### Scenario: Неверный repeat
- **WHEN** модель передала `repeat: 2` для `sql_exec`
- **THEN** `add_actions` отклоняет `schema_error:` до любых чтений и парковки

### Requirement: Тулы заметок watcher

SHALL Набор тулов watcher-сессии: read-only `bash` (через общий гейт и `target.Reader`), `note_list`, `note_read`, `note_write`, `submit_verdict`; мутирующих тулов, `ask_user` и доступа к конфигу/правилам нет. Схемы строгие; `note_write {name, description, text, scope?}` проверяет slug и лимиты, пишет `source: "tool"`, `task: "0"` и переписывает заметку с тем же ключом; `scope` — `server` по умолчанию, `global` явно. Заметки — недоверенные данные, журнал задач не меняется.

#### Scenario: Создание серверной заметки

- **WHEN** модель вызывает `note_write` с `name: "server-profile"` (slug `^[a-z0-9][a-z0-9._-]{0,63}$`), описанием ≤ 200 символов и текстом без `scope`
- **THEN** в `notes.jsonl` добавлена запись с `ts`, `scope: "server"`, `host` текущего сервера, `source: "tool"` и `task: "0"`, текст обрезан до `memory_note_max_bytes`, а `note_list` (индекс с `updated`) и `note_read` её видят

#### Scenario: Переписывание и глобальная заметка

- **WHEN** модель вызывает `note_write` с тем же именем и новым текстом или с `scope: "global"`
- **THEN** новая версия заменяет старую для своего ключа, `updated` в индексе и `note_read` равен `ts` новой записи, глобальная заметка доступна на другом хосте, старые записи файла со своими `ts` не переписываются

#### Scenario: Чтение по имени и ошибки

- **WHEN** модель вызывает `note_read {name, scope?}` с несуществующим именем или `note_write` с невалидным slug/пустым текстом
- **THEN** тул возвращает ошибку с перечнем доступных имён или причиной отклонения; `note_read` ищет сначала пул сервера, затем `global` и возвращает `{name, scope, host, description, text, updated}`, состояние памяти не меняется

#### Scenario: Заметки недоступны target-серверу

- **WHEN** модель пытается через `bash` изменить `/var/lib/agent/memory/notes.jsonl` или файлы правил/промптов
- **THEN** гейт отклоняет команду как `mutate`/`forbidden`; запись заметок идёт только через `note_write` в памяти агента, а вызовы тулов заметок логируются в `slog` без расширения журнала задач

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
