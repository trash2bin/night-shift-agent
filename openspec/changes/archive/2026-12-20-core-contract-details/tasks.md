# Tasks

## 1. Конфигурация и владелец сессии

- [x] 1.1 `internal/llm` и `cmd/agent/serve.go`: `pool` — непустое имя пула из `Registry.Pools`, `model` — непустое имя модели из `Registry.Models`; оба проверяются по загруженному реестру на старте, ошибка называет ключ конфига (`docs/contracts.md`, разделы «Конфигурация» и «Реестр моделей ядра»). Проверить: unit-тесты на пул из `pools`, пул не из реестра, пустое значение, пустую модель, модель не из `models` и отказ старта при неизвестном пуле.
- [x] 1.2 `internal/orchestrator` и `internal/agents`: константа владельца `duty`; `Start`, `Attach`, `Reply`, `Stop`, `State` вызываются с `UserID: duty`; при восстановлении задачи используется та же константа (в файле задачи хранятся id сессии и диалога). Проверить: тест «чужие вызовы с другим `UserID` получают `ErrSessionOwned`, задача не меняется» и тест «после рестарта `Attach` и `Reply` идут с `duty`.

## 2. Решение человека в core.Reply

- [x] 2.1 `TaskService.Reply` в `awaiting_reply`: первый шаг — `core.Reply{Text: "<текст>"}`; при `ErrInvalidReply` — прочитать `SessionState.PendingInput` через `agent.State` и повторить `core.Reply{Answers}` с тем же текстом на каждый вопрос; отклонён и повтор — ошибка человеку, сессия запаркована; нет ожидающего вопроса — ошибка до вызова сессии (маппинг — `docs/contracts.md`, раздел «Тулы»). Проверить: тесты «один вопрос свободного текста — ушёл `Text`», «вопрос с выбором — ушёл `Answers` с `QuestionID` из `PendingInput`», «два вопроса — два ответа», «`QuestionID` не равен `PendingInput.ID`», «состояние не изменилось после отклонённого `Reply`», «повторный `ErrInvalidReply` оставляет задачу в `awaiting_reply`», «`reply` в `investigating`/`executing` — ошибка до вызова сессии».
- [x] 2.2 `TaskService.Approve`/`Reject`: проверка текущего плана, `plan_id`, `plan_hash` и единственности решения до отправки; `core.Reply{Payload: {decision, note, plan_id, plan_hash}}`; при расхождении хэша `Reply` не отправляется и состояние не меняется. Проверить: тесты «одобрение кладёт payload в результат `finish_plan`», «хэш разошёлся — `Reply` не ушёл», «отклонение с причиной кладёт payload», «после рестарта `Attach` затем `Reply.Payload` работает».
- [x] 2.3 `reply` в `awaiting_approval` не вызывает `Reply` и копится заметкой, которая приписывается к `note` при решении. Проверить: тест «заметка не возобновляет сессию и не тратит лимит ответов».

## 3. Синхронизация спек `ops-verify-agents`

- [x] 3.1 `openspec/changes/ops-verify-agents/tasks.md` (задача 6.7 и 7.3): описать двухшаговый маппинг ответа — `Reply.Text` для единственного вопроса свободного текста без выбора, `Reply.Answers` с `QuestionID` из `PendingInput` при выборе или нескольких вопросах.
- [x] 3.2 `openspec/changes/ops-verify-agents/specs/agent-runtime/spec.md` (требования про бюджеты и пул): `pool` — имя пула из секции `pools` реестра, `model` — из `models`, оба проверяются по реестру на старте; `validateBudget` требует непустые `Model` и `Pool`; неизвестный пул ядро отвергает только на первом вызове модели.
- [x] 3.3 `openspec/changes/ops-verify-agents/design.md` (раздел «Стыковка с ядром `v0.1.10`»), `specs/task-lifecycle/spec.md`, `specs/agent-tools/spec.md` и `specs/plan-approval/spec.md`: описать владельца `duty` и уточнить, что `status` не отдаёт `PendingInput`; отказ — только `Declined: true`, ответ на вопрос — `Reply.Text`/`Reply.Answers`, решение по плану — `Reply.Payload`.
- [x] 3.4 Проверить согласованность: `openspec validate core-contract-details --strict` и `openspec validate ops-verify-agents --strict` зелёные; `grep` по `QuestionID: <PendingInput.ID>`, отказу через `Reply.Text` и зашитым именам пулов не находит старых формулировок.

## 4. Документация

- [x] 4.1 Сверять `docs/core-behaviors.md` и `docs/contracts.md` с кодом ядра при обновлении пина `agentygo`: проверить, что разделы про бюджеты, `Reply`, пулы, тулы и сессии соответствуют версии в `go.mod` (сверено для `v0.1.10`).

## 5. Синхронизация с ядром v0.1.10

- [x] 5.1 `openspec/changes/ops-verify-agents/{proposal,design,tasks}.md` и `specs/*/spec.md`: пин `v0.1.10`, правило одного исхода `Reply` и двухшаговый маппинг ответа, `budget_turns` в закрытом списке причин `failed`, типизированные `Event.Budget`/`WarningCode`, пулы из реестра, исходы verify-сессии по бюджету и ошибкам.
- [x] 5.2 `docs/core-behaviors.md`: заголовок `v0.1.10`, бюджеты (`Model`/`Pool`, лимит турнов как исход), события (`Budget`, `WarningCode`, `Text` — только отображение), `Reply` (один исход, `ErrInvalidReply`, `Declined`), реестр (`models`/`providers`/`pools`).
- [x] 5.3 Проверка: `openspec validate ops-verify-agents --strict` и `openspec validate core-contract-details --strict` без замечаний; `grep` по устаревшим формулировкам (прежний пин ядра, зашитые имена пулов, отказ через `Reply.Text`, лимит турнов как всегда `succeeded`, текст-only `EventBudget`) пуст.
