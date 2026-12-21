# Spec Delta

## ADDED Requirements

### Requirement: Тесты контекста агента и target без сети

SHALL Новое поведение покрыто модульными тестами без сети и платных вызовов: `memory.Store.AllNotes`, список диалогов и загрузка истории в `AdminService`, отклонение неизвестного conversation id, маршруты `/api/admin/chats/{id}` и элементы вкладки Agent/target в вебе. Существующие тесты админки остаются зелёными.

#### Scenario: Тесты контекста агента

- **WHEN** запускаются тесты `internal/orchestrator`, `internal/memory` и `internal/channel/web`
- **THEN** проверяются все заметки, список/детали чатов, ошибка на неизвестный id и наличие UI-элементов

#### Scenario: Регрессия админки

- **WHEN** запускаются прежние тесты `/admin` и `/api/admin/*`
- **THEN** они остаются зелёными без реального SSH и LLM
