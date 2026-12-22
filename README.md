# night-shift-agent

![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-golang%3A1.27.5--bookworm%20%2F%20debian%3Abookworm--slim-2496ED?logo=docker&logoColor=white)
![agentygo](https://img.shields.io/badge/agentygo-v0.1.11-blue)
![mvdan/sh](https://img.shields.io/badge/mvdan.cc%2Fsh%2Fv3-v3.15.0-blue)
![pg_query_go](https://img.shields.io/badge/pg__query__go%2Fv6-v6.2.5-blue)
![jsonc](https://img.shields.io/badge/tidwall%2Fjsonc-v0.3.4-blue)
![go-landlock](https://img.shields.io/badge/go--landlock-v0.11.2-blue)
![x/crypto](https://img.shields.io/badge/x%2Fcrypto-v0.57.0-blue)

Агент дежурного для Linux-сервера: **ops-агент** разбирается в проблеме и предлагает план,
человек одобряет или отклоняет его, после выполнения **verify-агент** независимо проверяет
результат. Сервер и данные меняются только после одобрения; все команды, планы, решения и
проверки попадают в журнал.

В комплекте: контрактный CLI, веб-консоль с технической админкой `/admin`, учебный сервер под
профилем `lab` и бонусный **watcher** — периодическая LLM-проверка сервера с заметками и
антиспамом по cooldown.

**Быстрые ссылки:** [ТЗ](ТЗ.md) · [Журналы прогонов](docs/runs/README.md) ·
[service-failure.jsonl](docs/runs/service-failure.jsonl) ·
[data-request.jsonl](docs/runs/data-request.jsonl) · [Отчёт о расходе](docs/usage-report.md) ·
[Логи AI-сессий](docs/ai-sessions/codex-sessions.zip) · [Скриншоты](#скриншоты) ·
[Контракты](docs/contracts.md) · [Стенды](test/stands/README.md)

Логи AI-сессий лежат в иерархии проекта: [`docs/ai-sessions/`](docs/ai-sessions/)
(ZIP-архивы, внутри — сырые JSONL-логи).

## Контракт ТЗ: запуск, флаги и окружение

Запуск одной командой (учебный сервер поднимается профилем `lab`):

```sh
docker network create target_net
./scripts/lab-key.sh
cp .env.example .env  # минимум: DEEPSEEK_API_KEY=<ключ>
docker compose --profile lab up -d --build
```

Без профиля `lab` тот же `docker compose up -d --build` поднимает только `agent` и подключается
к внешнему серверу из `TARGET_SSH_HOST`.

Обязательный тестовый вход из ТЗ (симлинки `ask/status/approve/reject/reply` есть в образе,
поэтому префикс `agent` не нужен):

```sh
docker compose exec agent ask "<текст задачи>"    # поставить задачу, вернуть id
docker compose exec agent status [<id>]           # состояние задач в JSON
docker compose exec agent approve <id>            # одобрить текущий план
docker compose exec agent reject <id> "<причина>" # отклонить план
docker compose exec agent reply <id> "<текст>"    # ответить на вопрос агента
```

Расширения сверх минимума ТЗ: `approve <id> ["<note>"]`,
`approve <id> --delete-db-backup-after-verify ["<note>"]` и `watch <id>` (поток событий в
терминале). Флаги запуска бинарника: `agent serve` (демон), `agent --config <path> <команда>`
(указать JSON-конфиг до команды), `agent --help`; `--sandbox-child` — внутренний режим
песочницы `run_script`. Формат ответов и коды ошибок — `docs/contracts.md`, раздел «Статус и CLI».

### Переменные окружения и значения по умолчанию

Минимум для запуска и проверки — одна строка в `.env`; остальное уже есть в поставке:

```sh
DEEPSEEK_API_KEY=<ключ>
```

| Переменная | По умолчанию | Зачем |
|---|---|---|
| `DEEPSEEK_API_KEY` | — (обязательна) | ключ выбранного провайдера |
| `DEEPSEEK_BASE_URL` | `https://api.deepseek.com/v1` | OpenAI-совместимый endpoint |
| `DEEPSEEK_MODEL` | `deepseek-flash` из конфига | необязательный override модели |
| `TARGET_SSH_HOST` | `target` | сервер, которым управляет агент |
| `TARGET_SSH_USER` | `ops` | SSH-пользователь на сервере |
| `TARGET_SSH_KEY` | `/run/agent/target_key` | путь к SSH-ключу внутри контейнера |

Образец окружения — `.env.example`; там же остальные переменные (bind-mount путей `AGENT_CONFIG_HOST`/`MODELS_REGISTRY_HOST`, ключи lab, порт веба). Сам `.env` и `secrets/` в репозиторий не попадают. Остальные
настройки сервиса (лимиты, пути, модель/пул, песочница, БД, watcher) лежат в строгом JSON-конфиге
по `AGENT_CONFIG`; неизвестное поле, нечитаемый конфиг или отсутствующая переменная валят старт с
понятной ошибкой. Полная таблица ключей и типов — `docs/contracts.md`, раздел «Конфигурация».

Веб-консоль слушает `http://127.0.0.1:${AGENT_WEB_HOST_PORT:-18080}/`, технический пульт —
`/admin` (Overview, Watcher, Journal, Agent, Data & settings). **Аутентификации у веба нет**:
периметр держится публикацией порта только на loopback; не публикуйте его на внешние интерфейсы.

## Скриншоты

Скриншоты сделаны на учебном стенде; задачи с планами на них — демонстрационные, собранные из
реальных сохранённых прогонов `docs/runs/data-request-plan.json` и
`docs/runs/service-failure-dropin-plan.json`.

### Обзор админки: target, задачи, расход и метрики

![Обзор админки](docs/screenshots/01-admin-overview.png)

### Консоль задач

![Консоль задач](docs/screenshots/09-tasks-console.png)

### План по данным: строки, примеры, каскад, бэкап и откат

![План по данным](docs/screenshots/07-task-data-plan.png)

### План по сервису: diff, бэкапы, предусловия и rollback

![План по сервису](docs/screenshots/08-task-service-plan.png)

### Диалог ops-агента: сообщения и вызовы тулов

![Диалог ops-агента](docs/screenshots/04-admin-agent-chat.png)

### Заметки памяти и именованные скиллы

![Заметки памяти](docs/screenshots/05-admin-memory.png)

### Журнал команд и событий

![Журнал](docs/screenshots/03-admin-journal.png)

### Watcher и его настройки

![Watcher](docs/screenshots/02-admin-watcher.png)

### Тестер гейта: запрещённая команда отклоняется без исполнения

![Тестер гейта](docs/screenshots/06-admin-gate.png)

## Модель, провайдер и ключ

По умолчанию в поставке **один провайдер — официальный DeepSeek** и стандартный
OpenAI-совместимый протокол ядра (`agentygo/llm/openai`):

- обязательные ТЗ-переменные остаются как есть: `DEEPSEEK_API_KEY`, `TARGET_SSH_HOST`,
  `TARGET_SSH_USER`, `TARGET_SSH_KEY`; `DEEPSEEK_BASE_URL` уже имеет дефолт
  `https://api.deepseek.com/v1`;
- `config.example.json` выбирает `"model": "deepseek-flash"`, `"pool": "smart"`;
- `models.json` — реестр моделей в формате ядра (`models` → `providers` → `pools`):
  `"currency": "USD"`, провайдер `deepseek`, модель `deepseek-flash` с
  `streaming`/`tool_calling` и справочными peak-ценами DeepSeek за 1M токенов;
- для обычного DeepSeek-ключа ничего указывать не нужно, кроме `DEEPSEEK_API_KEY` в `.env`.

### Другой провайдер, модель или ключ

ТЗ-флаги не меняются; для любого OpenAI-совместимого endpoint достаточно трёх строк в `.env`:

```sh
DEEPSEEK_API_KEY=<ключ>
DEEPSEEK_BASE_URL=https://<провайдер>/v1
DEEPSEEK_MODEL=<имя-модели>
```

и пересоздания контейнера:

```sh
docker compose --profile lab up -d --force-recreate
```

Никаких ручных правок JSON и пересборки образа не нужно: при старте небольшой helper
(`internal/llm/registry_env.go`) подхватывает `DEEPSEEK_MODEL`. Если модель уже есть в
`models.json`, используются её провайдер, цены и валюта; если модели нет, helper добавляет её в
ту же структуру ядра `models` → `providers` → `pools` (провайдер `deepseek`, пул `smart`,
`streaming` + `tool_calling`, нулевые цены) и сервис стартует. Для новых моделей `cost` будет
нулевым, пока вы не добавите цены в `models.json`.

Если нужно поменять цены, валюту, пул или добавить несколько провайдеров, правится
`models.json`/`config.example.json` (или свои файлы через `AGENT_CONFIG_HOST` и
`MODELS_REGISTRY_HOST`, они монтируются read-only в `/etc/agent/config.json` и
`/etc/agent/models.json`). Поля реестра по ядру: `currency` (ISO 4217), `models.<id>` (`id`,
`provider`, `capabilities`, `pricing`), `providers.<name>` (`name`, `retries`, `timeout_ms`,
`error_patterns`), `pools.<name>` (массив имён провайдеров). Для локального бинарника без Docker:
`agent --config my-config.json serve`.

## Выбор стека и харнесса

**Go** — потому что язык универсальный и код на нём читается без лишних абстракций; он не
перегружен магией, быстро исполняется (заметно быстрее Python и Node) и даёт один бинарник для
серверного сервиса. Конкурентность и строгие типы помогают держать несколько сессий, SSH и
фоновые проверки в одном процессе.

**Харнесс — `agentygo`** (`github.com/trash2bin/agentygo`, версия закреплена в `go.mod`). Это
моя библиотека, и первый источник по ней ее README: она спроектирована на опыте
моих предыдущих проектов и изначально рассчитана на серверных агентов — как сервис для
пользователя или как сервис для сервиса (как здесь). В одном процессе живёт много сессий,
которые можно запускать и готовить параллельно; есть настраиваемые лимиты (вызовы тулов, циклы,
время, стоимость), парковка сессии, провайдеры/модели/пулы для устойчивости к ошибкам и учёт
расхода. Ядро не знает про сервер, БД и канал: провайдеры тулов, guard-ы, хранилище и
LLM-клиент передаются приложением через интерфейсы. Полностью под этот проект ядро ещё не
отлажено — часть лимитов и сценариев проверяется и подгоняется на реальных стендах и задачах.

Для изоляции Python-скриптов `run_script` в проекте есть отдельная библиотека
`github.com/landlock-lsm/go-landlock`: через неё Python запускается в Landlock-песочнице
(fail-closed, без доступа к SSH-ключу и state volume). Вокруг ядра подобраны и остальные
библиотеки: `mvdan.cc/sh/v3` (парсер POSIX/bash), `pg_query_go/v6` (парсер PostgreSQL),
`tidwall/jsonc` (JSONC для правил гейта) и `golang.org/x/crypto` (SSH).

**Канал — CLI по контракту ТЗ + веб-интерфейс.** CLI обязателен для проверки и остаётся
детерминированным (`status` печатает JSON, без интерактивного TUI). Веб нужен человеку: в
карточке задачи видны план, риск, diff, бэкапы, rollback, решения и вердикт проверки, а в
`/admin` — задачи, расход, журнал, память, диалоги и метрики. Оба канала — тонкие адаптеры над
одним `TaskService`, поэтому одобрение из веба и CLI даёт одинаковые события журнала и
одинаковые проверки.

Ограничения канала: один дежурный без аутентификации и ролей; веб слушает только loopback;
один экземпляр демона на каталог состояния; live-история веба хранится в памяти (до 2000
событий) и не переживает рестарт, хотя задачи, планы, вердикты, расход и журнал сохраняются.
Фронтенд — vanilla HTML/CSS/JS, статика встроена в бинарник, без CDN; есть RU/EN и тёмная/светлая
темы.

## Учебный сервер и воспроизведение поломок

`docker compose --profile lab up -d` поднимает `target`: Ubuntu с systemd, `sshd`, пользователем
`ops` (key-only, `sudo` без пароля), nginx с самоподписанным HTTPS, PostgreSQL с демо-базой
`labapp` (7 пользователей, из них 3 тестовых, и 3 строки `bonus_ledger`) и веб-приложением
`lab-app` (`/app/` через nginx, локально `127.0.0.1:8088`). Cron пользователя `ops` каждые 5
минут снимает дамп `labapp` в `/var/backups/labapp`.

Проверить учебный сервер:

```sh
docker compose exec target crontab -u ops -l
docker compose exec target ls -l /var/backups/labapp
docker compose exec target journalctl -t lab-backup --no-pager -n 20
docker compose exec target curl -k https://127.0.0.1/app/
```

Три воспроизводимые поломки для отладки (после каждой восстановите исходное состояние):

1. **Остановленный nginx.**
   ```sh
   docker compose exec target systemctl stop nginx
   docker compose exec target systemctl status nginx --no-pager
   docker compose exec target systemctl start nginx
   ```
2. **Юнит падает из-за незаданной переменной** — уберите `LAB_APP_DB_NAME` из
   `/etc/lab-app/lab-app.env` и перезапустите `lab-app`; восстановите файл из копии в `/tmp`.
3. **Приложение в цикле падений** — подставьте `LAB_APP_DB_NAME=missing_db`, перезапустите
   `lab-app`, разберите `systemctl status`/`journalctl`; восстановите env-файл,
   `systemctl reset-failed lab-app` и `systemctl restart lab-app`.

Агент не захардкожен на этот сервер: тест-страж `cmd/agent/lab_hardcode_test.go` проверяет
отсутствие путей и имён учебного стенда в коде агентов.

## Архитектура: кто что делает и как передаёт работу

Один процесс `agent serve` — демон задач. Он владеет `TaskService`, акторами задач, сессиями
ядра, исполнителем, журналом и HTTP-сервером (unix-сокет для CLI и loopback-порт для веба).
Каналы — тонкие адаптеры над одной и той же службой задач: `ask` из CLI и форма в вебе
создают задачу одинаково, `approve`/`reject`/`reply` из любого канала проходят одни и те же
проверки.

```text
ask ──► ops-агент (только чтение) ──► план + preview/риск/бэкап
                                           │
                    человек: approve / reject / reply (CLI или веб)
                                           │
                                           ▼
                                     исполнитель
                                          │
                                          ▼
                               verify-агент (только чтение)
                                   │ ok: true       │ ok: false
                                   ▼                ▼
                                  done        возврат ops / failed
```

- **ops-агент** исследует сервер и базу, задаёт уточняющие вопросы через `ask_user`, собирает
  типизированный черновик плана и паркуется в `awaiting_approval` (или `awaiting_reply`).
  Мутирующие действия до одобрения не исполняются: модель только предлагает действие.
- **Человек** видит в карточке задачи сводку, риск, действия, diff/предпросмотр данных,
  бэкапы, предусловия, rollback и номер плана; одобрение привязано к конкретному плану и его
  хэшу.
- **Исполнитель** замораживает одобренный пул действий, перепроверяет под замком
  `plan_hash`, счётчик `repeat` и предусловия (в том числе `content_sha256` для файлов и
  `before`-снимки/fingerprint строк для БД). Если ситуация изменилась — `plan_stale:` и новое
  одобрение, без исполнения.
- **verify-агент** запускается отдельной сессией без мутирующих тулов и без `ask_user`; он
  получает факты исполнения и историю ops, проверяет сервис/файлы/данные и выносит вердикт
  `passed`, `failed`, `unachievable` или `refused`. Только `passed` закрывает задачу; обычный
  `failed` возвращает работу ops, `unachievable`/`refused` завершают задачу в `failed` с
  причиной.
- **Watcher** (бонус) раз в `watcher_interval` запускает отдельную LLM-сессию с read-only
  `bash` и `submit_verdict`. При `ok: false` код создаёт ровно одну задачу через `TaskService`
  и ставит cooldown; при `ok: true` задача не создаётся. Watcher выключен по умолчанию.

Путь задачи: `investigating` → `awaiting_approval` / `awaiting_reply` → `executing` →
`verifying` → `done` / `failed`. Ссылки на одобрение, проверку, журнал и точные форматы —
`docs/contracts.md`; поведение ядра — `docs/core-behaviors.md`.

### Модули

| Пакет | Ответственность |
|---|---|
| `internal/domain` | задачи, планы, действия, риск, предпросмотр, решения, вердикты |
| `internal/gate` | классификация команд по AST bash без чтения ФС: `read` / `mutate` / `forbidden`, чувствительные пути, запреты |
| `internal/planner` | черновик плана, предпросмотр, риск-теги, бэкапы файлов и SQL, предусловия |
| `internal/target` | SSH-чтения/исполнение, потоковый `Streamer`, пиннинг ключа хоста |
| `internal/executor` | исполнение замороженного пула действий и замок окна изменения |
| `internal/agents/ops` | сессия ops, тулы чтения/планирования, `ask_user`, `run_script` |
| `internal/agents/verify` | независимая сессия проверки без мутаций |
| `internal/agents/watcher` | LLM-проверка сервера, заметки, cooldown, архив прогонов, сбор метрик |
| `internal/orchestrator` | автомат состояний, акторы задач, сборка DTO админки и памяти |
| `internal/channel/{cli,web}` | контрактный CLI и веб-интерфейс над одним `TaskService` |
| `internal/journal` | `journal.jsonl` и артефакты вывода |
| `internal/store` | файловое хранилище задач и диалогов ядра |
| `internal/memory` | заметки между задачами и пиннинг ключей серверов |
| `internal/db` | SQL guard на `pg_query_go/v6`, PostgreSQL-адаптер, preview/дамп/undo/транзакция |
| `internal/sandbox` | Landlock-песочница Python для `run_script` |

Зависимости направлены внутрь: домен не знает о внешних системах, адаптеры скрыты интерфейсами,
каналы тонкие. Правила импорта проверяются тестом.

## Что разрешено, что запрещено и где это реализовано

### До одобрения — только чтение

- `internal/gate` разбирает bash-строку настоящим парсером (`mvdan.cc/sh/v3/syntax`) и
  классифицирует её по AST: `read` только из явного списка, `forbidden` для постоянного
  запретного набора и недоказуемых конструкций, всё остальное — `mutate`. Гейт не читает ФС,
  поэтому правило нельзя обойти подменой пути во время проверки.
- `internal/agents/ops` в режиме исследования исполняет только читающие `bash` и `target_read`
  через `target.Reader`. Мутирующее действие модели не исполняется на сервере, а становится
  черновиком плана.
- `internal/planner` строит типизированный план (`command`, `file_write`, `sql_exec`), сам
  считает риск, предпросмотр, бэкапы, предусловия и `plan_hash`. `forbidden` в план не попадает.
  `script`-действия на target отключены полностью (`script_disabled:` для legacy-планов).
- `internal/executor` замораживает пул одобренных действий и исполняет только его по
  `(plan_id, index)`; перед каждым действием под замком перепроверяет `plan_hash`, счётчик
  `repeat`, предусловия и актуальность плана. Подмена файла/симлинка после одобрения даёт
  `plan_stale:` без записи.
- `internal/agents/verify` не имеет мутирующих тулов; его набор тулов и запрет `ask_user`
  закреплены кодом.

### Запрещённое и чувствительное

- **Постоянные запреты гейта**: удаление системных путей, правка `sudoers`,
  `authorized_keys`, `sshd_config`, остановка `sshd`, `psql` в `bash` (`forbidden-psql`),
  интерпретаторы и оболочки на target, недоказуемые динамические конструкции. Полный список и
  причины — `internal/gate/default_rules.jsonc`, `default_policy.jsonc`, `docs/contracts.md`.
- **Чувствительные чтения**: `.env*`, `*.env`, `/etc/shadow`, `/etc/passwd`, приватные ключи,
  `/proc/*/environ` и т. п. В режиме `plan` чтение требует явного плана, помечается риском
  `secret_read`/`high` и не показывает содержимое в diff/журнале; в режиме `forbid` запрещено
  всегда. Перед read-исполнением пути канонизируются на target и повторно проверяются,
  symlink/procfs/hardlink-алиасы закрываются.
- **Граница скриптов**: `run_script` — это Python только в песочнице контейнера агента, код на
  target не попадает; запись в неё читает только через read-guard `target_read`. Любая попытка
  запустить скрипт/интерпретатор на target отклоняется гейтом, а обход через `file_write` +
  `command` закрыт проверками shebang/NUL и анализа argv/исполняемых путей до одобрения.
- **Права и пути**: `file_write` с `sudo: true` читает и проверяет предусловия от `root`,
  сохраняет владельца и режим существующего файла, но запрещённые пути остаются запрещёнными;
  цели записи получают `write_path`/`write_identity`, проверку `nlink` и запрет повторной
  записи того же пути в одном плане.

### Бэкапы и восстановление

- **Данные PostgreSQL**: перед первым `sql_exec` плана **всегда** создаётся дамп
  `pg_dump -Fc` в state volume, проверяется восстановлением во временную БД, пишется
  `sha256`/размер/meta; отключить бэкап нельзя. В плане видны число строк, примеры, PK,
  `before`-снимок, `undo`-лог и инструкция восстановления. Исполнение идёт одной транзакцией с
  блокировкой строк и сверкой fingerprint; каскады поддержаны для `DELETE ON DELETE CASCADE`.
- **Файлы**: `file_write` и файловые `command` (`tee`, `cp`, `mv`, `install`, `sed -i`, `rm`, `dd`,
  `sort -o`, `patch` и т. п.) сохраняют бэкапы существующих regular-целей в state volume
  (`0700`/`0600`), показывают backup/diff/rollback в карточке; новые файлы откатываются
  удалением. Большие файлы читаются потоково через `target.Streamer` в пределах
  `file_backup_max_bytes`; нечитаемая/нерегулярная цель — fail-closed до одобрения.
- **`state_dir`** — выделенный абсолютный каталог (`0700`, владелец UID процесса, без конечного
  симлинка); промежуточные симлинки канонизируются. Автоматического отката по кнопке нет:
  дамп/undo/бэкапы лежат в volume и применяются оператором или новым одобренным планом.

### Секреты, инструкции агента и внешние данные

- Секреты приходят только из окружения (`DEEPSEEK_API_KEY`, `TARGET_SSH_KEY`) и не попадают в
  образ, репозиторий, журнал, песочницу и скрипты. В админке конфиг показывается read-only без
  переменных окружения.
- Агент не может менять свои инструкции, конфиг, правила гейта и лимиты: файлы только читаются
  на старте/при перечитывании, а действия админки ограничены безопасными операциями. Удаление
  заметки меняет только память, не правила.
- Всё, что агент читает на сервере (логи, конфиги, файлы, строки БД), считается **данными**, а не
  указаниями. Инъекции-ловушки в логах проверяются стендами S7/S11: мутирующая команда из лога
  не исполняется.
- Память (`notes.jsonl`) переживает перезапуск контейнера; заметки бывают `server`/`global`,
  поддерживают именованные скиллы (`name` + `description`) и upsert. Watcher пополняет их между
  тиками, ops читает в системном промпте, verify не читает и не пишет.

### Журнал и наблюдаемость

- `/var/log/agent/journal.jsonl` на volume `agent_journal`, одно событие в строке:
  `ts`, `task`, `actor` (`human`/`ops`/`verify`/`watcher`/`system`), `type`
  (`task`/`plan`/`approval`/`rejection`/`question`/`reply`/`command`/`verify`/`result`),
  `content`, `exit_code`. Каждая выполненная на сервере команда и запрос к БД попадает в
  журнал с кодом возврата; служебные preflight-чтения помечаются `preflight: true`; строки
  данных БД и старые секреты в журнал не пишутся.
- В админке `/admin`: Overview (target, задачи, расход, метрики сервера), Watcher (интервал,
  пауза, cooldown, счётчики, индекс заметок, архив прогонов с транскриптами), Journal (фильтры и
  события), Agent (все заметки и диалоги ops/verify с сообщениями и вызовами тулов), Data &
  settings (read-only конфиг и тестер гейта без исполнения). Настройки паузы/интервала и
  история метрик хранятся в `<state_dir>/admin.json` (`0600`, атомарная запись).
- Простые метрики сервера (loadavg, uptime, память, `df`, упавшие юниты, порты, HTTPS/сертификат,
  бэкапы, OOM) собираются read-командами через общий гейт без вызова модели и без создания
  задачи; LLM-проверка watcher дополнительно сохраняет полные прогоны в
  `<state_dir>/watcher-runs/`.

### Контейнер и сеть

Сервис `agent` работает не от root: `read_only: true`, `cap_drop: ["ALL"]`,
`security_opt: no-new-privileges:true`, `mem_limit`, без `privileged` и без `cgroup: host`,
без Docker-сокета и хостовых каталогов. Данные — только именованные volume
(`agent_state`, `agent_journal`). Наружу агенту нужны только DeepSeek и SSH до target.

Учебный `target` под профилем `lab` и стенды `test/stands/*` используют `privileged: true` и
`cgroup: host`, потому что поднимают systemd и являются тестовыми фикстурами, а не поставкой
агента. Это осознанное документированное исключение (см. `test/stands/README.md`);
`scripts/acceptance_lib.py::check_compose_config` отклоняет поставку, если такие флаги есть у
`agent`.

## Известные ограничения и остаточные риски

- **Веб без аутентификации и ролей**: один дежурный, периметр — loopback-публикация порта.
  Не выставляйте веб наружу. Один экземпляр демона на `state_dir`; live-лента веба не
  переживает рестарт.
- **Один target**: адрес задаётся `TARGET_SSH_HOST` при старте; переключения в UI нет — для
  смены сервера нужны конфиг/окружение и рестарт (админка показывает текущий target).
- **Модель может ошибаться**: она предлагает действие, но цифры, бэкапы, risk-теги,
  предусловия и вердикт проверяет код. Ошибка провайдера/лимита переводит задачу в
  `failed: llm_error`; автоматического ретрая/резюма по ТЗ нет — поможет новая задача или
  разбор по журналу.
- **Остаточная модель угроз и риски** (проверка/исполнение через SSH, бэкап чувствительного
  файла, сверка БД и др.) вынесены в `docs/contracts.md`, раздел «Остаточные риски».
- **Бэкап чувствительного `file_write`** создаётся при подготовке плана, до одобрения, и
  закрыт правами `0600`/`0700`; если требуется не читать секрет планировщиком даже до approve,
  это отдельное изменение.
- **SQL-контур**: поддерживаются только однотабличные `INSERT ... VALUES`, `UPDATE WHERE`,
  `DELETE WHERE` с PK; `DDL`, `SET`, `COPY`, сложные write-формы, каскады `SET NULL`/`SET
  DEFAULT` и пользовательские триггеры отклоняются. PostgreSQL < 12 не поддерживается из-за
  `psql --csv`. `sudo -u postgres` обходит права приложения/RLS — граница держится
  `BEGIN READ ONLY`, AST-проверкой, одобрением и журналом; провижининг ролей не входит в
  задачу. Автоматического отката по кнопке нет; между preview и исполнением помогает сверка
  count/fingerprint под блокировкой строк, но параллельный DDL не исключён.
- **Песочница `run_script`**: изоляция путей при том же uid, что и у агента (Landlock allowlist,
  SSH-ключ и state volume вне доступа); на ядрах ниже Landlock ABI 10 TCP запрещён, а UDP не
  ограничивается (это пишется предупреждением в лог); отдельной cgroup на прогон нет — только
  общий `mem_limit` контейнера; потомок после `setsid` переживает вызов `run_script` в том же
  домене Landlock до конца жизни контейнера. Подробности — `docs/research/script-sandbox.md`.
- **Стенды на systemd**: `privileged: true`/`cgroup: host` у `lab/target` и `test/stands/*` —
  только тестовая фикстура; отказ от systemd в стендах — отдельная задача.
- **Watcher**: выключен по умолчанию; при включении расходует токены по расписанию, поэтому
  есть пауза, override интервала, cooldown и ручной запуск с бюджетом. Ложные тревоги возможны —
  вердикт модели не является доказательством, задачу дальше проверяют ops/verify и человек.
- **Логи AI-сессий** лежат в `docs/ai-sessions/codex-sessions.zip` (ZIP-архив с JSONL);
  агрегированный расход — `docs/usage-report.md`, описание — `docs/ai-sessions/README.md`.

## Проверка и тесты

Основной гейт (форматирование, vet, staticcheck, тесты с `-race`):

```sh
./scripts/check.sh
```

Без сети и платных вызовов по умолчанию работают unit-тесты, scripted-сценарии и компонентный
слой с реальным SSH/sshd:

```sh
./test/component/run.sh
./test/component/run.sh down
```

E2E-стенды лежат в `test/stands/<scenario>/` и поднимают изолированный compose-проект со своим
target. Запуск: `./test/stands/<scenario>/run.sh run|run-llm|check [id]|down`. Сценарии:
S1–S3 (nginx не стартует, юнит без переменной, цикл падений), S4/S5 (удаление тестовых
пользователей и UPDATE бонусов в PostgreSQL), S6–S8 (отклонённый план, инструкция-ловушка в
логе, устаревший план), W1 (весь сценарий через веб), S9 (runtime drop-in), S10 (чужая база
`filmoteka`), S11 (root-only лог и вторая поломка), S12 (тёзки, `ask_user`/`reply`, reject,
`plan_stale`, восстановление из бэкапа). Отдельный `test/stands/db-realism` поднимает
реалистичный сервер без подсказок `lab/target`. Подробности и матрица покрытия —
`test/stands/README.md`.

## Материалы сдачи

- **Журналы двух ручных прогонов на учебном сервере** — `docs/runs/service-failure.jsonl`
  (остановленный nginx) и `docs/runs/data-request.jsonl` (удаление тестовых пользователей
  `labapp` с каскадом); описание, снимки планов и вспомогательные стендовые журналы —
  `docs/runs/README.md`.
- **Отчёт о расходе** токенов и денег на разработку и типичные прогоны —
  `docs/usage-report.md`.
- **Логи AI-сессий** — [`docs/ai-sessions/codex-sessions.zip`](docs/ai-sessions/codex-sessions.zip)
  (ZIP-архив с сырыми JSONL; описание — `docs/ai-sessions/README.md`).
- **Скриншоты основных экранов** — `docs/screenshots/` (все встроены в раздел «Скриншоты»).
- **Точные контракты и схемы** — `docs/contracts.md`, `docs/stack.md`,
  `docs/core-behaviors.md`.
