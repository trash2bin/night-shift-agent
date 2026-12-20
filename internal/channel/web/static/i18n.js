// i18n.js: RU/EN translations and header language toggle for the task console.
(function () {
  "use strict";

  var STORAGE_KEY = "night-shift-lang";
  var root = document.documentElement;
  var DICT = {
    en: {
      "nav.tasks": "Tasks",
      "theme.light": "[ LIGHT ]",
      "theme.dark": "[ DARK ]",
      "theme.label": "Color theme",
      "lang.label": "Language",
      "eyebrow.duty": "DUTY CONSOLE",
      "title.tasks": "Tasks",
      "title.task": "Task",
      "title.liveTail": "live",
      "state.investigating": "Investigating",
      "state.awaiting_approval": "Awaiting approval",
      "state.awaiting_reply": "Needs your reply",
      "state.executing": "Executing",
      "state.verifying": "Verifying",
      "state.done": "Complete",
      "state.failed": "Failed",
      "summary.passedChecks": "Passed checks: {count}",
      "summary.verified": "Verified successfully",
      "summary.failed": "Task failed",
      "list.subtitle": "Ask the on-call agent to investigate or change the server. Every plan waits for your approval before anything changes.",
      "form.newTask": "New task",
      "form.placeholder": "Describe the problem, for example: The website is not opening",
      "form.hint": "The agent investigates first and proposes a plan.",
      "form.ask": "Ask agent",
      "eyebrow.queue": "QUEUE",
      "list.allTasks": "All tasks",
      "list.refresh": "Refresh",
      "group.attention": "Needs your attention",
      "group.attentionHint": "Waiting for a decision or an answer",
      "group.active": "In progress",
      "group.activeHint": "Agent is working",
      "group.closed": "Finished",
      "group.closedHint": "Done or failed",
      "list.emptyTitle": "No tasks yet",
      "list.emptyHint": "Describe the problem above to start a task. The agent will investigate and return with a plan for your approval.",
      "risk.low": "low",
      "risk.medium": "medium",
      "risk.high": "high",
      "risk.target_script": "script on target",
      "risk.executable_write": "writes an executable file",
      "risk.secret_read": "reads a sensitive file",
      "risk.data_write": "changes database data",
      "action.sql": "sql",
      "action.database": "database",
      "action.affectedRows": "affected rows",
      "action.rows": "rows",
      "action.primaryKey": "primary_key",
      "action.fingerprint": "fingerprint",
      "action.examples": "examples",
      "action.pks": "primary keys",
      "action.sqlDetails": "SQL preview details",
      "action.undoLog": "undo_log",
      "action.undoPending": "undo_pending",
      "action.backupRequired": "A full database backup is created automatically before the first data change.",
      "action.backupDeleteAfterVerify": "Delete database backup after successful verification",
      "nav.back": "← All tasks",
      "nav.backTask": "← Task",
      "eyebrow.task": "TASK",
      "eyebrow.request": "REQUEST",
      "stage.investigate": "Investigate",
      "stage.approval": "Plan approval",
      "stage.execute": "Execute",
      "stage.verify": "Verify",
      "stage.done": "Done",
      "workflow.current": "current stage",
      "next.label": "next step",
      "next.plan": "plan {id}",
      "next.awaiting_approval": "Review {plan} and approve or reject it below. Nothing changes on the server until you approve.",
      "next.awaiting_approval_no_plan": "Review the proposed plan and approve or reject it below. Nothing changes on the server until you approve.",
      "next.awaiting_reply": "The agent needs your answer before it can continue.",
      "next.executing": "The agent is executing the approved plan. Follow live activity in the side panel.",
      "next.verifying": "The verify agent is checking the result independently.",
      "next.done": "Task complete and verified. The final result is shown below.",
      "next.failed": "Task failed. {message} No further actions will run.",
      "next.approved": "The approved plan is in progress. Only actions you approved can be executed.",
      "next.investigating": "The agent is investigating. It only reads the server until you approve a plan.",
      "outcome.result": "RESULT",
      "outcome.failed": "FAILED",
      "question.eyebrow": "NEEDS YOUR ANSWER",
      "question.title": "Question",
      "question.replyLabel": "Reply",
      "question.placeholder": "Your answer",
      "question.send": "Send reply",
      "plan.eyebrow": "PLAN",
      "plan.actions.one": "action",
      "plan.actions.few": "actions",
      "plan.actions.many": "actions",
      "plan.technical": "Technical details",
      "plan.planId": "plan_id",
      "plan.plansCount": "plans_count",
      "plan.verifyRound": "Verification round",
      "plan.risk": "risk",
      "action.label": "Action",
      "action.repeat": "repeat",
      "action.command": "command",
      "action.stdin": "stdin",
      "action.file": "file",
      "action.script": "script",
      "action.interpreter": "interpreter",
      "action.riskTags": "risk_tags",
      "action.sensitiveReadWarning": "This action reads a sensitive file. Its content is not shown here.",
      "action.rollback": "rollback",
      "action.preview": "Preview & safety details",
      "action.newFile": "new_file",
      "action.sizeBefore": "size_before",
      "action.shaBefore": "sha256_before",
      "action.backup": "backup",
      "action.preconditions": "preconditions",
      "action.expected": "expected",
      "action.modelClaims": "model_claims_mismatch",
      "decision.eyebrowRecorded": "HUMAN DECISION",
      "decision.title": "Decision",
      "decision.approved": "Approved",
      "decision.rejected": "Rejected",
      "decision.note": "note",
      "decision.eyebrowPending": "YOUR DECISION",
      "decision.titlePending": "Approve or reject plan {plan}",
      "decision.titlePendingNoPlan": "Approve or reject the plan",
      "decision.hint": "Nothing changes on the server until you approve. Approval applies only to this exact plan.",
      "decision.approvalNote": "Approval note (optional)",
      "decision.approvalPlaceholder": "Optional",
      "decision.approve": "Approve",
      "decision.rejectReason": "Rejection reason (required)",
      "decision.rejectPlaceholder": "Why this plan is not acceptable",
      "decision.reject": "Reject",
      "verify.eyebrow": "INDEPENDENT CHECK",
      "verify.title": "Verification",
      "verify.rounds.one": "round",
      "verify.rounds.few": "rounds",
      "verify.rounds.many": "rounds",
      "verify.passed": "✓ Passed",
      "verify.failed": "✗ Failed",
      "verify.unachievable": "! Unachievable",
      "verify.refused": "× Refused",
      "verify.checkPassed": "Passed",
      "verify.checkFailed": "Failed",
      "verify.round": "Round {round}",
      "verify.showChecks": "Show checks ({count})",
      "verify.expected": "expected",
      "verify.actual": "actual",
      "verify.remarks": "remarks",
      "verify.none": "none",
      "verify.empty": "No verdict yet. The verify agent runs after the approved plan is executed.",
      "verify.noChecks": "No checks",
      "live.eyebrow": "REALTIME",
      "live.title": "Live",
      "live.inputTokens": "input tokens",
      "live.outputTokens": "output tokens",
      "live.cost": "cost",
      "live.turns": "turns",
      "live.toolCalls": "tool calls",
      "live.modelStream": "MODEL STREAM",
      "live.activity": "ACTIVITY",
      "live.empty": "Live events will appear here while the task runs.",
      "live.emptyDone": "This task has finished; the detailed trace keeps its last live events.",
      "live.openTrace": "Open detailed trace",
      "live.planReady": "Plan ready",
      "trace.eyebrow": "DETAILED TRACE",
      "trace.filterAll": "All",
      "trace.filterModel": "Model",
      "trace.filterTools": "Tools",
      "trace.filterEvents": "Events",
      "trace.follow": "Follow",
      "trace.loading": "Loading trace…",
      "trace.empty": "No live trace yet. Events appear here while the agent works.",
      "trace.noHistory": "Live trace is available only while the agent is running. Task state, plan, verdict, usage and command history remain saved.",
      "trace.modelThinking": "Model thinking",
      "trace.modelText": "Model text",
      "trace.tool": "Tool · {tool}",
      "trace.toolStarted": "started",
      "trace.toolFinished": "finished",
      "trace.command": "Command · exit {code}",
      "trace.state": "Stage",
      "trace.plan": "Plan",
      "trace.verdict": "Verification round {round}",
      "trace.usage": "Model usage",
      "trace.warning": "Warning",
      "trace.event": "Event",
      "trace.output": "output",
      "trace.stdout": "stdout",
      "trace.stderr": "stderr",
      "trace.args": "arguments",
      "trace.error": "error",
      "trace.duration": "{ms} ms",
      "trace.timedOut": "timed out",
      "trace.truncated": "truncated",
      "trace.more": "details",
      "trace.risk": "risk",
      "trace.actions": "actions",
      "trace.remarks": "remarks",
      "trace.round": "round",
      "trace.phaseThinking": "thinking",
      "trace.phaseOutput": "text",
      "live.thinking": "thinking",
      "live.output": "output",
      "stream.connecting": "connecting",
      "stream.connected": "connected",
      "stream.complete": "complete",
      "stream.reconnecting": "reconnecting",
      "stream.polling": "polling",
      "event.state": "Stage changed",
      "event.tool": "Tool {tool} · {phase}",
      "event.command": "Command · exit {code}",
      "event.usage": "Model usage updated",
      "event.warning": "Budget warning",
      "event.plan": "Plan proposed {id}",
      "event.verdict": "Verification round {round} · {status}",
      "event.verdictPassed": "passed",
      "event.verdictFailed": "failed",
      "event.checks": "{n} checks",
      "event.raw": "raw event",
      "event.timedOut": "timed out",
      "event.truncated": "output truncated"
    },
    ru: {
      "nav.tasks": "Задачи",
      "theme.light": "[ СВЕТЛАЯ ]",
      "theme.dark": "[ ТЁМНАЯ ]",
      "theme.label": "Цветовая тема",
      "lang.label": "Язык",
      "eyebrow.duty": "ПУЛЬТ ДЕЖУРНОГО",
      "title.tasks": "Задачи",
      "title.task": "Задача",
      "title.liveTail": "журнал",
      "state.investigating": "В работе",
      "state.awaiting_approval": "Ждёт одобрения",
      "state.awaiting_reply": "Нужен ваш ответ",
      "state.executing": "Выполняется",
      "state.verifying": "Проверяется",
      "state.done": "Завершено",
      "state.failed": "Ошибка",
      "summary.passedChecks": "Пройдено проверок: {count}",
      "summary.verified": "Проверка пройдена",
      "summary.failed": "Задача завершилась ошибкой",
      "list.subtitle": "Попросите дежурного агента разобраться или изменить сервер. Любой план ждёт вашего одобрения — без него ничего не меняется.",
      "form.newTask": "Новая задача",
      "form.placeholder": "Опишите проблему, например: сайт не открывается",
      "form.hint": "Агент сначала разберётся и предложит план.",
      "form.ask": "Поставить задачу",
      "eyebrow.queue": "ОЧЕРЕДЬ",
      "list.allTasks": "Все задачи",
      "list.refresh": "Обновить",
      "group.attention": "Ждут вашего решения",
      "group.attentionHint": "Ждут решения или ответа",
      "group.active": "В работе",
      "group.activeHint": "Агент работает",
      "group.closed": "Завершённые",
      "group.closedHint": "Готово или ошибка",
      "list.emptyTitle": "Задач пока нет",
      "list.emptyHint": "Опишите проблему выше, чтобы поставить задачу. Агент разберётся и вернётся с планом на одобрение.",
      "risk.low": "низкий",
      "risk.medium": "средний",
      "risk.high": "высокий",
      "risk.target_script": "скрипт на сервере",
      "risk.executable_write": "запись исполняемого файла",
      "risk.secret_read": "чтение чувствительного файла",
      "risk.data_write": "изменение данных БД",
      "action.sql": "SQL",
      "action.database": "база данных",
      "action.affectedRows": "затрагивается строк",
      "action.rows": "строк",
      "action.primaryKey": "первичный ключ",
      "action.fingerprint": "отпечаток",
      "action.examples": "примеры",
      "action.pks": "первичные ключи",
      "action.sqlDetails": "Детали SQL-предпросмотра",
      "action.undoLog": "журнал отката",
      "action.undoPending": "временный откат",
      "action.backupRequired": "Полный бэкап БД создаётся автоматически перед первым изменением данных.",
      "action.backupDeleteAfterVerify": "Удалить бэкап БД после успешной проверки",
      "nav.back": "← Все задачи",
      "nav.backTask": "← К задаче",
      "eyebrow.task": "ЗАДАЧА",
      "eyebrow.request": "ЗАПРОС",
      "stage.investigate": "Исследование",
      "stage.approval": "Одобрение плана",
      "stage.execute": "Исполнение",
      "stage.verify": "Проверка",
      "stage.done": "Готово",
      "workflow.current": "текущая стадия",
      "next.label": "следующий шаг",
      "next.plan": "план {id}",
      "next.awaiting_approval": "Проверьте {plan} и одобрите или отклоните его ниже. На сервере ничего не изменится до вашего одобрения.",
      "next.awaiting_approval_no_plan": "Проверьте предложенный план и одобрите или отклоните его ниже. На сервере ничего не изменится до вашего одобрения.",
      "next.awaiting_reply": "Агенту нужен ваш ответ, чтобы продолжить.",
      "next.executing": "Агент выполняет одобренный план. Следите за активностью в боковой панели.",
      "next.verifying": "Проверяющий агент независимо проверяет результат.",
      "next.done": "Задача выполнена и проверена. Итог ниже.",
      "next.failed": "Задача завершилась с ошибкой. {message} Дальнейшие действия не выполняются.",
      "next.approved": "Одобренный план в работе. Могут выполняться только одобренные действия.",
      "next.investigating": "Агент исследует сервер. Он только читает и ничего не меняет до одобрения плана.",
      "outcome.result": "РЕЗУЛЬТАТ",
      "outcome.failed": "ОШИБКА",
      "question.eyebrow": "НУЖЕН ВАШ ОТВЕТ",
      "question.title": "Вопрос",
      "question.replyLabel": "Ответ",
      "question.placeholder": "Ваш ответ",
      "question.send": "Отправить ответ",
      "plan.eyebrow": "ПЛАН",
      "plan.actions.one": "действие",
      "plan.actions.few": "действия",
      "plan.actions.many": "действий",
      "plan.technical": "Технические детали",
      "plan.planId": "plan_id",
      "plan.plansCount": "plans_count",
      "plan.verifyRound": "Раунд проверки",
      "plan.risk": "риск",
      "action.label": "Действие",
      "action.repeat": "повтор",
      "action.command": "команда",
      "action.stdin": "stdin",
      "action.file": "файл",
      "action.script": "скрипт",
      "action.interpreter": "интерпретатор",
      "action.riskTags": "риск-теги",
      "action.sensitiveReadWarning": "Это действие читает чувствительный файл. Его содержимое здесь не показывается.",
      "action.rollback": "откат",
      "action.preview": "Предпросмотр и безопасность",
      "action.newFile": "новый файл",
      "action.sizeBefore": "размер до",
      "action.shaBefore": "sha256 до",
      "action.backup": "бэкап",
      "action.preconditions": "предусловия",
      "action.expected": "ожидается",
      "action.modelClaims": "model_claims_mismatch",
      "decision.eyebrowRecorded": "РЕШЕНИЕ ЧЕЛОВЕКА",
      "decision.title": "Решение",
      "decision.approved": "Одобрено",
      "decision.rejected": "Отклонено",
      "decision.note": "заметка",
      "decision.eyebrowPending": "ВАШЕ РЕШЕНИЕ",
      "decision.titlePending": "Одобрить или отклонить план",
      "decision.titlePendingNoPlan": "Одобрить или отклонить план",
      "decision.hint": "На сервере ничего не изменится до одобрения. Одобрение относится только к этому плану.",
      "decision.approvalNote": "Заметка к одобрению (необязательно)",
      "decision.approvalPlaceholder": "Необязательно",
      "decision.approve": "Одобрить",
      "decision.rejectReason": "Причина отклонения (обязательно)",
      "decision.rejectPlaceholder": "Почему план не подходит",
      "decision.reject": "Отклонить",
      "verify.eyebrow": "НЕЗАВИСИМАЯ ПРОВЕРКА",
      "verify.title": "Проверка",
      "verify.rounds.one": "раунд",
      "verify.rounds.few": "раунда",
      "verify.rounds.many": "раундов",
      "verify.passed": "✓ Пройдено",
      "verify.failed": "✗ Ошибка",
      "verify.unachievable": "! Невыполнимо",
      "verify.refused": "× Отказ модели",
      "verify.checkPassed": "Пройдено",
      "verify.checkFailed": "Не пройдено",
      "verify.round": "Раунд {round}",
      "verify.showChecks": "Показать проверки ({count})",
      "verify.expected": "ожидалось",
      "verify.actual": "получено",
      "verify.remarks": "замечания",
      "verify.none": "нет",
      "verify.empty": "Проверки ещё не было. Проверяющий агент запустится после выполнения одобренного плана.",
      "verify.noChecks": "Проверок нет",
      "live.eyebrow": "ОНЛАЙН",
      "live.title": "Активность",
      "live.inputTokens": "вх. токены",
      "live.outputTokens": "вых. токены",
      "live.cost": "стоимость",
      "live.turns": "ходы",
      "live.toolCalls": "вызовы тулов",
      "live.modelStream": "ПОТОК МОДЕЛИ",
      "live.activity": "СОБЫТИЯ",
      "live.empty": "Здесь появятся события, пока задача выполняется.",
      "live.emptyDone": "Задача завершена. Подробный журнал хранит последние живые события.",
      "live.openTrace": "Открыть подробный журнал",
      "live.planReady": "План готов",
      "trace.eyebrow": "ПОДРОБНЫЙ ЖУРНАЛ",
      "trace.filterAll": "Все",
      "trace.filterModel": "Модель",
      "trace.filterTools": "Инструменты",
      "trace.filterEvents": "События",
      "trace.follow": "Следовать",
      "trace.loading": "Загрузка журнала…",
      "trace.empty": "Журнал пока пуст. События появятся, когда агент начнёт работу.",
      "trace.noHistory": "Живой журнал доступен только во время работы агента. Состояние задачи, план, вердикт, расход и журнал команд сохраняются.",
      "trace.modelThinking": "Модель думает",
      "trace.modelText": "Модель отвечает",
      "trace.tool": "Инструмент · {tool}",
      "trace.toolStarted": "запущен",
      "trace.toolFinished": "завершён",
      "trace.command": "Команда · код {code}",
      "trace.state": "Стадия",
      "trace.plan": "План",
      "trace.verdict": "Проверка, раунд {round}",
      "trace.usage": "Расход модели",
      "trace.warning": "Предупреждение",
      "trace.event": "Событие",
      "trace.output": "вывод",
      "trace.stdout": "stdout",
      "trace.stderr": "stderr",
      "trace.args": "аргументы",
      "trace.error": "ошибка",
      "trace.duration": "{ms} мс",
      "trace.timedOut": "таймаут",
      "trace.truncated": "обрезано",
      "trace.more": "подробнее",
      "trace.risk": "риск",
      "trace.actions": "действий",
      "trace.remarks": "замечания",
      "trace.round": "раунд",
      "trace.phaseThinking": "размышления",
      "trace.phaseOutput": "ответ",
      "live.thinking": "размышления",
      "live.output": "ответ",
      "stream.connecting": "подключение",
      "stream.connected": "подключено",
      "stream.complete": "завершено",
      "stream.reconnecting": "переподключение",
      "stream.polling": "опрос",
      "event.state": "Стадия изменена",
      "event.tool": "Инструмент {tool} · {phase}",
      "event.command": "Команда · код {code}",
      "event.usage": "Расход модели обновлён",
      "event.warning": "Предупреждение о лимите",
      "event.plan": "Предложен план {id}",
      "event.verdict": "Проверка, раунд {round} · {status}",
      "event.verdictPassed": "пройдена",
      "event.verdictFailed": "ошибка",
      "event.checks": "проверок: {n}",
      "event.raw": "сырое событие",
      "event.timedOut": "таймаут",
      "event.truncated": "вывод обрезан"
    }
  };

  function storedLang() {
    try {
      var value = window.localStorage.getItem(STORAGE_KEY);
      return value === "ru" || value === "en" ? value : null;
    } catch (err) {
      return null;
    }
  }

  function storeLang(value) {
    try { window.localStorage.setItem(STORAGE_KEY, value); } catch (err) {}
  }

  function current() {
    var attr = root.getAttribute("lang");
    return attr === "en" ? "en" : "ru";
  }

  function t(key, vars) {
    var table = DICT[current()] || DICT.en;
    var value = table[key];
    if (value === undefined) value = DICT.en[key];
    if (value === undefined) return key;
    if (vars) {
      Object.keys(vars).forEach(function (name) {
        value = value.split("{" + name + "}").join(String(vars[name]));
      });
    }
    return value;
  }

  function translateNextStep(node) {
    var kind = node.getAttribute("data-next-kind");
    if (!kind) return;
    var plan = node.getAttribute("data-plan-id") || "";
    var message = "";
    var messageEl = document.getElementById("task-message");
    if (messageEl) message = messageEl.textContent || "";
    var key = "next." + kind;
    var vars = {};
    if (kind === "awaiting_approval") {
      if (plan) vars.plan = t("next.plan", { id: plan });
      else { key = "next.awaiting_approval_no_plan"; }
    } else if (kind === "failed") {
      vars.message = message;
    }
    var label = node.querySelector(".field-label");
    if (label) label.textContent = t("next.label");
    // Заменяем только текстовый узел после метки, сохраняя span.field-label.
    var textNode = null;
    for (var i = 0; i < node.childNodes.length; i++) {
      if (node.childNodes[i].nodeType === 3 && node.childNodes[i].textContent.trim() !== "") {
        textNode = node.childNodes[i];
        break;
      }
    }
    var translated = t(key, vars);
    if (!textNode) {
      textNode = document.createTextNode(" " + translated);
      node.appendChild(textNode);
    } else {
      textNode.textContent = " " + translated;
    }
  }

  function translate(scope) {
    var area = scope || document;
    var nodes = area.querySelectorAll("[data-i18n]");
    for (var i = 0; i < nodes.length; i++) {
      var key = nodes[i].getAttribute("data-i18n");
      if (key) {
        var count = nodes[i].getAttribute("data-i18n-count");
        nodes[i].textContent = t(key, count === null ? null : { count: count });
      }
    }
    var placeholders = area.querySelectorAll("[data-i18n-placeholder]");
    for (var j = 0; j < placeholders.length; j++) {
      var pkey = placeholders[j].getAttribute("data-i18n-placeholder");
      if (pkey) placeholders[j].setAttribute("placeholder", t(pkey));
    }
    var plurals = area.querySelectorAll("[data-i18n-plural]");
    for (var p = 0; p < plurals.length; p++) {
      var pluralKey = plurals[p].getAttribute("data-i18n-plural");
      var count = Math.abs(parseInt(plurals[p].getAttribute("data-i18n-count"), 10) || 0);
      var mod10 = count % 10;
      var mod100 = count % 100;
      var category = "many";
      if (current() === "ru") {
        if (mod10 === 1 && mod100 !== 11) category = "one";
        else if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) category = "few";
      } else {
        category = count === 1 ? "one" : "many";
      }
      if (pluralKey) plurals[p].textContent = t(pluralKey + "." + category);
    }
    var risks = area.querySelectorAll("[data-risk]");
    for (var k = 0; k < risks.length; k++) {
      var risk = risks[k].getAttribute("data-risk");
      if (risk) risks[k].textContent = t("risk." + risk);
    }
    var states = area.querySelectorAll("[data-i18n-state]");
    for (var s = 0; s < states.length; s++) {
      var state = states[s].getAttribute("data-i18n-state");
      if (!state) continue;
      var stateKey = "state." + state;
      var stateLabel = t(stateKey);
      states[s].textContent = stateLabel === stateKey ? state.replace(/_/g, " ") : stateLabel;
    }
    var decisions = area.querySelectorAll("[data-i18n-decision]");
    for (var d = 0; d < decisions.length; d++) {
      var decision = decisions[d].getAttribute("data-i18n-decision");
      var decisionKey = "decision." + (decision === "approve" ? "approved" : "rejected");
      decisions[d].textContent = t(decisionKey);
    }
    var nexts = area.querySelectorAll("[data-next-kind]");
    for (var n = 0; n < nexts.length; n++) translateNextStep(nexts[n]);
    var rounds = area.querySelectorAll("[data-verify-round]");
    for (var r = 0; r < rounds.length; r++) {
      rounds[r].textContent = t("verify.round", {
        round: rounds[r].getAttribute("data-verify-round") || ""
      });
    }
    var titles = area.querySelectorAll("[data-i18n-title]");
    for (var m = 0; m < titles.length; m++) {
      var tkey = titles[m].getAttribute("data-i18n-title");
      if (tkey) titles[m].setAttribute("title", t(tkey));
    }
    if (document.title === "Tasks" || document.title === "Задачи") {
      document.title = t("title.tasks");
    } else {
      var liveMatch = document.title.match(/^(?:Task|Задача)\s+(\S+)\s+live$/);
      if (liveMatch) {
        document.title = t("title.task") + " " + liveMatch[1] + " — " + t("title.liveTail");
      } else {
        var titleMatch = document.title.match(/^(?:Task|Задача)\s+(.+)$/);
        if (titleMatch) document.title = t("title.task") + " " + titleMatch[1];
      }
    }
  }

  function renderToggle() {
    var button = document.getElementById("lang-toggle");
    if (!button) return;
    button.textContent = current() === "ru" ? "[ RU ]" : "[ EN ]";
    button.setAttribute("aria-label", t("lang.label") + ": " + (current() === "ru" ? "RU" : "EN"));
  }

  function setLang(value) {
    var next = value === "en" ? "en" : "ru";
    root.setAttribute("lang", next);
    storeLang(next);
    translate(document);
    renderToggle();
    window.dispatchEvent(new CustomEvent("night-shift:langchange", { detail: next }));
  }

  function init() {
    var initial = storedLang();
    if (!initial) initial = root.getAttribute("lang") === "en" ? "en" : "ru";
    root.setAttribute("lang", initial);
    renderToggle();
    translate(document);
    var button = document.getElementById("lang-toggle");
    if (button) {
      button.addEventListener("click", function () {
        setLang(current() === "ru" ? "en" : "ru");
      });
    }
    window.addEventListener("storage", function (event) {
      if (event.key !== STORAGE_KEY) return;
      var value = storedLang();
      if (value) setLang(value);
    });
  }

  window.NightShiftI18n = {
    t: t,
    translate: translate,
    current: current,
    setLang: setLang
  };

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init);
  else init();
})();
