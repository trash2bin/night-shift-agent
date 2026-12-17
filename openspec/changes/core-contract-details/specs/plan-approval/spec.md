# Spec Delta

## Purpose

Фиксирует, что решение человека по плану уходит в сессию через `core.Reply.Payload`, а проверку
плана и хэша до отправки держит наше приложение. Форма payload и записи решения — `docs/contracts.md`,
разделы «Тулы» и «План и предпросмотр».

## ADDED Requirements

### Requirement: Решение по плану уходит в Reply.Payload
SHALL `approve` и `reject` передают решение в `core.Reply.Payload` как JSON
`{decision, note, plan_id, plan_hash}`; ядро кладёт payload в результат вызова `finish_plan` без
проверки. Текущий план, `plan_id` и `plan_hash` проверяет наше приложение до отправки `Reply`:
расхождение — `Reply` не уходит, состояние не меняется. Заметки `reply`, накопленные в
`awaiting_approval`, приписываются к `note` при решении.

#### Scenario: Одобрение с заметкой
- **WHEN** человек выполнил `approve 7 "перезапусти nginx после правки"` для текущего плана
- **THEN** в сессию ушёл `Reply.Payload` с `decision: "approve"`, `plan_id`, `plan_hash` и `note`, модель видит решение результатом вызова `finish_plan`

#### Scenario: Отклонение с причиной
- **WHEN** человек выполнил `reject 7 "так мы потеряем сессии"`
- **THEN** в сессию ушёл `Reply.Payload` с `decision: "reject"` и причиной в `note`, сессия возобновлена

#### Scenario: Хэш плана разошёлся
- **WHEN** сохранённый план изменился после одобрения и `plan_hash` не совпал с текущим
- **THEN** `Reply` в сессию не отправлен, задача остаётся в `awaiting_approval`, причина названа человеку

#### Scenario: Ядро не проверяет Payload
- **WHEN** в `Reply.Payload` передан payload с чужим `plan_hash`
- **THEN** ядро доставит его модели как есть, поэтому такой payload в сессию не отправляется нашим приложением
