# Proposal

## Why

Независимое ревью после `target-script-boundary` и два исследовательских прототипа показали, что
закрытая связка `file_write` + `command` не закрывает запуск кода через `command`:

- `command` принимает `stdin`, а планировщик проверяет только `argv` и абсолютный `argv[0]`:
  цепочка `sudo tee /usr/local/bin/cleanup` (текст в `stdin`) → `chmod +x` → `cleanup` по имени
  проходит как обычные команды, не получает тега риска и не попадает в `WrittenPaths`;
- транспорт исполняет `CommandLine(argv)` через удалённый login shell: `let`, `declare`,
  `printf -v` и другие встроенные команды/ключевые слова исполняют код в обход проверки
  «argv без оболочки», а `awk`, `sed e`, `tar`, `curl -o` и подобные не покрыты таблицей `writes`;
- проверка абсолютного пути смотрит только регулярный файл и ELF-магию на момент планирования и
  не ловит подмену бинарника между одобрением и исполнением; `file_write` и пишущие команды не
  проверяют фактическое право записи от эффективного пользователя;
- запись через `stdin`/`tee`/`cp`/`install`/`dd`/`sed -i` не отражается в риске и не учитывается
  как путь, который нельзя затем исполнить; `finish_plan` не получает `Task.WrittenPaths`.

Это отдельный узкий change: закрыть границу запуска `command`, сбор путей записи и качество
предпросмотра. Модель доверия к явному `script`-действию и требования ТЗ по изменению данных
(число строк, примеры, проверяемый бэкап) остаются отдельному change'ю/фазе 2.

## What Changes

- **Прямой разбор `argv` по политике.** Гейт получает анализ `command`: снятие обёрток с
  контекстом (`sudo -u`/`-D`/`-E`, `env -C`/`-i`, `command -p`, ...), цели записи известных
  команд (`tee`, `cp`/`mv`/`install`/`ln`, `dd of=`, `sed -i`/`w`, `patch -o` и ошибочный
  `patch -b`, `simple_writers`, `sort -o`, `rm`, `chmod`/`chown`/`chgrp`), кандидаты назначения
  и алиасы; неизвестные флаги, недоказуемые формы и непрозрачные писатели дают fail-closed.
- **Граница запуска и транспорт.** Планировщик отклоняет shell builtins/ключевые слова,
  интерпретаторы/загрузчики (`awk`, `ld.so`, `bash` и т. п.), запуск/запись скриптов, запись в
  PATH-каталоги, shebang в `stdin`, exec-бит на записанном пути и исполнение любого пути из
  `WrittenPaths`/плана (raw, abs, realpath, симлинк, basename, inode). Транспорт остаётся
  login-shell с корректным quoting, но исполняет только разрешённый абсолютный ELF: планировщик
  резолвит всю цепочку бинарников в точном контексте, сохраняет `Preview.ResolvedArgv` и
  предусловия `binary_path`/`binary_sha256`/`binary_inode`/`binary_mode`, а исполнитель
  перепроверяет их перед запуском (`plan_stale:`).
- **Пути и риск записывающих команд.** Все цели записи всех действий черновика, пачки и
  `Task.WrittenPaths` собираются до проверки любого действия; успешное исполнение пишущей
  команды добавляет её пути в `Task.WrittenPaths`; `finish_plan` повторяет проверку с учётом
  `Task.WrittenPaths`. Пишущие команды получают теги `new_file`/`file_overwrite`/`config_write` и
  новый `executable_write` (риск `high`); NUL в `stdin` command отклоняется.
- **Право записи.** `file_write` и пишущие команды получают предусловие `writable` с эффективным
  пользователем (`User` в `Precondition`), проверяемое до одобрения и повторно перед исполнением;
  неписанный план отклоняется до парковки.
- **Стенды и поставка.** Поставка `docker compose up` поднимает только неprivileged `agent`; для
  target-стендов с systemd (`lab`/`test/stands`) фиксируется документированное исключение
  `privileged`/`cgroup: host`, без переписывания systemd-стендов в этом change'е.

## Capabilities

### New Capabilities

Нет.

### Modified Capabilities

- `command-gate`: извлечение целей записи и контекста обёрток из `argv` по JSONC-политике, запрет
  shell-имён/интерпретаторов/непрозрачных писателей, исправление таблиц (`patch -b`, `dd of=`,
  `sed`), честный контракт shell-транспорта.
- `plan-approval`: сбор путей записи, резолв и ELF-идентичность бинарников, `ResolvedArgv`,
  `writable`, риск-теги, граница `command`, повтор в `finish_plan`, расширенный `WrittenPaths`.
- `agent-tools`: отказы `add_actions`/`finish_plan`/`execute_plan_action` на новые нарушения и
  устаревшие предусловия, внутренние результаты с несколькими записанными путями; схемы тулов
  не меняются.
- `human-channel`: отображение тега риска `executable_write` и подсказки об исполняемом файле в
  карточке на RU/EN.
- `test-harness`: табличные, scripted- и компонентные проверки обходов, подмены ELF, `writable` и
  запрета shell-транспорта; проверка стендов/поставки без платных вызовов.
- `deployment`: проверка, что `agent` в поставке неprivileged, а `privileged`/`cgroup: host` у
  target-стендов — только документированное исключение тестовых фикстур с systemd.

## Impact

- `internal/domain`: виды предусловий `binary_path`/`binary_sha256`/`binary_inode`/`binary_mode`/
  `writable`, `Precondition.User`, `Preview.ResolvedArgv`/`Preview.WritePaths`, тег
  `executable_write`, несколько `WrittenPaths` в результате исполнения.
- `internal/target`: вычисление новых предусловий, контекст пользователя, уточнение контракта
  транспорта `command`.
- `internal/gate`: таблицы `writes`/`unprovable`/`shell_names`/`exec_dirs`, анализ `argv` и
  извлечение целей записи с fail-closed, тесты и fuzz-инварианты.
- `internal/planner`: сбор путей всех действий, резолв бинарников через target, `ResolvedArgv`,
  проверки границы, риск-теги, `writable`, `Finish` с `Task.WrittenPaths`.
- `internal/executor`, `internal/agents/ops`: запуск по `ResolvedArgv`, перепроверка предусловий,
  запись всех исполненных путей в `Task.WrittenPaths`, обновление тестовых транскриптов.
- `internal/channel/web`: подпись/подсказка для `executable_write` в RU/EN.
- `docs/contracts.md`, `README.md`, `test/stands/README.md`, `scripts/acceptance_lib.py` (проверка
  `agent` без `privileged`), `openspec/changes/command-launch-boundary`.
- Тесты: `gate`/`planner`/`target`/`executor`/`ops`/`web`, scripted-сценарии, компонентный тест;
  без сети и платных вызовов.
