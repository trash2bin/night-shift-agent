# Design

## Decisions

### D1. Источник диалогов — существующий filestore ядра

В задачах уже хранятся `OpsConversationID` и `VerifyConversationID`, а `filestore.Store`
умеет `LoadHistory(ctx, conversationID)` и `ListConversations(ctx, userID)`. Админка не
создаёт новых форматов: список диалогов строится по `TaskRepository.List()` (task id, текст,
состояние, kind ops/verify, conversation id, время задачи), а полная история читается
`LoadHistory` только при открытии диалога. Допускаются только id, найденные в задачах.

### D2. DTO сообщений

`core.Message` преобразуется в `AdminChatMessage{Role, Parts}`; часть (`AdminChatPart`)
содержит `kind`, `text`, имя тула, аргументы/результат как строки JSON и `error`. Так фронт
показывает роли, текст модели, вызовы тулов и результаты без знания внутренних типов ядра.

### D3. Заметки памяти

`memory.Store.AllNotes(limit)` отдаёт заметки всех хостов и global в обратном хронологическом
порядке; админка запрашивает все (limit 0). Старый `Notes(host, limit)` не меняется.

### D4. Target сервер

Архитектура single-target: адрес задаёт `TARGET_SSH_HOST` при старте. Админка показывает
`target_host` в Overview, в подсказке формы задачи и в ответе API; переключение не
реализуется (`SwitchingSupported: false` не нужен — просто отображение и пояснение в UI).
Ручная проба на Overview вызывает тот же read-only `ObserveNow`.

### D5. Вкладка Agent

К существующим вкладкам добавляется `Agent`: список диалогов (фильтр по задаче/тексту/виду),
ленивый просмотр истории сообщений (`GET /api/admin/chats/{id}`) и все заметки памяти с
поиском. Журнал/задачи/гейт не меняются.
