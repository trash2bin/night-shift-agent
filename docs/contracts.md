# Форматы и контракты

Единственное место точных форматов, полей, значений и схем `night-shift-agent`. Поведение — в спеках
`openspec/`, обоснования — в `design.md`, поведение ядра — в `docs/core-behaviors.md`.

## Конфигурация

Входы процесса разделены на три вида:

- **Флаги запуска** — режим работы и его аргументы: подкоманды `serve`, `ask <text>`, `status [<id>]`,
  `approve <id> ["<note>"]`, `reject <id> "<reason>"`, `reply <id> "<text>"`, `watch <id>`,
  служебный `--sandbox-child` (launcher песочницы) и глобальный `--config <path>` (указывается до
  подкоманды: `agent --config <path> status`).
- **Окружение** — только секреты и контракт ТЗ: `DEEPSEEK_API_KEY`, `DEEPSEEK_BASE_URL`,
  `TARGET_SSH_HOST`, `TARGET_SSH_USER`, `TARGET_SSH_KEY`, `TARGET_SSH_KEY_HOST` (хостовая сторона
  монтирования ключа; читает compose, не процесс), путь к конфигу `AGENT_CONFIG`, необязательный
  `DEEPSEEK_MODEL` (override модели, helper дополняет реестр по схеме ядра), а также
  compose-переменные `AGENT_CONFIG_HOST` и `MODELS_REGISTRY_HOST` (хост-пути JSON-конфига и
  реестра моделей для read-only bind mount; процесс их не читает) и
  `AGENT_WEB_HOST_PORT` (интерполяция compose для публикации порта на loopback; процесс его не
  читает). Остальные настройки сервиса в окружении не читаются.
- **JSON-конфиг сервиса** — файл по `AGENT_CONFIG` (по умолчанию `/etc/agent/config.json`),
  переопределяется флагом `--config`. Формат — JSON: `encoding/json` уже в проекте, реестр моделей
  ядра тоже JSON, вторая зависимость на YAML не нужна. Файл разбирается строго
  (`DisallowUnknownFields`): неизвестное поле, нечитаемый файл или неверное значение — сервис не
  стартует и называет путь с полем.

| Ключ | По умолчанию | Смысл |
|---|---|---|
| `model` | — (обязателен) | идентификатор модели из секции `models` реестра; проверяется по `Registry.Models` на старте, уходит в `core.Budget.Model`; непустой `DEEPSEEK_MODEL` переопределяет значение |
| `pool` | — (обязателен) | имя пула из секции `pools` реестра; проверяется по `Registry.Pools` на старте, уходит в `core.Budget.Pool` |
| `language` | `ru` | язык человекочитаемых ответов модели (`ru`/`en` или иное имя/код); ядро получает его в системных промптах ops и verify; машинные значения и команды не переводятся |
| `model_registry` | `/etc/agent/models.json` | реестр моделей ядра |
| `state_dir` | `/var/lib/agent` | выделенный каталог состояния (задачи, черновики, бэкапы, память); абсолютный clean-путь, не общий/системный корень, конечный каталог не симлинк; создаётся `0700`, существующий не меняется и обязан быть `0700` и принадлежать UID процесса; все предки — root или UID процесса и не доступны на запись группе/остальным (кроме sticky); промежуточные симлинки резолвятся, сервис использует канонический путь |
| `journal_path` | `/var/log/agent/journal.jsonl` | журнал задач (контрактный путь) |
| `control_socket` | `/var/lib/agent/control.sock` | unix-сокет службы задач для CLI |
| `gate_rules` | `""` (значит `<state_dir>/gate-rules.jsonc`) | JSONC-лайт файл переопределения правил гейта |
| `gate_policy` | `""` (значит `<state_dir>/gate-policy.jsonc`) | JSONC-лайт политика гейта (пути, устройства, `sensitive_reads`, команды, флаги, stdin, обёртки); отсутствует — встроенная, изменения читаются на горячую; внешний файл — полная замена |
| `plans_per_task` | `10` | максимум принятых планов на задачу; `-1` — без лимита |
| `verify_rounds` | `3` | максимум раундов проверки; `-1` — без лимита |
| `plan_max_actions` | `20` | максимум действий в одном плане; `-1` — без лимита |
| `plan_add_batch_max` | `20` | максимум действий за один вызов `add_actions`; `-1` — без лимита |
| `plan_add_calls_max` | `10` | максимум вызовов `add_actions` на один черновик; `-1` — без лимита |
| `plan_action_repeat_max` | `5` | максимум значения `repeat` у действия; `-1` — без лимита |
| `plan_pool_reset_on_new_plan` | `false` | при одобрении нового плана очищать пул одобренных действий прошлых планов (`true`) или добавлять новые, сохраняя старые и их счётчики (`false`); оба режима регламентированы и обкатываются на стендах |
| `disable_ask_user` | `false` | убрать встроенный тул `ask_user` из ops-сессии (`Options.DisableAskUser: true`); у verify он выключен всегда |
| `script_max_lines` | `120` | максимум строк скрипта `run_script`; `-1` — без лимита |
| `replies` | `20` | максимум ответов человека, возобновляющих сессию; `-1` — без лимита |
| `task_timeout` | `30m` | активное время жизни задачи; только строка Go duration, `-1` не принимается |
| `script_output_cap` | `262144` | предел вывода `run_script`, байт |
| `read_output_cap` | `262144` | предел вывода `bash`, моста `target_read` и результата `execute_plan_action`, байт |
| `file_backup_max_bytes` | `16777216` | предел потокового чтения оригинала для бэкапа `file_write`/`command`, байт; превышение — `precondition_failed: backup ...` до одобрения |
| `command_timeout` | `30s` | таймаут читающей команды `bash` по умолчанию |
| `command_timeout_max` | `300s` | потолок `timeout_ms` вызова `bash` и таймаут действия плана |
| `memory_notes` | `40` | сколько заметок вклеивается в системный промпт ops |
| `memory_note_max_bytes` | `4096` | предел размера одной заметки, байт |
| `session_max_turns` | `60` | `core.Budget.MaxTurns`; `-1` — сентинел `math.MaxInt32` |
| `session_max_tool_calls` | `300` | `core.Budget.MaxToolCalls`; `-1` — `math.MaxInt32` |
| `session_max_duration` | `30m` | `core.Budget.MaxDurationMillis`, активное время сессии; только строка Go duration |
| `session_max_cost_usd` | `-1` | `core.Budget.MaxCostUSD`; сумма в валюте реестра моделей (`currency` в `models.json`), имя поля историческое; `<= 0` — проверка стоимости выключена |
| `parking_ttl` | `876000h` | `core.LoopConfig.ParkingTTLMillis`; ≈ 100 лет, практически не истекает |
| `tool_parallelism` | `6` | `core.LoopConfig.MaxToolParallelism` (параллельные провайдерные тулы; дефолт ядра — 4, у нас 6) |
| `tool_rate_per_second` | `50` | `core.LoopConfig.ToolRatePerSecond` (дефолт ядра — 5) |
| `tool_rate_burst` | `10` | `core.LoopConfig.ToolRateBurst` (дефолт ядра — 1) |
| `extra_turns` | `2` | `core.LoopConfig.ExtraTurns` |
| `watcher_enabled` | `false` | включить watcher: периодическую LLM-проверку сервера с заметками и вердиктом `internal/agents/watcher` |
| `watcher_interval` | `15m` | интервал тиков watcher; Go duration `1s..24h` (тот же диапазон у админского override) |
| `watcher_cooldown` | `15m` | окно подавления фоновых тиков после созданной задачи; только положительная Go duration |
| `watcher_keep_conversation` | `false` | вести один диалог watcher между тиками (при `true` `conversation_id` хранится в `watcher-state.json`); при `false` каждый тик — новая эфемерная сессия |
| `watcher_context_max_messages` | `40` | порог числа сообщений диалога watcher, после которого перед тиком выполняется сжатие в заметки; положительное число |
| `watcher_max_turns` | `8` | `core.Budget.MaxTurns` watcher-сессии; `-1` — сентинел `math.MaxInt32` |
| `watcher_max_tool_calls` | `20` | `core.Budget.MaxToolCalls` watcher-сессии; `-1` — `math.MaxInt32` |
| `watcher_max_duration` | `2m` | `core.Budget.MaxDurationMillis` watcher-сессии; только положительная Go duration |
| `watcher_runs_max` | `100` | сколько последних прогонов watcher хранить в архиве админки; положительное число |
| `metrics_https_port` | `443` | порт HTTPS для пассивного сбора метрик (`1..65535`); проверяется только если порт слушается |
| `metrics_backup_dirs` | `["/var/backups"]` | каталоги для пассивного сбора свежести бэкапов; clean абсолютные пути |
| `db_default_host` | `""` | host PostgreSQL по умолчанию (`""` — локальный сокет psql); непустой обязан входить в `db_allowed_hosts` |
| `db_default_port` | `0` | порт по умолчанию; `0` — не передавать `-p`; `0..65535` |
| `db_default_database` | `postgres` | база по умолчанию для `db_connect`/`db_query`; простое имя `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,62}$` без `..` |
| `db_superuser` | `postgres` | имя роли для `sudo -n -u <role>`; `^[a-z_][a-z0-9_-]{0,62}$` |
| `db_allowed_hosts` | `["localhost","127.0.0.1","::1"]` | разрешённые значения `host` для подключения; непустой список |
| `db_query_max_rows` | `500` | серверный лимит строк `db_query` (`LIMIT max+1`) |
| `db_preview_examples_max` | `5` | сколько примеров строк хранить в `SQLTablePreview.Examples` |
| `db_max_rows_per_action` | `1000` | предел затронутых строк одного `sql_exec` (по таблицам/суммарно) |
| `db_snapshot_max_rows` | `1000` | предел строк таблицы для полного снимка «до/после» в preview/verify; больше — `complete: false` без sha256 |
| `db_statement_timeout` | `10s` | `SET LOCAL statement_timeout` psql-сессий БД |
| `db_lock_timeout` | `2s` | `SET LOCAL lock_timeout` |
| `db_idle_in_transaction_timeout` | `15s` | `SET LOCAL idle_in_transaction_session_timeout` |
| `db_query_timeout` | `15s` | таймаут одного read-only psql-вызова (`db_query`, probe, preview) |
| `db_exec_timeout` | `60s` | таймаут интерактивной транзакции `sql_exec` (отдельный от `command_timeout`) |
| `db_dump_timeout` | `600s` | таймаут `pg_dump` (отдельный контекст) |
| `db_restore_timeout` | `600s` | таймаут проверочного восстановления `pg_restore` |
| `db_dump_lock_timeout` | `30s` | `pg_dump --lock-wait-timeout=<ms>` |
| `sandbox.python` | `python3` | имя или путь интерпретатора `run_script`; имя разрешается через `PATH` |
| `sandbox.workspace_root` | `""` (значит системный temp-каталог) | родитель временных каталогов прогона; каждый каталог удаляется после вызова |
| `sandbox.read_dirs` | `["/usr/lib", "/usr/local/lib", "/lib", "/lib64", "/usr/lib64"]` | каталоги только для чтения (без execute) в allowlist Landlock |
| `sandbox.read_files` | `["/dev/urandom", "/dev/zero"]` | файлы только для чтения |
| `sandbox.read_write_files` | `["/dev/null"]` | файлы для чтения и записи |
| `sandbox.loader_globs` | `["/lib*/ld-*.so*", "/usr/lib*/ld-*.so*", "/lib/*-linux-gnu/ld-*.so*", "/usr/lib/*-linux-gnu/ld-*.so*"]` | glob-шаблоны динамического загрузчика и библиотек, которым разрешено чтение и execute |
| `sandbox.env` | `PATH`, `LANG`, `LC_ALL`, `PYTHONDONTWRITEBYTECODE` | явное окружение скрипта; секретоподобные ключи (`*_KEY`, `*_TOKEN`, `*_SECRET`, `*_PASSWORD`) и `HOME`/`TMPDIR`/`TMP`/`TEMP` запрещены (последние задаются внутрь каталога прогона) |
| `sandbox.rlimit_as_bytes` | `536870912` | `RLIMIT_AS` дочернего процесса, байт |
| `sandbox.rlimit_fsize_bytes` | `16777216` | `RLIMIT_FSIZE`, байт |
| `sandbox.rlimit_nofile` | `64` | `RLIMIT_NOFILE` |
| `sandbox.rlimit_nproc` | `64` | `RLIMIT_NPROC` |

Длительности в конфиге — строки положительных Go duration (`30m`, `876000h`); `-1` для них не принимается (только для целочисленных лимитов).

Отображение значений на поля ядра:

- `model` → `core.Budget.Model`, `pool` → `core.Budget.Pool`; оба обязательны, пустые отклоняет и
  `validateBudget`, и `SessionState.Validate`, и `store.LoadDefaultBudget`.
- `session_max_turns -1` → `math.MaxInt32`, `session_max_tool_calls -1` → `math.MaxInt32`,
  `session_max_cost_usd <= 0` → `0` (ядро читает `<= 0` как «проверки нет»). `-1` принимают только
  целочисленные лимиты; duration-ключи (`task_timeout`, `session_max_duration`, `parking_ttl`,
  `command_timeout`, `command_timeout_max`) — только строки Go duration, `-1` для них не
  разбирается и валит старт.
- `parking_ttl` → `ParkingTTLMillis`; значение `< 1` ядро молча заменяет дефолтом 24 часа.
- `db_*`: значения валидируются при старте (`postgres`-совместимые имена, порт `0..65535`, разрешённые хосты, положительные лимиты и duration-таймауты); отрицательные/нулевые лимиты и невалидные имена/хосты останавливают запуск с именем поля. `db_dump_timeout`/`db_restore_timeout` действуют в отдельном контексте адаптера и не обрезаются `command_timeout`/`command_timeout_max`; `task_timeout` остаётся внешним.
- `plans_per_task`, `verify_rounds`, `plan_max_actions`, `plan_add_batch_max`,
  `plan_add_calls_max`, `plan_action_repeat_max`, `script_max_lines`, `replies` — целочисленные
  лимиты приложения, `-1` значит «без лимита». `task_timeout` — активное время задачи, только
  положительная Go duration. `watcher_*`: интервал — `1s..24h`, cooldown и `watcher_max_duration`
  — положительные длительности (`watcher_max_duration` не меньше `1ms`); `watcher_context_max_messages`
  и `watcher_runs_max` — положительные числа; `watcher_max_turns`/`watcher_max_tool_calls` — `-1`
  или положительные; порты и пути метрик валидируются при старте; состояние watcher лежит в
  `<state_dir>/watcher-state.json` (`0600`, атомарная запись); архив прогонов — в
  `<state_dir>/watcher-runs/` (`index.json` + `runs/<id>.json`, `0600`); настройка паузы,
  override интервала и история наблюдений админки — в `<state_dir>/admin.json` (`0600`).

Watcher (`internal/agents/watcher`): при `watcher_enabled: true` тикер раз в эффективный интервал
(дефолт `15m`, админский override `1s..24h` без рестарта) запускает LLM-сессию проверки сервера
(`FrontID: agent`, `UserID: duty`, системный промпт из `watcher_system.tmpl` с индексом заметок
как недоверенными данными, сообщение из `watcher_task.tmpl`, отдельный бюджет `watcher_max_*` с
общими `model`/`pool`, `DisableAskUser: true`). Модель сама выбирает read-команды через
read-only `bash` (общий гейт, `ReadGuard`, журнал `actor: watcher`, `task: "0"`), тулы заметок
`note_list`/`note_read`/`note_write` и `submit_verdict` (`ok`, `summary`, `task`). `ok: false`
требует непустой `task` и создаёт ровно одну задачу через `TaskService.Create`, после чего
`cooldown_until = now + watcher_cooldown` подавляет фоновые тики без LLM; `ok: true` задачу не
создаёт. В коде нет зашитого списка команд или симптомов для запуска модели: единственный триггер —
тик или ручной запуск из админки (`POST /api/admin/watcher/run`: вне cooldown/интервала, даже на
паузе, не отменяется обрывом HTTP-соединения и ограничен тем же бюджетом). Ошибка запуска/сессии, ошибка создания задачи, исчерпание бюджета или отсутствие
вердикта задача не создают и увеличивают счётчик ошибок; последний вердикт, проверка, cooldown и
`conversation_id` хранятся в `<state_dir>/watcher-state.json`.
При `watcher_keep_conversation: false` каждая проверка — новая эфемерная сессия
(`Ephemeral: true`, без диалога); при `true` — обычная сессия с сохранённым `conversation_id`
(первый тик создаёт диалог). Перед тиком при `watcher_keep_conversation: true` и размере истории
`>= watcher_context_max_messages` выполняется сессия сжатия в том же диалоге с тулами только
заметок (без `bash` и вердикта): модель переносит важное в заметки, после успеха
`conversation_id` очищается и проверка идёт в новом диалоге, старый файл остаётся в
`engine/conversations`; ошибка сжатия — счётчик ошибок и пропуск тика без сброса диалога.
Каждая проверка и каждое сжатие сохраняются в архив прогонов `<state_dir>/watcher-runs/`:
`index.json` хранит сводки (`id`, `kind` check/compaction, `trigger` tick/manual/auto, время,
`status`, `error`, вердикт, задачу, `conversation_id`, `session_id`, турны/вызовы/токены/стоимость,
записанные заметки), а `runs/<id>.json` — полный прогон с системным промптом, пользовательским
сообщением и транскриптом (роли, текст, вызовы тулов с аргументами, результаты/ошибки). Архив
ограничен `watcher_runs_max` (старые прогоны и их файлы удаляются), сжатые/ошибочные прогоны
сохраняются наравне с успешными, ошибка записи архива только логируется и не валит тик.
Пассивный сбор метрик сервера (`MetricsCollector.Collect`) выполняет простые read-команды через
общий гейт и `target.Reader` (журнал `actor: system`, `task: "0"`): loadavg, uptime, память, `df`,
упавшие юниты, слушающие порты, HTTPS/сертификат, бэкапы, OOM; порогов, симптомов и
fingerprint-ов нет, в решениях watcher он не участвует и запускается вручную из админки
(`POST /api/admin/metrics/collect`). Watcher отдаёт `Snapshot` без
ожидания LLM-сессии (интервалы, `cooldown_until`, `conversation_id`, последний вердикт и счётчики
тиков/проверок/задач/ok-вердиктов/ошибок/заметок/компактаций), поддерживает `SetPaused`
(пауза пропускает тик без LLM, команд и изменения состояния), `SetInterval`, `ResetCooldown` и
`RunNow`.
- Пути по умолчанию: журнал, состояние, сокет и файл правил вычисляются от `state_dir`.
- Пример конфига в репозитории — `config.example.json` в корне; в образ он кладётся как
  `/etc/agent/config.json`.

Настройки, значения которых обкатываются на стендах и уточняются по итогам испытаний (меняются
только ключом конфига, без правок кода): `plan_pool_reset_on_new_plan` (по умолчанию `false`;
режим `true` тоже регламентирован — очистка пула при одобрении нового плана — и проверяется
сценариями), `plan_add_batch_max`, `plan_add_calls_max`, `plan_action_repeat_max`,
`plan_max_actions`, `tool_parallelism` (по умолчанию `6`), `tool_rate_per_second`,
`tool_rate_burst`, `extra_turns`.

При нечитаемом или неразобранном реестре, нечитаемом или неразобранном JSON-конфиге, неизвестном
поле конфига, отсутствующей обязательной переменной окружения, неизвестных `model`/`pool`, битом
файле правил сервис не стартует и называет путь, поле или переменную. Ключи и типы разбирает
`internal/config` (только stdlib); сверку `model`/`pool` с загруженным реестром выполняет
`internal/llm` после `LoadRegistry` до сборки `Dependencies` — `config` не импортирует `agentygo`.

Константы кода (не конфиг):

- `UserID` сессий ядра — `"duty"`; `FrontID` — `"agent"`, регистрируется один раз на процесс через
  `service.RegisterFront("agent")`.
- `WrapUpPrompt` — текст шаблона `wrap_up.tmpl` из `internal/prompts`.
- `timeout_millis` провайдерных тулов: константа объявления тула `> 0` у `bash`, `run_script`,
  `remember`, `read_ops_session`, `submit_verdict` и watcher-тулов `note_list`/`note_read`/`note_write` (ops/verify/watcher). `TimeoutMillis == 0` валит старт сессии ядра, `< 0` значит «без ограничения», поэтому
  правило `> 0`. У control-тулов (`start_plan`, `add_actions`, `finish_plan`, `execute_plan_action`,
  `ask_user`) таймаут не объявляется: свой таймаут исполнения действия проверяет код.
- `agent.Dependencies.Guard` — `agent.NilGuard{}`.
- Опции сессии: `DisableAskUser` для ops равен `disable_ask_user` (дефолт `false`), для verify и
  watcher — всегда `true`; сессия watcher эфемерная (`Ephemeral: true`) при
  `watcher_keep_conversation: false`, иначе ведёт диалог с сохранённым `conversation_id`; сессия
  сжатия идёт в том же диалоге с тулами только заметок; снимок опций — в `SessionState.Options`.
- `internal/prompts` (`*.tmpl`, `embed`) — обязательное место для текстов, которые задают
  поведение модели и правятся при обкатке до релиза: системные промпты `ops`, `verify` и
  `watcher`, сообщение тика и сжатия watcher, индекс заметок, текст
  `WrapUpPrompt`, текст перезапуска verify, описания всех тулов, маркер недоверенного содержимого
  `<untrusted-data>`. Литерал такого текста в коде — ошибка (проверяется тестом).
  Короткие утилитарные тексты — однострочные отказы и ошибки тула, возвращаемые модели, и строки
  `message` для человека — допустимо держать литералами в коде, если текст занимает одну строку,
  короче 150 символов, не пересказывает инварианты из системного промпта и не является спорным
  (тот, что вероятно будет меняться при тестировании, остаётся в `*.tmpl` даже коротким).
  Машинные префиксы отказов (`plan_not_approved:`, `plan_stale:`, `unknown_action:`,
  `action_exhausted:`, `draft_open:`, `no_open_draft:`, `draft_empty:`, `schema_error:`,
  `script_action_required:`, `add_limit:`, `plan_limit:`, `precondition_failed:`,
  `forbidden_action:`, `plans_limit:`; `Failed: plans_limit` — в `message` задачи) входят в
  контракт и обязаны сохраняться в литерале;
  тест проверяет префиксы и отсутствие кириллицы.

## Реестр моделей ядра

Файл `model_registry` (по умолчанию `/etc/agent/models.json`), разбирается `llm.LoadRegistry`
строго: `DisallowUnknownFields`, неизвестное поле — ошибка загрузки с путём и причиной (в том числе
устаревшее поле `pool` у провайдера).

- Секции: `models` (`id`, `provider`, `capabilities`, `pricing`), `providers` (паттерны ошибок,
  локдауны, `retries`, `timeout_ms`; поля `pool` нет) и `pools` — именованные упорядоченные цепочки
  провайдеров: `{"pools":{"smart":["openai","deepseek"]}}`.
- Каждый провайдер входит хотя бы в один пул. Пустой пул, неизвестный провайдер и повтор в цепочке
  отклоняют загрузку реестра. Неявного перехода между пулами нет: запасные провайдеры перечисляются
  в цепочке.
- Сборка: `llm.LoadRegistry(model_registry)` и
  `llm.NewRouter(registry, clients, usageSink, meter, logger)`; клиенты — `llm/openai.NewClient` с
  `DEEPSEEK_BASE_URL` и `DEEPSEEK_API_KEY`.
- Стоимость считает роутер по `pricing` реестра: `llm/openai` заполняет только токены
  (`InputTokens`, `OutputTokens`, `ReasoningTokens`, `CacheReadTokens`, `CacheWriteTokens`). Без
  реестра или цен `CostUSD` нулевой и денежный потолок не работает. Валюта задаётся в реестре
  верхним полем `currency` (ISO 4217, по умолчанию `USD`; для Polza — `RUB`) и относится ко всем
  ценам `pricing` за миллион токенов (включая `reasoning_per_million`); пересчёта курсов в коде
  нет. Ядро `agentygo` с `v0.1.11` переносит `currency` реестра в `Usage.Currency` и
  `SessionResult.Currency`; приложение хранит и показывает `cost` и `currency` из результата ядра.
- Проверка конфигурации: `model` ∈ `Registry.Models`, `pool` ∈ `Registry.Pools` на старте,
  ошибка называет переменную. Имя пула ядро сверяет только на первом обращении к модели
  (`llm.ProviderChain`, `unknown provider pool`).
- JSON-конфиг и реестр моделей по умолчанию (`./config.example.json` и `./models.json`)
  монтируются compose read-only в `/etc/agent/config.json` и `/etc/agent/models.json`; пути на
  хосте переопределяются `AGENT_CONFIG_HOST`/`MODELS_REGISTRY_HOST`, поэтому смену провайдера,
  модели и тарифа можно применить пересозданием контейнера без пересборки образа.
- Необязательный `DEEPSEEK_MODEL` переопределяет `model` после загрузки конфига; `LoadRegistryForModel`
  сначала строго читает реестр, а при отсутствии модели добавляет её в `models`, провайдера и
  пул (провайдер `deepseek`/первый из пула, пул из конфига, `streaming`/`tool_calling`, нулевые
  цены) и повторно валидирует через ядро. Структура `models`/`providers`/`pools` сохраняется.
- Поставляемый `models.json` по умолчанию содержит официальные модели DeepSeek
  (`deepseek-flash`) с провайдером `deepseek`, пулом `smart` и валютой `USD`;
  `config.example.json` выбирает `deepseek-flash`/`smart`. Один клиент `llm/openai`
  обслуживает все провайдеры реестра по общему `DEEPSEEK_BASE_URL` и `DEEPSEEK_API_KEY`, поэтому
  другой OpenAI-совместимый провайдер подключается правкой `models.json`/JSON-конфига или
  `DEEPSEEK_MODEL` без кода.

## Статус и CLI

Форма вывода одна: **JSON-массив объектов задачи** (`status <id>` — массив из одного элемента).
Поля в фиксированном порядке следования структуры, у необязательных `omitempty`; задачи отсортированы
по числовому `id`; `id` — десятичная строка (`"7"`); карт и изменчивого времени в выводе нет
(`updated_at` живёт в вебе и `GET /tasks/{id}`, в `status` не выводится).

```go
type StatusView struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Message     string `json:"message"`
	PlanID      string `json:"plan_id,omitempty"`
	PlanHash    string `json:"plan_hash,omitempty"`
	Risk        string `json:"risk,omitempty"`
	VerifyRound int    `json:"verify_round,omitempty"` // номер последнего раунда проверки
}

type TaskView struct {
	ID             string     `json:"id"`
	Text           string     `json:"text,omitempty"`        // исходная просьба из ask
	State          string     `json:"state"`
	Message        string     `json:"message"`
	Failed         string     `json:"failed,omitempty"`      // код причины failed
	FailedFrom     string     `json:"failed_from,omitempty"` // состояние перед failed
	UpdatedAt      time.Time  `json:"updated_at"` // RFC3339 UTC, только веб и GET /tasks/{id}
	Plan           *Plan      `json:"plan,omitempty"`
	Decision       *Decision  `json:"decision,omitempty"`
	Verdict        *Verdict   `json:"verdict,omitempty"`
	VerdictHistory []Verdict  `json:"verdict_history,omitempty"`
	VerifyRound    int        `json:"verify_round,omitempty"`
	AwaitText      string     `json:"await_text,omitempty"`
	PlansCount     int        `json:"plans_count"`
	Usage          *Usage     `json:"usage,omitempty"`
}

type Usage struct {
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	ReasoningTokens  int64   `json:"reasoning_tokens,omitempty"`
	CacheReadTokens  int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64   `json:"cache_write_tokens,omitempty"`
	Cost             float64 `json:"cost"`
	Currency         string  `json:"currency,omitempty"`
	Turns            int     `json:"turns"`
	ToolCalls        int     `json:"tool_calls"`
}

type Verdict struct {
	Round   int     `json:"round"`
	OK      bool    `json:"ok"`
	Checks  []Check `json:"checks"`
	Remarks string  `json:"remarks"`
}

type Check struct {
	Name     string `json:"name"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Pass     bool   `json:"pass"`
}
```

Поля `status` — это `StatusView` (без `updated_at`); `status <id>` — массив из одного элемента.
`TaskView` — проекция для веба и `GET /tasks/{id}`; журнал пишет `Event`, а не `TaskView`.
`text` — исходная просьба из `ask`; `failed`/`failed_from` — код причины и состояние перед
`failed` (пусты для остальных состояний). `usage` — накопленный по всем сессиям задачи расход
модели; хранится в файле задачи и обновляется после завершения каждой сессии; `cost` измеряется
в валюте `currency` из `usage` (валюта реестра моделей через ядро). `decision` показывает записанное решение человека
(approve/reject, заметка, план и хэш), `await_text` — текст вопроса в `awaiting_reply`. `verdict_history` — вердикты всех состоявшихся
раундов в порядке раундов (последний дублируется в `verdict`); `verify_round` остаётся номером
последнего раунда. Конфигурационный ключ `verify_rounds` (лимит) и поле вывода `verify_round` —
разные имена.

Команды CLI (режимы бинарника `agent`): `serve` (демон, команда по умолчанию в образе),
`--sandbox-child` (служебный launcher песочницы), `ask <text>`, `status [<id>]`, `approve <id> [--delete-db-backup-after-verify] ["<note>"]`,
`reject <id> "<reason>"`, `reply <id> "<text>"`, `watch <id>`. В контейнере основной формат —
буквальный вызов из `ТЗ.md`: `docker compose exec agent ask "..."` (а также `status`, `approve`,
`reject`, `reply`, `watch`); в образе для этих имён есть симлинки на `/usr/local/bin/agent`.
Форма `agent <mode>` (и `docker compose exec agent agent <mode>`) остаётся совместимой; глобальный
`--config` указывается до режима в форме `agent --config <path> <mode>`, прямой вызов использует
`AGENT_CONFIG`.

| Ситуация | Что делает CLI |
|---|---|
| демон работает | запрос к сокету, код 0 при принятом решении |
| сокет не существует | код ≠ 0, сообщение «task service unavailable at <path>; is the agent daemon running?», задача не создаётся |
| сокет есть, но нет прав | код ≠ 0, сообщение с путём и причиной |
| служба отклонила решение | код ≠ 0, текст причины из `409` |
| `approve --no-db-backup` | неизвестный флаг: код ≠ 0 до обращения к службе; бэкап БД обязателен и не отключается |
| `approve --delete-db-backup-after-verify` | включает `delete_backup_after_verify: true`; дефолт `false`; флаг игнорируется для планов без `sql_exec` |
| `ask` | печатает только идентификатор и выходит сразу: задача уже создана и зафиксирована |
| `status [<id>]` | печатает JSON-массив (один элемент для `<id>`); неизвестный id — код ≠ 0 |
| `reject <id> ""` | код ≠ 0 до обращения к службе задач, план остаётся текущим |
| `watch <id>` | поток событий задачи до завершения или прерывания, только чтение |

HTTP/JSON API (один mux на unix-сокете и TCP):

```
POST   /tasks                  {"text": "..."}      -> {"id": "7"}
GET    /tasks                                       -> [{id, state, message, ...}, ...]
GET    /tasks/{id}                                  -> {id, state, message, ...}
POST   /tasks/{id}/approve     {"note": "...", "delete_backup_after_verify"?: bool} -> 200 | 400 | 409 с причиной
POST   /tasks/{id}/reject      {"reason": "..."}    -> 200 | 409
POST   /tasks/{id}/reply       {"text": "..."}      -> 200 | 409
GET    /tasks/{id}/events                           -> text/event-stream
GET    /tasks/{id}/events/history                   -> {"events":[{id,...},...]} история в памяти
GET    /                                          -> веб-интерфейс (только TCP-слушатель)
GET    /admin                                     -> техническая админ-страница (только TCP)
GET    /api/admin/state                           -> снимок состояния админки (JSON)
GET    /api/admin/chats/{id}                      -> история диалога агента (JSON)
GET    /api/admin/watcher/runs/{id}               -> полный прогон watcher (JSON)
POST   /api/admin/metrics/collect                 -> пассивный сбор простых метрик сервера (без модели и задачи)
POST   /api/admin/watcher/paused                  {"paused": bool} -> пауза/возобновление
POST   /api/admin/watcher/cooldown/reset          -> сброс cooldown
POST   /api/admin/watcher/interval                {"interval": "30s"} (пусто — дефолт конфига) -> {"ok": true}
POST   /api/admin/watcher/run                     -> {"ok": true, "created": bool, "task_id"?: "..."}
POST   /api/admin/notes/delete                    {"scope","host","name"} | {"key": "..."} -> {"ok": true} | 404
POST   /api/admin/gate/check                      {"command": "..."} -> {class, rule, cause}
POST   /api/admin/gate/reload                     -> {warnings, last_error}
```

## Тулы

Наборы закрыты: у ops — ровно десять имён: `bash`, `start_plan`, `add_actions`, `finish_plan`,
`ask_user`, `execute_plan_action`, `run_script`, `remember`, `db_connect`, `db_query` (при
`disable_ask_user: true` — девять, без `ask_user`); у verify — ровно пять: `bash` (только
чтение), `read_ops_session`, `run_script`, `submit_verdict`, `db_query` (только чтение); у
watcher — ровно пять: `bash` (только чтение), `note_list`, `note_read`, `note_write` и `submit_verdict`
(вердикт watcher, не control-тул); сессия сжатия watcher получает только `note_list`/`note_read`/`note_write`.
`db_connect` доступен только ops. Схема аргументов строгая (`jsonschema/v6`): лишнее поле —
ошибка валидации до исполнения.

Объявление в ядре: `start_plan`, `add_actions`, `finish_plan`, `ask_user`, `execute_plan_action` —
control-тулы (`core.ToolDef.Control: true`). `Control` — признак объявления (исполнение вне квот,
таймаута и гейта частоты, последовательно после провайдерных тулов), а не только парковка:
паркуют только `finish_plan` и встроенный `ask_user`. Ядро исполняет control-тулы последовательно в порядке
вызовов турна и после всех провайдерных тулов; паркует только один control-тул за турн, парковка
применяется после цикла. Поэтому `start_plan`/`add_actions`/`finish_plan` в одном турне идут в
порядке, написанном моделью, а несколько `execute_plan_action` в одном турне исполняются по одному
в порядке вызовов. Провайдерные тулы (`bash`, `run_script`, `remember`, `note_list`, `note_read`, `note_write`) объявляют
`timeout_millis > 0` и получают Loop-лимит частоты; они могут исполняться параллельно.
`Interaction.ID` тул не задаёт: ядро назначает его по id вызова тула.

```json
bash                  args {"command": string, "timeout_ms"?: int}
                      result {"exit_code": int, "stdout": string, "stderr": string,
                              "truncated": bool, "timed_out": bool, "source": string}
start_plan            args {"title"?: string}
                      result {"actions": int}
add_actions           args {"actions": [{"kind": "command", "command": {"argv": [...], "stdin": "..."},
                                          "reason"?: string, "repeat"?: int},
                                         {"kind": "file_write", "file": {"path": "/...", "content": "...", "sudo"?: true},
                                          "reason"?: string},
                                         {"kind": "sql_exec", "sql": {"database": "...", "sql": "...",
                                                                     "host"?: "...", "port"?: int},
                                          "reason"?: string}]}
                      result {"added": int, "actions": int, "limit": int, "add_calls_left": int}
finish_plan           args {"summary"?: string}
                      result (после решения человека) {"decision": "approve"|"reject",
                              "note": string, "plan_id": string, "plan_hash": string}
execute_plan_action   args {"plan_id": string, "index": int}
                      result {"plan_id": string, "index": int, "kind": string,
                              "action": {"command"?: {"argv": [...], "stdin": "..."},
                                         "file"?: {"path": string, "size": int, "sha256": string},
                                         "sql"?: {"database": string, "sql": string,
                                                  "host"?: string, "port"?: int},
                                         "reason"?: string, "repeat": int},
                              "exit_code": int, "rows_affected"?: int,
                              "sql"?: {"database": string, "sql": string, "rows_affected": int,
                                       "tables": [{"table": string, "rows_affected": int,
                                                   "pks": [object], "fingerprint": string,
                                                   "undo_log": string}]},
                              "stdout": string, "stderr": string,
                              "truncated": bool, "timed_out": bool, "duration_ms": int,
                              "executions_used": int, "executions_limit": int}
db_connect            args {"database"?: string, "host"?: string, "port"?: int}
                      result {"connected": bool, "database": string, "user"?: string,
                              "version"?: string, "databases"?: [string], "error"?: string}
db_query              args {"sql": string, "database"?: string, "host"?: string, "port"?: int}
                      result {"exit_code": int, "stdout": string, "stderr": string,
                              "truncated": bool, "timed_out": bool, "columns": [string],
                              "rows": [[string]], "row_count": int, "duration_ms": int}
run_script            args {"script": string, "stdin"?: string, "timeout_ms"?: int}
                      result {"exit_code": int, "stdout": string, "stderr": string, "truncated": bool}
remember              args {"note": string, "scope"?: "global"|"server"}; result {"stored": bool}
read_ops_session      args {"query"?: string, "offset"?: int, "limit"?: int}
                      result {"items": [{"kind": "message"|"tool_call"|"tool_result", "role": string,
                                              "text": string, "truncated": bool}],
                              "total_matches": int, "offset": int, "has_more": bool}
submit_verdict        args {"ok": bool, "checks": [{"name": string, "expected": string,
                                                    "actual": string, "pass": bool}],
                              "remarks": string,
                              "outcome"?: "passed"|"failed"|"unachievable"|"refused"}
                      result {"accepted": bool}
note_list             args {"scope"?: "server"|"global"}
                      result {"notes": [{"name": string, "scope": "server"|"global",
                                         "host"?: string, "description": string, "updated": RFC3339}]}
note_read             args {"name": string, "scope"?: "server"|"global"}
                      result {"name": string, "scope": "server"|"global", "host"?: string,
                              "description": string, "text": string, "updated": RFC3339}
note_write            args {"name": string, "description": string, "text": string,
                              "scope"?: "server"|"global"}
                      result {"stored": bool, "name": string, "scope": "server"|"global",
                              "host"?: string, "updated": RFC3339}
```

`submit_verdict` в watcher-сессии имеет другую схему (это не verify-вердикт):
`args {"ok": bool, "summary": string, "task"?: string}` → `result {"accepted": bool, "created": bool, "task_id"?: string}`.
При `ok: false` непустой `task` обязателен и передаётся в `TaskService.Create` (ровно один раз);
при `ok: true` `task` должен отсутствовать и задача не создаётся; `summary` непустой и короткий.
Тулы заметок watcher: `name` — slug `^[a-z0-9][a-z0-9._-]{0,63}$`, `description` — непустая строка
до 200 символов, `text` непустой и обрезается до `memory_note_max_bytes`; `scope` по умолчанию
`server` (`host` текущего сервера), явно `global` — без host. `note_write` пишет запись с
`source: "tool"`, `task: "0"` и полностью заменяет заметку с тем же `(scope, host, name)`
(append-only upsert); `note_read` без `scope` ищет сначала пул сервера, затем `global`, а при
промахе возвращает ошибку со списком доступных имён; `note_list` возвращает индекс (сервер, затем
`global`) не больше `memory_notes` записей. Схемы строгие (лишние поля отклоняются схемой);
мутирующих тулов и доступа к конфигу/правилам у watcher нет, вызовы тулов заметок пишутся в
`slog` и не меняют журнал задач.

Правила значений:

- `db_connect`: аргументы `database?`, `host?`, `port?`; параметры валидируются до psql (`schema_error:` при
  инъекции/недопустимом host/port/database/superuser); подключение идёт только через
  `sudo -n -u <db_superuser> psql -X -q -w -v ON_ERROR_STOP=1 --csv -d <db> [-h host] [-p port]` без
  пароля и DSN; probe проверяет `server_version_num >= 120000` (иначе `connected: false` с причиной
  про `psql --csv`), возвращает `connected`, `database`, `user`, `version`; без аргумента `database`
  используется `db_default_database` и дополнительно возвращается `databases` из `pg_database WHERE
  NOT datistemplate`. Неудачное подключение — `connected: false` с короткой причиной, а не отказ
  гейта; вызов журналируется `command` `db_connect <database>` с `actor: ops` и `exit_code` psql
  (включая неудачу); отказ валидации до psql записи не создаёт.
- `db_query`: один простой `SELECT` через `internal/db` guard: ровно один оператор, без CTE,
  подзапросов, set operations, окон, `LATERAL`, set-returning функций, `SELECT INTO`, locking;
  закрытые allowlist узлов/операторов/типов/функций; запрещены `pg_authid`, `pg_shadow`,
  `pg_user_mappings`, `pg_largeobject`, `pg_toast` (включая неквалифицированные имена), опасные
  функции (`pg_read_file`, `pg_ls_dir`, `lo_import`/`lo_export`, `dblink*`, `nextval`, `setval`,
  `set_config`, `pg_terminate_backend`, `pg_cancel_backend`, `pg_reload_conf`,
  `pg_rotate_logfile`, `pg_sleep`, `query_to_xml`, `COPY`, `DO`, `CALL`) и неизвестные узлы.
  Канонический SQL получается `Deparse` проверенного дерева и повторно разбирается; исполняется
  только канонический `SELECT * FROM (<canonical>) AS agent_query LIMIT <db_query_max_rows+1>` в
  `BEGIN READ ONLY` с `SET LOCAL statement_timeout`/`lock_timeout`/
  `idle_in_transaction_session_timeout` через `psql --csv` (PostgreSQL 12+) и разбор
  `encoding/csv` (`NULL` → пустая строка, дубли имён колонок сохраняются, неполная последняя
  CSV-строка при обрыве по `read_output_cap` отбрасывается, `truncated: true`); лишние строки
  сверх `db_query_max_rows` отбрасываются с `truncated: true`. Отказы guard возвращаются
  `sql_refused: <kind>: <detail>` до psql без записи `command`; ошибка psql/транспорта/таймаут —
  результат с `exit_code` (`124`/`255` для таймаута/транспорта). `output` журнала —
  `rows=<n> columns=<n> truncated=<bool>` без строк данных; полный вывод — в артефакте `0600`.
- `sql_exec`: аргументы `{"kind":"sql_exec","sql":{"database","sql","host"?,"port"?},"reason"?}`;
  `database` обязателен, эффективные `database`/`host`/`port` замораживаются в `SQLAction` уже в
  `add_actions` (дефолты конфига подставляются там же, затем хранятся явно); `repeat` только `1`
  (иное — `schema_error:` до любых чтений). Допустим один однотабличный `INSERT ... VALUES`
  (явный список колонок, константы/арифметика без функций), `UPDATE ... WHERE` или `DELETE ...
  WHERE`; системные схемы (`pg_catalog`, `information_schema`, `pg_toast`), алиасы, CTE,
  подзапросы, `FROM`/`USING`, `RETURNING`, `ON CONFLICT`, функции во всех write-выражениях,
  изменение PK в `UPDATE`, DDL, `TRUNCATE`, `COPY`, `SET`, `GRANT` отклоняются
  `schema_error: <kind>: <detail>`. `CheckWrite` возвращает канонический DML и метаданные
  `{Kind, Table, Schema, WhereSQL, Columns, Values}`; исполняется только депонированный SQL.
  `add_actions` проверяет guard, таблицу, PK, каскады/триггеры и лимиты (без count/examples), а
  `finish_plan` считает `SQLPreview`: по каждой таблице (целевой и cascade) `RowsAffected`,
  полные `PKs` в пределах `db_max_rows_per_action`, `Fingerprint = hex(sha256(json([отсортированные
  канонические JSON-объекты PK])))` (для `INSERT` пусто), `Examples` до
  `db_preview_examples_max`, `PrimaryKey`, пути `UndoLog`/`UndoPending`, `Preview.Backup` и
  `Preview.Rollback`, а также снимок `Before` `{rows, sha256?, complete}`: `count(*)` таблицы и
  sha256 канонического JSON-массива строк (значения приведены к строкам, строки упорядочены по PK);
  при `rows > db_snapshot_max_rows` снимок `complete: false` без `sha256`. `DELETE` рекурсивно включает таблицы ссылающихся FK с `confdeltype='c'`
  (`ON DELETE CASCADE`) с видом `cascade`; `SET NULL`/`SET DEFAULT`, `UPDATE`-каскады и
  пользовательские триггеры (`NOT tgisinternal`) отклоняются `schema_error: cascade/trigger is not
  supported`. Ошибка preview — `precondition_failed:`/`schema_error:`. Исполнение — в одной
  интерактивной `psql`-сессии через `target.Streamer`: `BEGIN; SET LOCAL ...;`, блокировка
  before-image/PK целевой и cascade-таблиц `FOR UPDATE`, сверка количества строк и `Fingerprint`
  с одобренными; расхождение → `ROLLBACK` и `plan_stale:` без DML и без инкремента
  `executions_used`; в той же транзакции до и после DML снимаются снимки `Before`/`After` таблиц
  (те же `{rows, sha256?, complete}` с лимитом `db_snapshot_max_rows`) и попадают в
  `ExecutionSQLFact.Tables` для verify; DML с код-генерируемым `RETURNING` PK/строк, undo-JSONL (`action`, `kind`,
  `table`, `pk`, `before`/`inserted`, `database`) пишется в `<undo>.pending` (`0600`) до `COMMIT`,
  после успеха атомарно переименовывается в `undo-<index>.jsonl`, при `ROLLBACK`/ошибке удаляется;
  падение между `COMMIT` и rename оставляет `.pending` свидетельством для восстановления. Перед
  первым `sql_exec` плана всегда создаётся `pg_dump -Fc -Z1 --no-owner
  --no-privileges --lock-wait-timeout=<db_dump_lock_timeout>` в
  `<state>/backups/<task>/db/<plan_id>/<sanitized-db>/<hostport>.dump` (`0700`/`0600`, `sha256`/
  размер, `<...>.dump.meta.json` с `{sha256,size,database,host,port,verified}`), один дамп на
  `(task, plan, database, host, port)` с переиспользованием по совпадению meta/файла; проверка
  восстановления — `createdb --template=template0 <tempdb>` + `pg_restore --no-owner
  --no-privileges --exit-on-error --dbname <tempdb>` с дампом на stdin + `dropdb --if-exists` в
  defer; ошибка дампа/проверки останавливает действие `precondition_failed:`. Отключить бэкап
  нельзя: `create_backup` отклоняется API (400), отсутствует в CLI/вебе, старые решения с
  `create_backup=false` игнорируются; после
  `verify passed` при `delete_backup_after_verify=true` дамп/meta/undo-логи плана удаляются до
  очистки плана/пула, журнал пишет `command` с `actor: system` `backup delete <path>` (`exit_code`
  `0`/`1`), ошибка удаления не отменяет `done`; при `failed`/`unachievable`/`refused` файлы
  остаются. Восстановление дампа/undo — вручную оператором или новым одобренным планом; агент
  state volume не читает.

- `bash`: `source` — сама исполненная команда; без `timeout_ms` действует `command_timeout`,
  значение выше `command_timeout_max` — ошибка вызова; по истечении процесс убивается,
  `timed_out: true`, возврат уже полученного вывода; класс `mutate` — отказ
  `command requires a plan: <rule>: <cause>`, класс `forbidden` — отказ
  `command is forbidden by rule <rule>: <cause>` (при пустой причине суффикс опускается). Причина —
  однострочная, не длиннее 120 рун, из `Result.Cause`; команда при отказе не исполняется и
  запись `command` о ней не пишется (служебные preflight-чтения путей записываются как `command` с
  actor сессии и `exit_code`, с пометкой `preflight: true` у служебных чтений read-guard,
  предусловий и планировщика); те же правило и причина идут в `slog` (`rule`, `cause`) и заметку
  памяти `source: code`. Verify-тул `bash` и мост `target_read` (ops и verify) возвращают тот же
  формат. Чтение чувствительного файла по `sensitive_reads` даёт тот же отказ: режим `plan` —
  `command requires a plan: <rule>: <path>`, режим `forbid` — `command is forbidden by rule
  <rule>: <path>`; исходная команда не исполняется и в журнал не пишется. Вывод ограничен
  `read_output_cap`.
- `start_plan`: открывает черновик плана задачи; необязательный `title` — имя плана (обрезается
  кодом до 200 символов). Повторный вызов при открытом черновике — ошибка `draft_open:`.
- `add_actions`: дописывает пачку действий в открытый черновик атомарно; `index` назначает код в
  порядке добавления (1-based). Каждое `command` проверяется гейтом: `forbidden` отклоняет всю
  пачку ошибкой `forbidden_action: <subject> denied by rule <rule>: <cause>` (причина — конкретный
  вложенный атом), `read`-действия не запрещаются; план с ними всё равно требует одобрения.
  `reason` — зачем действие (необязательное, обрезается до 500 символов). `repeat` — сколько раз
  действие разрешено исполнить, по умолчанию 1, от 1 до `plan_action_repeat_max`; у `file_write`
  `repeat` не принимается, а у пишущей `command` (есть цели записи/предусловия записи) `repeat > 1`
  отклоняется ошибкой `script_action_required:` до одобрения. `kind: "script"` отклоняется
  схемой/планировщиком с `schema_error: script actions are disabled; use command, file_write or
  sql_exec`; сохранённые legacy-действия `script` не исполняются (`script_disabled:`).
  `file_write` с необязательным `sudo: true` читает оригинал, проверяет предусловия и пишет файл
  от `root` через `sudo -n`; запрещённые и `forbid`-пути отклоняются до чтения в обоих режимах,
  без `sudo` поведение и ошибки для недоступных `ops` путей прежние. `file_write` с содержимым,
  начинающимся с `#!` (с точностью до ведущих пробелов/BOM), или с NUL, `command` с NUL в
  `argv`/`stdin`, `command` с `argv[0]` из `shell_names`
  без `/` (`let`, `declare`, `typeset`, `printf`, `command`, `exec`, `builtin`, `time` и др.),
  оболочкой/интерпретатором (`bash`/`sh`/`python3`/`awk` и аналогичные из политики),
  загрузчиком (`ld.so`/`ld-linux*`) или непрозрачным писателем/формой (`sed e`/`w`/`-f`,
  `patch` без `-o`, `tar` с записью/распаковкой, `unzip`, `xargs`, `find -exec/-delete/-fprint*`,
  `curl`/`wget` с файловыми флагами, неизвестный флаг пишущей команды, `..`/glob в пути записи,
  `env -S`, `env -u PATH`, `PATH=...`, `sudo -i/-s/-e/-R`, `busybox`, динамический `-S`)
  отклоняются ошибкой `script_action_required:` или `schema_error:` (NUL) до любых чтений,
  кроме допустимого `pwd` для относительных путей. `finish_plan` повторяет все проверки с
  переданными `Task.WrittenPaths`.
  Пути записи всех `file_write` и всех пишущих `command` черновика и новой пачки (а также
  `Task.WrittenPaths`) собираются в известные пути **до** проверки любого действия: цели и
  кандидаты `cp`/`mv`/`install`/`ln` (`-t`, `-T`, `--parents`, `dest/base(src)`), источник `mv`,
  ссылка `ln`, операнды `rm`/`chmod`/`chown`/`chgrp`, файлы `sed -i`, `dd of=`, `sort -o`,
  `patch -o`/`-r`, `tee`, `truncate`, `shred`, `touch`, `mkdir`, `unlink`, а также `time -o`.
  Каждый исполняемый слот цепочки обёрток (внешние обёртки и эффективная команда) резолвится
  на target в точном контексте (`PATH` ops, `sudo`/`sudo -u` secure_path, `env -i`/`command -p`
  default PATH из `resolve.default_path`, `sudo -D`/`env -C` cwd через `pwd`): планировщик
  читает `sh -c` поиск по PATH, `readlink -f -- путь`, `stat -c '%F %a %d %i' -- путь`,
  `head -c 4 -- путь`, `sha256sum -- путь` (журнал `command`, `actor: ops`), требует
  регулярный ELF с exec-битом, раскрывает симлинки и заменяет слоты абсолютными путями в
  `Preview.ResolvedArgv`. Путь бинарника сравнивается с известными путями (raw, абсолютный,
  realpath/симлинк, inode и basename для имени без `/`); совпадение, отсутствие файла,
  не-ELF, каталог, отсутствие exec-бита, неоднозначный PATH и неразобранная обёртка дают
  `script_action_required:`. Запись `command` в `writes.exec_dirs` (системные PATH-каталоги),
  `stdin` пишущей команды с `#!` и `chmod +x` на известном пути также дают
  `script_action_required:`. Невыполненное предусловие `writable` даёт `precondition_failed:`
  до парковки. Ссылки `ln` и link-формы `cp` (`-s`/`-l`) дополнительно проверяют исходные
  операнды: защищённый путь (`ClassifyFileWritePath`) и правило `sensitive_reads` с режимом
  `forbid` дают `forbidden_action:`, путь из `writes.exec_dirs`, известный путь черновика или
  `Task.WrittenPaths` либо план-правило `sensitive_reads` — `script_action_required:`.
  Повторная запись/изменение прав пути, уже затронутого предыдущим действием того же плана
  (кроме `move-src`/`remove`), запись внутрь пути ссылки, созданной предыдущим действием, и
  существующая цель с `nlink > 1` для `command` дают `script_action_required:`, для
  `file_write` — `precondition_failed:`. Цепочки сравниваются по canonical-путям (с учётом
  эффективного `sudo`-пользователя действия; ошибка `readlink -f` — fail-closed отказ), поэтому
  запись в `/tmp/real` и последующая запись через существующий `/tmp/link -> /tmp/real` тоже
  отклоняется. `analysis.SensitiveReads` собирает чувствительные пути из всех статических
  операндов эффективной команды (включая источники `cp`/`mv`/`install` и не-read команды вроде
  `base64`/`xxd`/`systemd-analyze cat-config`), с резолвом относительно cwd обёртки/`pwd`;
  правило `forbid` для любого из них даёт `forbidden_action:` в `add_actions` и `finish_plan`,
  правило `plan` — `secret_read`/`high`/`Preview.SensitiveReads`. Динамический чувствительный
  операнд (glob/brace/tilde/подстановка или неразобранное значение флага) в плане даёт
  `script_action_required:` с причиной `sensitive-read-dynamic`, а не принимается молча.
  Относительный путь чтения с `..` при неизвестном cwd также даёт `sensitive-read-dynamic`
  (нельзя проверить, куда он ведёт); в плане cwd резолвится через `pwd`, а read-only
  инструменты такой путь не исполняют. `file_write` проверяется по `sensitive_reads` для
  исходного и canonical-пути до чтения содержимого: `forbid` даёт `forbidden_action:` в
  `add_actions`/`finish_plan`, `plan` — `secret_read`, риск `high`, `Preview.SensitiveReads` и
  предупреждение в карточке; старый контент не попадает в diff предпросмотра и в журнал
  (чтение для plan/preconditions пишется без stdout/stderr), но сохраняется в бэкапе для
  отката.
  Лимиты: размер пачки `plan_add_batch_max`, общее число действий `plan_max_actions`,
  число вызовов на черновик `plan_add_calls_max`. При превышении пачка отклоняется целиком,
  черновик сохраняется, ошибка называет текущее число и лимит (`add_limit:`/`plan_limit:`), а
  модель видит лимиты в описании тула и в результате успешного `add_actions` (`add_calls_left: -1`
  при `plan_add_calls_max: -1`).
- `finish_plan`: закрывает черновик — требует непустой черновик; прогоняет проверку схемы и
  гейта, считает предпросмотр, риск, `plan_id`, `plan_hash`, сохраняет план, очищает черновик и
  паркует сессию через `tools.Park` с видом `approval` и планом в полезной нагрузке. `summary`
  (или `title` черновика) обрезается до 2000 рун по границе слова с `…` (`title` черновика —
  до 200). Отказ планировщика — ошибка
  `forbidden_action: <subject> denied by rule <rule>: <cause>` (или иная ошибка схемы/лимита),
  черновик остаётся открытым, парковки нет, счётчик планов не двигается; `read`-действия плана не
  запрещаются. `finish_plan` повторяет проверку `sensitive_reads` (действие с `forbid` отклоняется
  `forbidden_action:`) и проверки целостности целей записи/ссылок с `Task.WrittenPaths`. После возобновления результат
  вызова несёт решение человека `{decision, note, plan_id, plan_hash}`. Неоткрытый черновик —
  ошибка `no_open_draft:`; пустой — `draft_empty:`. Если счётчик планов задачи уже равен
  `plans_per_task`, `finish_plan` не паркует, а задача переходит в `failed` с `Failed: plans_limit`;
  отказ планировщика — другое: черновик остаётся открытым, счётчик не двигается. После
  запаркованного `finish_plan` любой следующий control-вызов турна ядро отклоняет ошибкой
  `AskUserSinglePending`.
- `execute_plan_action`: один вызов — одно действие одобренного плана (`plan_id`, `index`).
  Код проверяет: план у задачи есть, решение `approve` записано, `plan_hash` совпал, действие есть
  в пуле одобренных действий, его счётчик исполнений меньше `repeat`, предусловие всё ещё
  выполнено; для `command` и `file_write` до исполнения перепроверяются `write_path` и
  `write_identity`. Расхождение этих предусловий даёт `plan_stale:` без записи, без инкремента
  счётчика и без добавления `Task.WrittenPaths`. Отказы — короткие тексты с машинными префиксами:
  `plan_not_approved:`, `plan_stale:`, `unknown_action:`, `action_exhausted:`. Исполняется только
  замороженное действие из хранилища, с таймаутом `command_timeout_max`; перед исполнением берётся
  замок окна изменения (если ещё не взят) и держится до конца проверки. Результат возвращает модели
  эхо действия (`command` с `argv`/`stdin` или `file` с `path`/`size`/`sha256`, `reason`,
  `repeat`), код возврата, оба потока в пределах `read_output_cap`, признаки обрезки и таймаута,
  длительность и счётчики `executions_used`/`executions_limit` — чтобы модель видела, что именно
  исполнилось, даже если её контекст сдвинулся. Содержимое `file_write` в эхо не возвращается:
  только `path`/`size`/`sha256` (контент модель уже передала в `add_actions`). Сохранённое
  legacy-действие `script` не исполняется: вызов возвращает `script_disabled:` без запуска
  интерпретатора, без журнала и без инкремента счётчика. Каждое исполнение пишется в журнал
  `command` с `exit_code`; `file_write` — `content: "file_write <path>"`, `output` с `size`,
  `sha256_before`, `sha256_after`, `diff_sha256`, приватный diff-артефакт в `output_file`.
  Предусловие `content_sha256` проверяется через `sha256sum -- <path>`; вывод старого
  содержимого чувствительного `file_write` в журнал и его артефакты не пишется.
  Для `command` исполняется `Preview.ResolvedArgv` (при отсутствии `ResolvedArgv` у старого
  плана — `plan_stale:` без запуска); исходный `Action.Command.Argv` остаётся в плане,
  `plan_hash`, эхе и журнале. Транспортно завершённое исполнение (включая ненулевой код и
  таймаут) дописывает все `Preview.WritePaths` в `Task.WrittenPaths` (`written_paths`,
  omitempty) той же записью состояния, что и факт исполнения; транспортная ошибка пути не
  добавляет. Успешно исполненный `file_write` дописывает разрешённый путь как раньше.
- `ask_user` — встроенный тул ядра, ответ по правилу одного исхода `core.Reply` (ниже).
- `run_script`: лимит строк `script_max_lines`, лимит вывода `script_output_cap`; stateless
  (временный каталог удаляется); мост `target_read` внутри скрипта проверяет `sensitive_reads`
  тем же гейтом и не возвращает содержимое при отказе.
- `read_ops_session`: `limit` по умолчанию 50, максимум 200, больше — ошибка вызова; текст одной
  записи обрезается до 4096 байт с `truncated: true`; читает через хранилище ядра
  (`store.SessionStore.LoadHistory` по `ConversationID` ops-сессии).
- `submit_verdict`: `name` — свободный непустой текст ≤ 64 символов; `checks` может быть пустым;
  `ok: true` требует, чтобы все переданные `checks` имели `pass: true`; при `ok: false` нужен
  хотя бы один проваленный check либо непустые `remarks`; один вызов на сессию, повторный
  отклоняется. Необязательный `outcome` (`passed`, `failed`, `unachievable`, `refused`): пустое
  значение выводится из `ok` (`passed`/`failed`) и сохраняется в вердикте; `passed` требует
  `ok: true`, `failed` — `ok: false`, `unachievable`/`refused` — `ok: false` и непустые
  `remarks`. Противоречивые `ok`/`checks`/`outcome` и неизвестное значение отклоняются без
  сохранения вердикта (та же проверка выполняется при `ApplyVerdict`), повторный валидный вызов
  в этой же сессии остаётся возможным.
- Результат `bash` и моста `target_read` несёт машинные поля `source` (сама команда) и
  `truncated`; `run_script` и `execute_plan_action` несут `truncated` и свои поля (эхо действия,
  вывод, счётчики). Длинные тексты для модели — шаблоны `internal/prompts/*.tmpl`, короткие
  однострочные отказы — литералы в коде (см. «Константы кода»).

Ответ на вопрос (`ask_user`) — правило одного исхода `core.Reply`:

- единственный вопрос свободного текста без выбора: приложение шлёт `core.Reply{Text: "<текст>"}`,
  ядро само подставляет `QuestionID`;
- вопрос с выбором или несколько вопросов: первый `Reply{Text}` отклоняется `ErrInvalidReply` без
  изменения состояния; приложение читает `SessionState.PendingInput` через `agent.State` и повторяет
  `core.Reply{Answers: []core.Answer{{QuestionID: <id вопроса>, Text: "<текст>"}}}` — по одному ответу
  на каждый вопрос из `PendingInput.FreeText`/`Choices` с тем же текстом;
- `QuestionID` — id вопроса из `PendingInput.FreeText`/`Choices`, не `PendingInput.ID` (id интеракции);
- отказ — только `Declined: true` (с необязательным `Text`, который дописывается сообщением
  пользователя); контрактный CLI команды отказа не имеет;
- отклонён и повтор — человек получает ошибку, сессия остаётся запаркованной;
- решение по плану — `core.Reply.Payload` `{"decision","note","plan_id","plan_hash"}` (ядро payload не
  проверяет; проверка плана и хэша — в приложении до отправки).

## План и предпросмотр

```go
type Plan struct {
	ID       string        `json:"id"`        // "<task>-<n>", n — 1-based счётчик принятых планов
	Task     domain.TaskID `json:"task"`
	Summary  string        `json:"summary"`   // из модели (finish_plan.summary или title черновика), обрезана кодом до 2000 рун
	Risk     Risk          `json:"risk"`      // считается кодом, модель его не передаёт
	Actions  []Action      `json:"actions"`
	PlanHash string        `json:"plan_hash"` // hex(sha256(json.Marshal(actions)))
}

type Action struct {
	Index   int            `json:"index"`             // 1-based внутри плана
	Kind    string         `json:"kind"`              // command | file_write | script | sql_exec
	Command *CommandAction `json:"command,omitempty"` // {argv, stdin?}
	File    *FileAction    `json:"file,omitempty"`    // {path, content, sudo?}
	Script  *ScriptAction  `json:"script,omitempty"`  // {interpreter, content}
	SQL     *SQLAction     `json:"sql,omitempty"`     // {database, sql, host?, port?}
	Reason  string         `json:"reason,omitempty"`  // зачем действие, из add_actions; входит в хэш
	Repeat  int            `json:"repeat"`            // сколько раз разрешено исполнить, 1..plan_action_repeat_max; входит в хэш
	Preview Preview        `json:"preview,omitempty"` // считается кодом, не моделью; в хэш не входит
}

type FileAction struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Sudo    bool   `json:"sudo,omitempty"` // true — чтение/запись от root через sudo -n
}

type ScriptAction struct {
	Interpreter string `json:"interpreter"` // bash | python3
	Content     string `json:"content"`
}

type SQLAction struct {
	Database string `json:"database"`
	SQL      string `json:"sql"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
}

type SQLTablePreview struct {
	Table        string           `json:"table"` // schema.table
	Kind         string           `json:"kind"`  // target | cascade
	PrimaryKey   []string         `json:"primary_key"`
	RowsAffected int64            `json:"rows_affected"`
	PKs          []map[string]any `json:"pks"`
	Fingerprint  string           `json:"fingerprint"`
	Examples     []map[string]any `json:"examples"`
}

type SQLPreview struct {
	Database     string            `json:"database"`
	Statement    string            `json:"statement"` // insert | update | delete
	Tables       []SQLTablePreview `json:"tables"`
	RowsAffected int64             `json:"rows_affected"`
	UndoLog      string            `json:"undo_log"`
	UndoPending  string            `json:"undo_pending"`
}

type BackupPreview struct {
	Target       string `json:"target"`
	Backup       string `json:"backup"`
	SizeBefore   int    `json:"size_before"`
	SHA256Before string `json:"sha256_before"`
}

type Preview struct {
	Diff                string          `json:"diff"`                    // unified diff a/ b/, 3 строки контекста
	NewFile             bool            `json:"new_file"`
	SizeBefore          int             `json:"size_before"`
	SHA256Before        string          `json:"sha256_before"`
	Backup              string          `json:"backup"`
	Backups             []BackupPreview `json:"backups,omitempty"`       // бэкапы существующих целей файловых command
	Rollback            string          `json:"rollback"`
	RiskTags            []string        `json:"risk_tags"`
	Preconditions       []Precondition  `json:"preconditions"`
	ModelClaimsMismatch []string        `json:"model_claims_mismatch"`
	ResolvedArgv        []string        `json:"resolved_argv,omitempty"`   // копия argv с абсолютными путями исполняемых слотов; в plan_hash не входит
	WritePaths          []string        `json:"write_paths,omitempty"`     // вычисленные цели записи; в plan_hash не входит
	SensitiveReads      []string        `json:"sensitive_reads,omitempty"` // пути чувствительных чтений; содержимое не читается и в plan_hash не входит
}

type Precondition struct {
	Kind     string `json:"kind"`           // unit | dir | file | content_sha256 | executable | binary_path | binary_sha256 | binary_inode | binary_mode | writable | write_path | write_identity
	Target   string `json:"target"`
	Expected string `json:"expected"`
	OK       bool   `json:"ok"`
	User     string `json:"user,omitempty"` // эффективный пользователь; пусто — текущий SSH-пользователь (ops)
}
```

Правила:

- **Черновик.** Модель собирает план тулами `start_plan` → `add_actions` (можно несколько раз,
  между ними — чтения `bash`) → `finish_plan`. Черновик — поле задачи в `<state volume>`, один
  открытый черновик на задачу; он переживает рестарт (продолжение — по файлу задачи, без
  реконструкции по истории диалога) и очищается успешным `finish_plan` или завершением задачи.
  Порядок действий — порядок добавления; `index` назначает код. `finish_plan` — единственная
  парковка в `awaiting_approval`; `start_plan`/`add_actions` не паркуют и счётчик планов не
  двигают.
- `plan_id` = `"<task>-<n>"`, `n` — 1-based счётчик **принятых** планов задачи: план, отвергнутый
  планировщиком, счётчик не двигает; отклонённый человеком план — двигает.
- `plan_hash` = `hex(sha256(json.Marshal(actions)))`: действия маршалятся полями структуры в их
  порядке (`index`, `kind`, `command`, `file`, `script`, `sql`, `reason`, `repeat`), пустые
  необязательные поля (`command`, `file`, `script`, `sql`, `stdin`, `sudo`, `host`, `port`, `reason`)
  опущены; `summary` и `preview` (включая `preview.sql`, `before`/`after`, `backup`, `backups`, `undo_log`, `rollback`) в хэш не
  входят (`preview` с тегом `omitempty` обнуляется перед маршалингом). `FileAction` маршалится
  полями `path`, `content`, `sudo` (false опускается); старые планы без `sudo` читаются как
  `false` и сохраняют `plan_hash`. `SQLAction` маршалится полями `database`, `sql`, `host`, `port`;
  `repeat` у `sql_exec` всегда `1`. Имя
  ключа — `plan_hash` везде: в плане, решении, `TaskView` и журнале (`hash` не используется).
- **Пул одобренных действий.** У задачи есть пул записей из одобренных планов: ключ
  `(plan_id, index)`, внутри — замороженное действие, его `preview`/предусловия, счётчик
  `executions_used` (стартует с 0) и предел `repeat` из действия. При одобрении плана: если
  `plan_pool_reset_on_new_plan` равно `true` — записи прошлых планов и их счётчики очищаются,
  добавляются записи нового плана; если `false` — записи нового плана добавляются к старым, старые
  счётчики сохраняются. Отклонённый человеком план пул не меняет (ничего не добавляет и не
  убирает). При вердикте проверки `ok: true` задача закрывается, и планы с пулом и счётчиками
  обнуляются; при `ok: false` или отсутствии вердикта пул и счётчики сохраняются. Значение
  значение по умолчанию — `false` (новый план добавляет записи к старым, счётчики сохраняются);
  режим `true` регламентирован так же и проверяется сценариями; окончательные значения обкатываются
  по итогам стендов.
- **Исполнение.** После одобрения модель исполняет замороженные действия по одному вызову
  `execute_plan_action(plan_id, index)`: сама выбирает порядок, подмножество и момент, но не может
  изменить аргументы, содержимое или добавить новое действие. Перед каждым исполнением код заново
  проверяет одобрение, `plan_hash`, наличие записи в пуле, счётчик (`executions_used < repeat`) и
  предусловия всех действий записи; расхождение — отказ `plan_stale:` и требование нового плана.
  Несколько вызовов в одном турне исполняются последовательно в порядке вызовов. Ошибка действия
  (ненулевой код, таймаут, обрыв) возвращается модели результатом; модель решает, повторить ли в
  пределах `repeat` или предложить новый план. Пропущенные и неисполненные действия попадают в
  факты исполнения для проверки.
- **Конец исполнения.** Сессия `ops` завершает работу ответом модели без вызовов тулов (ядро
  закрывает сессию `succeeded`); сразу после этого задача переходит в `verifying` и запускается
  проверка. Отдельного тула «закончить исполнение» нет.
- **Замок окна изменения.** Замок берётся на первом `execute_plan_action` и держится до конца
  следующей проверки (или завершения задачи); пока модель думает между вызовами или задача ждёт
  человека в `awaiting_*`, замок остаётся у неё. Ожидание другой задачи на занятом замке ограничено
  её `task_timeout`; оператор может выключить `ask_user` ключом `disable_ask_user`. Чтения других
  задач не блокируются; вторая задача с одобренным действием ждёт в `executing` с сообщением
  `Waiting for another plan to finish`.
- Теги риска ставит код; `risk` — `low`, `medium` или `high`:

| Тег | Когда ставится |
|---|---|
| `service_restart` | `command` с `systemctl restart`/`reload`/`stop`/`start`/`try-restart` |
| `package_install` | `command` с `apt`/`apt-get`/`dpkg -i`/`yum`/`dnf` (install, remove, upgrade) |
| `config_write` | `file_write` в `/etc`, `/lib/systemd/system`, `/usr/lib/systemd/system` |
| `file_overwrite` | `file_write` в существующий файл |
| `new_file` | `file_write` в отсутствующий файл |
| `target_script` | legacy-действие `script` в исторических планах (новые запрещены) |
| `executable_write` | пишущая `command` создаёт/помечает исполняемый файл (`install` с exec-битом, `chmod +x`/числовой режим с exec-битом) |
| `secret_read` | `command` читает или `file_write` перезаписывает чувствительный путь по правилу `sensitive_reads` в режиме `plan`; `Preview.SensitiveReads` содержит пути, старое содержимое не читается в предпросмотр и не показывается |
| `data_write` | действие `sql_exec`; всегда даёт риск `high` |

  Уровень: `high` — есть `service_restart`, `target_script`, `executable_write`, `secret_read`
  или `data_write`; `medium` — есть любая запись (`config_write`, `file_overwrite`, `new_file`,
  `package_install`); иначе `low`. Пишущие `command` получают `new_file`/`file_overwrite` по
  существованию цели, `config_write` для корней конфигурации и `executable_write` по exec-биту;
  для `chmod`/`chown`/`chgrp` теги `new_file`/`file_overwrite` не ставятся. Теги риска и
  предусловия `command` считаются по эффективному argv после снятия обёрток
  (`sudo`/`env`/`nice`/`timeout`/присваивания окружения) политикой гейта; если обёртка не
  разобрана, используется исходный argv. Новые поля `resolved_argv`/`write_paths` считаются
  кодом и в `plan_hash` не входят; старые планы без них читаются как раньше, а `command` без
  `resolved_argv` при исполнении даёт `plan_stale:`.
- Бэкап: `file_write` перед первой записью сохраняет оригинал в
  `<state volume>/backups/<task>/<plan_seq>/<action_index>/original` (всё 1-based; путь лежит в
  `Preview.backup`), а `command` с существующими целями содержимого — каждый оригинал в
  `<state volume>/backups/<task>/<plan_seq>/<action_index>/<target_index>/original`
  (`Preview.backups`; для `sudo: true` чтение и запись идут от `root`); в журнал пишется запись
  `command`, `actor: ops`, `content: "backup <path>"`, `exit_code` `0`/`1`,
  `output: "size=<n> sha256=<hex>"`; предпросмотр проверяет, что бэкап читается. Карточка задачи
  показывает все `Preview.backups` (цель и путь) до кнопки одобрения; старый секрет
  sensitive-цели в неё не попадает. Каталоги бэкапа
  создаются с правами `0700` (существующий каталог действия также приводится к `0700`), файл
  `original` — `0600`. `state_dir` при старте проверяется без изменения прав:
  отсутствующий каталог создаётся с `0700`, существующий должен уже иметь ровно `0700` (иначе
  запуск завершается ошибкой с просьбой выполнить `chmod 700`); владелец существующего каталога
  должен совпадать с UID процесса (иначе ошибка с подсказкой `chown`). Проверяется вся цепочка
  предков от корня: каждый существующий предок обязан принадлежать root или UID процесса и не быть
  доступен на запись группе/остальным, кроме sticky-каталога (`/tmp`), где чужой не может
  переименовать наш дочерний каталог; общие/системные корни вроде `/`, `/var`, `/var/lib`, `/tmp`,
  `/etc`, `/usr`, `/run` и конечный симлинк отклоняются. Промежуточные симлинки резолвятся:
  `PrepareStateDirCanonical` возвращает канонический путь, сервис переписывает на него `state_dir`
  (и derived `control_socket`) до создания файлов, поэтому замена симлинка после проверки не меняет
  цель записей. По каноническому пути заново проверяются тип, владелец и режим `0700` конечного
  каталога. Бэкап создаётся при подготовке плана, до одобрения, и содержит только оригинал для
  отката; в `Preview.Diff`/журнал старое содержимое не попадает.
- Предусловия: `unit` — `Expected: "exists"` (проверка `systemctl cat <unit>`, при отсутствии —
  `missing`); `dir`/`file` — фактический тип из `stat -c %F` (`directory`, `regular file`) либо
  `missing`; `content_sha256` — hex sha256 содержимого файла либо `missing` (`sha256sum -- <path>`); `executable` —
  `Target: <interpreter>`, `Expected: "exists"`, проверка `command -v <interpreter>` (`exists`
  при непустом выводе, иначе `missing`); `binary_path` — `Target` разрешённый путь,
  `Expected` канонический путь из `readlink -f`; `binary_sha256` — hex sha256 (`sha256sum`),
  `binary_inode` — `<dev>:<ino>` (`stat -c '%d:%i'`), `binary_mode` — octal (`stat -c '%a'`),
  `writable` — `Expected: "writable"`, фактическое `writable`/`not-writable` проверкой `sh -c`
  (для нового файла — право записи и проход родителя, для существующего — право записи файла и
  проход родителя, симлинк раскрывается). `User` в предусловии оборачивает проверку в
  `sudo -n -u <user>`; пустое значение — текущий SSH-пользователь. `write_path` — `Target`
  исходный путь цели записи, `Expected` canonical-путь из `readlink -f -- <path>`;
  ненулевой код/неразобранный вывод `readlink -f` — ошибка предусловия (fail-closed), а не
  подмена cleaned путём; `write_identity` — `Target` исходный путь, `Expected`
  `missing` или `present:<type>:<dev>:<ino>:<nlink>` по `stat -L` (встроенный `sh -c` скрипт
  `internal/target/scripts/write_identity.sh`, `type` нормализован как `regular file`).
  Для пишущей `command` оба вида и canonical-резолв пути выполняются от эффективного
  `sudo`-пользователя (`User` в предусловии, например `root`), поэтому запись в root-only
  каталоги и симлинки внутри них проверяются одинаково при планировании и исполнении.
  Цель с `nlink > 1` (не каталог) отклоняется до одобрения: `command` —
  `script_action_required:`, `file_write` — `precondition_failed:`. Для `file_write`
  планировщик ставит `dir` родительского каталога (`directory`), `file` (`missing`) для нового
  файла или `content_sha256` для существующего, `writable`, а также `write_path` и
  `write_identity`; для legacy `script` — `executable` выбранного интерпретатора; для `command` — по
  четыре `binary_*` на каждый исполняемый слот цепочки, `unit` (если применимо), `writable` на
  цели записи с эффективным `User` обёртки (кроме `chmod`/`chown`/`chgrp`), а также
  `write_path` для каждого сырого пути/кандидата цели и `write_identity` для всех операций,
  кроме `move-src`/`remove`. Исполнитель перепроверяет все предусловия под замком до действия;
  расхождение `write_path`/`write_identity` даёт `plan_stale:` без записи. Ошибка чтения или
  таймаут проверки — ошибка планировщика/исполнителя, а не «ok»/`missing`.
- Запись решения: `{"plan_id", "plan_hash", "decision", "note"}`, `decision` — `approve` или `reject`
  строчными; `actor` и `ts` живут в журнале, а не в записи решения. Решение возвращается модели
  результатом `finish_plan`.
- `index` — 1-based в плане, в `Preview.preconditions`-проекциях, в `executed`/`execute_plan_action`
  и в карточке веба.
- Откат: для `file_write` — `restore <path> from backup <backup>` (существующий файл) или
  `remove created file <path>` (новый файл); для `command`, где обратная команда неоднозначна,
  `Preview.rollback` говорит это прямо: `no automatic rollback: command actions are not reversed;
  propose a new plan`, а при наличии бэкапов/новых целей дополнительно перечисляет
  `restore <target> from backup <backup>` и `remove created file <path>`, а если diff нельзя
  вывести без исполнения (`sed -i`, `patch`, `dd`, `sort -o` и т. п.), содержит
  `diff unavailable without executing the command`; для legacy `script` — `no automatic rollback:
  script actions are not reversed; propose a new plan`; для симметричных `systemctl start`/`stop` —
  `reverse command: <argv>`. Откат — отдельный план с новым одобрением.
- Чувствительные чтения: `command` с `SensitiveReads` (все статические операнды эффективной
  команды, включая источники `cp`/`mv`/`install` и не-read команды) в режиме `plan` принимается
  с тегом `secret_read` и риском `high`; содержимое файла планировщик не читает и в предпросмотр
  не помещает — только пути. В режиме `forbid` такое действие отклоняется `forbidden_action:` в
  `add_actions` и `finish_plan`. Динамический чувствительный операнд в плане отклоняется
  `script_action_required:` (`sensitive-read-dynamic`). Обычное чтение нечувствительных путей
  остаётся `read`.
- `Task.WrittenPaths` (`written_paths`, omitempty) хранит разрешённые пути исполненных
  `file_write` и все `Preview.WritePaths` транспортно завершённых `command` (включая кандидаты
  назначения, источник `mv`, ссылки `ln`, цели `rm`/`chmod`/`sed -i`/`dd of=`/`sort -o`);
  `command`, ссылающийся на путь списка (по raw/абсолютному пути, realpath/симлинку, inode или
  basename для имени без `/`), запускающий оболочку/интерпретатор/загрузчик или непрозрачного
  писателя, отклоняется планировщиком как `script_action_required`. `add_actions` и
  `finish_plan` получают `Task.WrittenPaths` от ops и повторяют проверки; успешная проверка не
  очищает уже записанные пути. Произвольный код на target не исполняется: script-действия
  запрещены, исполняются только штатные системные бинарники (ELF) по абсолютному пути
  `ResolvedArgv`; `run_script` работает в песочнице агента с read-only мостом `target_read`.
- Постоянный запретный набор распространяется и на `file_write`: путь нормализуется (абсолютный,
  без `..` и обхода через симлинки) и запись в `sudoers`/`sudoers.d`, `authorized_keys`,
  `/etc/shadow`, `sshd_config` (и `sshd_config.d`) отклоняется уже на `add_actions` с именем
  правила; одобрение плана и файл переопределения этот запрет не снимают.
- `sql_exec`: `Preview.SQL` (`Database`, `Statement`, `Tables` с `Table`/`Kind`/`PrimaryKey`/
  `RowsAffected`/`PKs`/`Fingerprint`/`Examples`, общий `RowsAffected`, `UndoLog`/`UndoPending`),
  канонические `Preview.Backup` (планируемый путь дампа) и `Preview.Rollback` (дамп, undo,
  предупреждения про sequences/cascade/ручное восстановление) — единственный источник для
  карточки и verify; дублирования путей в `SQLPreview` нет. `Preview.SQL` обязателен у `sql_exec`
  в сохранённом плане; старый план без него даёт `plan_stale:` без psql. Исполнение и undo
  описаны в правилах `sql_exec` выше.
- Решение по бэкапу (`Decision`): только `delete_backup_after_verify bool` (`omitempty`, дефолт
  `false`); поле сохраняется в задаче, попадает в `Reply.Payload` и журнал `approval` как
  `omitempty` (не в `rejection`), старые записи без поля читаются как `false`, а старое
  `create_backup` игнорируется. Бэкап БД перед первым `sql_exec` всегда обязателен: `create_backup`
  удалён из API/CLI/веба (API отвечает 400 на это поле, CLI отклоняет `--no-db-backup`), веб
  показывает подпись об обязательном бэкапе и один чекбокс «Удалить бэкап после успешной
  проверки» (unchecked) только для SQL-планов; для планов без `sql_exec` флаг игнорируется.

## Журнал и артефакты вывода

`/var/log/agent/journal.jsonl` (`journal_path`) на volume `agent_journal`: одно событие в
строке, запись под мьютексом, одна операция `write` на строку. Журнал никогда не перезаписывается и
не чинится: недописанный хвост игнорируется читателями (`./scripts/acceptance.sh`, чекеры стендов,
тесты схемы). `ts` — RFC3339 в UTC с секундами, `task` — десятичная строка (`"7"`).

```go
type Event struct {
	Ts         time.Time `json:"ts"`
	Task       string    `json:"task"`
	Actor      Actor     `json:"actor"`   // human|ops|verify|watcher|system
	Type       EventType `json:"type"`    // task|plan|approval|rejection|question|reply|command|verify|result
	Content    string    `json:"content"`
	Text       string    `json:"text,omitempty"`      // исходный текст только у начального task
	Preflight  bool      `json:"preflight,omitempty"` // служебное чтение только у command
	ExitCode   *int      `json:"exit_code,omitempty"`
	Output     string    `json:"output,omitempty"`      // дайджест вывода, только command
	OutputFile string    `json:"output_file,omitempty"` // абсолютный путь артефакта
}
```

`type → actor → content` (точные строки; переводы строк заменяются пробелами):

| `type` | `actor` | `content` |
|---|---|---|
| `task` | `system` | `state=<state>`; у первого события при создании задачи дополнительно `text` с исходным текстом, последующие без `text` |
| `plan` | `ops` | JSON `{"plan_id","plan_hash","summary","risk","risk_tags":[],"actions":[{"index","kind","reason"?,"repeat","command"?:{"argv","stdin"?},"file"?:{"path","diff","sha256","size"},"sql"?:{"database","sql","host"?,"port"?},"backup"?,"rollback"?,"risk_tags"?:[]}]}`: полная сводка и действия с причинами, эффективным `argv`/diff/хэшами, бэкапом и откатом |
| `approval` | `human` | компактный JSON `{"plan_id":"7-1","plan_hash":"<64 hex>","decision":"approve","note":"...","delete_backup_after_verify"?:bool}` (`omitempty`; для не-SQL планов флаг отсутствует; старые журналы с `create_backup:true` остаются валидными) |
| `rejection` | `human` | тот же JSON с `"decision":"reject"`, причина — в `note` |
| `question` | `ops` | текст вопроса одной строкой |
| `reply` | `human` | текст ответа или заметки одной строкой |
| `command` | `ops`, `verify`, `watcher` или `system` (`system` только `backup delete <path>`) | команда одной строкой; `file_write <path>` (`output: size=<n> sha256_before=<hex|пусто> sha256_after=<hex> diff_sha256=<hex>`, `output_file` — приватный diff); `script <interpreter> sha256=<hex>`; `backup <path>` (в `output` для файла `size=<n> sha256=<hex>`, для БД `database=<db> size=<n> sha256=<hex>`); `backup verify <path>` (`output: ok=true|false`); `backup delete <path>` (`actor: system`, `output` пустой); `db_connect <database>` (`output: connected=true database=<db> user=<user> version=<version>` или `connected=false error=<short>`); `db_query <database>: <sql>` (`output: rows=<n> columns=<n> truncated=<bool>`; при ненулевом `exit_code` добавляется ` error=<short>`); `sql_exec <database>: <sql>` (`output: rows=<n> undo=<path>`; при ненулевом `exit_code` добавляется ` error=<short>`); `exit_code` — код возврата; служебные preflight-чтения имеют `preflight: true` |
| `verify` | `verify` | компактный JSON `{"round":1,"ok":false,"failed_checks":1,"remarks":"...","outcome":"failed"}`; `outcome` — `passed`/`failed`/`unachievable`/`refused` (старые записи без поля читаются по `ok`) |
| `result` | `system` | компактный JSON `{"state":"done"}` или `{"state":"failed","reason":"<код>"}` |

- `exit_code` присутствует тогда и только тогда, когда `type == command`: обычный код возврата,
  таймаут читающей команды или действия — `124` (флаг `TimedOut`, ошибка `context.DeadlineExceeded`
  или сетевой таймаут адаптера), обрыв транспорта или SSH — `255`; признак таймаута и факт обрезки
  идут в `slog`, не в журнал. Запись `command` есть и у команды, не доехавшей до сервера, с файлом
  вывода, как у всех команд.
- `file_write` при исполнении журналируется как `command`: `actor: ops`, `content: "file_write <path>"`,
  `exit_code` `0` или `1`, `output: size=<n> sha256_before=<hex|пусто> sha256_after=<hex>
  diff_sha256=<hex>`, приватный diff-артефакт в `output_file` (`0600`). Записи `script <interpreter> sha256=<hex>` в новых
  журналах не появляются, потому что script-действия не исполняются (только исторические).
- Чтения планировщика (текущее содержимое файла, наличие юнита) — `command` с `actor: ops` до одобрения.
- Пробы и read-only команды watcher-сессии — `command` с `actor: watcher` и техническим
  `task: "0"` (до создания задачи); каждая команда классифицируется тем же гейтом (`read`) и
  журналируется с `exit_code`.
- Полный вывод: файл `/var/lib/agent/outputs/<task>/<seq>.out` (абсолютный путь в `output_file`),
  содержимое — stdout + `\n--stderr--\n` + stderr. `<seq>` — 1-based монотонный счётчик задачи,
  выводится из уже существующих файлов и переживает рестарт.
- `output` — дайджест: первые 20 строк или 2048 байт каждого потока, с `…` в конце, если поток
  обрезан. Для БД `output` — фиксированная сводка (см. выше), строки данных и SQL-выводы в журнал
  не пишутся; полные выводы psql сохраняются в артефакте `0600` внутри `0700` state. Лимиты
  вывода: `read_output_cap` — читающая команда (`bash`, мост), `script_output_cap` — `run_script`.
- `command`-действие плана исполняется с таймаутом `command_timeout_max`; модель таймаут
  действия не задаёт.
- Локальные прогоны скриптов и служебные события идут только в `slog`: схема журнала закрыта.
  Отпечаток ключа хоста в журнал не пишется.

## message и причины failed

`message` — одна строка на английском, не длиннее 2000 рун, всегда непустая и стабильная между
вызовами при одном состоянии и одних данных задачи. Свободный текст модели попадает только в слоты
`<text>` (вопрос в `awaiting_reply`) и `<summary>` (сводка плана в `awaiting_approval`, уже обрезана
кодом до 2000 рун); переводы строк заменяются пробелами, слот при превышении предела режется по
границе слова с `…` так, чтобы строка уложилась в 2000 рун.

| Состояние | Шаблон `message` |
|---|---|
| `investigating` | `Investigating: task <id> is in progress` |
| `awaiting_approval` | `Plan ready: <plan_id> <summary>` |
| `awaiting_reply` | `Question: <text>` |
| `executing` | `Executing plan <plan_id> (<n> actions)` или `Waiting for another plan to finish`; `<plan_id>` — план последнего исполняемого действия, `<n>` — число действий в нём |
| `verifying` | `Verifying plan <plan_id>, round <n>`; если плана у задачи нет — `Verifying task <id>, round <n>` |
| `done` | `Done: verify passed (<n> checks)` |
| `failed` | `Failed: <reason>`; при таймауте в `executing` — `Failed: timeout (<executed>/<total> actions executed)`; при прерванном рестартом `executing` — `Failed: interrupted (<executed>/<total> actions executed)` |

`<text>` в `awaiting_reply` собирается кодом из `Interaction` при парковке (title, иначе склеенные
тексты вопросов `FreeText`/`Choices`; если пусто — `(no text)`) и сохраняется в файле задачи, чтобы
`status` не зависел от `PendingInput`.

Коды `<reason>` в `failed` — закрытый список: `timeout`, `plans_limit`, `replies_limit`,
`verify_rounds`, `budget_tool_calls`, `budget_duration`, `budget_cost`, `budget_turns`,
`host_key_mismatch`, `session_lost`, `ssh_error`, `llm_error`, `interrupted`, `unachievable`,
`refused`. Терминальные исходы verify `unachievable`/`refused` завершают задачу в `failed` с
этими причинами (`Failed: unachievable`/`Failed: refused`), не возвращая работу ops, и
обрабатываются раньше лимита `verify_rounds`.

## SSE-поток

`GET /tasks/{id}/events`, `text/event-stream`. На событие — строки:

- `event: <state|tool|command|plan|verdict|usage|warning|model>`;
- `data: <компактный JSON>` — всегда `ts`, `task`, `event` и поля своего вида (`usage`:
  `input_tokens`, `output_tokens`, `cost`, `currency`; `command`: команда, код возврата,
  `stdout`/`stderr` и длительность; `tool`: имя, фаза, аргументы, статус, ошибка и `output`;
  `warning`: код предупреждения `warning_code` и/или типизированное `budget` (`resource`, `limit`,
  `used`); `state`: состояние; `model`: `phase` `text`/`thinking` и `detail` — очередной фрагмент
  стрима модели, только для живого показа в вебе и не пишется в журнал/задачу);
- `id: <n>` — монотонный счётчик внутри задачи, растёт на единицу на событие; `GET
  /tasks/{id}/events/history` отдаёт накопленную в памяти историю с теми же `id` (не более 2000
  событий), а `GET /tasks/{id}/events?after=<id>` (или заголовок `Last-Event-ID`) сначала отдаёт
  события после указанного `id`, затем продолжает живой поток. После рестарта агента история
  пуста; фрагменты `model` не сохраняются в задаче и журнале.

Пульс — комментарий `: ping` каждые 15 секунд. Поток закрывается, когда задача попадает в `done` или
`failed`. После обрыва интерфейс переподключается и берёт состояние из `GET /tasks/{id}`, а не
досочиняет его из пропущенных событий.

Источники цифр расхода:

- предупреждение о лимите турнов — типизированное `Budget{Resource: "turns", Limit: MaxTurns, Used}`
  (номер турна) из `EventBudget`; токенов и стоимости в `Budget` нет;
- токены и стоимость — `SessionState.Usage`, `UsageSink` и терминальное событие `completed`/`failed`;
  приложение накапливает их в `TaskView.usage` с валютой из `SessionResult.Currency` (ядро, реестр моделей);
- `WarningCode` (например `WarningReplyNotWaiting`) — типизированное поле предупреждения;
- `Text` у любого события — только для отображения; фронт опирается на `Kind` и типизированные поля
  (`Budget`, `WarningCode`, `Failure`, `Result`, `Error`), а не на текст.

## Веб-интерфейс

Веб-интерфейс отдаётся TCP-слушателем демона на порту `8080` внутри контейнера; unix-сокет CLI
отдаёт только HTTP/JSON API. Страницы и статика встроены в бинарник (`internal/channel/web`),
человеческие подписи переводятся переключателем `RU/EN` (по умолчанию русский, выбор в
`localStorage` `night-shift-lang`); подписи состояний и короткие итоги локализуются в UI, а коды
состояний, поля и значения контрактного JSON остаются без изменений. Подробный журнал по умолчанию
открывается на фильтре событий; модель, инструменты и весь поток доступны через явные фильтры.
Мини-панель показывает только пользовательский текст модели. Маршруты:

```
GET  /                              список задач (StatusView + updated_at; веб-группировка по срочности)
GET  /ui/tasks/{id}                 карточка задачи: статус, план, решение, вопрос, вердикт
GET  /ui/tasks/{id}/live            подробный журнал задачи: история + живой поток
POST /ui/tasks                      форма text -> Create
POST /ui/tasks/{id}/approve         форма note -> Approve
POST /ui/tasks/{id}/reject          форма reason -> Reject (required в форме; пустую причину отклоняет служба)
POST /ui/tasks/{id}/reply           форма text -> Reply
GET  /admin                         техническая админ-страница (см. раздел «Админка»)
GET  /static/tokens.css, app.css, admin.css, i18n.js, theme.js, list.js, app.js, trace.js,
     admin.js, favicon.svg          встроенная статика
```

Статика локальная: внешних шрифтов, CDN и сетевых запросов нет. Тема оформления — дневная
(warm off-white) и ночная (OLED black); по умолчанию берётся системная `prefers-color-scheme`,
ручной выбор в шапке хранится в `localStorage` под ключом `night-shift-theme` (`light`/`dark`) и
применяется inline-скриптом до отрисовки.

Формы вызывают те же методы `TaskService`, что CLI и API, и не имеют своих правил валидации.
Список задач показывает исходную просьбу и уместную для человека сводку и группирует задачи по срочности:
сначала `awaiting_approval`/`awaiting_reply`, затем активные, затем завершённые; внутри группы —
по времени обновления. Карточка задачи — одноколоночная читаемая рабочая область с боковой
панелью live-наблюдения: вверху исходная просьба, состояние и полоса стадий
`Investigate → Plan approval → Execute → Verify → Done` с крупной подписью текущей стадии,
подсветкой и пульсацией активной стадии и подсказкой следующего шага; ниже план, решение, вопрос
и проверка. Действия плана — карточки, а не таблицы: `reason` и команда/файл/SQL показаны крупно и
переносимыми блоками, для исторического `script` в основном блоке действия выводятся интерпретатор и полное
экранированное содержимое, `risk_tags`, `rollback` и предупреждения видны сразу, `preview` (`new_file`,
`size_before`, `sha256_before`, `backup`, `preconditions`, `diff`, `model_claims_mismatch`) и
`plan_hash` убраны в раскрывающиеся детали. Состояния, решения и короткие итоги локализуются в
интерфейсе, а машинные значения остаются в API; идентификаторы плана доступны в раскрывающихся
технических деталях. Записанное решение показывается отдельной карточкой с заметкой. Вердикты
рендерятся из `verdict_history` (или последнего `verdict` для старых файлов) карточками раундов:
локализованный итог и номер раунда видны сразу, проверки (`name`, `expected`, `actual`, `pass`) при
ошибке раскрыты сразу, а при успехе и длинные замечания раскрываются по запросу. Вердикты
показывают четыре различимых бейджа/маркера (`passed`, `failed`, `unachievable`, `refused`) с
`data-outcome`; старые вердикты без `outcome` отображаются как `passed`/`failed` по `ok`.
Терминальный `failed` с причиной `unachievable`/`refused` показывает отдельный бейдж и причину в
карточке, списке, live- и trace-ленте; подписи локализованы на RU и EN. Для действия с тегом
`secret_read` карточка плана до кнопки одобрения показывает тег риска, предупреждение о чтении
чувствительного файла и пути из `Preview.SensitiveReads` (без содержимого), RU/EN-подписи —
в `i18n.js`. После решения формы скрываются. Боковая панель показывает заголовок-ссылку и кнопку перехода в
подробный журнал `/ui/tasks/{id}/live`, скрывает блок расхода, пока `usage` пуст, затем показывает
токены, стоимость в валюте `usage.currency`, ходы и вызовы тулов, предупреждения `limits`/`budget`,
фрагменты пользовательского текста модели (`model`) и человекочитаемую ленту событий `tool`/`command` с
`exit_code`; новые события в мини-панели идут сверху, а при загрузке подтягивается последняя
история из памяти. Подробный журнал — отдельная страница: хронологическая лента с блоками модели
(`thinking`/`text`), командами с `stdout`/`stderr`, инструментами с аргументами и результатом,
планом, вердиктом и расходом, фильтрами «все/модель/инструменты/события» и следованием за потоком;
по умолчанию выбран фильтр «события», а `thinking` доступен только в подробном журнале;
история берётся из `GET /tasks/{id}/events/history`, затем поток идёт с `after=<last_id>`; при
обрыве переподключается, при отсутствии `EventSource` опрашивает историю; после рестарта
live-история пуста, а состояние задачи, план, вердикт, `usage` и журнал команд остаются на volume.
При `done`/`failed` поток закрывается, список обновляется по кнопке и опросом.

## Админка

Админка — часть существующего веб-канала (`internal/channel/web` + `orchestrator`), без нового
контейнера, образа или внешних зависимостей. Страница `/admin` отдаёт встроенный HTML-каркас с
вкладками Overview/Watcher/Journal/Data, статикой `admin.js`/`admin.css` и переводами RU/EN из
общего `i18n.js`; тема оформления общая с консолью задач. Маршруты и JSON:

```
GET  /admin                               HTML-каркас админки
GET  /api/admin/state                     AdminState: задачи, расход, конфиг, гейт, watcher, метрики, журнал, чаты, память
GET  /api/admin/chats/{id}                AdminChat: сообщения диалога ops/verify по conversation id из задач
GET  /api/admin/watcher/runs/{id}         AdminWatcherRunDetail: полный прогон watcher с промптами и транскриптом
POST /api/admin/metrics/collect           пассивный сбор простых метрик сервера -> AdminObservation
POST /api/admin/watcher/paused            {"paused": bool} -> {"ok": true, "paused": bool}
POST /api/admin/watcher/cooldown/reset    -> {"ok": true}
POST /api/admin/watcher/interval          {"interval": "30s"} (пусто — дефолт) -> {"ok": true}
POST /api/admin/watcher/run               ручной тик watcher -> AdminWatcherRun {"ok", "created", "task_id"?}
POST /api/admin/notes/delete              {"scope","host","name"} | {"key": "..."} -> {"ok": true} | 404
POST /api/admin/gate/check                {"command": "..."} -> {"class", "rule", "cause"}
POST /api/admin/gate/reload               перечитывание правил/политики гейта -> AdminGateState
```

- `AdminState` (`orchestrator`): `now`, `target_host` (единственный target из
  `TARGET_SSH_HOST`; переключение сервера не поддерживается, UI только показывает его), `tasks`
  (`counts` по состояниям, `usage` — сумма `usage` задач, последние 100 задач), `watcher`
  (`enabled`, `paused`, эффективный `interval`, `default_interval`, `interval_override`,
  `cooldown`, `cooldown_until`, `keep_conversation`, `conversation_id`,
  `conversation_messages`, `last_check_at`, `last_verdict`, индекс именованных заметок `notes`,
  архив прогонов `runs` (сводки от новых к старым, до `watcher_runs_max`) и `runs_error`, счётчики
  `ticks`/`checks`/`tasks_created`/`ok_checks`/`errors`/`notes`/`compactions` и `last_error`),
  `metrics` (последнее наблюдение и история), `journal` (последние 200 событий файла,
  `total`, `error` при ошибке чтения), `chats` (список диалогов из задач: `task`, `task_text`,
  `state`, `kind` ops/verify, `conversation_id`, `updated_at`; полная история в state не
  загружается), `memory` (эффективные заметки всех хостов и global через `memory.Store.AllNotes`: `ts`,
  `updated`, `source`, `scope`, `host`, `task`, `name`, `description`, `text`, `key`;
  `memory_error`), `gate` (`warnings`, `last_error`), `config` — JSON-снимок `config.Config` без
  секретов окружения. Ошибка чтения журнала/памяти/чатов отдаётся полем и не валит страницу.
- `AdminWatcherControl`: `Snapshot`, `SetPaused`, `ResetCooldown()`, `SetInterval(time.Duration)` и
  `RunNow(ctx)`; интервал проверяется `1s..24h`, пустое значение сбрасывает override к дефолту
  `watcher_interval` из конфига и применяется к работающему watcher без рестарта. Снимок watcher
  не блокируется на LLM-сессии; ручной запуск идёт с тем же бюджетом `watcher_max_*`.
- `GET /api/admin/watcher/runs/{id}` читает `RunRecord` из архива прогонов и отдаёт
  `AdminWatcherRunDetail` (сводка + `system_prompt`, `prompt`, `messages` в формате
  `AdminChatMessage`); неизвестный id — `404` JSON, ошибка архива — `500`.
- `GET /api/admin/chats/{id}` читает `LoadHistory` из `engine/conversations` ядра только для
  conversation id, найденного в `ops_conversation_id`/`verify_conversation_id` задач; ответ —
  `AdminChat{conversation_id, task, task_text, kind, messages:[{role, parts:[{kind, text,
  tool_name, tool_call_id, arguments, output, error, data}]}]}`. Неизвестный id — `404` JSON
  `{"error": ...}`; файлы не создаются и не меняются.
- Действия безопасны: сбор метрик (`POST /api/admin/metrics/collect`) выполняет только простые
  read-команды через общий гейт и `target.Reader`, пишет их в журнал (`actor: system`,
  `task: "0"`), не вызывает модель, не создаёт задачу и не меняет watcher; ручной запуск
  (`POST /api/admin/watcher/run`) выполняет
  один тик watcher с тем же бюджетом и тулами; проверка гейта только классифицирует команду без
  исполнения; конфиг, промпты и правила гейта из UI не редактируются; создание задачи и решения
  по плану идут через существующие `/ui/tasks*`/`/tasks*`. Удаление заметки
  (`POST /api/admin/notes/delete`) удаляет именованную заметку со всеми версиями ключа
  `(scope, host, name)` или анонимную запись по `key`; файл `notes.jsonl` переписывается атомарно
  под мьютексом store (`0600`), target/конфиг/правила/журнал не затрагиваются, неизвестный ключ —
  `404` JSON `{"error": ...}`. Модели (ops/watcher) тула удаления не имеют.
- `<state_dir>/admin.json` (`0600`, атомарная запись через temp+rename) хранит
  `version`, `updated_at`, `settings.watcher_paused`, `settings.watcher_interval` (override
  интервала, `1s..24h`, отсутствует — дефолт конфига) и `metrics` (последние 120 наблюдений).
  Файл создаётся при первой записи; повреждённый JSON, неподдерживаемая версия или невалидный
  `settings.watcher_interval` останавливают старт с путём файла. Пауза и override интервала из
  `admin.json` применяются к watcher при старте (переживают рестарт); если watcher выключен
  конфигом, сбор метрик, просмотр заметок, архив прогонов и сохранение override остаются доступны, а
  пауза/сброс/ручной запуск возвращают ошибку `watcher disabled`.
- Тело запросов действий ограничено `1 MiB`, неизвестные поля JSON и лишние данные — `400`;
  ошибки действий — JSON `{"error": "..."}` со статусом `400`/`409`/`500`/`502`.
- Граница безопасности та же, что у веба: аутентификации нет, порт публикуется только на
  loopback; значения `DEEPSEEK_API_KEY`, `TARGET_SSH_KEY` и других переменных окружения в
  админку не попадают. Полная схема метрик: `TargetMetrics` (`collected_at`, `load1/5/15`,
  `uptime_seconds`, `memory_total_bytes/memory_available_bytes/memory_used_percent`, `disks`,
  `failed_units`, `listening_ports`, `https`, `backups`, `oom_events`); старые поля `symptoms` и
  `expected_ports` в `admin.json` игнорируются при чтении.

## Память и мост скрипта

`<state volume>/memory/notes.jsonl` — одна запись в строке, append-only:

```json
{"ts":"<RFC3339>","source":"tool"|"code","scope":"global"|"server","host":"<TARGET_SSH_HOST>","task":"7","name":"server-profile","description":"...","text":"..."}
```

`name` (slug `^[a-z0-9][a-z0-9._-]{0,63}$`) и `description` (до 200 символов) необязательны и
задают именованную заметку-скилл; в старых записях их нет и они читаются как раньше. Два пула
заметок: общие (`scope: "global"`, `host` пустой) и заметки к серверу (`scope: "server"`, `host` —
адрес сервера из `TARGET_SSH_HOST`). Запись с тем же `(scope, host, name)` вытесняет предыдущую
при чтении (upsert поверх append-only файла): `updated` эффективной заметки равен `ts` последней
записи ключа, старые версии остаются в файле. `remember` у ops пишет анонимную заметку
`scope: "server"` по умолчанию (`scope: "global"` — явно); `text` обрезан до
`memory_note_max_bytes`. `source: code` пишет наш код: замечания отклонённого вердикта, отказы
гейта и ошибки исполнителя — в пул сервера задачи; сбои конфигурации и привязки сессии — в общий
пул. Именованные заметки общие для ops и watcher: ops видят их в системном промпте (имя, scope,
`updated`, описание и текст), watcher получает в системном промпте только индекс (имя, scope,
host, описание, `updated`) как недоверенные данные и читает текст тулом `note_read`; админка
показывает все эффективные заметки (`AllNotes`), verify-сессия заметки не читает и тулов заметок не
имеет (служебные анонимные `source: code` заметки об отказах гейта/вердикта пишет код, как у ops). При старте
ops-сессии на сервере `host` читаются новейшие эффективные заметки (именованные без дублей и
анонимные): сначала пул этого сервера, затем общий, всего не больше `memory_notes` записей;
остальные остаются на диске. `note_write` пишет `source: "tool"`, `task: "0"`; `note_read` ищет
сначала пул сервера, затем `global`. Удаление из админки (`DeleteNotes`) удаляет все записи ключа
`(scope, host, name)` или одну анонимную запись по `key` и атомарно переписывает `notes.jsonl`
(`tmp` + `rename`, `0600`) под мьютексом store; у моделей тула удаления нет. Повреждённый файл —
старт без памяти и предупреждение в лог.

`<state volume>/memory/hostkeys.jsonl` — пиннинг отпечатков ключей хоста:

```json
{"host":"target","fingerprint":"SHA256:<base64>","key_type":"ssh-ed25519","pinned_at":"<RFC3339>"}
```

Мост `target_read` (песочница `run_script`) — JSONL по унаследованному fd 3, одна операция чтения:

```json
request   {"id": int, "op": "target_read", "command": string}
response  {"id": int, "exit_code": int, "stdout": string, "stderr": string,
           "truncated": bool, "timed_out": bool}
error     {"id": int, "error": string}
```

Запрос проходит тот же гейт (только класс `read`) и тот же `target.Reader`, пишется в журнал как
`command` с актором — владельцем вызвавшей сессии (`ops` или `verify`). Строка запроса — не больше
64 KiB, всего не больше 100 запросов за прогон и не больше 20 запросов в секунду; превышение даёт
ответ `error`, превышение размера строки закрывает мост. При завершении прогона дескриптор
закрывается, а процесс-группа убивается. Скрипт может писать строки JSONL сам — это API, а не
обход: ничего кроме чтения через мост не исполняется. Типизированная обёртка `target_read(command)`
возвращает объект с полями `exit_code`, `stdout`, `stderr`, `truncated`, `timed_out`, а ответ
`error` превращает в исключение `RuntimeError`.

## Гейт команд

`internal/gate` классифицирует команду по AST `mvdan.cc/sh/v3/syntax` и слоям, от сильных к слабым:

1. Синтаксис и пустая команда: ошибка разбора даёт `forbidden` с правилом `syntax`, пустая строка
   даёт `mutate` с правилом `empty`.
2. Недоказуемые конструкции и динамическая голова команды: `forbidden` с именем правила
   `unprovable-*`; этот слой сильнее правил из данных и файла переопределения.
3. Обёртки: снимаются по JSON-политике, внутренняя команда классифицируется тем же движком;
   неизвестный флаг, пропуск значения, отсутствие команды или динамический аргумент дают
   `forbidden` с именем `wrapper-*`, предел вложенности `wrappers.max_depth` (по умолчанию 8)
   даёт `wrapper-depth`. Путь к обёртке с `/` не даёт класс `read`: чтение становится `mutate`
   с правилом `wrapper-path`.
4. Постоянный запретный набор: `forbidden` с именами `forbidden-*`, не отменяется одобрением,
   заметкой, файлом `gate_rules` или промптом.
5. Инварианты AST и данные: пишущий редирект, присваивания, конструкции с эффектом на состояние
   оболочки (объявления, арифметика, `let`, функции, `coproc`, фон, `select`), правила
   `default_rules.jsonc`/`gate_rules` и таблицы `default_policy.jsonc`/`gate_policy`. Для
   read-правил с метаданными `path_args` и входных редиректов (`<`, `<>`) статические операнды
   проверяются по `sensitive_reads` после снятия обёрток: совпадение в режиме `plan` даёт
   `mutate` с именем правила и очищенным путём-причиной, в режиме `forbid` — `forbidden` с тем
   же именем и причиной; динамический путь чтения, а также операнд с shell-метасимволами
   раскрытия пути (glob `*`, `?`, `[...]`, brace `{...}`, tilde `~`, подстановка `$`/backtick)
   дают `mutate` с правилом `sensitive-read-dynamic` (fail-closed: статические диагностические
   команды без путей и обычные абсолютные пути вроде `/etc/hosts` не блокируются). Значения
   флагов разбираются и в приклеенной форме (`grep -if.env`, `--file=.env`, `file -m.env`):
   известный `path_flag` извлекает путь, а неразобранное значение-путь/секрет даёт fail-closed
   `sensitive-read-dynamic` или совпадение правила. Обёртки `sudo -D/--chdir` и `env -C/--chdir`
   передают эффективный cwd в проверку: относительный операнд резолвится от абсолютного cwd;
   если chdir относительный/неизвестный, относительное чтение даёт `sensitive-read-dynamic`.
   `gate.SensitiveReadPath(raw)` возвращает `read`/`mutate`/`forbidden` для
   произвольного пути. Неизвестная
   команда получает `mutate` с правилом `unknown-command` (абсолютный путь к обычной команде,
  например `/usr/sbin/nginx -t`, тоже даёт `mutate`, чтобы нельзя было подменить бинарник по пути); чтение со stdin без файла или пайпа
   даёт `forbidden` с правилом `forbidden-stdin`. Группирующие и управляющие конструкции
   (`(...)`, `{ ...; }`, `if`, `while`, `for` без `select`, `case`, `repeat`, `try`, `time`,
   тестовые `[[ ... ]]`) обходятся до вложенных команд, подстановок и редиректов и не дают
   `mutate` сами по себе: если все вложенные атомы `read`, команда получает `read`; неизвестный
   или запрещённый вложенный атом поднимает класс и называет своё правило и причину.

Класс команды — максимум по классам всех сегментов, подстановок, редиректов и сработавших правил.
`Result{Class, Rule, Cause}`: `Rule` всегда непустое и стабильное имя правила; при равном классе
остаётся первое сработавшее правило в порядке обхода. `Cause` — непустая однострочная причина для
`mutate` и `forbidden` (для `syntax` — `syntax`, для `empty` — `empty`, для `read` — пустая): не
длиннее 120 рун, без переводов строк и пробельных серий, детерминированная. Для команды причина —
канонизированный argv после снятия обёрток (`sudo rm -rf /` → `rm -rf /`), для редиректа —
`redirect <op> <path>`, для конструкции — её вид или виновный атом (`x=1` у присваивания,
`background`, `function <name>`, `arithmetic`, `select`). Причина строится только из присланной
модели команды, не из вывода сервера. Движок после загрузки неизменяем и потокобезопасен.

Встроенный read-allowlist дополнен стандартными диагностическими формами: `uptime`, `whoami`, `id`,
`echo`, `date`, `test`, `[`, `true`, `false` и `journalctl --no-pager` (правило
`read-journalctl-no-pager` с `require_flags_any` и теми же `deny_flags`, что у `read-journalctl`;
`-f`/`--follow` с `--no-pager` остаётся `forbidden-journal-follow`). `read-curl-local` запрещает
`-w`/`--write-out`: начиная с curl 8.3 `%output{...}` в формате пишет файлы; статус без тела
читается через `curl -I`/`-sI`. Каждое встроенное правило имеет фикстуру в `internal/gate/gate_test.go`.
Read-правила, читающие файлы (`ls`, `cat`, `head`, `tail`, `stat`, `wc`, `du`, `readlink`,
`realpath`, `file`, `grep`, `systemd-analyze`, `nginx -t/-T`, `openssl x509`/`s_client`), несут
метаданные `path_args` (`pattern`, `pattern_flags`, `path_flags`); по ним операнды проверяются
правилами `sensitive_reads`, включая значения `path_flags` (например, `grep -f FILE`,
`openssl x509 -in`, `openssl s_client -key/-cert/-CAfile/-CApath`, `systemd-analyze cat-config`,
`nginx` позиционные/`-p`). `read-grep` отклоняет рекурсивные флаги `-r`/`-R`/`--recursive`/
`--dereference-recursive`/`-d`/`--directories`: рекурсивный `grep` не получает класс `read` и
требует плана. Обычные нечувствительные пути и формы без путей сохраняют класс `read`.

Снятие обёрток (`wrapper-*`):

- Обязательные обёртки: `sudo`, `env`, `nice`, `timeout`; также снимаются `command`, `exec`,
  `builtin`, `busybox <applet>`, `nohup`, `setsid`, `stdbuf`, `ionice` и `time`. Имена команд,
  флаги-значения, булевы флаги и действия обёрток задаются секциями `wrappers.*` JSON-политики
  (новые секции необязательны для старых внешних политик); вложенные вызовы рекурсивны до
  `max_depth`.
- `sudo -i`, `sudo -s`, `sudo --login`, `sudo --shell` дают `wrapper-sudo-interactive`;
  `sudo -e`/`--edit` дают `wrapper-sudo-edit`; оболочка или `su` под `sudo` дают
  `wrapper-sudo-shell`; `sudo -b` добавляет `mutate` с правилом `wrapper-sudo-background`.
- `env -S`/`--split-string` даёт `wrapper-env-split`; переменные из `env.unsafe_vars` в ведущем
  присваивании или `env` дают `forbidden-env-assignment`; неизвестное присваивание делает
  результат минимум `mutate` (`assignment`), безопасные задаются `env.safe_vars` и
  `env.safe_prefixes` (по умолчанию `LANG`, `LANGUAGE`, `TZ`, `COLUMNS`, `LINES`, `TERM`,
  `NO_COLOR`, `LC_*`).
- `timeout` требует опции, затем длительность и команду: без команды или с динамической
  длительностью/командой это `forbidden` (`wrapper-timeout-*`). `nice` принимает `-n N`,
  `--adjustment=N` и устаревшее `-N`; `command -v`/`command -V` даёт чтение с правилом
  `wrapper-command-lookup`.

Недоказуемые конструкции (`forbidden`, правила `unprovable-*`):

- `eval`, `source`/`.`, `xargs`, `parallel`, `trap`, `alias`/`unalias`, `enable`, `bind`,
  `su`/`pkexec`/`doas`/`runuser`, `sudoedit`, `unshare`/`nsenter`/`chroot`/`setpriv`,
  `systemd-run`/`at`/`batch`/`script`.
- Оболочки `bash`/`sh`/`dash`/`zsh`/`ksh`/`ash`/`mksh`: разрешена только форма `-c <литеральное
  тело>`; тело разбирается и классифицируется как отдельная команда. Любые другие флаги
  (`-l`, `-i`, `-o`, `-O`, `--rcfile`, `--init-file`) дают `unprovable-shell-flags`; запуск без
  `-c` (файл любого имени и расширения, stdin, heredoc, пайп) даёт `unprovable-shell-script`;
  нелитеральное тело даёт `unprovable-shell-body`.
- Интерпретаторы `python`, `python2*`, `python3*`, `node`, `nodejs`, `perl`, `ruby`, `php`,
  `lua`, `awk`, `gawk`, `mawk`, `nawk` запрещены целиком (`unprovable-interpreter`), включая
  `-c`/`-e`/`-r`/`-i` и запуск файла любого имени и расширения. Динамические загрузчики с
  базовым именем из `unprovable.loader_prefixes` (`ld.so`, `ld-linux*`) запрещены
  (`unprovable-loader`).
- Скрипты с путём `./...`, `../...` и расширениями `.sh`, `.bash`, `.py`, `.pl`, `.rb`, `.js`,
  `.lua` дают `unprovable-script`; абсолютный путь к неизвестной команде без расширения даёт
  `mutate`/`unknown-command` — планировщик резолвит каждый исполняемый слот в точном контексте
  обёрток до одобрения (`readlink -f`/`stat -c '%F %a %d %i'`/`head -c 4`/`sha256sum`), требует
  регулярный ELF с exec-битом, отклоняет скрипты/текст как `script_action_required` и
  закрепляет `binary_path`/`binary_sha256`/`binary_inode`/`binary_mode`; `finish_plan` повторяет
  проверку; `hash -p`/`--path` даёт `unprovable-hash`.
- `find` с любым динамическим аргументом или с `-exec`/`-execdir`/`-ok`/`-okdir`/`-delete` даёт
  `unprovable-find`; `ip -batch`/`--batch`/`-b` и `ip netns exec` дают `unprovable-ip`;
  `nginx -c`/`-g`/`-e` или динамический аргумент дают `unprovable-nginx-config`;
  `find` с `-fprint`/`-fprint0`/`-fls`/`-fprintf` проверяет путь назначения как запись
  (`forbidden-*` для защищённых путей и устройств, `forbidden-write-dynamic` для `..`/glob);
  `flock -c`/`--command` даёт `unprovable-flock`; `openssl` с `-engine`, `-provider`,
  `-provider-path` или `-config` даёт `unprovable-openssl-module`.
- `let`, `declare`/`typeset`/`local`/`export`/`readonly` и `printf -v` дают
  `forbidden-shell-builtin` (shell-имена без `/` не исполняются как внешний бинарник);
  остальные имена из `unprovable.shell_names` отклоняются планировщиком `command`
  (`script_action_required:`).
- `sed` с `-f`/`--file` даёт `forbidden-sed-script`, `sed` с командами скрипта `e`, `s///e`
  даёт `forbidden-sed-exec`, с `w`/`W`/`s///w` — `forbidden-sed-write`; `sed -i` с обычным
  скриптом остаётся `mutate` и проверяется путями.
- `dd` с безопасным `of=` даёт `mutate` (путь проверяется планировщиком по таблице writes);
  `dd` с `of=` на устройство/защищённый путь, с `..`/glob, неизвестным операндом/ключом,
  пустым или повторным `of=` даёт `forbidden-dd`.
- Динамическая голова команды (`$CMD`, `$(...)` в позиции команды, `rm$IFS...`) даёт
  `unprovable-dynamic-command`.

Постоянный запретный набор (`forbidden`, правила `forbidden-*`):

- Следование и интерактив: `tail -f/-F/--follow` (`forbidden-tail-follow`), `journalctl -f/--follow`
  (`forbidden-journal-follow`), `watch` (`forbidden-watch`), `top` без `-b` (`forbidden-top`),
  `less`/`more`/`most`/`man`/`info`/`htop` и `systemctl help` (`forbidden-pager`),
  `vi`/`vim`/`nano`/`emacs`/`pico`/`ed` (`forbidden-editor`), `tmux`/`screen`
  (`forbidden-multiplexer`), `crontab -e` (`forbidden-crontab-edit`).
- Чтение со stdin без файла, пайпа, входа из редиректа или herestring, а также `select`, даёт
  `forbidden-stdin` (команды `cat`, `head`, `tail`, `wc`, `du`, `file`, `grep`, а также пути `/dev/stdin`, `/dev/fd/0`, `/proc/self/fd/0` и `-`).
- Остановка SSH: `systemctl stop|disable|mask|kill ssh|sshd`, `service ssh|sshd stop|disable`,
  `pkill`/`killall` по sshd, `killall5` дают `forbidden-stop-sshd`.
- `rm` с динамической, glob/brace, `~`, `..`, `.` или абсолютной целью (любой путь от `/`) и
  `--no-preserve-root` дают `forbidden-rm`; относительная цель без `..` остаётся `mutate`.
- `dd` с опасным/неизвестным `of=` (устройство, защищённый путь, `..`/glob, неизвестный
  операнд/ключ, пустой или повторный `of=`) даёт `forbidden-dd`; `mkfs`/`mkfs.*`/`mke2fs` дают `forbidden-mkfs`; `mkswap`, `wipefs`,
  `fdisk`, `sfdisk`, `gdisk`, `sgdisk`, `parted`, `blkdiscard`, `cryptsetup` дают `forbidden-disk`.
- Пользователи и права: `useradd`/`adduser`/`usermod`/`userdel`/`deluser`/`group*`/`gpasswd`,
  `addgroup`/`delgroup`, `passwd`/`chpasswd`/`chage`, `visudo`/`vipw`/`vigw`/`newusers` дают
  `forbidden-user-management`.
- `psql` в эффективном argv (после снятия обёрток `sudo`/`env`/`nice`/`timeout`/… ) —
  `forbidden` с правилом `forbidden-psql` из `internal/gate/psql.go` и причиной-подсказкой
  `use db_connect/db_query; change data via an sql_exec plan action`; правило окончательное и не
  ослабляется override/одобрением/заметкой. Отдельного тестового режима с отключением правила
  нет; `psql` всегда остаётся `forbidden-psql` и не входит в read-allowlist.
- База через оболочку: `dropdb`, `createdb`, `createuser`, `dropuser`, `mysql`,
  `mysqladmin`, `mariadb`, `mariadb-dump`, `mysqldump`, `sqlite3`, `redis-cli`, `mongo`, `mongosh`,
  `clickhouse-client`, `cockroach`, `sqlcmd`, `pg_dump`, `pg_dumpall`, `pg_restore` дают
  `forbidden-database`.
- Выход с target-хоста: `ssh`, `scp`, `sftp`, `mosh`, `sshpass`, `telnet`, `ftp`, `nc`, `ncat`,
  `netcat`, `socat`, `wget`, `rsync`, `sshfs` дают `forbidden-remote-access`; `curl` с прокси,
  `-L`/`--location`, `--connect-to`, `--resolve` или `--socks*` даёт `forbidden-curl-egress`.
- Перезагрузка и выключение: `reboot`, `shutdown`, `poweroff`, `halt` дают `forbidden-power`.
- Firewall: `iptables`/`ip6tables` с `-F`/`--flush`, `-X`/`--delete-chain`, `-P`/`--policy`,
  `iptables-restore`/`ip6tables-restore`, `nft flush|delete`, `ufw disable|reset` дают
  `forbidden-firewall`.
- Защищённые файлы (константы контракта, не раскладка сервера): запись в `sudoers`/`sudoers.d`
  (`forbidden-write-sudoers`), `.ssh/authorized_keys` (`forbidden-write-authorized-keys`),
  `/etc/shadow` (`forbidden-write-shadow`), `sshd_config`/`sshd_config.d`
  (`forbidden-write-sshd-config`), `/etc/passwd` (`forbidden-write-passwd`), `/etc/group`
  (`forbidden-write-group`), `/etc/gshadow` (`forbidden-write-gshadow`),
  `/etc/ld.so.preload` (`forbidden-write-ld-so-preload`) и приватные ключи хоста
  `/etc/ssh/ssh_host_*_key` (`forbidden-write-ssh-host-key`); пишущие команды включают
  `touch`, `mkdir`, `unlink`, `patch`, `truncate`, `shred`, `sed -i`, `cp`/`mv`/`install`/`ln`
  и `tee`; запись на устройство (`/dev/*` кроме `/dev/null`) даёт
  `forbidden-write-device`, в `/dev/tcp`/`/dev/udp` даёт `forbidden-network-device`, запись
  с динамической/glob-целью или содержащей `..` в пишущей команде даёт `forbidden-write-dynamic`
  (пути с `..` отклоняются до сопоставления с `protected_files`), `chmod`/`chown`/`chgrp`
  на `/`, с `..` или рекурсивно по системному корню даёт `forbidden-permission-system`.
- Пишущим считается редирект `>`, `>>`, `>|`, `&>`, `&>>`, `<>`, а также `>&` без номера fd
  с не-fd словом; `2>&1`, `>&2`, `>&-` это дублирование/закрытие fd. Запись в `/dev/null` не
  считается файловой; остальные пути `/dev/*` считаются устройствами.

Действие плана `file_write` дополнительно отклоняется планировщиком, если содержимое после
ведущих пробелов/BOM начинается с `#!` или содержит NUL (`script_action_required`/`schema_error`):
script-действия на target отключены, используйте `command`/`file_write`/`sql_exec`. Действие плана `file_write` проверяется `gate.ClassifyFileWritePath(path)`: путь обязан быть
абсолютным, без `NUL`, `..` и glob/brace; защищённые пути, устройства и `/dev/tcp` дают `forbidden`
с именем `invalid-write-path`, `forbidden-write-*`, `forbidden-network-device` или
`forbidden-write-device`; разрешённый путь даёт `mutate` с правилом `file-write`. `Result.Cause`
для файла — нормализованный путь (или имя правила, если путь пуст). Это лексическая
проверка; планировщик и исполнитель обязаны разрешать реальный путь на цели и писать без обхода
симлинков (`O_NOFOLLOW` или эквивалент), иначе `file_write` в `/tmp/link -> /etc/sudoers` обойдёт
запрет.

### Разбор argv команды (`command`)

`internal/gate` предоставляет доказательный разбор `command`-argv без обратного парсинга shell-строки:
`AnalyzeCommand(argv []string, stdin string, cwd string) CommandAnalysis` (пакетная функция,
`Engine.AnalyzeCommand`, `Reloader.AnalyzeCommand` с горячей перезагрузкой). `cwd` — известный cwd
target; пустое значение даёт fail-closed причину и `NeedsCwd=true` для относительных путей, после
чего планировщик читает `pwd` и повторяет разбор.

`CommandAnalysis`: `Original`, `Effective`, `Context` (эффективный `User`, `Sudo`, `Group`,
`PreserveEnv`, `Cwd`/`CwdRelative`, `PathMode` `ops|sudo|default`, `PathAmbiguous`, `EnvCleared`,
`Chroot`, `DefaultPath`), `Executables` (`ArgvIndex`, `Argv0`, `Role` `wrapper|command`, `Context`
каждого слота), `Targets []WriteTarget`, `Reasons []string` (короткие машинные причины
fail-closed), `StdinFed`, `Lookup`, `NeedsCwd`, `SensitiveReads []string` (пути чтения,
совпавшие с правилами `sensitive_reads`, для тега `secret_read` плана).

`WriteTarget`: `Command`, `Raw` (операнд как в argv), `Path` (абсолютный cleaned путь), `Op`
(`write|modify|remove|chmod|chown|chgrp|mkdir|link|move|move-src|install|truncate|shred|touch|patch`),
`FromStdin`, `Executable`, `Remove`, `Recursive`, `Candidates` (альтернативные абсолютные пути
назначения), `Relative`, `Device`, `Stream`, `LinkKind` (`symlink`/`hardlink` для `ln` и
link-форм `cp`), `Sources` (абсолютные разрешённые исходные операнды ссылки).

Разбор снимает обёртки (`sudo`, `env`, `nice`, `timeout`, `command`, `exec`, `builtin`, `busybox`,
`nohup`, `setsid`, `stdbuf`, `ionice`, `time`) рекурсивно до `wrappers.max_depth` с контекстом:
`sudo -u/--user`, `-g`, `-D/--chdir`, `-E`/`--preserve-env`, `env -C/--chdir`, `-i`,
`command -p`, `time -o FILE` (цель записи обёртки). `sudo -i/-s/--login/--shell`, `-e/--edit`,
`-R/--chroot`, `env -S/--split-string`, `env -u PATH`, `PATH=`/`LD_*`/`BASH_ENV`
(`env.unsafe_vars`), `busybox`, неизвестный флаг/значение обёртки и предел вложенности дают
fail-closed причину. `command -v/-V` и lookup-действия помечаются `Lookup` (исполнения нет).

Цели записи извлекаются по таблицам `writes` JSONC-политики:
- `tee` (`tee_flags`);
- `copy_like` (`cp`/`mv`/`install`/`ln`: `-t/--target-directory`, `-T`, `-d/--directory`,
  `--parents`, кандидаты `dest/base(src)`, источник `mv`, ссылка `ln`, exec-бит `install`;
  `ln` и `cp -s/--symbolic-link`, `cp -l/--link` заполняют `LinkKind`/`Sources`, неизвестный
  флаг — fail-closed причина);
- `simple_writers` (`truncate`, `shred`, `touch`, `mkdir`, `unlink`, `patch` только с `-o`,
  `patch -b/--backup` — bool, `patch -r`, `patch -d`; без `-o` — fail-closed);
- `sed` (`-i` файлы; `e`, `s///e`, `w`/`W`, `-f` дают fail-closed причину и цель `w`);
- `dd` (`dd_keywords`, `of=`, `if=/dev/stdin` → `FromStdin`);
- `output_writers` (`sort -o/--output`, `FromStdin` без файлов);
- `rm` (`rm_flags`, рекурсивность), `permissions` (`chmod`/`chown`/`chgrp`, `--reference`,
  `--from`, `mode_operand_commands`, exec-бит по `+x`/`X` или восьмеричному режиму).
Неизвестный флаг пишущей команды, пустой/с `..`/glob путь, относительный путь без cwd, пустой
или несколько операндов `dd`, кандидат с динамическим basename и непрозрачные формы из
`unprovable.opaque_writers` (`tar` с записью/распаковкой, `unzip`/`zip`/`cpio`/`bsdtar`/`gzip`,
`rsync`/`scp`/`sftp`/`git`/`make`/`xargs`, `find` с `-exec/-delete/-fprint*`, `curl`/`wget` с
файловыми флагами) дают fail-closed причину. Неизвестная команда вне таблиц остаётся без целей
и причин (граница держится резолвом ELF, путями и `WrittenPaths`); грамматика sed разбирается
консервативно в `internal/gate/sedscan.go`.

### Политика гейта

Таблицы, которые нельзя вывести из AST (пути, устройства, системные корни, защищённые файлы,
команды, флаги, stdin-ридеры, лимит обёрток), лежат в JSONC-лайт файле
`internal/gate/default_policy.jsonc` и встраиваются в бинарник как значения по умолчанию. Внешний
файл задаётся `gate_policy` и является полной политикой той же схемы (удобно копировать
`default_policy.jsonc` и править под задачу или стенд). Секции и ключевые поля:

- `urls`: `allowed_schemes`, `local_hosts`.
- `paths`: `safe_devices`, `safe_device_prefixes`, `device_prefixes`, `network_device_prefixes`,
  `system_roots`, `system_root_exceptions`, `protected_files` (правило и списки `exact`,
  `prefixes`, `suffixes`).
- `sensitive_reads`: `rules` — список правил `{"rule", "exact"?, "prefixes"?, "suffixes"?,
  "basenames"?, "mode": "plan"|"forbid"}`. `basenames` — glob по базовому имени (`path.Match`),
  путь нормализуется `path.Clean`; `forbid` сильнее `plan`. Встроенная политика содержит
  правила для `.env`/`.env.*`/`*.env`, `/etc/shadow` и `/etc/shadow-`, `/etc/gshadow` и
  `/etc/gshadow-`, `/etc/passwd` и `/etc/passwd-`, `/etc/group` и `/etc/group-`, `/etc/sudoers*`,
  `/root` и `/root/**`, `/var/backups/**`, `/proc/*/environ`, приватных SSH-ключей и типовых
  секретных файлов с режимом `plan`. Правило валидируется: непустое имя и шаблоны, известный режим, корректный
  glob, уникальное имя; ошибка останавливает загрузку (битый внешний файл не заменяет прошлый
  движок). Внешний `gate_policy` — полная замена: без раздела `sensitive_reads` правил нет.
- `env`: `unsafe_vars`, `safe_vars`, `safe_prefixes`.
- `stdin`: `stdin_paths`, `readers` (`command`, `pattern`, `pattern_flags`, `files0_flag`).
- `unprovable`: `commands`, команды особых проверок, `shells`, `interpreters`,
  `interpreter_prefixes`, `script_extensions`, списки флагов `find`/`find_write_flags`/`ip`/`nginx`/`flock`/`openssl`/`hash`,
  а также `shell_names` (опасные builtins/keywords для планировщика), `loader_prefixes`
  (`ld.so`/`ld-linux*`) и `opaque_writers` (`command` + `flags`/`words`; пустые списки значат
  любую форму команды).
- `interactive`: `flag_triggers`, `always`, `forbid_without_flags`.
- `commands`: `named` (правило, `names`, `prefixes`) и `curl_egress`.
- `ssh`: команды `systemctl`/`service`, действия, units, value-флаги, `kill_contains`, `help_*`.
- `firewall`: команды, флаги, слова `nft` и действия `ufw`.
- `writes`: `rm_command`, `rm_forbidden_flags`, `rm_flags`, `tee_command`, `tee_flags`,
  `copy_like`, `simple_writers`, `sed`, `permissions`, `output_writers`, `dd_command`,
  `dd_keywords`, `exec_dirs` (см. `internal/gate/default_policy.jsonc`; все пути и флаги —
  данные политики). Флаги команд задаются ролями `value_flags`, `optional_value_flags`,
  `bool_flags`; у `copy_like` link-семантика задаётся `symlink_flags`/`hardlink_flags`
  (`cp -s/--symbolic-link`, `cp -l/--link`, `ln -s/--symbolic`).
- `paths`: также `stream_devices`/`stream_prefixes` (потоки не являются файловой записью).
- `resolve`: `default_path` (PATH по умолчанию для `env -i`/`command -p`) и `max_symlinks`.
- Политика валидируется при загрузке: `exec_dirs`/`default_path` обязаны быть абсолютными,
  `max_symlinks > 0`, у `output_writers` и `opaque_writers` непустые обязательные поля, списки
  флагов не содержат пустых значений.
- `wrappers`: `max_depth` и секции `sudo`/`env`/`nice`/`timeout`/`command`/`exec`/`builtin`/`busybox`,
  а также необязательные `nohup`/`setsid`/`stdbuf`/`ionice`/`time` с `command`, `value_flags`,
  `optional_value_flags`, `bool_flags`, `actions`.

Формат файлов гейта:

- `default_rules.jsonc`, `default_policy.jsonc`, внешние `gate_rules`/`gate_policy` и примеры — JSONC-лайт:
  обычный JSON плюс комментарии `//`, `/* */` и trailing comma; однокавычные строки и прочие
  JSON5-вольности не разрешены. Комментарии внутри JSON-строк не считаются комментариями,
  незакрытый `/*` даёт ошибку разбора; переводы строк в комментариях сохраняются для номеров строк.
  Схема, `DisallowUnknownFields` и контроль лишних данных после JSON остаются строгими. Конфиг сервиса
  `AGENT_CONFIG` остаётся чистым JSON.

Загрузка и перезагрузка:

- `gate.LoadOverride(path)` и `gate.NewReloader(policyPath, rulesPath)` читают файлы; отсутствие
  файла означает встроенную политику/правила. Существующий нечитаемый или неразобранный файл
  (неизвестное поле, лишние данные, пустые обязательные значения) останавливает запуск сервиса.
- `gate.Reloader.Classify` проверяет mtime/размер файлов и перезагружает их без рестарта и
  перекомпиляции; `Reload()` делает это принудительно. При ошибке фоновой перезагрузки остаётся
  прошлый валидный движок, ошибка доступна в `LastError()`, предупреждения в `LastWarnings()`.
- `Classify`/`ClassifyFileWritePath` пакета используют встроенные политику и правила; для
  настроенного движка используйте `Reloader` или `Engine`. В коде остаются только generic-алгоритмы
  и стабильные имена правил из контракта, без списков путей, устройств, команд и флагов.
- На каждое правило встроенной политики и встроенных правил есть фикстура; тест падает при
  добавлении правила без фикстуры.

### Файл переопределения правил гейта

`gate_rules` (по умолчанию `<state dir>/gate-rules.jsonc`) читается при старте через
`gate.LoadOverride(path)`. Встроенный набор лежит в `internal/gate/default_rules.jsonc` и
встраивается в бинарник; файл переопределения использует ту же схему и JSONC-лайт формат (см.
«Политика гейта»). Полная схема показана в `internal/gate/default_rules.jsonc`, пример override:

```jsonc
// комментарии // и /* */ разрешены
{
  "read": [
    {"name": "systemctl-list-dependencies", "argv_prefix": ["systemctl", "list-dependencies"]}
  ],
  "mutate": [],
  "forbid": [
    {"name": "systemctl-reload-forbid", "argv_prefix": ["systemctl", "reload"]}
  ]
}
```

- Правило это объект с непустым `argv_prefix`. Первый токен сравнивается с командой, остальные
  литеральные токены ищутся по порядку, пропуская опции между ними (`systemctl --no-pager status`
  совпадает с `["systemctl", "status"]`).
- `name` необязателен; без него имя собирается из класса и `argv_prefix`. Имена правил уникальны
  внутри файла и по объединению со встроенным набором; дубликат имени это ошибка загрузки.
- Необязательные условия: `require_flags_any` (есть хотя бы один из флагов), `deny_flags` (нет ни
  одного), `deny_args` (нет ни одного аргумента, равного запрещённому или являющегося его непустым
  префиксом: так закрываются сокращения вроде `ip link s` → `set`), `min_args`/`max_args` (границы числа
  позиционных аргументов), `value_flags` (флаги, съедающие следующий аргумент),
  `url_value_flags` (то же, но значение является URL), `local_urls` (все URL-аргументы обязаны быть
  loopback со схемой `http`/`https`; внешний или не-HTTP URL делает команду `forbidden` с именем
  правила, отсутствие или динамический URL не дают правилу сделать команду `read`).
- Короткие флаги распознаются в группах (`-sx`), длинные как `--flag` и `--flag=value`; для
  длинных флагов совпадает любой непустой префикс, включая одну букву (`--f` совпадает с
  `--follow`), что консервативно ужесточает `deny_flags` и `require_flags_any`. В read-правиле с
  `deny_flags` неизвестный длинный флаг не даёт `read`. Однобуквенный дефис в многобуквенной
  форме вроде `-out` считается полным именем флага.
- Если у правила есть `require_flags_any`, `deny_flags` или `deny_args`, динамическое слово в
  аргументах делает правило неприменимым: подтвердить `read` по нему нельзя.
- Класс команды это максимум по сработавшим правилам и инвариантам AST; неизвестная команда
  получает `mutate`, ошибка разбора `forbidden`. Переопределение может ужесточать класс
  (`read` → `mutate` или `forbid`) и добавлять правила; оно не может снять постоянный запретный
  набор и недоказуемые конструкции. Только `read`-правила проверяются пробой по `argv_prefix`:
  если она даёт `forbidden`, правило игнорируется. `read`-правила для команд из постоянных таблиц
  политики (пишущие команды, недоказуемые, интерактивные, firewall, curl, именованные, обёртки) не
  принимаются, кроме `systemctl <подкоманда>` с непустым вторым токеном; `mutate`- и `forbid`-правила
  принимаются всегда. `forbid` применяется к полному argv до снятия обёрток, поэтому запрещает и
  `sudo <команда>`; `LoadOverride` возвращает предупреждения в `[]string` (его пишет в `slog`
  вызывающий слой).
- Встроенные правила содержат только стандартные формы команд Linux, без путей и имён сервисов
  конкретного сервера; особенности сервера оператор добавляет файлом `gate_rules`.
- Отсутствие файла по `gate_rules` означает отсутствие переопределения (возвращается встроенный
  движок). Существующий, но нечитаемый или неразобранный файл, лишние данные после JSON,
  неизвестное поле, правило без непустого `argv_prefix`, дубликат имени, пустой элемент списка или
  `min_args > max_args` останавливают запуск сервиса (сообщение содержит путь и причину).
- На каждое правило встроенного набора, пример переопределения из этого раздела и
  каждый именованный жёсткий запрет (`unprovable-*`, `forbidden-*`) есть минимум одна фикстура
  `{команда, ожидаемый класс/правило}`; файл, который оператор кладёт в рантайме, фикстур не
  требует. Правило встроенного набора без фикстуры валит тест.

## Адаптеры и интерфейсы

```go
// internal/target
type Command struct {
	Argv  []string
	Stdin []byte
}

type Result struct {
	ExitCode  int
	Stdout    []byte
	Stderr    []byte
	Duration  time.Duration
	Truncated bool
	TimedOut  bool
}

type Reader interface {
	Read(ctx context.Context, cmd Command) (Result, error)
}

type Executor interface {
	Exec(ctx context.Context, cmd Command) (Result, error)
}

// internal/target — опциональный потоковый адаптер (не расширяет Reader/Executor)
type Streamer interface {
	Stream(ctx context.Context, cmd Command, stdin io.Reader, stdout, stderr io.Writer) (Result, error)
}

// internal/db — раздельные read-only и мутирующий интерфейсы
type Reader interface {
	Discover(ctx context.Context, req DiscoverRequest) (DiscoverResult, error)
	Query(ctx context.Context, req QueryRequest) (QueryResult, error)
	Preview(ctx context.Context, req PreviewRequest) (Preview, error)
}

type Writer interface {
	Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error)
	Dump(ctx context.Context, req DumpRequest) (DumpResult, error)
	Restore(ctx context.Context, req RestoreRequest) (RestoreResult, error)
}

// internal/memory
type Memory interface {
	Notes(host string, limit int) ([]Note, error) // новейшие первыми: сначала пул host, затем общий
	Add(note Note) error
	HostKey(host string) (string, bool, error)
	PinHostKey(host, fingerprint string) error
}

// internal/orchestrator — единственный фасад для каналов
type TaskService interface {
	Create(ctx context.Context, text string) (domain.TaskID, error)
	List(ctx context.Context) ([]domain.TaskView, error)
	Get(ctx context.Context, id domain.TaskID) (domain.TaskView, error)
	Approve(ctx context.Context, id domain.TaskID, note string) error
	Reject(ctx context.Context, id domain.TaskID, reason string) error
	Reply(ctx context.Context, id domain.TaskID, text string) error
	Events(ctx context.Context, id domain.TaskID) (<-chan domain.TaskEvent, error)
	EventsAfter(ctx context.Context, id domain.TaskID, after int64) (<-chan domain.TaskEvent, error)
	EventHistory(ctx context.Context, id domain.TaskID) ([]domain.TaskEvent, error)
}
```

- `sshTarget` реализует `Reader`, `Executor` и `Streamer`: `golang.org/x/crypto/ssh`, ключ из `TARGET_SSH_KEY`,
  хост и пользователь из `TARGET_SSH_HOST`/`TARGET_SSH_USER`. Один SSH-сеанс на вызов, таймаут
  соединения 10s, ошибка транспорта — ошибка вызова (не пустой успех), ретраев внутри адаптера нет,
  несовпадение отпечатка ключа хоста фатально и не повторяется. `Read` ограничивает вывод
  `read_output_cap` (`Truncated`), по таймауту ставит `TimedOut` и код `124`.
- Контракт транспорта `command`: sshd исполняет квотированную строку `target.CommandLine(argv)`
  через login shell пользователя, поэтому `CommandLine` обязан сохранять все аргументы как
  данные (метасимволы, пробелы, `;`, `$`, кавычки, зарезервированные слова в аргументах), а
  `command`-действие плана исполняется только по `Preview.ResolvedArgv` с абсолютными путями
  проверенных ELF в позициях исполняемых слотов; входной `argv` остаётся в плане, хэше, эхе и
  журнале. Script-действия на target запрещены; сохранённые legacy-планы со `script` возвращают
  `script_disabled:` без запуска интерпретатора.
- `scriptedTarget` — фейк по транскрипту (команда → результат) для тестов; запрос вне транскрипта —
  ошибка, а не пустой успех.
- Тул-слой получает только `Reader`; `Executor` доступен лишь `internal/executor`.
- Журналирование команд адаптер не ведёт: это делает вызывающий слой.
- `db.Adapter`/`db.PostgresWriter`: `Reader` работает поверх `target.Reader`, `Writer` — поверх
  `target.Executor`+`target.Streamer`; PostgreSQL запускается только как `sudo -n -u <db_superuser>`
  (`psql`, `pg_dump`, `pg_restore`, `createdb`, `dropdb`) без пароля/DSN; `db` не импортирует
  `executor`/`agents`/`orchestrator` и не имеет вложенных подпакетов; тул-слой и планировщик
  получают только `db.Reader`, `db.Writer` — только `internal/executor`. SQL guard
  (`CheckRead`/`CheckWrite`) разбирает `pg_query_go/v6`, исполняет только `Deparse` и повторно
  разбирает каноническую строку. `psql` в bash остаётся `forbidden-psql`.

## Остаточные риски

- **Окно между preflight-проверкой и исполнением (TOCTOU).** Между проверкой пути/предусловий
  планировщиком или read-guard и отдельным SSH-вызовом (read-only `bash`, запуск команды,
  запись) остаётся теоретическое окно для параллельного процесса на target. Закрыть его
  полностью можно только fd-pinning/`openat2` или target-side песочницей, что недоступно через
  SSH-транспорт. Риск сужен закреплёнными предусловиями `binary_path`/`binary_sha256`/
  `binary_inode`/`binary_mode`, `write_path`/`write_identity`, каноническими путями
  `ResolvedArgv` и замком окна изменения; модель угроз — защита от ошибок и инъекций модели, а не
  от враждебного процесса с доступом к target. При инциденте разбор идёт по `journal.jsonl`,
  логам сервиса и target (`journalctl`/файлы).
- **Бэкап чувствительного `file_write` до одобрения.** Создаётся при подготовке плана, чтобы
  зафиксировать `content_sha256` и `Preview.Backup`; закрыт правами `0600`/`0700` в state volume.
  Если требуется не читать секрет планировщиком до approve, создание бэкапа нужно переносить в
  исполнитель.
- **Wall-clock сверка БД.** Сверка count/fingerprint идёт под блокировкой строк, но параллельный
  DDL или изменение схемы между preview и транзакцией не исключены; дополнительные риски —
  `sudo -u postgres` обходит права приложения/RLS, а автоматического отката по кнопке нет.

## Глоссарий

- `task_id` = `id` в `status` = поле `task` в журнале = десятичная строка (`"7"`).
- `plan_id` = `"<task>-<n>"`, `n` — 1-based счётчик принятых планов задачи (`"7-1"`).
- `plan_hash` — `hex(sha256(json.Marshal(actions)))`; одно имя ключа в плане, решении, `TaskView` и
  журнале (`hash` не используется).
- «замок окна изменения» (change lock) — мьютекс в исполнителе на адрес сервера: окно от первого
  `execute_plan_action` до конца следующей проверки идёт под ним, исследование — нет.
- «черновик плана» (draft) — накапливаемые `start_plan`/`add_actions` действия задачи до
  `finish_plan`; лежит в файле задачи, переживает рестарт.
- «пул одобренных действий» (approved pool) — записи `(plan_id, index)` одобренных планов со
  счётчиками исполнений; очищается по `plan_pool_reset_on_new_plan` или после `ok: true`.
- «конфиг» — JSON-файл по `AGENT_CONFIG`/`--config`; окружение — только секреты и контракт ТЗ.
- `<state volume>` — named volume `agent_state`, точка монтирования `/var/lib/agent`.
- владелец сессий ядра — константа `duty` (`UserID`), фронт — `agent` (`FrontID`).
