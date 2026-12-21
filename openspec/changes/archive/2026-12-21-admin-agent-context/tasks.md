# Tasks

## 1. Данные агента в AdminService

- [x] 1.1 Добавить `memory.Store.AllNotes(limit)` и использовать все заметки в админке.
- [x] 1.2 Добавить в `AdminService` чтение списка диалогов из задач и filestore, DTO чатов и метод `Chat(ctx, id)`, маршрут `GET /api/admin/chats/{id}`; проверить: чужие/неизвестные id отклоняются, сообщения содержат роли, текст и tool call/result.
- [x] 1.3 Передать `TaskRepo` и filestore в `NewAdminService` из `cmd/agent/serve.go`.

## 2. Веб-интерфейс

- [x] 2.1 Добавить вкладку Agent: список диалогов с фильтром, ленивый просмотр сообщений, все заметки памяти с фильтром; i18n RU/EN.
- [x] 2.2 Показать target-сервер в Overview и рядом с формой задачи, добавить кнопку ручной пробы на Overview и пояснение про single-target.

## 3. Тесты и документация

- [x] 3.1 Покрыть тестами `AllNotes`, список/детали чатов, неизвестный id, новые маршруты и элементы UI; старые тесты зелёные.
- [x] 3.2 Обновить `README.md`, `docs/contracts.md`, спеки; прогнать `./scripts/check.sh`, `gopls check -severity=hint`, `openspec validate --all --strict`, `git diff --check`.
