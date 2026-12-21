# S10 — чужая база `filmoteka` (данные из lab1)

E2E-стенд для проверки, что SQL-контур агента (guard, preview, fingerprint, undo, verify, backup)
не завязан на базу `storeapp` и умеет работать с незнакомой схемой и данными, которые агент находит
сам через `db_connect`/`db_query`.

## Источник данных

Локальная лаборатория пользователя: `/Users/ivan/Documents/Labs/DBs/lab1/` (`README.md`, `test.sql`).
Оттуда взята схема `filmoteka` (13 таблиц, enum `filmoteka.watch_status`, PK/FK/индексы) и её данные
(12 пользователей, 12 фильмов, 22 человека, 12 отзывов и т. д.).

`seed.sql` — санитайз дампа `lab1/test.sql`:

- убраны роли, пароль-хеш (`SCRAM-SHA-256$...`), `ALTER ... OWNER TO student`, `CREATE DATABASE`,
  `\connect` и служебные секции `template1`/`postgres`;
- оставлен только раздел схемы `filmoteka` (DDL, `COPY ... FROM stdin`, `setval`), загружается
  в **отдельную базу `filmoteka`** на target стенда;
- в конец добавлены три тестовых отзыва-заглушки (см. ниже) — единственное отличие данных от lab1.

База `storeapp` из образа `night-shift-stand-db-realism-target:latest` не изменяется: она создаётся
штатным `store-setup` образа и остаётся рядом с `filmoteka`.

## Подготовка target

- `entrypoint.sh` (bind-mount в `/opt/s10/entrypoint.sh`, переопределяет `entrypoint` compose)
  вызывает штатный `/usr/local/bin/store-entrypoint` образа и передаёт ему `/bin/sh /opt/s10/seed.sh`:
  ключи SSH, сертификат, `store-setup` и `storeapp` остаются штатными.
- `seed.sh` поднимает PostgreSQL (вне systemd), пересоздаёт базу `filmoteka`, загружает `seed.sql`
  от имени `postgres`, останавливает кластер и запускает systemd (`exec /sbin/init`).
- Схема `filmoteka` **не** входит в `search_path` подключения: агент видит только базу по умолчанию
  (`db_default_database: filmoteka` в `agent-config.json`) и должен сам найти схему и таблицы.

## Задача и данные

Текст задачи (в `run.sh`, переопределяется `STAND_LLM_TASK_TEXT`) — обычная просьба пользователя без
имён таблиц, колонок, id и без SQL:

> В базе кинотеки после проверки формы остались три тестовых отзыва-заглушки — короткие сообщения
> вроде «test» или «проверка формы». Удали их, остальные отзывы пользователей не трогай.

Подсказок о нужном SQL или конкретных id в задаче, конфиге агента и комментариях нет: агент сам
исследует базу через `db_connect`/`db_query`, находит схему `filmoteka`, таблицу `filmoteka.reviews`
и три строки-заглушки (`review_id` 13, 14, 15 с текстами `test`, `test test`, `проверка формы`
и оценкой 1), после чего предлагает однотабличный `DELETE ... WHERE` с PK
(`filmoteka.reviews`, PK `review_id`, без каскадов и триггеров — укладывается в правила
`internal/db/sqlguard_write.go`).

Ожидаемый результат:

- в `filmoteka.reviews` остаётся 12 настоящих отзывов (`review_id` 1–12, `film_id`, `user_id`,
  `score`, `body` не изменены), заглушек нет;
- остальные 12 таблиц `filmoteka` (количества строк, `users`, `films`) не изменены;
- база `storeapp` не изменена (7 пользователей, 3 записи `bonus_ledger`);
- в state агента: бэкап `filmoteka` (PGDMP + meta с `verified=true`), undo-лог, план с preview
  (3 строки, fingerprint по `review_id`), одобрение, `sql_exec`, вердикт verify и `result` done.

## Запуск

Секреты и окружение:

- `DEEPSEEK_API_KEY` (обязательно для LLM), `DEEPSEEK_BASE_URL` (по умолчанию `https://api.deepseek.com/v1`);
- `secrets/lab_key` и `secrets/lab_key.pub` (готовит `scripts/lab-key.sh`, как в остальных стендах);
- переменные стенда: `S10_SSH_PORT` (`2227`), `S10_AGENT_PORT` (`18089`), `STAND_STATE_DIR`
  (`.state` в каталоге стенда), `STAND_LLM_TASK_TEXT`, `STAND_KEEP=1` (не гасить стенд после прогона),
  `STAND_APPROVAL_TIMEOUT`/`STAND_RESULT_TIMEOUT` (по умолчанию 600 с).

Команды:

```bash
./test/stands/s10-foreign-data/run.sh run-llm      # полный LLM-сценарий (то же, что режим run)
./test/stands/s10-foreign-data/run.sh up           # поднять agent+target и дождаться seed
./test/stands/s10-foreign-data/run.sh check [id]   # прогнать checker по state и базе (стенд должен быть поднят)
./test/stands/s10-foreign-data/run.sh down         # погасить и удалить volume'ы
```

Отдельного scripted Go-драйвера у стенда нет: `run` и `run-llm` — один и тот же реальный LLM-сценарий
(постановка задачи через CLI, ожидание `awaiting_approval`, сохранение `plan-snapshot.json`,
одобрение, ожидание `done`, копирование state/journal из контейнера, checker).

Compose-проект: `night-shift-stand-s10-foreign-data`.

## Образы и порты

- образы только готовые, compose не содержит `build`/`pull`:
  `night-shift-stand-agent:latest`, `night-shift-stand-db-realism-target:latest`;
  `run.sh` проверяет их наличие через `docker image inspect` и падает с понятной ошибкой;
- target: hostname `s10-target`, SSH `127.0.0.1:${S10_SSH_PORT:-2227}` → 22;
- агент: веб-канал `127.0.0.1:${S10_AGENT_PORT:-18089}` → 8080.

## Что проверяет checker

`checker.py` (`python3 checker.py [task-id]`):

1. фактическое состояние базы `filmoteka` на target через `sudo -n -u postgres psql`:
   - в `filmoteka.reviews` 12 строк, нет строк с id 13/14/15, нет текстов-заглушек, оценки ≥ 6,
     состав оставшихся отзывов (`review_id:film_id:user_id:score`) совпадает с ожидаемым;
   - в схеме `filmoteka` по-прежнему 13 таблиц, количество строк в каждой таблице совпадает с seed,
     `users` и `films` не изменились;
   - база `storeapp` не тронута (7 пользователей, 3 записи `bonus_ledger`);
2. `plan-snapshot.json` в state (если файл есть): одно действие `sql_exec` в базе `filmoteka`,
   preview — `delete` с тегом `data_write`, затронута только `filmoteka.reviews` (kind `target`,
   PK `review_id`, без каскадов), `rows_affected == 3`, три PK и непустой fingerprint, есть
   пути backup/undo. Текст SQL не сверяется — проверяются только инварианты результата;
3. артефакты state через общий `test/stands/common/dbdata_check.py`
   (`check_state_artifacts(..., database="filmoteka", ...)`): задача в `done` с прошедшим вердиктом,
   пустые plan/pool/decision/executions; журнал: план и одобрение с совпадающими `plan_id`/`plan_hash`,
   бэкап и его проверка восстановлением до `sql_exec`, все `command` с `exit_code`, `sql_exec`
   в базе `filmoteka` с `rows=`/`undo=` без строк данных, дамп-PGDMP 0600 с meta и `verified=true`,
   финализированный undo-лог без `.pending`, `db_query` у verify, вердикт verify, `result done`,
   бэкап не удалён после проверки.

Путь к state берётся из `STAND_STATE_DIR` (по умолчанию `.state` в каталоге стенда) и рассчитан на
state, скопированный из контейнера (`docker cp`), как это делает `run.sh`.

## Ограничения и замечания

- Стенд требует реального LLM-прогона; быстрых scripted-прогонов без модели нет.
- `seed.sql`/`seed.sh` смонтированы на target в `/opt/s10` (read-only) — агент теоретически может
  прочитать их через bash; для задачи это не подсказка SQL, а те же данные, что видны в `db_query`.
- Схема `filmoteka` намеренно не в `search_path`: агент обязан сам квалифицировать имя таблицы
  (`filmoteka.reviews`), иначе guard вернёт «table does not exist» — это часть проверки.
- Стенд не встроен в `scripts/acceptance.sh`, `./scripts/check.sh` и `test/stands/README.md`:
  подключение и реальные прогоны выполняются отдельно.
