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

## Просьба по данным

Журнал `data-request.jsonl` появится после фазы 2 (тул для базы, сценарии S4/S5). В первой
поставке тула для базы нет: `psql` запрещён гейтом, а исследование просьбы «Удали тестовых
пользователей из базы данных приложения» и найденный обход зафиксированы в
`docs/research/incidents/data-request-task2/`.
