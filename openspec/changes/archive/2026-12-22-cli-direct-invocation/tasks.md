# Tasks

## 1. Реализация

- [x] 1.1 Добавить в `cmd/agent` диспетчер по `argv[0]` для `ask`, `status`, `approve`, `reject`, `reply`, `watch`; проверить: обе формы вызова работают, `serve` и неизвестные имена не меняются.
- [x] 1.2 Создать в `Dockerfile` симлинки команд на `/usr/local/bin/agent`; проверить: `command -v ask` и остальные команды находятся в образе, `ENTRYPOINT`/`CMD` прежние.
- [x] 1.3 Покрыть диспетчер модульным тестом и обновить `scripts/acceptance.sh` и стенды на буквальную форму `exec agent <cmd>` из ТЗ.
- [x] 1.4 Обновить `README.md`, `docs/contracts.md`, `openspec/changes/ops-verify-agents/design.md` и его дельту `deployment`; убрать ошибочное утверждение об `ENTRYPOINT`.
- [x] 1.5 Прогнать `./scripts/check.sh`, `openspec validate --all --strict` и приёмку с прямым вызовом CLI; проверить: все проверки зелёные.
