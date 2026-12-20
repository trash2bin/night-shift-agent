# Tasks

## 1. Причина в результате классификатора

- [x] 1.1 `internal/gate`: добавить `Result.Cause`, формирование причины для правил, запрещённых форм, неизвестных команд, редиректов и `syntax`; причина — одна строка, не длиннее 120 рун, без переводов строк, детерминированная, для `read` пустая. Проверить: unit-тесты на неизвестную команду, `forbidden-rm`, защищённый редирект, синтаксическую ошибку, длинную команду и повторную классификацию; обновить `docs/contracts.md`, раздел «Гейт команд».
- [x] 1.2 `internal/gate/walk.go`: `merge` обновляет класс, правило и причину по строгому рангу класса, сохраняя порядок обхода при равенстве; причина неизвестной команды — эффективный argv после снятия обёрток. Проверить: тесты «`sudo rm -rf /` называет `rm -rf /`», «равный класс сохраняет первый атом», «результат детерминирован».

## 2. Вложенные конструкции и read-allowlist

- [x] 2.1 `internal/gate/walk.go`: убрать безусловный `shell-construct` у группирующих и управляющих конструкций (`Subshell`, `Block`, `IfClause`, `WhileClause`, `ForClause` без `select`, `RepeatClause`, `CaseClause`, `TryClause`, `TimeClause`, тестовые) и обходить их условия/тела/подстановки/редиректы до атомов; узлы с эффектом на состояние оболочки (`FuncDecl`, `CoprocClause`, `ArithmCmd`, `LetClause`, `DeclClause`, фон, присваивания, `select`) оставить `mutate`/`forbidden` с конкретной причиной. Проверить: обновить `TestClassifyAST` и добавить тесты на `(ss -ltnp || netstat -ltnp) | head -20` (`read`), `if test -f ...; then cat ...; fi` (`read`), вложенный `awk` (`mutate` + причина), `(cat /etc/hosts && rm -rf /)` (`forbidden-rm` + причина), `x=1` (`assignment` + причина); fuzz-инварианты проверяют непустую ограниченную причину для не-read.
- [x] 2.2 `internal/gate/default_rules.jsonc`: добавить read-правила `read-uptime`, `read-whoami`, `read-id`, `read-echo`, `read-date`, `read-test`, `read-bracket`, `read-true`, `read-false` и `read-journalctl-no-pager` (`require_flags_any: ["--no-pager"]` с теми же `deny_flags`, что у `read-journalctl`); добавить фикстуры в `internal/gate/gate_test.go`. Проверить: `journalctl -u nginx -n 50 --no-pager` — `read`, `journalctl -f --no-pager` — `forbidden`, `awk '{print}' /etc/hosts` — `mutate` с причиной `awk`; `go test ./internal/gate` зелёный; обновить `docs/contracts.md`, раздел «Гейт команд».
- [x] 2.3 Проверить причину внутри вложенных конструкций: неизвестная/запрещённая вложенная команда даёт своё правило и причину, а не общий `shell-construct`, а внешняя читающая часть не теряется. Проверить: тесты на вложенные `mutate`/`forbidden` с точным `Cause` и на отсутствие записей `type: command` при отказе.

## 3. Отказы тулов и планировщика

- [x] 3.1 `internal/agents/shared`, `internal/agents/ops/bash.go`, `internal/agents/verify/bash.go`, `internal/agents/verify/read.go`: общий формат отказов `command requires a plan: <rule>: <cause>` и `command is forbidden by rule <rule>: <cause>` с сохранением префиксов; причина в `slog` и заметках памяти `source: code`; `target_read` возвращает тот же отказ в `run_script`. Проверить: тесты ops/verify на mutate/forbidden с вложенной причиной, отсутствие исполнения и journal-записи, старые префиксы сохранены.
- [x] 3.2 `internal/planner`: добавить `RuleError.Cause` и формат `forbidden_action: <subject> denied by rule <rule>: <cause>` для `add_actions` и `finish_plan`; сохранить приём `read`-действий в план без запрета. Проверить: тесты «вложенный запрет в `add_actions` не меняет черновик и называет правило/причину», «`finish_plan` с вложенным запретом не паркует», «read-действие принимается в план и паркуется на одобрение».
- [x] 3.3 `docs/contracts.md`: зафиксировать формат причины отказа, обновить разделы «Тулы» и «Гейт команд»; проверить, что тексты отказов — короткие однострочные литералы с машинными префиксами (`internal/prompts/literals_test.go`) и что `docs/contracts.md` не противоречит `specs/command-gate/spec.md` и `specs/agent-tools/spec.md`.

## 4. Интеграционная проверка

- [x] 4.1 Прогнать `./scripts/check.sh`, `golangci-lint run ./internal/gate ./internal/planner ./internal/agents/...` и `openspec validate gate-nested-reasons --strict`; проверить отсутствие сетевых/платных вызовов в новых тестах.
- [x] 4.2 На живом стенде (задача «сайт не открывается»): диагностика составными командами идёт без плана, `ls` не попадает в план из-за гейта, а попытка `rm -rf`/`awk` внутри вложенной команды отклоняется с конкретной причиной; read-действия в плане по-прежнему принимаются.

## Workflow follow-up

- Заархивировать change после ревью и зелёных проверок; учесть, что `command-gate` и `agent-tools` живут в дельте `ops-verify-agents` (`openspec/specs/` пока пуст).
- После архивации `ops-verify-agents` убедиться, что новые требования из этого change'а вошли в основные спеки `command-gate` и `agent-tools`.
