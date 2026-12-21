# Spec Delta

## ADDED Requirements

### Requirement: Просмотр диалогов агента в админке

SHALL Админка показывает на вкладке `Agent` список диалогов ops/verify из существующих задач и файлового хранилища ядра: задача, вид, conversation id, состояние и время; по выбору диалога страница запрашивает `GET /api/admin/chats/{id}` и показывает сообщения с ролями, текстом, вызовами тулов и результатами. Неизвестный conversation id отклоняется, данные не изменяются.

#### Scenario: Список диалогов из задач

- **WHEN** в состоянии есть задачи с `ops_conversation_id` или `verify_conversation_id`
- **THEN** `GET /api/admin/state` содержит `chats.items` с task, kind, conversation_id и временем, а сама история сообщений в state не загружается

#### Scenario: Ленивый просмотр диалога

- **WHEN** человек открывает диалог в админке
- **THEN** `GET /api/admin/chats/{id}` возвращает роли, текст, tool call и tool result из `engine/conversations/<id>.json`

#### Scenario: Неизвестный диалог

- **WHEN** запрошен conversation id, которого нет среди задач
- **THEN** API отвечает ошибкой, файлы не создаются и не меняются

### Requirement: Все заметки памяти и target-сервер в админке

SHALL Вкладка `Agent` показывает все заметки памяти всех хостов и global с фильтром; `AdminState.memory` содержит их без ограничения host/200. Overview показывает текущий target-сервер (`target_host`) и кнопку ручной read-only пробы; смена сервера в single-target режиме не выполняется и поясняется в UI.

#### Scenario: Заметки всех хостов

- **WHEN** в `notes.jsonl` есть заметки server для разных хостов и global
- **THEN** `GET /api/admin/state` и вкладка Agent показывают их все, с поиском по тексту/задаче

#### Scenario: Видно, куда уходит задача

- **WHEN** человек открывает Overview или форму новой задачи
- **THEN** на странице показан `target_host` из конфигурации запуска

#### Scenario: Ручная проба из Overview

- **WHEN** человек нажимает кнопку пробы на Overview
- **THEN** вызывается тот же read-only `POST /api/admin/probe`, модель не вызывается и задача не создаётся
