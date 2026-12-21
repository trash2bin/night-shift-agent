# Proposal

## Why

В админке уже видны задачи, расход, журнал, память и метрики watcher, но человек не может
посмотреть полный контекст диалогов агента (ops/verify), все заметки памяти и явно увидеть,
на какой сервер уходит задача. Эти данные уже лежат в файловом хранилище ядра
(`<state_dir>/engine/conversations/*.json`) и памяти (`notes.jsonl`), поэтому нужен только
read-only доступ к ним из существующей админки.

## What Changes

- Добавить в `AdminState` список диалогов агента (задача, вид ops/verify, conversation id,
  состояние, время) из существующих задач и файлового хранилища ядра; историю сообщений
  отдавать по требованию через `GET /api/admin/chats/{id}` (роли, текст, tool call/result).
- Показывать в админке на вкладке `Agent` список диалогов с просмотром сообщений и все заметки
  памяти (включая все хосты) с фильтром; память читать из существующего `notes.jsonl`.
- Показать текущий target-сервер (`TARGET_SSH_HOST`) в Overview и рядом с формой задачи,
  добавить кнопку ручной read-only пробы на Overview; переключение сервера в single-target
  архитектуре не добавляется (только отображение, смена — конфигом/рестартом).

## Capabilities

### Modified Capabilities

- `human-channel`: вкладка Agent с диалогами и заметками, JSON API чатов, отображение target.
- `test-harness`: тесты чтения диалогов, памяти и новых маршрутов без сети и LLM.

## Impact

- `internal/orchestrator`: `AdminService` получает `TaskRepo` и хранилище диалогов, DTO чатов и
  `Chats/Chat`, чтение всех заметок.
- `internal/memory`: метод `AllNotes` для чтения заметок всех хостов.
- `internal/channel/web`: маршрут `GET /api/admin/chats/{id}`, вкладка Agent, `admin.js`/`admin.css`/i18n.
- `cmd/agent/serve.go`: передать task store и filestore в админ-сервис.
- Документация и спеки; формат задач, журнала и conversations не меняется.
