# Proposal

## Why
План `ops-verify-agents` описывает требования к ядру `agentygo v0.1.10`; после сверки с его контрактом
остались стыки, не зафиксированные в спеках или зафиксированные по прежнему контракту. Без них первая
же сессия упадёт на проверках ядра, ответ на вопрос соберётся не по правилу одного исхода `Reply`, а
бюджет стоимости не будет считать деньги.

## What Changes

- **Владелец сессии ядра.** `Start` требует непустой `UserID`, остальные вызовы сверяют владельца
  (`ErrSessionOwned`): вводится константа `duty`, она уходит во все вызовы; в файле задачи хранятся id сессии и диалога.
- **Ответ на `ask_user` по правилу одного исхода `Reply`.** `Text` — единственный вопрос свободного
  текста без выбора; при `ErrInvalidReply` — `Answers` из `PendingInput`; отказ — только `Declined`.
  Решение по плану — `Reply.Payload`, проверка плана и хэша наша.
- **Пул и модель из реестра.** `pool` ⊆ `Registry.Pools`, `model` ⊆ `Registry.Models`:
  проверка конфигурацией на старте, пустые отклоняет `validateBudget`.
- **Справочники:** `docs/core-behaviors.md` — поведение ядра, `docs/contracts.md` — точные форматы.

## Capabilities

### Modified Capabilities

- `task-lifecycle` — владелец `duty`, перевод `reply` в `core.Reply`, `status` без `PendingInput`;
  `agent-tools` — ответ на `ask_user` по правилу одного исхода `Reply`.
- `plan-approval` — решение в `Reply.Payload`, проверка хэша и плана приложением;
  `agent-runtime` — `pool`/`model` по `Registry.Pools`/`Registry.Models`.

Capability живут в дельте `ops-verify-agents` (`openspec/specs/` пусто); change применяется после него.

## Impact

- `internal/agents/shared` — константа `duty`; `internal/llm` и `cmd/agent` — проверка пула и модели по реестру; `internal/orchestrator` —
  `PendingInput` через `agent.State`, сборка `core.Reply`, проверка плана и хэша; `internal/agents` —
  вызовы сессии с `UserID = duty`; спеки `ops-verify-agents`, `docs/*`.
