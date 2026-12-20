# Стенды

Каталог `test/stands/<scenario>/` содержит отдельный compose-проект с общим `target` или
собственным образом; общие помощники лежат в `common/`.

## Документированное исключение: privileged и cgroup у target-стендов

Стенды в `test/stands/*` и учебный `target` под профилем `lab` в корневом `docker-compose.yaml`
поднимают systemd (и проверяют системные сценарии), поэтому их compose-файлы используют
`privileged: true` и `cgroup: host`. Это **тестовые фикстуры**, а не поставка агента: основной
`docker compose up` без профиля `lab` поднимает только сервис `agent`, который остаётся
непривилегированным (`read_only`, `cap_drop: ALL`, `no-new-privileges`, без `privileged` и
`cgroup: host`). `scripts/acceptance_lib.py::check_compose_config` проверяет отсутствие
`privileged: true` и `cgroup: host` у `agent` и отклоняет такую поставку. Полный отказ от
`privileged`/`cgroup: host` у стендов с systemd требует отдельного change с заменой
systemd-контейнеров и в этот change не входит.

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

## wrv-boundaries

`wrv-boundaries` — детерминированный target без LLM для границ change
`write-read-verify-boundaries`: Ubuntu с systemd, `sshd`, `ops` с `sudo`, порт SSH
`127.0.0.1:2223` (переопределяется `WRV_SSH_PORT`), compose-проект
`night-shift-stand-wrv-boundaries`. Go-драйвер под тегом `wrvstand` использует реальные
`gate.Reloader` (встроенная политика и внешняя политика с `mode: forbid`), `planner`,
`executor`, ops/verify-тулбоксы и scripted-оркестратор поверх SSH:

```sh
./test/stands/wrv-boundaries/run.sh up
./test/stands/wrv-boundaries/run.sh check [sensitive|integrity|outcomes]
./test/stands/wrv-boundaries/run.sh down
./test/stands/wrv-boundaries/run.sh run [group]
```

Группы проверок: `sensitive` — классификация и отказы чтения секретов (`cat`, glob,
`env -C`, `sudo -D`, `cp`, `base64`, `install`), plan/forbid, ops/verify `bash` и мост
`target_read` без записи `command` в журнал; `integrity` — запрет источников ссылок,
symlink/hardlink-цепочек, pre-existing симлинков, `nlink > 1`, `plan_stale` при подмене цели
`file_write` и обычные записи; `outcomes` — валидация `submit_verdict` и терминальные исходы
`unachievable`/`refused` в scripted-оркестраторе с реальным SSH, журналом, API и веб-рендером.
Проверка `ordinary cp/ln to new destination accepted (real-target candidate regression)`
фиксирует известную регрессию: на реальной ФС кандидат `dest/base(src)` у несуществующего
назначения даёт `readlink -f` exit 1 и план `cp src newdest`/`ln -s src newlink` отклоняется.
Цель не входит в `./scripts/check.sh`.
