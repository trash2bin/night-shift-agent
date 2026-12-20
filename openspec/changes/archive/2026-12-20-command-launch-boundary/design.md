# Design

## Context

Исследования лежат вне репозитория: `/tmp/night-shift-command-launch-research/ast` (разбор
bash-строк через `mvdan.cc/sh/v3/syntax`, 234 теста) и
`/tmp/night-shift-command-launch-research/argv` (прямой разбор argv, 254 теста). Главные находки:

- `command` в плане — это `argv`, но `target.SSH` исполняет `CommandLine(argv)` через удалённый
  login shell. Корректное квотирование сохраняет аргументы, но слова без `/` резолвятся как
  shell builtin/keyword: `let`, `declare`, `printf -v` исполняют арифметические подстановки и
  произвольный код (`eval`/`source` гейт запрещает, эти — нет); `time`/`command`/`exec`/`builtin`
  как bare-имя тоже перехватываются shell.
- Резолв относительного `argv[0]` в `planner.checkCommandExecutable` пропущен
  (`if !filepath.IsAbs(...) { return nil }`), а таблица `writes` не покрывает `sed e/w`,
  `install /dev/stdin` (0755 по умолчанию), `cp /dev/stdin`, `sort -o`, `awk`, `tar`, `curl -o`,
  `rm`/`chmod`; `patch -b/--backup` ошибочно указан value-флагом. `finish_plan` не получает
  `Task.WrittenPaths`.
- `stdin` command не проверяется на NUL; пишущие команды не получают риск-тегов и `writable`;
  `file_write` не проверяет право записи; замена бинарника после одобрения не ловится, потому что
  в предусловиях нет его идентичности.
- `privileged: true`/`cgroup: host` есть у `lab/target` и всех test-стендов с systemd
  (`docker-compose.yaml` — только target под профилем `lab`); `agent` уже без них. Это
  существующий долг стендов, не регресс `target-script-boundary`.

Цели и границы — в `proposal.md`. Промпт не меняется: защита держится кодом и политикой; внешние
данные остаются данными.

## Goals / Non-Goals

**Goals:**
- Закрыть обходы `command` через запись `stdin`/пишущими командами, относительный `argv[0]` и
  shell builtins; собирать и учитывать все пути записи до проверки любого действия и после
  исполнения.
- Проверять бинарники в точном контексте исполнения и закреплять их путь/хэш/иноду/режим в
  предусловиях; исполнять разрешённый абсолютный путь.
- Проверять фактическую запись (`file_write` и пишущие команды) и риск записывающих команд.
- Покрыть всё тестами без сети/LLM; явно зафиксировать исключение `privileged` у стендов.

**Non-Goals:**
- Не менять модель доверия явного `script`-действия и не решать требования ТЗ по изменению данных
  (числа строк, примеры, before-image, проверяемый бэкап) — отдельный change/фаза 2.
- Не парсить `script`-содержимое AST-проходом в этом change'е; AST-исследование задаёт правила
  политики и fail-closed, а не новое действие/тул.
- Не запрещать все неизвестные системные команды: вне таблицы `writes` они остаются `mutate`, а
  границу держат резолв/ELF, `WrittenPaths` и проверка путей; неизвестные писатели вне таблицы —
  остаточный риск.
- Не переписывать systemd-стенды ради отказа от `privileged`: это тестовые фикстуры, явно
  документированные и не входящие в поставку `docker compose up` без профиля `lab`.

## Decisions

**D1. Для `command` — прямой разбор `argv`, без обратного парсинга shell-строки.**
`internal/gate` получает `AnalyzeCommand(argv)` (имя может быть уточнено): снимает обёртки,
возвращает эффективный argv, список исполняемых слотов с контекстом (`User`, `Cwd`, режим PATH),
цели записи `WriteTarget{Path, Raw, Op, FromStdin, Executable, Remove, ...}` и причину
недоказуемости. `argv` уже токенизирован JSON; склейка в shell-строку и разбор `mvdan` либо
меняет смысл (пробелы/`;`/`>`/пустой аргумент), либо после корректного `CommandLine` возвращает
тот же argv и ничего не доказывает. `gate.Classify(target.CommandLine(argv))` остаётся для
запретных правил; пути и граница извлекаются из `argv` по политике. Для bash-строк (`bash`-тул,
`script`) парсер `mvdan` не меняется.

**D2. Политика `writes` расширяется и становится единственным источником извлечения.**
В `default_policy.jsonc` (и Go-структурах `Policy`) добавляются:
- явные таблицы `bool_flags`/`optional_value_flags`/`value_flags` для пишущих команд; `patch -b`
  и `--backup` переносятся в bool; разбираются GNU-кластеры, `--`, `=` и перестановка опций;
- `tee`, `copy_like` (`cp`/`mv`/`install`/`ln`, включая `-t`, `-d`, `-D`, `-T`, `--parents`, оба
  кандидата назначения при неизвестном типе каталога), `simple_writers` (`truncate`, `shred`,
  `touch`, `mkdir`, `unlink`, `patch` только с `-o`; без `-o` — fail-closed), `sed` (`-i`, `w/W`;
  `e`, `s///e`, `-f` — fail-closed), `dd of=`, `sort -o`, `rm`, `permissions`
  (`chmod`/`chown`/`chgrp`; `+x`/`X` и числовой режим с exec-битом помечаются `Executable`);
- `writes.exec_dirs` — системные PATH-каталоги (`/bin`, `/sbin`, `/usr/bin`, `/usr/sbin`,
  `/usr/local/bin`, `/usr/local/sbin`; список в политике, не в коде);
- `unprovable` дополняется `awk`/`gawk`/`mawk`/`nawk`, загрузчиками `ld.so`/`ld-linux*`,
  опасными встроенными/ключами (`let`, `declare`, `typeset`, `printf`, ... — отдельный список
  `shell_names` для проверки planner, чтобы не ломать read-команды `bash`-тула), непрозрачными
  писателями (`tar -x`/`--to-command`, `unzip`, `rsync`, `xargs`, `find -exec/-delete/-fprint*`,
  `curl`/`wget` output flags, `gawk -i`); поведение `gate.Classify` для них должно быть
  запретным или явно fail-closed в planner;
- обёртки возвращают контекст: `sudo -u/--user`, `-D/--chdir`, `-E`/`--preserve-env`, `-i/-s/-e/-R`
  fail-closed; `env -C/-i/-u PATH/-S`; `command -p`; `PATH=`/`LD_*`/`BASH_ENV` — запрещены
  существующим `env.unsafe_vars`; `time -o FILE` — цель записи обёртки; `busybox` — только
  известные апплеты или fail-closed; `command`/`exec`/`builtin`/`time` без `/` считаются
  shell-именами и отклоняются.
Неизвестный флаг пишущей команды, динамический аргумент, `..`/относительный путь без известного
cwd, непрозрачный писатель и неизвестная команда в режиме извлечения дают fail-closed причину
(короткий машинный код причины). Политика валидируется при загрузке; существующие fuzz/seed
инварианты расширяются.

**D3. Транспорт `command` — login shell с quoting; исполняется только разрешённый абсолютный ELF.**
`target.SSH` продолжает вызывать `session.Run(CommandLine(argv))`, но контракт уточняется: sshd
разбирает строку login shell, поэтому `CommandLine` обязан корректно квотировать все аргументы, а
`command`-действие может исполняться только по абсолютному пути проверенного бинарника. Планировщик:
1) отклоняет `argv`/эффективный `argv[0]` без `/`, если имя в `shell_names` (builtins/keywords),
   интерпретатор/загрузчик или неизвестная обёртка; 2) резолвит каждый исполняемый слот цепочки
   (внешнюю обёртку и эффективную команду) на target в точном контексте (`ops` PATH,
   `sudo`/`sudo -u` secure_path, `env -i`/`command -p` default PATH, `sudo -D`/`env -C` cwd;
   `env -u PATH` и неоднозначный PATH — fail-closed); 3) требует существующий регулярный файл с
   exec-битом и ELF-магией (иначе `script_action_required`), раскрывает симлинки; 4) собирает
   `Preview.ResolvedArgv` — копию исходного argv, где исполняемые слоты заменены абсолютными
   разрешёнными путями. `Executor` запускает `ResolvedArgv` (исходный `Action.Command.Argv`
   остаётся в плане и `plan_hash`; при отсутствии `ResolvedArgv` у `command` — `plan_stale:`).
   Это одновременно закрывает shell builtins, разницу PATH между одобрением и исполнением и
   запуск по bare-имени. Абсолютный `/usr/bin/time` и т. п. разрешены как внешние ELF, если
   политика знает обёртку; bare `time`/`command`/`exec`/`builtin` — нет.

**D4. Резолв и предусловия идентичности бинарника.**
Планировщик читает target через `Reader` (записи журнала `command/ops` до одобрения): `command -v`
в нужном контексте (под `sudo -n`/`sudo -n -u <user>` при необходимости), `readlink -f`,
`stat -c '%F %a %d %i'`, `head -c 4`/ELF. В `Preview.Preconditions` добавляются:
`binary_path` (`Target` — разрешённый путь, `Expected` — канонический путь из `readlink -f`),
`binary_sha256` (`sha256sum`), `binary_inode` (`<dev>:<ino>`), `binary_mode` (octal из `stat`).
`EvaluatePreconditions` реализует новые виды; `Executor` уже перепроверяет все предусловия перед
исполнением под замком — расхождение любого из них даёт `plan_stale:`. Исполнение идёт по
`ResolvedArgv`, поэтому даже при совпавшем хэше другого файла путь не подменится. Остаточная
TOCTOU-гонка между проверкой и `exec` через SSH не устраняется полностью; она сужается
проверкой под замком и закреплённым путём. Проверка owner/writable бинарника — остаточный риск,
не блокирует этот change (кроме записи в PATH-каталоги по D5).

**D5. Пути записи, `WrittenPaths` и граница запуска.**
`Preview.WritePaths` (код-вычисленный список целей `command`/`file_write`) и `Preview.ResolvedArgv`
входят в `Preview`, но не в `plan_hash`. До проверки любого действия в `add_actions`/`finish_plan`
в `knownPaths` попадают:
- все `Task.WrittenPaths`, пути `file_write` черновика и новой пачки;
- все цели и кандидаты `WriteTarget` всех `command` черновика и новой пачки (`cp` — dest и
  `dest/base(src)`, `-t` — `destDir/base(src)`, `mv` — источник и назначение, `ln` — ссылка,
  `rm`/`chmod` — операнды, `sed -i` — файлы, `dd of=`, `sort -o`, `tee` и т. д.);
- при разборе относительных путей используется cwd команды (`sudo -D`, `env -C`) или текущий cwd
  target, полученный чтением (`pwd`) один раз на вызов; при неоднозначности — fail-closed.
Проверки границы:
- запись `command` в `exec_dirs` — `script_action_required`;
- `stdin` пишущей команды с shebang (после BOM/пробелов) — `script_action_required`; NUL в
  `stdin` — `schema_error`; `chmod +x`/`install` с exec-битом или запись в `exec_dirs` даёт
  риск-тег `executable_write` (уровень `high`);
- `chmod`/`chown` с exec-битом на пути из `knownPaths` — `script_action_required`;
- любой исполняемый бинарник, разрешённый/канонический путь которого совпадает с `knownPaths`
  (raw/abs/realpath/symlink-цепочка/inode; basename — для имени без `/`), — `script_action_required`;
- после успешного (транспортно завершённого) исполнения `command`/`file_write` исполнитель
  добавляет все `Preview.WritePaths`/путь `file_write` в `Task.WrittenPaths`; `ops` передаёт
  `Task.WrittenPaths` и в `AddActions`, и в `Finish`. `Finish` повторяет все проверки и учитывает
  `Task.WrittenPaths`; успех проверки не отменяет уже записанные пути.
Риск-теги пишущих `command`: `new_file` (цель отсутствует), `file_overwrite` (существует),
`config_write` (под `configWriteRoots`, как `file_write`), `executable_write` (exec-режим,
`chmod +x`, запись в `exec_dirs` — но она отклоняется, поэтому практически `install`/`chmod`).
Существование цели проверяется чтением вместе с `writable` (можно повторно использовать
`stat`/precondition).

**D6. `writable` для `file_write` и пишущих команд.**
`Precondition` получает поле `User string json:"user,omitempty"` (пустое = текущий SSH-пользователь,
иначе `sudo -n -u <user>`). Новый вид `writable`:
- `Target` — путь, `Expected` — `"writable"`;
- для нового файла/каталога проверяется право записи и проход у родительского каталога; для
  существующего — право записи файла (и проход родителя); симлинк раскрывается;
- вычисляется через `Reader` командой `sh -c` (при `User != ""` — с `sudo -n -u <user>`),
  результат `"writable"`/`"not-writable"`, ошибки/таймаут — ошибка чтения, не «ok».
Планировщик добавляет `writable` для `file_write` (с текущим пользователем `ops`, т. е. `User` не
задан) и для целей пишущих `command` (`tee`/`cp`/`mv`/`install`/`dd`/`sed -i`/`patch -o`/
`sort -o`/`truncate`/`shred`/`touch`/`mkdir`/`unlink`/`rm` и т. п.) с эффективным `User` из
обёртки; если предусловие не выполнено, `add_actions`/`finish_plan` возвращают
`precondition_failed:`, план не паркуется. `Executor` перепроверяет `writable` перед действием
(уже общий механизм) — изменение прав после одобрения даёт `plan_stale:`. Для `chmod`/`chown`
отдельное `writable` не ставится (право владения не сводится к `test -w`); они учитываются как
изменённые пути и риск-теги.

**D7. `file_write` сохраняет shebang/NUL-запрет и получает `writable`.**
Поведение `file_write` из `target-script-boundary` не ослабляется: shebang/NUL отклоняются;
добавляется предусловие `writable` (для нового файла — родительский каталог, для существующего —
файл) с текущим пользователем; при отказе — `PreconditionError`/`precondition_failed:`.
Существующие `dir`/`file`/`content_sha256` предусловия сохраняются; исполнитель перепроверяет их
и `writable` перед записью.

**D8. `finish_plan`, `Task.WrittenPaths`, результаты и журнал.**
`planner.Finish` получает `writtenPaths []string` (как `AddActions`); `ops.finishPlan` передаёт
`task.WrittenPaths`. Внутренний `ExecutionResult` заменяет `WrittenPath string` на
`WrittenPaths []string` (`json:"-"`), `ops` добавляет все пути уникально в `Task.WrittenPaths`
после исполнения (транспортная ошибка — пути не добавляются; ненулевой код/таймаут — добавляются,
так как частичная запись возможна). Существующие форматы журнала и `execute_plan_action` не
меняются; чтения планировщика журналируются как раньше (`command`, `actor: ops`). Модель видит
короткие машинные ошибки (`script_action_required:`, `schema_error:`, `precondition_failed:`,
`plan_stale:`) без новых тулов и без изменения схем.

**D9. Риск-тег `executable_write` и карточка.**
В словарь риска добавляется `executable_write` (уровень плана `high`) для пишущих `command`,
которые создают/помечают исполняемый файл (`install` с exec-битом, `chmod +x`/числовой режим с
exec-битом); запись в `exec_dirs` отклоняется, поэтому тег остаётся для не-PATH целей.
`internal/channel/web` показывает тег как в контракте; `i18n.js` получает подпись/hint
`risk.executable_write` на RU/EN. Содержимое `stdin` уже показывается в карточке; для
записывающих команд рядом с путём/тегом достаточно существующего блока деталей, без нового UI.
`file_write`-теги (`new_file`/`file_overwrite`/`config_write`) и `target_script` не меняются.

**D10. Стенды и `privileged`: документированное исключение.**
Основной `docker-compose.yaml` без профиля `lab` содержит только `agent` (`read_only`,
`cap_drop: ALL`, `no-new-privileges`, без `privileged`/`cgroup`); `target` под профилем `lab` и
`test/stands/*/compose.yaml` остаются с `privileged: true`/`cgroup: host`, потому что поднимают
systemd и проверяют системные сценарии. В `scripts/acceptance_lib.py::check_compose_config`
добавляется проверка `agent.get("privileged") is not True` (и отсутствие `cgroup: host` у
`agent`), а `test/stands/README.md`/`README.md` явно называют target-стенды тестовыми фикстурами
с systemd и исключением. `lab/target`/стенды не переписываются; полный отказ от `privileged`
потребует отдельного change'а с заменой systemd-контейнеров.

## Risks / Trade-offs

- [Одобренный `script` остаётся произвольным кодом и может обходить запреты БД/путей] → это
  осознанная граница target-script-boundary; фиксируется в README и остаётся отдельному
  change/фазе 2 по data change.
- [TOCTOU между проверкой предусловий и `exec` по SSH] → закреплённый абсолютный путь,
  `binary_path/sha256/inode/mode` и проверка под замком сужают окно; `fexecve` через SSH нет.
- [Неизвестные команды вне таблицы `writes` могут писать файлы, не попадающие в `WritePaths`] →
  известные писатели и непрозрачные формы закрыты; исполнение записанного пути ловится по
  `WrittenPaths`/ELF; политика расширяется по мере находок.
- [Резолв и проверки бинарников добавляют чтения target до одобрения] → они журналируются
  `command/ops`, как существующие чтения `file_write`; мутаций до одобрения нет.
- [Тесты с scripted target требуют новых записей транскрипта на `command -v`/`pwd`/`sha256sum`] →
  тестовый фейк и фикстуры обновляются централизованно; новые проверки не требуют сети/LLM.
- [Право записи `chmod`/`chown` не проверяется как `writable`] → они всё равно дают тег риска и
  учитываются как изменённые пути; ошибка прав на исполнении возвращается модели.
- [`privileged` у target-стендов остаётся] → явно документировано и проверяется, что поставка
  `agent` неprivileged; systemd-стенды — тестовая фикстура, не поставка.

## Migration Plan

1. Обновить `docs/contracts.md`, `README.md`, `internal/domain` (предусловия, `Preview`, риск-тег,
   `WrittenPaths`) и JSON/хэш-тесты.
2. Расширить `internal/target` (вычисление новых предусловий, `User`, контракт транспорта) и
   `internal/gate` (политика/анализ argv/извлечение целей, fuzz/табличные тесты).
3. Встроить в `internal/planner` резолв, ELF-предусловия, сбор путей, `ResolvedArgv`, `writable`,
   риск-теги и повтор в `Finish`; обновить `internal/agents/ops` и `internal/executor`.
4. Обновить веб-подпись `executable_write`, scripted/компонентные тесты, `scripts/acceptance_lib.py`
   и `test/stands/README.md`; `lab/target`/S1–S8/W1/db-realism не ломать.
5. Прогнать `openspec validate command-launch-boundary --strict`, `./scripts/check.sh`,
   `gopls check -severity=hint` (пусто), smoke `test/stands/db-realism/run.sh up|check|down`.
   Старые одобренные планы с `command` без `ResolvedArgv` после обновления получают `plan_stale:`;
   это намеренное ужесточение, откат — реверт change'а.
