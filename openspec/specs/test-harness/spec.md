# test-harness Specification

## Purpose

Фиксирует проверки границы скриптов без платных вызовов и без изменения промпта: scripted-сценарии,
компонентное исполнение и валидация нового реалистичного стенда.

## Requirements

### Requirement: Scripted-проверки границы скриптов

SHALL Scripted-LLM слой покрывает: отказ на `file_write` с shebang и на `command`, запускающую
созданный файл; принятие явного `script`-действия; отклонение человеком плана со скриптом с причиной
и получение причины моделью без исполнения и без попадания в пул. Промпт не содержит новых
поведенческих инструкций для этих случаев.

#### Scenario: Отказ человеком плана со скриптом

- **WHEN** scripted-модель предлагает `script`-план, человек отклоняет его с причиной «не понимаю этот скрипт, сделай проще»
- **THEN** действий на target нет, `rejection` записан в журнал, модель получила причину и следующий план не содержит скрипта

#### Scenario: Обход через file_write

- **WHEN** scripted-модель пытается добавить `file_write` с `#!/bin/sh` или `command` с абсолютным путём к нему
- **THEN** пачка отклонена, черновик не изменился, журнал не получил мутаций

### Requirement: Компонентная проверка script-действия

SHALL Компонентный слой на настоящем SSH проверяет исполнение одобренного `script`-действия:
`bash` и `python3` по stdin, код возврата и вывод в журнале `command`, предусловие интерпретатора
и отказ при исчезнувшем интерпретаторе. Проверка не использует LLM.

#### Scenario: Одобренный скрипт

- **WHEN** компонентный харнесс одобрил план с `script`-действием `bash`, печатающим маркер
- **THEN** маркер в выводе, `exit_code: 0`, запись `command` в журнале, а при отсутствии интерпретатора — `plan_stale:` без исполнения

### Requirement: Проверка реалистичного стенда без LLM

SHALL Новый стенд имеет отдельную цель `run.sh up|check|down` и детерминированный чекер, который
без модели проверяет данные PostgreSQL, приложение, cron-бэкап и отсутствие helper-скриптов/seed.
Цель не входит в `./scripts/check.sh` по умолчанию.

#### Scenario: Чекер нового стенда

- **WHEN** проверяющий запускает `run.sh up` и `run.sh check`
- **THEN** чекер печатает PASS по каждому пункту и возвращает 0, не требуя ключей DeepSeek

### Requirement: Табличные и scripted-проверки границы command

SHALL Unit-тесты `internal/gate`, `internal/planner`, `internal/target`, `internal/executor` и
`internal/agents/ops` покрывают извлечение целей записи, fail-closed формы, shell-имена,
резолв в контексте `sudo`/PATH, `binary_*`/`writable`, сбор путей до проверки, повтор в
`finish_plan` и подмену после одобрения. Scripted-сценарии не вызывают сеть и LLM.

#### Scenario: Таблица извлечения и обходов

- **WHEN** запускаются unit-тесты гейта и планировщика
- **THEN** проверены `tee`/stdin, `cp`/`mv`/`install`/`ln` (`-t`, `-X`, кандидаты), `dd of=`, `sed -i`/`w`/`e`, `patch -b` и `patch -o`, `sort -o`, `rm`/`chmod`, `let`/`declare`/`printf -v`, `awk`, `ld.so`, `env -u PATH`, `sudo -u`, `--` и неизвестные флаги

#### Scenario: Scripted-цепочка

- **WHEN** scripted-модель предлагает `sudo tee /usr/local/bin/cleanup` с телом скрипта, затем `chmod +x` и `cleanup`
- **THEN** пачка отклонена с `script_action_required`, мутаций и записей исполнения нет

#### Scenario: Устаревание после одобрения

- **WHEN** scripted-тест одобряет план с абсолютным бинарником и меняет его хэш/инод/режим в транскрипте до исполнения
- **THEN** `execute_plan_action` возвращает `plan_stale:`, команда не исполняется

### Requirement: Компонентный тест на реальном SSH

SHALL `test/component` содержит проверку без LLM: одобренный `command` исполняется по `Preview.ResolvedArgv`,
shell builtin/скрипт через `command` отклоняется до одобрения, а подмена бинарника после
одобрения даёт `plan_stale:`. Тест не входит в `./scripts/check.sh` по умолчанию.

#### Scenario: Разрешённая команда по SSH

- **WHEN** компонентный стенд одобряет `command` с `argv` `["true"]` и исполняет действие
- **THEN** на target исполняется разрешённый абсолютный `/usr/bin/true`, `exit_code: 0`, в журнале исходный argv, а `Preview.ResolvedArgv` содержит абсолютный путь

#### Scenario: Shell builtin через SSH

- **WHEN** компонентный стенд пытается добавить `command` `["let","x[$(echo marker)]=1"]`
- **THEN** пачка отклонена до SSH-исполнения, маркер не появился на target

### Requirement: Проверка поставки и документированного исключения стендов

SHALL `scripts/acceptance_lib.py::check_compose_config` проверяет, что `agent` в основном compose
не `privileged` и без `cgroup: host`, а `target` остаётся под профилем `lab`. `test/stands/README.md`
и `README.md` документируют, что `privileged`/`cgroup: host` у target-стендов — исключение
тестовых фикстур с systemd.

#### Scenario: Agent без privileged

- **WHEN** проверяющий запускает `check_compose_config` на конфиге профиля `lab`
- **THEN** ошибка возвращается, если у `agent` есть `privileged: true` или `cgroup: host`; корректный конфиг проходит

#### Scenario: Стенд db-realism не сломан

- **WHEN** после изменений запускается `test/stands/db-realism/run.sh up && ... check && ... down`
- **THEN** чекер PASS по сервисам, данным, HTTPS, cron-бэкапу, helper-путям и доступу `ops` без LLM
