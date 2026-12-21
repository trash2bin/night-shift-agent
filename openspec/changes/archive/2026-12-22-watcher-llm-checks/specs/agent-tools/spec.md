# Spec Delta

## ADDED Requirements

### Requirement: Тулы заметок watcher

SHALL Набор тулов watcher-сессии: read-only `bash` (через общий гейт и `target.Reader`), `note_list`, `note_read`, `note_write`, `submit_verdict`; мутирующих тулов, `ask_user` и доступа к конфигу/правилам нет. Схемы строгие; `note_write {name, description, text, scope?}` проверяет slug и лимиты, пишет `source: "tool"`, `task: "0"` и переписывает заметку с тем же ключом; `scope` — `server` по умолчанию, `global` явно. Заметки — недоверенные данные, журнал задач не меняется.

#### Scenario: Создание серверной заметки

- **WHEN** модель вызывает `note_write` с `name: "server-profile"` (slug `^[a-z0-9][a-z0-9._-]{0,63}$`), описанием ≤ 200 символов и текстом без `scope`
- **THEN** в `notes.jsonl` добавлена запись с `ts`, `scope: "server"`, `host` текущего сервера, `source: "tool"` и `task: "0"`, текст обрезан до `memory_note_max_bytes`, а `note_list` (индекс с `updated`) и `note_read` её видят

#### Scenario: Переписывание и глобальная заметка

- **WHEN** модель вызывает `note_write` с тем же именем и новым текстом или с `scope: "global"`
- **THEN** новая версия заменяет старую для своего ключа, `updated` в индексе и `note_read` равен `ts` новой записи, глобальная заметка доступна на другом хосте, старые записи файла со своими `ts` не переписываются

#### Scenario: Чтение по имени и ошибки

- **WHEN** модель вызывает `note_read {name, scope?}` с несуществующим именем или `note_write` с невалидным slug/пустым текстом
- **THEN** тул возвращает ошибку с перечнем доступных имён или причиной отклонения; `note_read` ищет сначала пул сервера, затем `global` и возвращает `{name, scope, host, description, text, updated}`, состояние памяти не меняется

#### Scenario: Заметки недоступны target-серверу

- **WHEN** модель пытается через `bash` изменить `/var/lib/agent/memory/notes.jsonl` или файлы правил/промптов
- **THEN** гейт отклоняет команду как `mutate`/`forbidden`; запись заметок идёт только через `note_write` в памяти агента, а вызовы тулов заметок логируются в `slog` без расширения журнала задач
