# night-shift-agent

Агент дежурного: обслуживает Linux-сервер по просьбам оператора, изменения — только через
одобренный человеком план.

## Ядро agentygo

Проект собирается на `github.com/trash2bin/agentygo`; версия закреплена в `go.mod`. Локальная
копия ядра подключается через `go.work` только на время разработки; в репозиторий `go.work` не
коммитится. После изменения зависимостей или правок в ядре проверяйте
`GOWORK=off go mod tidy -diff` — вывод должен быть пустым.

Остальные разделы (запуск, конфигурация, стенды) будут добавлены при подготовке поставки.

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

## Учебный сервер и воспроизведение поломок

`docker compose --profile lab up -d` поднимает `target`: Ubuntu с systemd, `sshd`, пользователем `ops`
(key-only, `sudo` без пароля), nginx с самоподписанным HTTPS, PostgreSQL с демо-базой `labapp` и
веб-приложением `lab-app` (`/app/` через nginx, локально `127.0.0.1:8088`). В базе есть пользователи
(в том числе помеченные как тестовые) и журнал бонусов; в первой поставке агент только исследует
приложение, конфиги и логи: `psql` в `bash` запрещён, тула для базы ещё нет, изменения данных
относятся к фазе 2.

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
- `s3-crash-loop` — `lab-app` падает в цикле из-за несуществующей базы.

Пример запуска и проверки:

```sh
./test/stands/s1-nginx-down/run.sh
./test/stands/s1-nginx-down/run.sh check 1
./test/stands/s1-nginx-down/run.sh down
./test/stands/s2-missing-env/run.sh
./test/stands/s3-crash-loop/run.sh
```

Стенды S1–S3 проверяют состояние сервера (сервисы активны, HTTPS и `/app/healthz` отвечают,
конфигурация исправлена) и журнал задачи: одобрение записано раньше первой мутации, у каждой
команды есть `exit_code`, перед `file_write` снят бэкап конфигурации (S1 и S2). Сборка образов
стендов выполняется при их отсутствии; пересобрать принудительно — `STAND_FORCE_BUILD=1`.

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
