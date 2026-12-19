# Поведение ядра `agentygo` v0.1.10

Справочник по тому, что ядро делает само, а что остаётся приложению: бюджеты, стоимость и события
работают, просто часть данных приходит не из того места, где её ищут. Пути к файлам — внутри модуля
`agentygo` версии из `go.mod`. Форматы и соглашения нашего приложения — `docs/contracts.md`.

## Что делает ядро и что делаем мы

| Слой | Ядро `agentygo` | Наше приложение (`night-shift-agent`) |
|---|---|---|
| Цикл сессии | турны «модель → тулы → модель», стриминг, парковка на control-туле, лимиты и бюджеты | системный промпт, набор тулов, провайдер тулов, значения бюджета, решения по плану |
| Хранение | `SessionStore`, `ConversationStore`, `SessionIndex`, `PlanResolver`, `SessionSink`, `UsageSink` (всё закрывает `filestore.Store`) | `TaskService`, состояния задачи, журнал `/var/log/agent/journal.jsonl`, план и его хэш |
| LLM | `llm.Router`: пул провайдеров (цепочка из реестра), ретраи, fallback по моделям, cooldown, лимиты частоты, расчёт стоимости | реестр моделей `models.json` (`models`/`providers`/`pools`), ключ и base URL, выбор модели и пула в бюджете |
| Канал | события сессии (`core.Event`) | CLI, веб-карточки, SSE-поток, привязка событий к задаче |

## Бюджеты и деньги

- `validateBudget` (`internal/agentengine/budget.go`) требует четыре поля: `Model != ""`,
  `Pool != ""`, `MaxTurns >= 1`, `MaxDurationMillis >= 1`. Те же требования к непустым `Model` и
  `Pool` держат `SessionState.Validate` и `store.LoadDefaultBudget`; `MaxToolCalls`, `MaxCostUSD`,
  `Thinking`, `ModelFallbacks` не проверяются.
- Имя пула берётся из секции `pools` реестра моделей (`llm.Registry.Pools`): именованная
  упорядоченная цепочка провайдеров. Неизвестное имя отвергает `llm.ProviderChain` на первом
  обращении к модели ошибкой `unknown provider pool` с именем пула, поэтому `pool` валидируем
  конфигурацией на старте.
- `MaxCostUSD <= 0` выключает проверку стоимости, `MaxToolCalls <= 0` — проверку числа вызовов
  тулов. `MaxDurationMillis` считает только активное время: на паузе таймер стоит.
- **Лимит турнов — реальный исход.** При `turn == MaxTurns` ядро шлёт `EventBudget` с
  типизированным `Budget`, добавляет `WrapUpPrompt` (если задан), даёт `ExtraTurns` (по умолчанию 2)
  и делает финальный вызов без тулов. Текст без вызовов тулов на финальном вызове — `succeeded`;
  вызовы тулов (даже с текстом) или пустой текст — `BudgetExhausted{Resource: "turns"}`: статус
  `failed`, `stop_reason=budget`, `budget_resource=turns`, вызовы закрываются результатом-отказом,
  висячих вызовов в истории не остаётся. `BudgetExhausted` бывает по `turns`, `tool_calls`, `cost`
  и `duration`.
- **Стоимость считает роутер, а не адаптер.** `llm/openai` и `llm/nvidia` заполняют только токены
  (`InputTokens`, `OutputTokens`, `ReasoningTokens`, `CacheReadTokens`, `CacheWriteTokens`);
  `CostUSD` считает `Router` (`llm/accounting.go`) по `pricing` из реестра. Нет реестра или цен —
  стоимость нулевая, лимит стоимости не работает. `Usage.Currency`/`SessionResult.Currency`
  заполняются из верхнего поля `currency` реестра (ISO 4217, по умолчанию `USD`); арифметика идёт по
  числам `pricing` без пересчёта курсов.
- Реестр (`llm.LoadRegistry`) разбирается строго: `DisallowUnknownFields`, неизвестное поле —
  ошибка загрузки. Секции: `models`, `providers` (паттерны ошибок, локдауны, ретраи, таймауты; поля
  `pool` у провайдера нет) и `pools` — именованные упорядоченные цепочки провайдеров
  (`{"pools":{"smart":["openai","deepseek"]}}`). Каждый провайдер входит хотя бы в один пул; пустой
  пул, неизвестный провайдер и повтор в цепочке отклоняют загрузку; неявного перехода между пулами
  нет. Цифры расхода не обязаны приходить в `EventBudget` — источники ниже.

## События и где брать цифры

- Виды событий: `text`, `thinking`, `tool_args_delta`, `status`, `tool_started`, `tool_finished`,
  `budget`, `interaction`, `completed`, `final_text`, `failed`, `cancelled`, `superseded`,
  `expired`, `warning`.
- `EventBudget` несёт типизированное поле `Budget *core.BudgetEvent{Resource, Limit, Used}` и текст
  для отображения `Text`. Для предупреждения о лимите турнов: `Resource: "turns"`, `Limit: MaxTurns`,
  `Used` — номер турна. Токенов и стоимости в `Budget` нет.
- Предупреждения несут `WarningCode` (`core.WarningReplyNotWaiting` — отклонённый `Reply` без
  висящего вызова). `Text` у любого события — только для отображения, фронт его не разбирает.
- Токены, стоимость, турны и вызовы тулов лежат в:
  - `SessionState.Usage` и `SessionState.Turns`/`ToolCalls` (читается через `State`, работает из
    памяти и из стора);
  - `UsageSink` (запись на каждую попытку провайдера с провайдером, моделью и стоимостью);
  - `SessionResult` в терминальном событии `completed`/`failed` (статус, причина,
    `budget_resource`, турны, `cost_usd`, токены).
- Стриминговые события (`text`, `thinking`, `tool_args_delta`) usage не несут.

## Сессии, идентификаторы, пауза, рестарт

- `Start` требует непустые `UserID` и `FrontID`; фронт должен быть зарегистрирован
  `RegisterFront(id)` в этом процессе. Повторная регистрация того же id — ошибка; регистрация
  локальна для экземпляра движка.
- `Ephemeral` допустим только с пустым `ConversationID`. Пустой `ConversationID` создаёт новый
  диалог; непустой должен существовать (`ErrConversationNotFound`), принадлежать тому же `UserID`
  (`ErrConversationOwned`) и не иметь занятой сессии (`ErrActiveSession`).
- `Start` возвращает `Session{ID, ConversationID, Events}`. `Reply`, `Attach`, `Stop`, `State`
  адресуются **id сессии** и `UserID` владельца; чужой `UserID` получает `ErrSessionOwned`.
- Новый `Start` в существующем диалоге после завершённой сессии (не запаркованной и не активной)
  допустим: история и контекст поднимаются с последнего зафиксированного турна, висячие вызовы
  закрываются результатом `interrupted`, у новой сессии свой счётчик турнов и свой бюджет.
- Одна задача — один диалог, `ConversationID` не переиспользуется: старт в занятом диалоге
  вытесняет (`superseded`) запаркованную сессию этого диалога.
- Пауза хранится в `SessionStore`, срок — `LoopConfig.ParkingTTLMillis`. Значение `< 1` ядро
  молча заменяет дефолтом 24 часа; истёкшая пауза не возобновляется (`ErrSessionExpired`).
- После рестарта процесса живых сессий нет. `Reply` по запаркованной сессии возвращает
  `ErrSessionDetached`; `Attach` собирает сессию заново из стора и заново доставляет
  `EventInteraction` с тем же `PendingInput`. Прерванная активная сессия после `Attach`
  продолжается, висящие вызовы тулов закрываются как `interrupted`.
- `Attach` к живой сессии перепривязывает канал событий и тоже переотправляет `EventInteraction`:
  канал однопотребительский, прошлый закрывается, непрочитанные события теряются (метрика
  `events_discarded_on_rebind`).
- Доставка событий не гарантирована: при переполненном буфере и нечитающем фронте событие
  дропается с метрикой `events_dropped` (включая `EventInteraction`). Источник правды — состояние
  сессии (`State`) и история; фронт восстанавливает карточку по `PendingInput` (`Attach`).

## Человеческий ввод: `Reply` и `Interaction`

- `tools.Park(core.Interaction{Kind, Title, Payload, FreeText, Choices})` паркует сессию на
  control-туле. `Interaction.ID` назначает ядро — это id вызова тула
  (`PendingCallID == PendingInput.ID`).
- В одном турне паркует только один control-тул; второй получает `AskUserSinglePending`.
- `Reply` называет ровно один исход:
  - `{Declined: true, Text?}` — отказ; `Text` — сообщение пользователя, дописывается в историю
    отдельным сообщением. Это единственный способ отказаться от ответа.
  - `{Answers}` — ответы на вопросы `ask_user`, проверяются по `PendingInput.FreeText`/`Choices`:
    `QuestionID` — id вопроса (не `PendingInput.ID`), повторы запрещены, обязательные вопросы
    должны быть закрыты, `free_text` принимает только `Text`, `choices` — `Values` из опций или
    `Text`; при `Multiple: false` — не больше одного `Values`.
  - `{Payload}` — произвольный JSON; ядро кладёт его в результат вызова как есть, без проверки.
    На опросник (`PendingInput` с вопросами) `Payload` отклоняется. Наше приложение проверяет
    план и хэш до отправки.
  - `{Cancel: true}` — отмена сессии.
  - Непустой `Text` без `Declined`, `Answers` и `Payload` — ответ на единственный вопрос
    свободного текста опросника без вопросов с выбором: ядро само подставляет его `QuestionID`.
    При выборе или нескольких вопросах, смешении исходов и пустом `Reply` ядро возвращает
    `core.ErrInvalidReply` (алиас `agent.ErrInvalidReply`) до изменения состояния.
- Решение по плану (`approve`/`reject`) идёт в `Reply.Payload` как `{decision, note, plan_id,
  plan_hash}`; ответ на вопрос — `Reply.Text` для единственного вопроса свободного текста без
  выбора, а при выборе или нескольких вопросах приложение читает `SessionState.PendingInput` после
  `ErrInvalidReply` и отправляет `Reply.Answers` с тем же текстом на каждый вопрос.

## Тулы

- `core.ToolDef`: имя, описание, JSON Schema аргументов, `Control`, `TimeoutMillis`.
- Провайдерный тул (`Control: false`) без `TimeoutMillis` валит старт сессии: проверяется `== 0`, а
  `< 0` значит «без ограничения» — поэтому у нас правило `> 0`. Схема компилируется `jsonschema/v6`,
  вызов валидируется до исполнения, лишние поля запрещены схемой.
- `Options.SkipInvalidProviderTools` (по умолчанию `false`) пропускает невалидный тул с логом
  вместо отказа старта; нам это не нужно.
- Порядок турна: провайдерные тулы исполняются параллельно (до `MaxToolParallelism`, порядок
  завершения не гарантирован); control-тулы исполняются отдельно после них, последовательно в
  порядке вызовов турна, без таймаута, квот и гейта частоты; `CallLimit` из `ToolDef` у
  control-тулов не проверяется. Паркует только один control-тул за турн, парковка применяется
  после цикла: любой следующий control-вызов после запаркованного получает результат-ошибку
  `AskUserSinglePending` (в том числе непаркующий `add_actions`).
  `ask_user` встроен; `Options.DisableAskUser: true` убирает его из сессии. Эффективные опции
  снимком лежат в `SessionState.Options` и переживают `Attach`.
- Провайдерные тулы ограничены частотой `LoopConfig.ToolRatePerSecond`/`ToolRateBurst` (дефолт ядра
  5/сек и burst 1; у нас 50/10) и лимитом `MaxToolCalls`. Параллелизм — `MaxToolParallelism`
  (дефолт ядра 4; у нас `tool_parallelism` = 6); `MaxToolCalls` не тратится на control-тулы.

## Умолчания `LoopConfig` и `Dependencies`

- `ExtraTurns` — 2 (`-1` тоже даёт 2, `0` отключает добавочные турны); `MaxToolParallelism` — 4;
  `ToolRatePerSecond` — 5; `ToolRateBurst` — 1; `EventSendTimeoutMillis` — 1000;
  `ParkingTTLMillis` — 24 часа; `StateWriteTimeoutMillis` — 5000; `MaxConcurrentSessions` — 100;
  `WrapUpPrompt` — пусто.
- `NewService`/`New` требуют `LLM`, `Tools` (фабрика `func(core.SessionRef) tools.ToolProvider`),
  `Sessions`, `Plans`, `SessionSink`, `UsageSink`, `Conversations`, `Guard` (у нас
  `agent.NilGuard{}`). `Index` опционален (nil-безопасен), `Meter` и `Logger` имеют дефолты.
