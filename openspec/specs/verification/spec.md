# verification Specification

## Purpose

Описывает исходы независимой проверки результата: успешный, обычный отказ, невыполнимую задачу и
отказ модели, их влияние на состояние задачи, журнал и интерфейс.

## Requirements

### Requirement: Исходы вердикта проверки

SHALL `Verdict` несёт `outcome` (`passed`, `failed`, `unachievable`, `refused`); старые вердикты без
поля выводятся из `ok`. `submit_verdict` и `ApplyVerdict` отклоняют противоречивые
`ok`/`checks`/`outcome` и неизвестный исход без перехода; `ok: true` требует все `checks[].pass:
true`, `ok: false` — проваленный check или `remarks`, `unachievable`/`refused` — ещё и непустые
`remarks`.

#### Scenario: Старый формат вердикта

- **WHEN** `submit_verdict` вызван с `ok: true` без `outcome` или с `ok: false`, замечаниями и без `outcome`
- **THEN** вердикт получает `passed` или `failed` соответственно, а поведение задачи не меняется

#### Scenario: Невыполнимость и отказ

- **WHEN** verify вызывает `submit_verdict` с `ok: false`, `outcome: "unachievable"` или `"refused"` и непустыми `remarks`
- **THEN** тул принимает вердикт, сохраняет исход и замечания; повторный вердикт в сессии отклоняется

#### Scenario: Несовместимая комбинация

- **WHEN** verify передал `ok: true` с `outcome: "unachievable"`, `ok: false` с `outcome: "unachievable"` без `remarks` или `ok: true` с `checks[].pass: false`
- **THEN** тул возвращает ошибку, вердикт сессии не сохраняется, задача остаётся в `verifying`

### Requirement: Терминальные исходы завершают задачу без возврата ops

SHALL При `outcome: "unachievable"` или `"refused"` задача переходит в `failed` с причинами
`unachievable` или `refused` соответственно, вердикт попадает в `verdict` и `verdict_history` и
публикуется, после чего ops не перезапускается. Обычный `failed` по-прежнему возвращает задачу в
`investigating`; лимит `verify_rounds` не подменяет терминальный исход.

#### Scenario: Задача невыполнима

- **WHEN** verify вынес вердикт `outcome: "unachievable"` на любом раунде, включая последний
- **THEN** задача становится `failed` с `failed: "unachievable"`, `message` содержит эту причину, а новый ход ops не запускается

#### Scenario: Модель отказалась

- **WHEN** verify вынес вердикт `outcome: "refused"`
- **THEN** задача становится `failed` с `failed: "refused"` и не возвращается в ops

#### Scenario: Обычный провал проверки

- **WHEN** verify вынес вердикт `outcome: "failed"` или старый `ok: false` без исхода
- **THEN** задача возвращается в `investigating` с замечаниями, как раньше

### Requirement: Журнал и API различают исходы проверки

SHALL Событие журнала `type: verify` содержит `outcome`; терминальный исход также пишет
`type: result` с `state: failed` и причиной `unachievable`/`refused`. `TaskView.verdict`,
`verdict_history`, SSE-событие `verdict` и JSON API несут `outcome`; `StatusView.message`
содержит `Failed: unachievable` или `Failed: refused`.

#### Scenario: Журнал невыполнимой задачи

- **WHEN** verify вынес `outcome: "unachievable"`
- **THEN** в журнале есть `verify` с `outcome: "unachievable"` и `result` с причиной `unachievable`

#### Scenario: API и status

- **WHEN** человек запрашивает `GET /tasks/{id}` или `status <id>` после терминального вердикта
- **THEN** `verdict.outcome` равен нужному исходу, `state: "failed"`, `failed` — причина, а сообщение содержит её

### Requirement: Verify выбирает исход по фактам и сессии ops

SHALL Инструкция `submit_verdict` объясняет четыре исхода: `passed` — проверки прошли, `failed` —
обычный провал с возвратом ops, `unachievable` — задача не выполнима в текущих условиях сервера,
`refused` — модель ops отказалась выполнять задачу или не намеревалась её исполнять. Verify должен
опираться на факты сервера и при необходимости читать сессию ops; гадать исход запрещено.

#### Scenario: Verify видит отказ ops

- **WHEN** ops явно отказался или заявил, что не будет исполнять задачу, и это видно в `read_ops_session`
- **THEN** verify может отправить `outcome: "refused"` с объяснением в `remarks`

#### Scenario: Отказ не выводится из ожидания или сбоя

- **WHEN** задача ждёт одобрения, план отклонён человеком, гейт отказал или команда упала, но явного отказа ops нет
- **THEN** verify не выбирает `refused` по одному этому факту, а оценивает факты сервера и сессию ops

#### Scenario: Verify не нашёл способа выполнить задачу

- **WHEN** проверяющий установил, что задача невыполнима на сервере независимо от действий ops
- **THEN** verify отправляет `outcome: "unachievable"` с фактами и проверками

### Requirement: Verify проверяет данные через db_query

SHALL Verify получает read-only `db_query`; вход содержит `sql_exec`, `SQLPreview` (таблицы/PKs/
fingerprint/примеры) и `ExecutionSQLFact`. Verify через `db_query` проверяет каждую таблицу плана
(включая cascade): DELETE — отсутствие строк, UPDATE — значения, INSERT — наличие PK/значений,
возвращает checks и пишет запросы в журнал с `actor: verify`.

#### Scenario: Проверка DELETE с cascade
- **WHEN** план удалил тестовых пользователей и их `bonus_ledger`-строки
- **THEN** verify проверяет отсутствие строк в обеих таблицах по PK и отмечает checks `pass` только при совпадении

#### Scenario: Проверка UPDATE
- **WHEN** план начислил бонусы и исполнитель отчитался об успехе
- **THEN** verify читает затронутые строки по PK через `db_query` и сверяет значения с планом

#### Scenario: Данные не изменились
- **WHEN** фактическое состояние БД не совпадает с одобренным планом
- **THEN** verify возвращает `failed` с проваленным check и замечаниями, задача возвращается ops

#### Scenario: Read-only
- **WHEN** verify пытается выполнить мутирующий SQL через `db_query`
- **THEN** запрос отклоняется `sql_refused:`/`BEGIN READ ONLY`, данные не меняются

### Requirement: Журнал verify-запросов к БД

SHALL Запросы verify к БД журналируются как `command` с `actor: verify`, SQL, сводкой `output`
(без строк данных) и `exit_code`; отказы `sqlguard` до исполнения не создают запись `command`, а
отражаются в результате тула.

#### Scenario: Успешный запрос verify
- **WHEN** verify выполнил `db_query` для проверки данных
- **THEN** в журнале есть `command/verify` с SQL, сводкой и `exit_code: 0`

#### Scenario: Отказ guard
- **WHEN** verify передал недопустимый SQL
- **THEN** запрос отклонён до psql, запись `command` не добавлена

### Requirement: Verify получает снимки состояния до изменения

SHALL Вход verify содержит для каждого `sql_exec` замороженные снимки затронутых таблиц до и
после исполнения (count и sha256 строк в порядке PK) в пределах лимита; verify SHALL сравнивать
фактические строки со снимками и не утверждать неизменность остальных строк без снимка «до».

#### Scenario: Неизменные строки подтверждены снимком
- **WHEN** S10 удалил 3 отзыва из 15, а снимок «до» содержит 15 строк, «после» — 12
- **THEN** verify получает оба снимка, сверяет фактическую таблицу и подтверждает неизменность остальных 12 строк по снимку, а не только по тексту плана

#### Scenario: Снимок недоступен из-за лимита
- **WHEN** таблица превышает лимит снимка и снимок помечен неполным
- **THEN** verify проверяет доступные факты и явно указывает ограничение, не заявляя непроверенную неизменность

#### Scenario: Расхождение со снимком
- **WHEN** фактическая таблица не совпадает со снимком «после» или повреждена вне плана
- **THEN** verify возвращает `ok: false` с проваленной проверкой и замечанием
