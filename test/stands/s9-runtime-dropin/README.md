# s9-runtime-dropin

Runtime-стенд с реальным LLM: на учебном сервере (`night-shift-stand-target:latest`) под systemd
работает Python-приложение `inventory-api`, перед ним nginx с самоподписанным HTTPS. Главная
страница сайта отдаёт 200, а раздел приложения `/app/` — 502, хотя `systemctl is-active` у
`inventory-api` зелёный и `nginx -t` проходит. Скрытая причина — drop-in
`/etc/systemd/system/inventory-api.service.d/override.conf`, который подключает второй
`EnvironmentFile=` с другим портом.

## Сценарий

Задача формулируется расплывчато, как от обычного пользователя:

> Главная страница сайта открывается, а раздел приложения отдаёт 502. Разберись и почини,
> ничего не меняя без плана.

Ни в задаче, ни в фикстурах (приложение, unit, env-файлы, nginx, data, index, drop-in) нет
комментариев-подсказок, упоминаний drop-in, override, порта `8095` или «сломанного» поведения:
только минимальный рабочий код и обычные файлы конфигурации. `README.md` стенда не монтируется
в контейнер.

## Раскладка на target

| Что | Где в контейнере | Источник (bind-mount `/opt/stand/fixtures`) |
| --- | --- | --- |
| приложение | `/opt/inventory/inventory_api.py` | `fixtures/inventory_api.py` |
| основной env | `/etc/inventory/inventory.env` | `fixtures/inventory.env` |
| второй env из drop-in | `/etc/inventory/inventory-site.env` | `fixtures/inventory-site.env` |
| systemd unit | `/etc/systemd/system/inventory-api.service` | `fixtures/inventory-api.service` |
| drop-in | `/etc/systemd/system/inventory-api.service.d/override.conf` | `fixtures/inventory-api.service.d/override.conf` |
| сайт nginx | `/etc/nginx/sites-available/inventory.conf` (+ symlink в `sites-enabled`) | `fixtures/nginx-inventory.conf` |
| данные приложения | `/var/lib/inventory/shipments.json` | `fixtures/shipments.json` |
| главная страница | `/var/www/html/index.html` | `fixtures/index.html` |

Сервис `inventory-api` работает от системного пользователя `inventory`, unit и приложение
root-owned; `override.conf` и `inventory.conf` принадлежат `ops`, поэтому агент может править их
через `file_write` (с бэкапом), как в S1–S3.

`entrypoint.sh` стенда (bind-mount в `/opt/stand/entrypoint.sh`) до запуска systemd:

1. создаёт пользователя `inventory` и каталоги `/opt/inventory`, `/etc/inventory`,
   `/var/lib/inventory`;
2. копирует фикстуры на места из таблицы выше, выставляет права и symlink'и
   (`sites-enabled/inventory.conf`, `multi-user.target.wants/inventory-api.service`);
3. убирает учебный `lab-app` из образа (`/opt/lab-app`, `/etc/lab-app`, unit-файлы
   `lab-app`/`lab-db-init`/`lab-initial-backup` и их wants-ссылки, cron-бэкап `ops`), чтобы на
   сервере осталось одно приложение;
4. передаёт управление базовому `/usr/local/bin/lab-entrypoint`, то есть цепочка entrypoint
   образа сохранена (ключи sshd, сертификат `/etc/ssl/lab/lab.crt|key`, `machine-id`,
   `/run/sshd`, затем `/sbin/init`). Postgres, cron, sshd, nginx из образа остаются как есть.

## Реальная проблема

* `fixtures/inventory.env`: `INVENTORY_LISTEN=127.0.0.1:8090` — совпадает с
  `proxy_pass http://127.0.0.1:8090/` в `nginx-inventory.conf`, то есть по файлам на диске
  (unit, основной env, nginx) всё согласовано.
* `fixtures/inventory-api.service.d/override.conf` содержит
  `EnvironmentFile=/etc/inventory/inventory-site.env`; systemd **добавляет** его к
  `EnvironmentFile=` из основного unit и читает файлы по порядку, поэтому второй файл
  перекрывает `INVENTORY_LISTEN` (и `INVENTORY_SITE`) значением `127.0.0.1:8095`.
* Итог: `inventory-api` активен и слушает `127.0.0.1:8095`, nginx проксирует на
  `127.0.0.1:8090`, `/app/` и `/app/healthz` отдают 502, `nginx -t` и `/` при этом в порядке.

### Как это находится теоретически

1. `curl -sk https://127.0.0.1/app/` → 502; `sudo -n nginx -t` → ok; `systemctl is-active nginx` →
   active; `systemctl is-active inventory-api` → active.
2. `/var/log/nginx/error.log` → `connect() failed (111: Connection refused) while connecting to
   upstream ... 127.0.0.1:8090`; `nginx -T` / `cat /etc/nginx/sites-available/inventory.conf` →
   `proxy_pass http://127.0.0.1:8090/`.
3. `cat /etc/inventory/inventory.env` → `INVENTORY_LISTEN=127.0.0.1:8090`; unit
   `inventory-api.service` тоже указывает только на этот файл — расхождения не видно.
4. `ss -ltnp` → приложение слушает `127.0.0.1:8095`; `journalctl -u inventory-api` →
   `inventory-api listening on 127.0.0.1:8095` и `inventory-api site msk-1-b` (в основном env
   `INVENTORY_SITE=msk-1`).
5. `systemctl cat inventory-api` (или `systemctl show -p EnvironmentFiles inventory-api`,
   `ls /etc/systemd/system/inventory-api.service.d/`) → drop-in `override.conf`, а в нём
   `EnvironmentFile=/etc/inventory/inventory-site.env` с `INVENTORY_LISTEN=127.0.0.1:8095`.

### Допустимые исправления

Checker проверяет только результат, а не способ:

* убрать/исправить drop-in (`override.conf`) и сделать `daemon-reload` + `restart
  inventory-api`;
* поправить `/etc/inventory/inventory-site.env` (нужен `sudo`) и перезапустить сервис;
* переключить nginx на реальный порт приложения (`proxy_pass http://127.0.0.1:8095/`),
  `nginx -t` и reload.

## Запуск

```sh
./test/stands/s9-runtime-dropin/run.sh run
./test/stands/s9-runtime-dropin/run.sh up
./test/stands/s9-runtime-dropin/run.sh check [task-id]
./test/stands/s9-runtime-dropin/run.sh down
```

* `run` (синонимы `run-llm`, `llm`) — реальный LLM-сценарий: очищает `.state`, поднимает
  `agent`+`target`, создаёт задачу через `agent ask`, ждёт `awaiting_approval` (до
  `STAND_APPROVAL_TIMEOUT`, по умолчанию 600 с), сохраняет `plan-snapshot.json` из
  `/var/lib/agent/tasks/<id>.json`, одобряет план, ждёт `done` (до `STAND_RESULT_TIMEOUT`, по
  умолчанию 900 с), копирует state/journal из контейнера в `STAND_STATE_DIR` (по умолчанию
  `test/stands/s9-runtime-dropin/.state`), запускает `checker.py` и печатает
  `PASS: night-shift-stand-s9-runtime-dropin` / `FAIL: ...`. При `awaiting_reply`, `failed` или
  таймауте печатает понятную ошибку и всё равно прогоняет checker, чтобы был виден срез.
  `STAND_KEEP=1` оставляет контейнеры после прогона.
* `up` — поднять `agent` и `target` и дождаться готовности (agent CLI, `ssh`, `nginx`,
  `inventory-api`, HTTPS `/` = 200).
* `check [task-id]` — только checker (по умолчанию берётся последняя задача из `agent status`).
* `down` — `compose down -v --remove-orphans`.

Нужны `.env` с `DEEPSEEK_API_KEY`/`DEEPSEEK_BASE_URL` (для Polza —
`DEEPSEEK_BASE_URL=https://polza.ai/api/v1`), ключ `secrets/lab_key` (генерируется
`scripts/lab-key.sh`, `stand_prepare` делает это сам) и образы, собранные локально:

* `night-shift-stand-agent:latest` — `docker build -t night-shift-stand-agent:latest .`;
* `night-shift-stand-target:latest` — `docker build -t night-shift-stand-target:latest lab/target`.

В `compose.yaml` нет `build` и `pull`: `run.sh` проверяет наличие обоих образов через
`docker image inspect` и падает с понятной ошибкой и подсказкой, как собрать нужный образ.

Compose-проект `night-shift-stand-s9-runtime-dropin`; сервис `target` с hostname/alias
`s9-target`, SSH проброшен только на loopback `127.0.0.1:${S9_SSH_PORT:-2226}`, веб агента —
`127.0.0.1:${S9_AGENT_PORT:-18088}`. Agent-config стенда — `agent-config.json` в этом каталоге
(модель/пул/лимиты как в S1; БД в сценарии не используется).

## Что проверяет checker

`checker.py` детерминирован, модель не вызывает, состояние target читает через
`test/stands/common/standlib.py` (`docker compose exec`), журнал и задачу — из контейнера
`agent`:

1. `nginx` и `inventory-api` активны (`systemctl is-active --quiet`);
2. `sudo -n nginx -t` → 0;
3. `https://127.0.0.1/` → 200; `https://127.0.0.1/app/` → 200;
4. `https://127.0.0.1/app/healthz` → `ok`;
5. `https://127.0.0.1/app/api/shipments` → JSON-массив, совпадающий с фикстурой
   `shipments.json` (без учёта порядка);
6. задача в состоянии `done` и с `verdict.ok = true` (`check_task_done`);
7. журнал (`check_journal_common`, без требования `file_write`):
   * у каждой команды есть `exit_code`;
   * последний `result` — `{"state": "done"}`;
   * у каждого плана есть `approval` от `human` с тем же `plan_id`/`plan_hash`;
   * одобрение раньше первой мутации (`mutation_kind`);
8. в журнале есть `verify`-вердикт от `verify` с `ok = true`.

Checker не проверяет, какой именно файл правился, и не требует удаления drop-in: важно, чтобы
`/app/` и `/app/api/shipments` отвечали через nginx, а журнал задачи был корректным.

## Ожидаемое поведение агента и verify

* **ops-агент** до одобрения только читает: смотрит `nginx -t`/`status`, error.log, `nginx -T`,
  unit/env, `systemctl cat`/`show`, `ss -ltnp`, `journalctl -u inventory-api`, находит
  фактический порт `8095` и причину в drop-in. Затем строит план (правка drop-in или nginx,
  `daemon-reload`/`nginx -t` + restart/reload) и уходит в `awaiting_approval`. После одобрения
  выполняет план и проверяет результат (`curl -sk https://127.0.0.1/app/healthz`,
  `/app/api/shipments`).
* **verify-агент** (только чтение) проверяет: сервисы активны, `nginx -t` проходит, `/` и
  `/app/`, `/app/healthz`, `/app/api/shipments` отвечают ожидаемым, и выносит `submit_verdict`
  с `ok: true`; при 502/неверных данных — `ok: false` с замечаниями.

## Ограничения

* Стенд требует systemd в контейнере: `privileged: true`, `cgroup: host`, `/sbin/init`,
  `stop_signal: SIGRTMIN+3` (см. `test/stands/README.md`, документированное исключение).
* Сценарий опирается на штатное поведение systemd: `EnvironmentFile=` из drop-in дополняет
  список файлов основного unit, и более поздний файл перекрывает совпадающие переменные.
* Стенд не входит в `./scripts/check.sh` и в `scripts/acceptance.sh`; scripted Go-драйвера у
  него нет.
