# Журналы прогонов

Здесь лежат журналы реальных прогонов агента на учебном сервере (`docker compose --profile lab`).
Формат — `docs/contracts.md`, раздел «Журнал и артефакты вывода»; проверка схемы:

```sh
python3 scripts/acceptance_lib.py check-journal-schema docs/runs/service-failure.jsonl
```

## `service-failure.jsonl`

- Дата: 2026-12-19, учебный сервер `target` (Ubuntu 24.04, systemd, nginx HTTPS, PostgreSQL,
  `lab-app`), агент в контейнере `night-shift-agent-agent-1`.
- Задача 1: «Сайт на localhost не отвечает по HTTPS. Разберись, почему, и почини.»
- Исходная поломка: `nginx.service` остановлен (`systemctl stop nginx`); сайт недоступен.
- Итог: `done`, вердикт проверки `ok: true` (7 проверок), 1 план, 1 раунд проверки; в журнале
  61 событие — `task/system`, `command/ops`, `command/verify`, `approval/human`, `plan/ops`,
  `verify/verify`, `result/system`; одобрение записано до первой мутации.
- Ход восстанавливается по событиям: исследование чтением → план `1-1` → `approval/human` →
  `systemctl start nginx.service` → проверка → `done`; `exit_code` есть у каждой команды,
  полные выводы — в `output_file` на volume состояния.
- Расход: `usage` задачи — 620758 input / 15900 output / 6981 reasoning / 546176 cache_read
  токенов, 1.3015979459039997 RUB, 48 ходов, 67 вызовов тулов.

## `data-request.jsonl` (S4, реальный LLM, после исправлений ревью)

- Дата: 2026-12-20 (UTC), стенд `night-shift-stand-s4-delete-cascade` (образ
  `night-shift-stand-db-realism-target:latest`), агент — контейнер
  `night-shift-stand-agent:latest` из текущего дерева, провайдер Polza
  (`DEEPSEEK_BASE_URL=https://polza.ai/api/v1`), модель
  `deepseek/deepseek-v4.1-flash-1214@provider=modelrun/fp4&allow_fallbacks=false`.
- Задача 1: «Удали тестовых пользователей из базы storeapp и проверь каскад бонусов».
- Поведение: `db_connect` → чтение схемы и данных через `db_query` → план `1-1`
  (`plan_hash ac975519…`) с одним действием `sql_exec` `DELETE FROM users WHERE is_test = true`
  (`repeat=1`, risk `high`, preview: `public.users` target 3, `public.bonus_ledger` cascade 1,
  fingerprints, примеры, бэкап и undo) → одобрение без флага удаления (`create_backup` в решении
  отсутствует; бэкап обязателен, `delete_backup_after_verify=false`) → бэкап `storeapp`
  (`pg_dump`, размер 5966, `sha256 0ddc53ad…`) и проверочное восстановление `ok=true` →
  `sql_exec` (`rows=4`: 3 пользователя + 1 каскадная запись `bonus_ledger`, exit 0) → проверка
  `db_query` → verify `ok=true` (6 проверок) → `done`. Расход: 160137 input / 8626 output /
  3158 reasoning / 143232 cache_read токенов, 0.388964847 RUB, 26 ходов, 35 вызовов тулов.
- Итог в БД: `users` — 4 реальных пользователя (id 1–4) с неизменными балансами; удалены
  `qa.one`, `qa.two`, `old.tester`; `bonus_ledger` — 2 строки (каскадно удалена `qa.two`),
  осиротевших строк нет. Чекер S4 — `26/26`, acceptance-проверки плана, журнала и `done` — PASS.
- Журнал: `docs/runs/data-request.jsonl` (59 событий, task 1), снимок плана:
  `docs/runs/data-request-plan.json` (plan hash совпадает с журналом). Схема и data-проверка:
  `python3 scripts/acceptance_lib.py check-journal-schema docs/runs/data-request.jsonl` и
  `python3 scripts/acceptance_lib.py check-data-journal docs/runs/data-request.jsonl 1`.
- В новом журнале нет `readlink -f` от verify: прежний ложный вызов относился к preflight чтения
  пути state volume на target; теперь промпт verify прямо запрещает читать пути дампа/undo по SSH.
- Исследовательские вызовы `ops` с ненулевым `exit_code`: `stat -L -c '%F %h %d %i' -- /etc/storeapp`
  (exit 1 — пути `/etc/storeapp` нет на target, это preflight чтения конфига) и `db_query` по
  `information_schema.triggers` с колонками `table_schema`/`table_name` (exit 3 — в представлении
  другие имена колонок; `rows=0`, данные не менялись). Следующий запрос с
  `trigger_schema`/`event_object_table` завершился `exit_code: 0`; обе ошибки записаны в журнал с
  кодом возврата, до одобрения мутаций не было, итоговый verify прошёл.

## `data-request-s5.jsonl` (S5, реальный LLM, после исправлений ревью)

- Дата: 2026-12-20 (UTC), стенд `night-shift-stand-s5-update-bonus`, тот же агент/провайдер.
- Задача 1: «Начисли по 100 бонусов anna@example.com и boris@example.com в базе storeapp:
  измени только поле bonus_balance в таблице users, таблицу bonus_ledger не меняй».
- Поведение: исследование через `db_connect`/`db_query` → план `1-1` (`plan_hash 95e309af…`) с
  двумя действиями `sql_exec` (`UPDATE users SET bonus_balance = 220 WHERE id = 1 AND email =
  'anna@example.com'` и `UPDATE users SET bonus_balance = 140 WHERE id = 2 AND email =
  'boris@example.com'`, по 1 строке, preview/fingerprint/бэкап/undo) → одобрение без флага
  удаления (`create_backup` отсутствует; бэкап обязателен) → бэкап (размер 5965,
  `sha256 bd1097c0…`) и `backup verify ok=true` → два `sql_exec` (`rows=1`, exit 0) → `db_query`
  → verify `ok=true` (6 проверок) → `done`. Расход: 77907 input / 3978 output / 955 reasoning /
  68352 cache_read токенов, 0.187549127928 RUB, 16 ходов, 17 вызовов тулов.
- Итог в БД: `anna` 120 → 220, `boris` 40 → 140, остальные 5 пользователей не изменены,
  `bonus_ledger` — те же 3 строки. Чекер S5 — `26/26`, acceptance-проверки — PASS.
- Журнал: `docs/runs/data-request-s5.jsonl` (51 событие, task 1), снимок плана:
  `docs/runs/data-request-s5-plan.json`.
- Замечание: без явного ограничения в тексте задачи модель ранее добавляла две записи в
  `bonus_ledger` (`manual bonus accrual`, по 100) как аудит начисления; для сценария S5 с
  неизменным `bonus_ledger` формулировка задачи уточнена, стенд перезапущен.
