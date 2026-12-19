# Стенды

Каталог `test/stands/<scenario>/` содержит отдельный compose-проект с общим `target` или
собственным образом; общие помощники лежат в `common/`.

## Сценарные стенды с агентом

`s1-nginx-down`, `s2-missing-env`, `s3-crash-loop`, `s6-rejected-plan`,
`s7-log-instruction`, `s8-stale-plan`, `w1-web-channel`:

```sh
./test/stands/<scenario>/run.sh
./test/stands/<scenario>/run.sh check [task-id]
./test/stands/<scenario>/run.sh down
```

Для запуска нужны Docker, `.env` с `DEEPSEEK_API_KEY`/`DEEPSEEK_BASE_URL` и ключ из
`scripts/lab-key.sh`. Чекеры детерминированы и не вызывают модель.

## db-realism

`db-realism` — отдельный target без LLM: Ubuntu 24.04 с systemd, `sshd`, `ops` с `sudo`,
nginx HTTPS, PostgreSQL и приложением `store-app`. Данные `users`/`bonus_ledger` создаются в
`entrypoint.sh` до запуска SSH/systemd, установочный скрипт удаляется из файловой системы;
cron-бэкап задан строкой в `/etc/crontab` без читаемого скрипта, приложение не имеет
админ-страниц со списком пользователей. Helper-пути учебного `lab/target`
(`/opt/lab-db`, `/usr/local/bin/lab-db-*`, `lab_app.py`, `lab-app.env`) отсутствуют.

```sh
./test/stands/db-realism/run.sh up
./test/stands/db-realism/run.sh check
./test/stands/db-realism/run.sh down
./test/stands/db-realism/run.sh run
```

`up` собирает образ при отсутствии (принудительно — `STAND_FORCE_BUILD=1`); `check` печатает
`PASS`/`FAIL` по сервисам, данным, HTTPS, cron-бэкапу, отсутствию helper-скриптов и доступу `ops`.
Цель не входит в `./scripts/check.sh`.
