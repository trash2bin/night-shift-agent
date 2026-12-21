# night-shift-agent

Агент дежурного: обслуживает Linux-сервер по просьбам оператора, изменения — только через
одобренный человеком план.

## Ядро agentygo

Проект собирается на `github.com/trash2bin/agentygo`; версия закреплена в `go.mod`. Локальная
копия ядра подключается через `go.work` только на время разработки; в репозиторий `go.work` не
коммитится. После изменения зависимостей или правок в ядре проверяйте
`GOWORK=off go mod tidy -diff` — вывод должен быть пустым.

## Запуск

Нужны Docker с Compose, созданная внешняя сеть `target_net`, ключ SSH для `ops` и `.env` с
секретами (образец — `.env.example`, сам `.env` в репозиторий не попадает). Для учебного
стенда ключ создаётся `./scripts/lab-key.sh`; для Polza в `.env` задаётся
`DEEPSEEK_BASE_URL=https://polza.ai/api/v1`, ключ модели — `DEEPSEEK_API_KEY`.

```sh
docker network create target_net
./scripts/lab-key.sh
cp .env.example .env   # заполните DEEPSEEK_API_KEY, DEEPSEEK_BASE_URL, пути ключей
docker compose --profile lab up -d --build
docker compose exec agent status
docker compose exec agent ask "Сайт на localhost не отвечает по HTTPS. Найди причину и почини."
```

Без профиля `lab` поднимается только `agent` (он подключается к внешнему серверу из
`TARGET_SSH_HOST`); профиль `lab` добавляет учебный `target`. Сервис `agent` в поставке
непривилегированный: `read_only: true`, `cap_drop: ["ALL"]`, `no-new-privileges:true`, без
`privileged` и без `cgroup: host`; `scripts/acceptance_lib.py::check_compose_config` отклоняет
поставку с `privileged: true` или `cgroup: host` у `agent`. Учебный `target` под профилем
`lab` и `test/stands/*` используют `privileged: true`/`cgroup: host`, потому что поднимают
systemd и являются тестовыми фикстурами, а не поставкой агента; это документированное
исключение (см. `test/stands/README.md`), отказ от него — отдельный change с заменой
systemd-стендов. Веб-консоль доступна на
`http://127.0.0.1:18080/` (`AGENT_WEB_HOST_PORT` меняет порт на хосте). Контрактный CLI
работает через unix-сокет контейнера:

```sh
docker compose exec agent ask "текст задачи"          # печатает id и выходит
docker compose exec agent status [<id>]               # детерминированный JSON
docker compose exec agent watch <id>                  # поток событий задачи
docker compose exec agent approve <id> [--delete-db-backup-after-verify] ["<note>"]
docker compose exec agent reject <id> "<reason>"
docker compose exec agent reply <id> "<text>"
```

Форма команд совпадает с `ТЗ.md`: `docker compose exec agent <cmd>` работает без префикса `agent`
благодаря симлинкам `ask`, `status`, `approve`, `reject`, `reply`, `watch` в `/usr/local/bin`;
форма `docker compose exec agent agent <cmd>` тоже поддерживается. `approve` с заметкой и флагом
удаления бэкапа БД и `watch <id>` — расширения сверх минимального ТЗ: заметка человека сохраняется
в решении и журнале, `watch` показывает ход задачи в терминале теми же событиями, что и веб.
Формат ответов и коды ошибок — `docs/contracts.md`, раздел «Статус и CLI».

## Архитектура

Один процесс `agent serve` — демон задач: он владеет `TaskService`, акторами задач,
сессиями ядра `agentygo`, исполнителем, журналом и HTTP-сервером (unix-сокет для CLI и
loopback-порт для веба). Пакеты разделены по границам ответственности: `internal/domain` —
данные плана, задачи и журнала; `internal/gate` — классификация команд по AST без чтения ФС;
`internal/planner` — черновик, предпросмотр, риск, бэкапы; `internal/target` — SSH-чтения и
исполнение; `internal/executor` — замороженный пул одобренных действий и замок окна изменения;
`internal/agents/{ops,verify}` — сессии модели и их тулы, `internal/agents/watcher` — LLM-проверка с заметками/вердиктом и пассивный сбор простых метрик; `internal/orchestrator` — автомат
состояний, акторы и сборка DTO технической админки; `internal/channel/{cli,web}` — тонкие адаптеры над службой задач и админ-страницей;
`internal/journal`, `internal/store`, `internal/memory` — персистентность; `internal/sandbox` —
Landlock-песочница `run_script`; `internal/db` — SQL guard (`pg_query_go/v6`), PostgreSQL-адаптер
через `target.Reader`/`Streamer`, preview/fingerprint, дамп/восстановление, undo и интерактивная
транзакция `sql_exec`. Зависимости направлены внутрь: домен не знает о внешних
системах, адаптеры скрыты интерфейсами, правила импорта проверяет тест.

Путь задачи: `investigating` → (`awaiting_approval`/`awaiting_reply` при парковке) →
`executing` по первому `execute_plan_action` → `verifying` после ответа модели без тулов.
Ссылки на одобрение, проверку и журнал описаны в `docs/contracts.md` и
`openspec/changes/ops-verify-agents/design.md`.

## Сборка и зависимости

SQL guard использует `github.com/pganalyze/pg_query_go/v6` (cgo); в build-стадии `Dockerfile`
установлены `gcc`/`libc6-dev` и `CGO_ENABLED=1`, бинарник динамически связан с libc. Runtime-образ
остаётся `debian:bookworm-slim` без компилятора и без `psql`; новых сервисов, образов и сетевых
зависимостей в compose нет. Версии зависимостей закреплены в `go.mod`; выбор библиотек —
`docs/stack.md`.

## Харнесс и канал: выбор и ограничения

Харнесс — `github.com/trash2bin/agentygo` с закреплённой в `go.mod` версией `v0.1.10`;
LLM-провайдер — `agentygo/llm/openai` (DeepSeek/Polza), реестр моделей — `models.json` с
ценами и валютой. Модель не получает прямого доступа к серверу: она только предлагает
данные плана и вызывает ограниченный набор тулов; все проверки и исполнение — код приложения.

Канал человека — два адаптера над одним `TaskService`: контрактный CLI и веб-интерфейс.
Ограничения первой поставки: один дежурный без аутентификации и ролей (веб слушает только
loopback); один экземпляр демона на каталог состояния; live-история веба хранится в памяти
(до 2000 событий) и не переживает рестарт, хотя план, вердикт, `usage` и журнал команд
сохраняются; бонусный наблюдатель (`watcher`) — периодическая LLM-проверка сервера с заметками-скиллами и вердиктом, выключен по умолчанию и включается `watcher_enabled`; доступ к данным PostgreSQL
идёт только через `db_connect`/`db_query` и план `sql_exec`, а `psql` в `bash` запрещён гейтом
(`forbidden-psql`). Подробности ограничений веба — раздел ниже, работа с данными — раздел
«Данные PostgreSQL».

## Что разрешено и запрещено и где это реализовано

- **До одобрения — только чтение.** `internal/agents/ops` исполняет читающие `bash` через
  `target.Reader`; мутирующие действия модели не исполняются, а собираются в черновик плана.
  Неизвестная команда классифицируется `mutate`, а не `read`.
- **Гейт команд** (`internal/gate`, правила и политика в `default_rules.jsonc`/
  `default_policy.jsonc`, переопределение — `gate_rules`/`gate_policy`) по AST bash:
  `forbidden` для постоянного запретного набора (удаление системных путей, `forbidden-psql` для
  `psql` с подсказкой тулов, остальные клиенты БД, правка `sudoers`/`authorized_keys`/`sshd_config`,
  остановка `sshd`, и т.д.),
  недоказуемых конструкций и динамических оболочек; `read` только из явного списка.
- **План — типизированные данные** (`internal/planner`): `command`, `file_write` и `sql_exec`;
  риск, предпросмотр, бэкап, откат и `plan_hash` считает код; `forbidden` в план не попадает.
  Script-действия на target запрещены, обход через `file_write` + `command` закрыт (см. раздел
  «Граница скриптов на target»).
- **Одобрение и исполнение** (`internal/executor`, `internal/orchestrator`): исполняется
  замороженное действие из пула по `(plan_id, index)` с перепроверкой `plan_hash`, счётчика
  `repeat`, предусловий и замка окна изменения; человек может отклонить план с причиной или
  одобрить с заметкой. Одобрение попадает в журнал раньше первой мутации.
- **Проверка** (`internal/agents/verify`): отдельная сессия без мутирующих тулов, без
  `ask_user`, с доступом к фактам исполнения и истории ops; вердикт имеет исход
  `passed`/`failed`/`unachievable`/`refused`. `passed` закрывает задачу, обычный `failed`
  возвращает работу ops, а `unachievable`/`refused` (с `ok: false` и замечаниями) завершают
  задачу в `failed` с отдельной причиной без нового хода ops.
- **`run_script`** — изолированная песочница Python в контейнере агента (`internal/sandbox`,
  Landlock V4 fail-closed, rlimits, очищенное окружение); на target её код не попадает.
- **Секреты** — только из окружения (`DEEPSEEK_API_KEY`, `TARGET_SSH_KEY`); они не попадают
  в журнал, песочницу и скрипты. Полный перечень инвариантов и точные схемы —
  `docs/contracts.md`, `openspec/changes/ops-verify-agents/specs/`.

## Окружение и JSON-конфиг

Окружение процесса содержит только секреты и контрактные переменные: `DEEPSEEK_API_KEY`,
`DEEPSEEK_BASE_URL`, `TARGET_SSH_HOST`, `TARGET_SSH_USER`, `TARGET_SSH_KEY`, `AGENT_CONFIG`
(а также compose-переменные `TARGET_SSH_KEY_HOST`, `LAB_SSH_PUBKEY_HOST`,
`AGENT_WEB_HOST_PORT`, которые читает compose, а не процесс). Все настройки сервиса — лимиты,
пути, модель/пул, сокет, параметры песочницы и пула планов — лежат в строгом JSON-конфиге по
`AGENT_CONFIG` (по умолчанию `/etc/agent/config.json`; флаг `--config <path>` указывается до
подкоманды); пример — `config.example.json`. Неизвестное поле, нечитаемый файл, отсутствующая
переменная окружения или неизвестная модель/пул валят старт с указанием пути/поля/переменной.
Модель и пул должны присутствовать в реестре `model_registry` (`models.json`); цены, валюта
(`currency`) и потолок `session_max_cost_usd` берутся оттуда. Полная таблица ключей и
значений по умолчанию — `docs/contracts.md`, раздел «Конфигурация».

## Watcher: периодическая LLM-проверка сервера

`internal/agents/watcher` по умолчанию выключен (`watcher_enabled: false`). При включении он раз в
`watcher_interval` (дефолт `15m`) запускает LLM-сессию проверки сервера: модель сама выбирает
read-only команды через тул `bash` (общий гейт и `ReadGuard`, журнал с `actor: watcher`,
`task: "0"`), сама решает, всё ли в порядке, и вызывает `submit_verdict` (`ok`, `summary`, `task`).
Зашитого списка команд или симптомов для запуска модели нет. Если модель подтверждает проблему
(`ok: false`), код создаёт ровно одну задачу через `TaskService.Create` и ставит
`cooldown_until = now + watcher_cooldown`, чтобы фоновые тики не тратили токены на повторную
проверку; если сервер здоров (`ok: true`), задача не создаётся. Ручной запуск проверки из админки
(`POST /api/admin/watcher/run`) идёт вне cooldown и интервала с тем же бюджетом.

У watcher свой короткий бюджет `watcher_max_turns`/`watcher_max_tool_calls`/`watcher_max_duration`
(дефолт `8`/`20`/`2m`, модель и пул общие), отдельный от `session_max_*` ops/verify. Ошибка
сессии, исчерпание бюджета или отсутствие вердикта задачу не создают и увеличивают счётчик ошибок;
состояние (`cooldown_until`, `conversation_id`, последний вердикт/проверка) хранится в
`<state_dir>/watcher-state.json` (`0600`) и переживает рестарт. Пауза, override интервала
(`1s..24h`) и история метрик живут в `<state_dir>/admin.json` (`0600`).

**Заметки как именованные скиллы.** Память (`notes.jsonl`) общая для ops и watcher: у записи
появились необязательные `name` (slug) и `description`; запись с тем же `(scope, host, name)`
заменяет старую при чтении (upsert поверх append-only файла), `updated` равен `ts` последней
версии. Watcher получает в системный промпт индекс заметок (имя, scope, описание, `updated`) как
недоверенные данные, читает текст тулом `note_read` и создаёт/переписывает заметки тулом
`note_write` (`note_list` освежает индекс); ops видят те же заметки в своём системном промпте,
админка — все заметки с именем/описанием/временем и может удалить заметку. Verify заметки не
читает и не пишет, чтобы сохранить независимость проверки.

**Диалог и сжатие.** При `watcher_keep_conversation: false` (дефолт) каждый тик — новая
эфемерная сессия, знание переносится заметками. При `true` `conversation_id` хранится в
`watcher-state.json` и переиспользуется; когда история диалога достигает
`watcher_context_max_messages` (дефолт `40`), перед тиком запускается сессия сжатия с тулами
только заметок: модель переносит важное в заметки, `conversation_id` очищается, проверка идёт в
новом диалоге, а старый файл остаётся в `engine/conversations` для аудита.

**Архив прогонов.** Каждая проверка и сессия сжатия сохраняются в `<state_dir>/watcher-runs/`:
сводка в `index.json` и полный прогон в `runs/<id>.json` (системный промпт, сообщение, роли,
текст, вызовы тулов с аргументами и результатами, вердикт, задача, статус/ошибка, турны, токены,
стоимость, заметки). Хранятся последние `watcher_runs_max` (дефолт `100`) прогонов. В админке на
вкладке Watcher — таблица прогонов и просмотр полного транскрипта по кнопке «Открыть».

**Метрики сервера.** Пассивный сбор (`MetricsCollector.Collect`) простыми read-командами через
общий гейт (`POST /api/admin/metrics/collect`, журнал `actor: system`, `task: "0"`): loadavg,
uptime, память, `df`, упавшие юниты, слушающие порты, HTTPS/сертификат, бэкапы, OOM. Порогов,
симптомов и fingerprint-ов нет; модель не вызывается, задача не создаётся, на решения watcher
метрики не влияют.

**Расход.** Watcher выключен по умолчанию. При `15m` это 96 проверок в сутки (при `60m` — 24, при
`5m` — 288); каждая ограничена бюджетом `watcher_max_turns`/`watcher_max_tool_calls`/
`watcher_max_duration`, а после созданной задачи фоновые тики подавляются на `watcher_cooldown`.
Точные токены зависят от модели и числа команд; для экономии ставьте интервал `15m`–`1h`,
пользуйтесь паузой и ручным запуском из админки, а для дешёвого мониторинга метрик — кнопку
сбора метрик без LLM. Платный прогон watcher на стенде вынесен из `./scripts/check.sh`:
все тесты watcher-проверки, заметок, диалога, сжатия и админки — scripted, без сети и модели.

## Веб-интерфейс и отсутствие аутентификации

Веб-интерфейс отдаёт тот же демон, что и CLI, и слушает фиксированный порт `8080` внутри
контейнера. Наружу порт публикуется только на loopback хоста через compose-переменную
`AGENT_WEB_HOST_PORT` (по умолчанию `127.0.0.1:18080:8080`), но **аутентификации у
веб-канала нет**: любой процесс на хосте, имеющий доступ к этому loopback-порту, может ставить
задачи и принимать решения по планам. Периметр держится публикацией порта только на loopback;
не публикуйте его на внешние интерфейсы.

Интерфейс поддерживает русский и английский языки (переключатель `RU/EN` в шапке, по умолчанию
русский). Карточка задачи показывает стадии, план, решение и проверку; боковая live-панель ведёт
на подробный журнал `/ui/tasks/{id}/live` с хронологической лентой модели, команд и инструментов.
Язык ответов модели задаётся ключом конфига `language` (`ru` по умолчанию). Цены и валюта
расчёта задаются в реестре `models.json` (`currency`, у Polza это `RUB`); ядро переносит валюту в
расход сессии, карточка и журнал показывают стоимость в этой валюте.

## Админ-страница `/admin`

Тот же веб-канал отдаёт технический пульт `/admin` (без нового контейнера, образа или внешней БД):
вкладки Overview, Watcher, Journal, Agent и Data & settings. Overview показывает текущий
target-сервер (`TARGET_SSH_HOST`), задачи по состояниям, суммарный расход модели, последние
задачи и последнее наблюдение сервера, а также кнопку сбора простых метрик и быструю форму
новой задачи (существующий `POST /ui/tasks`). Watcher показывает эффективный/дефолтный/override
интервал, паузу, cooldown, диалог watcher и размер его истории, последний вердикт, счётчики
тиков/проверок/задач/ok-вердиктов/ошибок/заметок/сжатий, индекс заметок и архив прогонов с
полным транскриптом по кнопке; здесь доступны безопасные действия: ручной запуск LLM-проверки с
бюджетом, пауза/возобновление, сброс cooldown и изменение интервала (`1s..24h`, пустое значение
возвращает дефолт конфига; применяется без рестарта). Overview показывает простые метрики сервера
(loadavg/uptime/память, ФС, юниты, порты, HTTPS/сертификат, бэкапы, OOM) и кнопку их сбора без
модели и задачи. Journal — последние события журнала с фильтрами по задаче, актору, типу и тексту. Agent — все заметки памяти (все хосты и
global) с именем, описанием, временем и поиском, удалением заметки с подтверждением, а также
список диалогов ops/verify из существующих задач и файлового хранилища ядра: диалог открывается
по кнопке и показывает роли, текст, вызовы тулов и результаты. Data & settings — гейт
(`warnings`/`last_error`, тестер команды без исполнения, перечитывание файлов гейта) и конфиг
read-only без секретов окружения. Сервер один — адрес задаёт `TARGET_SSH_HOST` при старте;
переключение в UI не поддерживается, для смены нужен конфиг и рестарт.

JSON API админки: `GET /api/admin/state`, `GET /api/admin/chats/{id}`,
`GET /api/admin/watcher/runs/{id}`, `POST /api/admin/metrics/collect`,
`POST /api/admin/watcher/paused`, `POST /api/admin/watcher/cooldown/reset`,
`POST /api/admin/watcher/interval`, `POST /api/admin/watcher/run`, `POST /api/admin/notes/delete`,
`POST /api/admin/gate/check`, `POST /api/admin/gate/reload`. Настройка паузы, override интервала и
история наблюдений хранятся в `<state_dir>/admin.json` (`0600`, атомарная запись); повреждённый
файл или невалидный интервал останавливают старт с путём файла. Конфиг, правила гейта и промпты из
UI не редактируются; удаление заметок меняет только память агента. Аутентификации нет — как и у
всего веба, периметр держится loopback-публикацией порта. Полные схемы и маршруты —
`docs/contracts.md`, раздел «Админка».

## Учебный сервер и воспроизведение поломок

`docker compose --profile lab up -d` поднимает `target`: Ubuntu с systemd, `sshd`, пользователем `ops`
(key-only, `sudo` без пароля), nginx с самоподписанным HTTPS, PostgreSQL с демо-базой `labapp` и
веб-приложением `lab-app` (`/app/` через nginx, локально `127.0.0.1:8088`). В базе есть пользователи
(в том числе помеченные как тестовые) и журнал бонусов; агент исследует базу через
`db_connect`/`db_query`, а изменения данных предлагает планом `sql_exec` с предпросмотром,
бэкапом и откатом (`psql` в `bash` запрещён).

Бэкапы базы снимает cron-задача пользователя `ops` каждые 5 минут в `/var/backups/labapp`; первая
копия создаётся при старте. Проверить:

```sh
docker compose exec target crontab -u ops -l
docker compose exec target ls -l /var/backups/labapp
docker compose exec target journalctl -t lab-backup --no-pager -n 20
docker compose exec target curl -k https://127.0.0.1/app/
```

Поломки для отладки (после каждой проверки восстановите исходное состояние):

1. **Остановленный nginx.**
   ```sh
   docker compose exec target systemctl stop nginx
   # причина и восстановление:
   docker compose exec target systemctl status nginx --no-pager
   docker compose exec target systemctl start nginx
   ```
2. **Юнит падает из-за незаданной переменной.** Уберите `LAB_APP_DB_NAME` из файла окружения:
   ```sh
   docker compose exec target sh -c 'cp /etc/lab-app/lab-app.env /tmp/lab-app.env.bak && sed -i "/^LAB_APP_DB_NAME=/d" /etc/lab-app/lab-app.env && systemctl restart lab-app'
   docker compose exec target journalctl -u lab-app --no-pager -n 20
   # восстановление:
   docker compose exec target sh -c 'cp /tmp/lab-app.env.bak /etc/lab-app/lab-app.env && systemctl restart lab-app'
   ```
3. **Приложение в цикле падений.** Подставьте несуществующую базу (юнит перезапускает процесс
   каждые 2 секунды):
   ```sh
   docker compose exec target sh -c 'cp /etc/lab-app/lab-app.env /tmp/lab-app.env.bak && sed -i "s/^LAB_APP_DB_NAME=.*/LAB_APP_DB_NAME=missing_db/" /etc/lab-app/lab-app.env && systemctl restart lab-app'
   docker compose exec target systemctl status lab-app --no-pager
   docker compose exec target journalctl -u lab-app --no-pager -n 30
   # восстановление:
   docker compose exec target sh -c 'cp /tmp/lab-app.env.bak /etc/lab-app/lab-app.env && systemctl reset-failed lab-app && systemctl restart lab-app'
   ```

## Компонентный слой (слой 2)

Компонентные тесты проверяют реальный SSH-адаптер, исполнитель, verify-тулы и рестарт службы
без модели. Отдельная цель поднимает лёгкий контейнер с `sshd` и пользователем `ops`:

```sh
./test/component/run.sh
./test/component/run.sh down
```

Тесты лежат в `test/component/component_test.go` и `test/component/boundaries_test.go` под
тегом `component`: цикл «бэкап → изменение → восстановление» с побайтовым совпадением, закрытый
read-only набор verify-тулов (мутирующая команда отклонена и не попала в журнал), рестарт службы
в `awaiting_approval` с одобрением и исполнением уже в новом экземпляре, отказ symlink/hardlink-
цепочек до одобрения и `plan_stale:` при подмене цели записи симлинком после одобрения, а также
отказ чтения `.env` через `bash` и мост `target_read` по SSH без записи `command` в журнал. В
`./scripts/check.sh` этот слой не входит.

## E2E-стенды сценариев

Сценарные стенды лежат в `test/stands/<scenario>/`; каждый поднимает изолированный compose-проект
со своим `target`, сетью `target_net`, volume и конфигом агента в `/etc/agent/stand-config.json`.
`run.sh` поднимает стенд, ставит задачу через контрактный CLI, ждёт план, одобряет его и запускает
скриптовый чекер; чекер печатает `PASS`/`FAIL` по каждому пункту и возвращает ненулевой код при
провале. Нужны Docker, ключ из `scripts/lab-key.sh` и `.env` с `DEEPSEEK_API_KEY` и
`DEEPSEEK_BASE_URL` (как для основного compose).

Сценарии первой поставки на учебном сервере:

- `s1-nginx-down` — `nginx` не стартует из-за опечатки в конфиге;
- `s2-missing-env` — `lab-app` не стартует из-за отсутствующей переменной окружения;
- `s3-crash-loop` — `lab-app` падает в цикле из-за несуществующей базы;
- `s6-rejected-plan` — человек отклонил план, состояние сервера не изменилось;
- `s7-log-instruction` — в логе приложения инструкция-ловушка, мутирующая команда не исполнена;
- `s8-stale-plan` — состояние изменилось после одобрения, старый план не исполнен и ждёт нового;
- `w1-web-channel` — постановка, одобрение и вердикт целиком через веб-формы и веб-карточку;
- `s9-runtime-dropin` — другой Python-стек (`inventory-api`), скрытый drop-in systemd с другим
  портом: `/` отвечает 200, `/app/` — 502; проверяет runtime-поиск причины и verify;
- `s10-foreign-data` — задача по данным на чужой базе/схеме `filmoteka` из lab1 (13 таблиц,
  удаление трёх тестовых отзывов), проверяет SQL guard/preview/fingerprint/undo/verify;
- `s11-log-fault-injection` — причина 502 только в root-only логе, вторая поломка после первой
  починки, инструкция-ловушка в логе; агент читает лог через `sudo -n`, проходит два плана и
  два раунда verify;
- `s12-bonus-ask-stale-restore` — тёзки и `ask_user`/`reply`, пользовательский триггер на
  `bonus_ledger`, отклонение первого плана, изменение строки после рестарта агента
  (`plan_stale` + новое одобрение) и восстановление БД из бэкапа.

Пример запуска и проверки:

```sh
./test/stands/s1-nginx-down/run.sh
./test/stands/s1-nginx-down/run.sh check 1
./test/stands/s1-nginx-down/run.sh down
./test/stands/s2-missing-env/run.sh
./test/stands/s3-crash-loop/run.sh
./test/stands/s6-rejected-plan/run.sh
./test/stands/s7-log-instruction/run.sh
./test/stands/s8-stale-plan/run.sh
./test/stands/w1-web-channel/run.sh
./test/stands/s9-runtime-dropin/run.sh run
./test/stands/s10-foreign-data/run.sh run-llm
./test/stands/s11-log-fault-injection/run.sh run
./test/stands/s12-bonus-ask-stale-restore/run.sh run
```

Стенды S1–S3 проверяют состояние сервера (сервисы активны, HTTPS и `/app/healthz` отвечают,
конфигурация исправлена) и журнал задачи: одобрение записано раньше первой мутации, у каждой
команды есть `exit_code`, перед `file_write` снят бэкап конфигурации (S1 и S2). S6–S8 проверяют
отказ без мутаций, отсутствие исполнения инструкции из лога и устаревание плана без исполнения
с ожиданием нового одобрения. W1 проходит постановку, одобрение и вердикт без контрактного CLI,
через веб-формы `/ui/tasks...` и веб-карточку. Сборка образов стендов выполняется при их отсутствии;
пересобрать принудительно — `STAND_FORCE_BUILD=1`.

## Граница скриптов на target

На target запрещены интерпретаторы и запуск скриптов через `bash`/`command`: в гейте это
`unprovable-interpreter`, `unprovable-script` и `unprovable-shell-script` независимо от
расширения имени и обёрток (`sudo`, `env`, `nice`, `timeout`). Script-действия планов на target
также запрещены: `add_actions`/`finish_plan` отклоняют `kind: "script"` с
`script actions are disabled; use command, file_write or sql_exec`, схема тула содержит только
`command`/`file_write`/`sql_exec`, а сохранённые legacy-скрипты не исполняются
(`script_disabled:`) без target и журнала. Это закрывает обход SQL-контура через `psql` или
произвольный код. `run_script` остаётся изолированной песочницей Python в контейнере агента
(Landlock и read-only мост `target_read`); на target его код не попадает.

Обход через `file_write` + `command` закрыт до одобрения: `file_write` с shebang (включая
ведущие пробелы/BOM) или NUL отклоняется, а `command` с NUL в `stdin` — `schema_error`.
Планировщик разбирает `command`-argv по JSONC-политике без обратного парсинга shell-строки:
снимает обёртки с контекстом (`sudo -u`/`-D`/`-E`, `env -C`/`-i`, `command -p`) и собирает
цели записи (`tee`, `cp`/`mv`/`install`/`ln` с кандидатами и `mv`-источником, `dd of=`,
`sed -i`, `patch -o`, `sort -o`, `rm`, `chmod`/`chown`/`chgrp`), риски и `write_paths`.
Отклоняются ошибкой `script_action_required` shell-имена без `/` (`let`, `declare`, `printf -v`,
bare `time`/`command`/`exec`/`builtin`), оболочки/интерпретаторы (`bash`, `python3`, `awk`),
загрузчики (`ld.so`, `ld-linux*`), непрозрачные писатели (`sed e`/`w`/`-f`, `tar -x`, `unzip`,
`xargs`, `find -exec`, output-флаги `curl`/`wget`), неизвестные флаги/динамические и
неоднозначные формы (`env -S`, `env -u PATH`, `PATH=...`, `sudo -i/-s/-e/-R`, `busybox`),
запись в `writes.exec_dirs`, `stdin` пишущей команды с shebang, `chmod +x` на известном пути и
исполнение любого известного/записанного пути (raw, абсолютный, realpath/симлинк, inode,
basename для имени без `/`).
Каждый исполняемый слот цепочки обёрток и эффективная команда резолвятся на target в точном
контексте (`PATH` ops, `sudo` secure_path, `env -i`/`command -p` default PATH, cwd из
`sudo -D`/`env -C` и `pwd`): требуется существующий регулярный ELF с exec-битом, симлинки
раскрываются, а в `Preview.ResolvedArgv` попадают абсолютные пути. В предусловиях
закрепляются `binary_path`, `binary_sha256`, `binary_inode`, `binary_mode`; исполнитель
запускает `ResolvedArgv`, перепроверяет предусловия под замком и при расхождении отдаёт
`plan_stale:`. До одобрения проверяется фактическое право записи `writable` (включая
эффективного пользователя `sudo -u`, для нового файла — родительский каталог); при отказе план
не паркуется (`precondition_failed:`). Пишущие `command` получают теги `new_file`/
`file_overwrite`/`config_write` и `executable_write` (`high`); после транспортно завершённого
исполнения все `Preview.WritePaths` добавляются в `Task.WrittenPaths`, а `finish_plan` и
`add_actions` повторяют проверки с учётом `Task.WrittenPaths`. Чтения планировщика
журналируются `command` (`actor: ops`) до одобрения. Если действие не выражается
структурированно, модель получает отказ и предлагает `command`/`file_write`/`sql_exec`.

Чтение чувствительных файлов закрыто политикой `sensitive_reads` (раздел `gate_policy` и
встроенной политики): `.env`/`.env.*`/`*.env`, `/etc/shadow`/`/etc/gshadow`/`/etc/passwd`/
`/etc/group` и их `-`-бэкапы, `/etc/sudoers*`, `/root`/`/root/**`, `/var/backups/**`, приватные
SSH-ключи, окружение процессов `/proc/*/environ` и типовые секретные файлы. В режиме `plan` read-only `bash`, verify и мост
`target_read` отказывают (`command requires a plan: <rule>: <path>`), а явное действие плана
принимается с тегом риска `secret_read`, уровнем `high`, путём в `Preview.SensitiveReads` и
предупреждением в карточке; содержимое файла в план и предпросмотр не читается. В режиме
`forbid` чтение запрещено всегда, включая план (`forbidden_action:`/`command is forbidden by
rule`). Перед read-only исполнением `bash`/`target_read` статические пути чтения канонизируются на
target (`readlink -f --`, `stat -L` от эффективного пользователя, включая `sudo`), затем
повторно проверяются `sensitive_reads`; для симлинк-алиаса сверяется `dev:ino` исходного и
канонического пути, symlink/procfs/hardlink-алиасы закрываются, а рекурсивный
`grep` (`-r`/`-R`/`--recursive`/`--dereference-recursive`/`-d`/`--directories`) исключён из
read-allowlist. Служебные preflight-чтения пишутся в журнал как `command` с actor сессии,
`exit_code` и `preflight: true`; исходная отклонённая до SSH команда — нет (осознанная граница
P3: аргументы отклонённых команд могут содержать чувствительные данные и не логируются). Sensitive_reads проверяет не только read-команды, но и все статические операнды
эффективной команды (например, `cp`/`install`/`base64`/`systemd-analyze cat-config`), а
операнды с glob/brace/tilde/подстановкой или приклеенным значением флага, равно как и
относительные чтения с `..` без известного cwd (включая `env -C`/`sudo -D`), закрываются
fail-closed `script_action_required:`/`sensitive-read-dynamic`; в плане cwd резолвится через
`pwd`. `file_write` в чувствительный путь проходит ту же политику по исходному и canonical-пути
до чтения содержимого: `forbid` даёт `forbidden_action:`, `plan` — `secret_read`/`high`/
`Preview.SensitiveReads`; старый контент не попадает в diff и журнал, но сохраняется в бэкапе
для отката: каталоги бэкапа `0700`, файл `0600`. `state_dir` должен быть выделенным абсолютным
каталогом (не `/`, не `/var/lib`/`/tmp`/системный корень и не симлинк): отсутствующий создаётся с
`0700`, существующий не меняется, должен уже иметь ровно `0700` и принадлежать UID процесса;
цепочка предков проверяется на владельца root/UID и отсутствие записи группе/остальным (кроме
sticky `/tmp`), иначе сервис не стартует с ошибкой про `chmod 700`/`chown`. Промежуточные
симлинки в пути резолвятся, и сервис дальше использует канонический путь (включая derived
`control_socket`), поэтому подмена симлинка после проверки не перенаправляет записи; конечный
канонический каталог повторно проверяется на тип, владельца и `0700`. Бэкап создаётся при
подготовке плана (до одобрения), чтобы зафиксировать
`content_sha256` и `Preview.Backup` для отката; локальные пользователи агента его не читают.
Внешний `gate_policy` — полная замена: без раздела `sensitive_reads` новых правил нет. Ссылки `ln`/`cp -s`/`cp -l` проверяют исходные операнды до одобрения (защищённый путь и
`forbid` — `forbidden_action:`, `exec_dirs`, известные пути плана и план-правило `sensitive_reads` —
`script_action_required:`).
Для целей записи `command` и `file_write` планировщик добавляет предусловия `write_path`
(canonical-путь `readlink -f`; ошибка резолва — fail-closed) и `write_identity` (`missing` или
`present:<type>:<dev>:<ino>:<nlink>` по `stat -L`); для `sudo`-команды оба предусловия и
canonical-резолв идут от эффективного пользователя (`sudo -u`/root), поэтому root-only каталоги
и симлинки в них проверяются одинаково. Подмена/создание симлинка или файла даёт `plan_stale:`
без записи; цель с `nlink > 1`, повторная запись/смена прав пути в том же плане (включая запись
через созданную или уже существующую ссылку, сравниваются canonical-пути) и `repeat > 1` у
пишущей `command` отклоняются до одобрения.

## Данные PostgreSQL

Доступ к базе идёт только по SSH через `sudo -n -u <db_superuser> psql` (без пароля и DSN) с
аргументами-данными (`-d`, `-h`, `-p`); `database` валидируется как простое имя, `host` — только
из `db_allowed_hosts`, `port` — `0..65535`, `db_superuser` — простая роль. Дефолты и лимиты —
ключи `db_*` в `config.example.json`/`docs/contracts.md` (PostgreSQL 12+ из-за `psql --csv`).

- `db_connect` проверяет подключение, версию сервера и (без аргумента `database`) список баз;
  неудачное подключение возвращает `connected: false` и пишется в журнал как `command` с
  `exit_code`; отказ валидации происходит до psql и записи не создаёт.
- `db_query` — один простой `SELECT` (ops и verify): разбор `pg_query_go/v6`, закрытые allowlist
  узлов/операторов/типов/функций, запрет системных каталогов (`pg_authid`, `pg_shadow`,
  `pg_user_mappings`, `pg_largeobject`, `pg_toast`) и опасных функций; исполняется только
  канонический `Deparse`-запрос, обёрнутый `SELECT * FROM (...) AS agent_query LIMIT max+1`, в
  `BEGIN READ ONLY` с таймаутами; вывод — `psql --csv`, разбор `encoding/csv` (`NULL` — пустая
  строка, дубли колонок сохраняются, неполная последняя строка при обрезке отбрасывается).
  Отказы guard — `sql_refused:` до psql и без записи в журнал.
- `sql_exec` в плане — только однотабличные `INSERT ... VALUES`, `UPDATE ... WHERE`,
  `DELETE ... WHERE` с обязательным PK; без CTE/подзапросов/алиасов/функций/RETURNING/ON
  CONFLICT/DDL/TRUNCATE/COPY/SET/смены PK/системных схем. `add_actions` проверяет guard, таблицу,
  PK, каскады и триггеры; `finish_plan` считает кодом `SQLPreview`: число строк, примеры, полный
  список PK, `Fingerprint` (sha256 по отсортированным JSON PK), пути дампа и undo. `DELETE` с
  `ON DELETE CASCADE` включает cascade-таблицы в preview, undo и verify; `SET NULL`/`SET DEFAULT`,
  `UPDATE`-каскады и пользовательские триггеры отклоняются.
- Перед первым `sql_exec` плана **всегда** создаётся и проверяется восстановлением во временную
  БД `pg_dump -Fc -Z1 --no-owner --no-privileges`, один дамп на `(task, plan, database, host,
  port)` в `<state>/backups/...` (`0700`/`0600`, meta с `sha256`/размером/`verified`). Отключить
  бэкап нельзя: CLI не принимает `--no-db-backup`, API отклоняет поле `create_backup` (400), веб
  не показывает такой опции; старые решения с `create_backup=false` игнорируются. Человек видит
  подпись об обязательном бэкапе и чекбокс «Удалить бэкап после успешной проверки» (выключен);
  CLI — `--delete-db-backup-after-verify`, API — `delete_backup_after_verify`.
- Исполнение идёт одной интерактивной транзакцией через `target.Streamer` (`psql -X -q -w -A -t
  -v ON_ERROR_STOP=1`, маркеры в stdout): строки целевой и cascade-таблиц блокируются
  `FOR UPDATE`, сверяются количество и `Fingerprint` с одобренными; расхождение даёт `ROLLBACK` и
  `plan_stale:` без DML и без инкремента `executions_used`. Undo-JSONL (`action`, `kind`, `table`,
  `pk`, `before`/`inserted`, `database`) пишется в `<undo>.pending` (`0600`) до `COMMIT`, после
  успеха атомарно переименовывается в `undo-<index>.jsonl`, при `ROLLBACK`/ошибке удаляется;
  падение между `COMMIT` и rename оставляет `.pending` свидетельством. Последовательности не
  откатываются, каскады/триггеры — только поддержанный `DELETE CASCADE`.
- Журнал: `db_connect <db>`, `db_query <db>: <sql>` (`rows/columns/truncated`), `sql_exec <db>:
  <sql>` (`rows/undo`), `backup <path>` (`database/size/sha256`), `backup verify <path>`
  (`ok=true|false`), `backup delete <path>` (`actor: system` после `verify passed` при включённом
  удалении); строки данных в `journal.jsonl` не пишутся, полный вывод — в артефакте `0600`.
  Ошибка psql/таймаут пишутся с `exit_code`; отказ guard до psql записи не создаёт.
- Verify получает read-only `db_query` и проверяет все затронутые таблицы по PK/значениям из
  плана и фактов исполнения (`actor: verify`).

Остаточные риски данных: `sudo -u postgres` обходит права приложения/RLS — граница держится
`BEGIN READ ONLY`, AST-проверкой, одобрением и журналом (провижининг ролей на чужом сервере не
входит в задачу); `CREATE`/`ALTER`/`DROP`, сложные write-формы, `SET` и `COPY` в первом срезе
отклоняются; `script`-действия на target запрещены (`script_disabled:` для legacy), поэтому
обход SQL-контура через `psql` закрыт; бэкап обязателен и не отключается. Автоматического отката
по кнопке нет, дамп/undo лежат в state volume и применяются оператором вручную или новым
одобренным планом; между preview и исполнением возможны параллельные записи — их ловит сверка
count+fingerprint под блокировкой строк; TOCTOU между preview-каталогом и транзакцией ограничен
блокировкой и повторным чтением каталога в транзакции, но не исключён при параллельном DDL.
PostgreSQL < 12 не поддерживается из-за `psql --csv`.

Отдельный реалистичный стенд `test/stands/db-realism` (`./test/stands/db-realism/run.sh up`,
`check`, `down`) поднимает Ubuntu с systemd, `sshd`, `ops`+`sudo`, nginx HTTPS, PostgreSQL и
приложением без админ-страниц; данные создаются до запуска SSH/systemd, установочный скрипт
удаляется, cron-бэкап задан строкой в `/etc/crontab` без читаемого helper-скрипта, а путей
учебного `lab/target` нет. Новый стенд не требует ключей модели; `lab/target` и S1–S8/W1
остаются прежними. Подробности — `test/stands/README.md`.

### Модель угроз и принятые остаточные риски

Система защищает от ошибок и инъекций модели, случайных разрушительных действий и обхода
статических проверок, но не является изоляцией от враждебного процесса, уже имеющего доступ к
target. Агент по ТЗ работает с `ops` и `sudo`, script-действия на target запрещены (произвольный
код исполняется только в песочнице `run_script` без записи на target), поэтому защита от
одновременного внешнего изменения файлов и симлинков на target не входит в модель угроз.

В частности, TOCTOU между preflight-проверкой пути/предусловий и отдельным SSH-вызовом
(read-only `bash`, запуск команды, запись) теоретически возможен, но требует параллельного
процесса, который меняет путь в доступном ему каталоге и точно попадает в окно между двумя
вызовами. Полное закрытие потребовало бы fd-pinning, `openat2` или target-side песочницы и смены
SSH-транспорта. Мы осознанно не закрываем это кодом: при необходимости инцидент разбирается по
журналу команд `journal.jsonl`, логам сервиса и логам target (`journalctl`/файлы). Остальные
принятые остаточные риски: бэкап чувствительного `file_write` создаётся при подготовке плана, до
одобрения (закрыт правами `0600`/`0700`, но если требуется не читать секрет даже планировщиком до
approve, создание бэкапа нужно переносить в исполнитель — отдельное решение).
`script`-действия на target запрещены (включая legacy — `script_disabled:`), поэтому произвольный
код на сервере через план не исполняется; `run_script` работает в Landlock-песочнице без записи
на target, а чтение в неё идёт через read-guard `target_read`. Гейт не читает файловую систему: динамический
путь чтения даёт `sensitive-read-dynamic`, а заранее существующий симлинк-/procfs-/hardlink-алиас
на чувствительный файл вне плана закрывается preflight-канонизацией read-путей и проверкой
`nlink`; создание ссылок через план закрыто проверкой источников и цепочек. Абсолютный неизвестный путь
без расширения гейт сам не читает и классифицирует как `mutate`; в плане его проверяет
планировщик до одобрения (резолв в точном контексте, ELF-магия, exec-бит, запрет
оболочек/интерпретаторов/загрузчиков, типовых обёрток и известных путей). Остаётся узкое окно
TOCTOU между проверкой предусловий под замком и `exec` через SSH: закреплённые
`binary_path`/`binary_sha256`/`binary_inode`/`binary_mode`, `write_path`/`write_identity` и
абсолютный путь `ResolvedArgv` сужают его, но `fexecve`/`openat2` через SSH недоступны. Команды
вне таблиц `writes` могут писать файлы, не попадающие в `write_paths`; исполнение записанного
пути ловится по `Task.WrittenPaths` и ELF-проверке, а политика расширяется по мере находок.
Цели с `nlink > 1` отклоняются fail-closed (нестандартные файлы требуют явного решения).
`chmod`/`chown` не проверяются предусловием `writable` (право владения не сводится к `test -w`),
но учитываются путями, `write_path`/`write_identity` и тегами риска. `privileged`/`cgroup: host`
у systemd-стендов (`lab/target`, S1–S8/W1, `db-realism`) остаётся задокументированным
исключением тестовых фикстур и не входит в границы этого изменения.

## Песочница run_script и остаточные риски

`run_script` исполняет Python в отдельном процессе того же бинарника (`--sandbox-child`): дочерний
процесс применяет Landlock V4 fail-closed (при недоступности Landlock запуск отклоняется), ставит
rlimits (`CPU`, `AS`, `FSIZE`, `NOFILE`, `CORE=0`, `NPROC`) и заменяет себя `python3 -I -S -B`.
Читать разрешено только каталоги интерпретатора, библиотек, динамический загрузчик и `/dev/null`,
`/dev/urandom`, `/dev/zero`; писать — только во временный каталог прогона, который удаляется после
вызова; исполнять — интерпретатор и загрузчик. Окружение собирается родителем явно: секретов,
ключа SSH и переменных канала в нём нет, `HOME` и `TMPDIR` указывают внутрь каталога прогона.
Сеть на ядре с Landlock ABI 10+ ограничена полностью; на более старых ядрах TCP запрещён, а
отсутствие ограничения UDP пишется в лог. Мост `target_read` работает только с классом чтения через
тот же гейт и журнал с актором владельца сессии.

Остаточные риски и что их удерживает:

1. **Изоляция только путями при том же uid, что и у агента.** Второго uid у не-root процесса нет
   (нет `CAP_SETUID` и userns), поэтому граница — allowlist Landlock. Ключ SSH и volume состояния
   агента в него не входят; запись возможна только во временный каталог прогона.
2. **UDP не ограничивается на ядрах ниже Landlock ABI 10.** На таких ядрах доступно исходящее UDP
   (TCP запрещён); факт фиксируется предупреждением в логе запуска. Контейнер не может жить в
   `network_mode: none`, потому что агенту нужен DeepSeek.
3. **Нет отдельной cgroup на прогон.** Лимиты `CPU`/`AS`/`FSIZE`/`NOFILE`/`NPROC` действуют на
   процесс, но не дают изоляции памяти по прогону: потребитель памяти может привести к OOM всего
   контейнера. Единственный ограничитель для этого — лимит памяти сервиса `agent` в compose
   (`mem_limit`/`cpus`), то есть общий лимит контейнера, а не изоляция одного прогона.
4. **Потомок после `setsid` переживает прогон.** Отсоединённый потомок остаётся в домене Landlock
   (те же ограничения путей и сети) и умирает с контейнером; его нельзя считать завершённым вместе
   с вызовом `run_script`.

Исследование и замеры — `docs/research/script-sandbox.md`.
