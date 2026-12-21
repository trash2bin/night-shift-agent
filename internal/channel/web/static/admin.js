// admin.js: technical dashboard page for tasks, watcher, metrics, journal, memory and settings.
(function () {
  "use strict";

  var root = document.getElementById("admin-app");
  if (!root) return;
  var errorEl = document.getElementById("admin-error");
  var statusEl = document.getElementById("admin-status");
  var state = null;

  function t(key, vars) {
    if (window.NightShiftI18n && window.NightShiftI18n.t) {
      var value = window.NightShiftI18n.t(key, vars);
      if (value && value !== key) return value;
    }
    return key;
  }

  function clear(node) {
    while (node && node.firstChild) node.removeChild(node.firstChild);
  }

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function setError(err) {
    if (!errorEl) return;
    if (!err) {
      errorEl.hidden = true;
      errorEl.textContent = "";
      return;
    }
    errorEl.hidden = false;
    errorEl.textContent = t("admin.error", { error: String(err.message || err) });
  }

  function setStatus(text) {
    if (!statusEl) return;
    if (!text) {
      statusEl.hidden = true;
      statusEl.textContent = "";
      return;
    }
    statusEl.hidden = false;
    statusEl.textContent = text;
  }

  function fmtTime(value) {
    if (!value) return "—";
    var date = new Date(value);
    if (isNaN(date.getTime())) return String(value);
    if (date.getUTCFullYear() < 1970) return "—";
    return date.toISOString().replace("T", " ").replace(/\.\d+Z$/, " UTC");
  }

  function fmtNumber(value) {
    if (value === undefined || value === null) return "—";
    return String(value);
  }

  function fmtBytes(value) {
    if (!value) return "0 B";
    var units = ["B", "KB", "MB", "GB", "TB"];
    var n = Number(value);
    var idx = 0;
    while (n >= 1024 && idx < units.length - 1) {
      n /= 1024;
      idx++;
    }
    return (idx >= 2 ? n.toFixed(1) : n.toFixed(0)) + " " + units[idx];
  }

  function fmtDuration(seconds) {
    if (seconds === undefined || seconds === null) return "—";
    var total = Math.max(0, Math.round(Number(seconds)));
    var days = Math.floor(total / 86400);
    var hours = Math.floor((total % 86400) / 3600);
    var minutes = Math.floor((total % 3600) / 60);
    var rest = total % 60;
    if (days > 0) return days + "d " + hours + "h";
    if (hours > 0) return hours + "h " + minutes + "m";
    if (minutes > 0) return minutes + "m " + rest + "s";
    return rest + "s";
  }

  function fmtCost(cost, currency) {
    var value = Number(cost || 0).toFixed(4);
    var code = String(currency || "").toUpperCase();
    if (code === "RUB") return value + " ₽";
    if (code === "USD") return "$" + value;
    if (code === "EUR") return "€" + value;
    return code ? value + " " + code : value;
  }

  function card(labelKey, value, hint) {
    var box = el("div", "admin-card");
    box.appendChild(el("span", "field-label", t(labelKey)));
    box.appendChild(el("strong", "admin-card-value", value === undefined || value === null ? "—" : value));
    if (hint) box.appendChild(el("span", "admin-card-hint", hint));
    return box;
  }

  function grid(nodes) {
    var wrap = el("div", "admin-grid");
    nodes.forEach(function (node) { wrap.appendChild(node); });
    return wrap;
  }

  function section(titleKey, contentNodes) {
    var sec = el("section", "admin-section");
    sec.appendChild(el("h2", "section-title", t(titleKey)));
    contentNodes.forEach(function (node) { sec.appendChild(node); });
    return sec;
  }

  function table(headers, rows) {
    var tbl = el("table", "admin-table");
    var thead = el("thead");
    var headRow = el("tr");
    headers.forEach(function (header) { headRow.appendChild(el("th", "", header)); });
    thead.appendChild(headRow);
    tbl.appendChild(thead);
    var tbody = el("tbody");
    rows.forEach(function (row) {
      var tr = el("tr");
      row.forEach(function (cell) {
        var td = el("td");
        if (cell instanceof Node) td.appendChild(cell);
        else td.textContent = cell === undefined || cell === null ? "—" : String(cell);
        tr.appendChild(td);
      });
      tbody.appendChild(tr);
    });
    tbl.appendChild(tbody);
    return tbl;
  }

  function linkTask(id) {
    var a = el("a", "admin-link", String(id));
    a.href = "/ui/tasks/" + encodeURIComponent(String(id));
    return a;
  }

  function renderObservation(parent, obs) {
    if (!obs) {
      parent.appendChild(el("p", "hint", t("admin.metrics.noObservation")));
      return;
    }
    var httpsText = t("admin.metrics.none");
    if (obs.https) {
      if (!obs.https.listening) {
        httpsText = t("admin.metrics.notListening");
      } else if (!obs.https.reachable) {
        httpsText = t("admin.metrics.httpsDown");
      } else {
        httpsText = t("admin.metrics.httpsReachable");
        if (obs.https.cert_days_left !== undefined && obs.https.cert_days_left !== null) {
          httpsText += ", " + t("admin.metrics.certDays", { days: Number(obs.https.cert_days_left).toFixed(1) });
        }
      }
    }
    var memHint = "";
    if (obs.memory_total_bytes) {
      memHint = t("admin.metrics.freeTotal", {
        free: fmtBytes(obs.memory_available_bytes),
        total: fmtBytes(obs.memory_total_bytes)
      });
    }
    var cards = [
      card("admin.metrics.load", Number(obs.load1 || 0).toFixed(2) + " / " + Number(obs.load5 || 0).toFixed(2) + " / " + Number(obs.load15 || 0).toFixed(2)),
      card("admin.metrics.uptime", fmtDuration(obs.uptime_seconds)),
      card("admin.metrics.memory", Number(obs.memory_used_percent || 0).toFixed(1) + "%", memHint),
      card("admin.metrics.oom", fmtNumber(obs.oom_events)),
      card("admin.metrics.https", httpsText),
      card("admin.metrics.failedUnits", fmtNumber((obs.failed_units || []).length)),
      card("admin.metrics.ports", ((obs.listening_ports || []).join(", ") || t("admin.metrics.none")))
    ];
    parent.appendChild(grid(cards));
    parent.appendChild(el("p", "hint", t("admin.metrics.collected") + ": " + fmtTime(obs.collected_at)));

    parent.appendChild(el("h3", "admin-subtitle", t("admin.metrics.disks")));
    var diskRows = (obs.disks || []).map(function (d) {
      return [d.filesystem, d.mount, d.used_percent + "%", fmtBytes(d.total_kb * 1024)];
    });
    parent.appendChild(table([t("admin.metrics.filesystem"), t("admin.metrics.mount"), t("admin.metrics.used"), t("admin.metrics.size")], diskRows));

    parent.appendChild(el("h3", "admin-subtitle", t("admin.metrics.failedUnits")));
    parent.appendChild(el("p", "admin-value", (obs.failed_units || []).join(", ") || t("admin.metrics.none")));

    parent.appendChild(el("h3", "admin-subtitle", t("admin.metrics.backups")));
    var backupRows = (obs.backups || []).map(function (b) {
      var age = "—";
      if (!b.checked) age = t("admin.metrics.notChecked");
      else if (!b.latest_at) age = t("admin.metrics.backupMissing");
      else age = fmtDuration(b.age_seconds);
      return [b.dir, age, fmtTime(b.latest_at)];
    });
    parent.appendChild(table([t("admin.metrics.backupDir"), t("admin.metrics.backupAge"), t("admin.tasks.updated")], backupRows));
  }

  function renderOverview(data) {
    var parent = document.getElementById("admin-overview");
    if (!parent) return;
    clear(parent);
    var targetHint = document.getElementById("admin-target-hint");
    if (targetHint) targetHint.textContent = t("admin.target.inline", { host: data.target_host || "—" });
    parent.appendChild(el("h1", "admin-title", t("admin.target.title")));
    parent.appendChild(grid([
      card("admin.target.title", data.target_host || "—", t("admin.target.hint"))
    ]));
    parent.appendChild(el("p", "hint", t("admin.target.single")));
    var counts = data.tasks.counts;
    var waiting = counts.awaiting_approval + counts.awaiting_reply;
    var active = counts.investigating + counts.executing + counts.verifying;
    parent.appendChild(el("h1", "admin-title", t("admin.tasks.title")));
    parent.appendChild(grid([
      card("admin.tasks.total", counts.total),
      card("admin.tasks.waiting", waiting),
      card("admin.tasks.active", active),
      card("admin.tasks.done", counts.done),
      card("admin.tasks.failed", counts.failed)
    ]));
    var usage = data.tasks.usage;
    parent.appendChild(el("h1", "admin-title", t("admin.usage.title")));
    parent.appendChild(grid([
      card("admin.usage.input", usage.input_tokens),
      card("admin.usage.output", usage.output_tokens),
      card("admin.usage.cost", fmtCost(usage.cost, usage.currency)),
      card("admin.usage.turns", usage.turns),
      card("admin.usage.tools", usage.tool_calls),
      card("admin.usage.currency", usage.currency || "—")
    ]));
    parent.appendChild(el("h1", "admin-title", t("admin.tasks.recent")));
    var taskRows = (data.tasks.items || []).slice(0, 30).map(function (item) {
      return [
        linkTask(item.id), item.state, item.text || item.message,
        item.risk || "—", fmtTime(item.updated_at)
      ];
    });
    parent.appendChild(table([
      t("admin.tasks.id"), t("admin.tasks.state"), t("admin.tasks.text"),
      t("admin.tasks.risk"), t("admin.tasks.updated")
    ], taskRows));
    parent.appendChild(el("h1", "admin-title", t("admin.metrics.title")));
    renderObservation(parent, data.metrics.last);
  }

  function renderWatcher(data) {
    var parent = document.getElementById("admin-watcher");
    if (!parent) return;
    clear(parent);
    var w = data.watcher;
    var pauseButton = document.getElementById("admin-pause");
    if (pauseButton) {
      pauseButton.textContent = t(w.paused ? "admin.watcher.resume" : "admin.watcher.pause");
      pauseButton.disabled = !w.enabled;
    }
    ["admin-reset-cooldown", "admin-watcher-run"].forEach(function (id) {
      var button = document.getElementById(id);
      if (button) button.disabled = !w.enabled;
    });
    var intervalInput = document.getElementById("admin-interval");
    if (intervalInput && document.activeElement !== intervalInput) {
      intervalInput.value = w.interval_override || "";
      intervalInput.placeholder = w.default_interval || w.interval || "15m";
    }
    var verdict = w.last_verdict;
    var verdictText = "—";
    if (verdict) {
      verdictText = (verdict.ok ? t("admin.watcher.okTrue") : t("admin.watcher.okFalse")) +
        ": " + (verdict.summary || "—");
      if (verdict.task) verdictText += " — " + verdict.task;
    }
    var cooldownUntil = w.cooldown_until ? fmtTime(w.cooldown_until) : "—";
    parent.appendChild(grid([
      card("admin.watcher.title", w.enabled ? t("admin.watcher.enabled") : t("admin.watcher.disabled")),
      card("admin.watcher.paused", w.paused ? t("admin.watcher.paused") : t("admin.watcher.running")),
      card("admin.watcher.interval", w.interval || "—"),
      card("admin.watcher.defaultInterval", w.default_interval || "—"),
      card("admin.watcher.intervalOverride", w.interval_override || "—"),
      card("admin.watcher.cooldown", w.cooldown || "—"),
      card("admin.watcher.cooldownUntil", cooldownUntil),
      card("admin.watcher.keepConversation", w.keep_conversation ? t("admin.watcher.yes") : t("admin.watcher.no")),
      card("admin.watcher.conversationId", w.conversation_id || "—"),
      card("admin.watcher.conversationMessages", fmtNumber(w.conversation_messages)),
      card("admin.watcher.ticks", w.stats.ticks),
      card("admin.watcher.checks", w.stats.checks),
      card("admin.watcher.created", w.stats.tasks_created),
      card("admin.watcher.okChecks", w.stats.ok_checks),
      card("admin.watcher.errors", w.stats.errors),
      card("admin.watcher.notes", w.stats.notes),
      card("admin.watcher.compactions", w.stats.compactions),
      card("admin.watcher.lastCheck", fmtTime(w.last_check_at)),
      card("admin.watcher.lastError", w.stats.last_error || "—")
    ]));
    parent.appendChild(el("h3", "admin-subtitle", t("admin.watcher.lastVerdict")));
    parent.appendChild(el("p", "admin-value", verdictText));
    parent.appendChild(el("h3", "admin-subtitle", t("admin.watcher.notesIndex")));
    var noteRows = (w.notes || []).map(function (note) {
      return [note.name, note.scope, note.host || "—", note.description, fmtTime(note.updated)];
    });
    if (!noteRows.length) {
      parent.appendChild(el("p", "hint", t("admin.watcher.noNotes")));
    } else {
      parent.appendChild(table([
        t("admin.memory.name"), t("admin.memory.scope"), t("admin.memory.host"),
        t("admin.memory.description"), t("admin.tasks.updated")
      ], noteRows));
    }
    renderWatcherRuns(data);
  }

  function runDuration(run) {
    if (!run || !run.started_at || !run.finished_at) return "—";
    var start = new Date(run.started_at).getTime();
    var end = new Date(run.finished_at).getTime();
    if (isNaN(start) || isNaN(end) || end < start) return "—";
    return fmtDuration((end - start) / 1000);
  }

  function runVerdictText(run) {
    if (run.verdict_ok === undefined || run.verdict_ok === null) return "—";
    var text = run.verdict_ok ? t("admin.watcher.okTrue") : t("admin.watcher.okFalse");
    if (run.verdict_summary) text += ": " + run.verdict_summary;
    return text;
  }

  function renderWatcherRuns(data) {
    var parent = document.getElementById("admin-watcher-runs");
    if (!parent) return;
    clear(parent);
    var w = data.watcher;
    if (w.runs_error) parent.appendChild(el("p", "error", w.runs_error));
    var runs = w.runs || [];
    if (!runs.length) {
      parent.appendChild(el("p", "hint", t("admin.watcher.runsEmpty")));
      return;
    }
    parent.appendChild(el("p", "hint", t("admin.watcher.runsTotal", { total: runs.length })));
    var rows = runs.map(function (run) {
      var open = el("button", "btn btn-secondary btn-small", t("admin.watcher.runOpen"));
      open.type = "button";
      open.addEventListener("click", function () { openWatcherRun(run.id); });
      var taskCell = run.task_id ? linkTask(run.task_id) : "—";
      return [
        fmtTime(run.started_at),
        t("admin.watcher.runKind_" + run.kind) || run.kind,
        t("admin.watcher.runTrigger_" + run.trigger) || run.trigger,
        run.status || "—",
        runVerdictText(run),
        taskCell,
        fmtNumber(run.turns) + " / " + fmtNumber(run.tool_calls),
        fmtNumber(run.notes_written),
        runDuration(run),
        open
      ];
    });
    parent.appendChild(table([
      t("admin.journal.time"), t("admin.watcher.runKind"), t("admin.watcher.runTrigger"),
      t("admin.watcher.runStatus"), t("admin.watcher.runVerdict"), t("admin.journal.task"),
      t("admin.watcher.runTurnsTools"), t("admin.watcher.notes"),
      t("admin.watcher.runDuration"), ""
    ], rows));
  }

  function openWatcherRun(id) {
    var parent = document.getElementById("admin-watcher-run-view");
    if (!parent) return;
    clear(parent);
    parent.appendChild(el("p", "hint", t("admin.chats.loading")));
    request("/api/admin/watcher/runs/" + encodeURIComponent(id), { cache: "no-store" }).then(function (run) {
      renderWatcherRunDetail(run);
    }).catch(function (err) {
      clear(parent);
      parent.appendChild(el("p", "error", t("admin.error", { error: String(err.message || err) })));
    });
  }

  function renderChatPart(part) {
    var wrap = el("div", "admin-chat-part");
    if (part.kind === "tool_call") {
      wrap.appendChild(el("div", "admin-chat-part-title", t("admin.chats.toolCall", { name: part.tool_name || part.tool_call_id || "tool" })));
      if (part.arguments) {
        wrap.appendChild(el("div", "admin-chat-part-title", t("admin.chats.arguments")));
        wrap.appendChild(el("pre", "", part.arguments));
      }
    } else if (part.kind === "tool_result") {
      wrap.appendChild(el("div", "admin-chat-part-title", t("admin.chats.toolResult", { name: part.tool_name || part.tool_call_id || "tool" })));
      if (part.error) {
        wrap.appendChild(el("div", "admin-chat-part-title", t("admin.chats.error")));
        wrap.appendChild(el("pre", "", part.error));
      }
      if (part.output) {
        wrap.appendChild(el("div", "admin-chat-part-title", t("admin.chats.output")));
        wrap.appendChild(el("pre", "", part.output));
      }
    } else if (part.data) {
      wrap.appendChild(el("pre", "", part.data));
    } else if (part.text) {
      wrap.appendChild(el("div", "admin-chat-text", part.text));
    }
    return wrap;
  }

  function renderWatcherRunDetail(run) {
    var parent = document.getElementById("admin-watcher-run-view");
    if (!parent) return;
    clear(parent);
    var box = el("section", "admin-chat-box");
    var head = el("div", "admin-chat-head");
    var title = t("admin.watcher.runDetailTitle") + " · " +
      (t("admin.watcher.runKind_" + run.kind) || run.kind) + " · " + fmtTime(run.started_at) + " · " + run.status;
    head.appendChild(el("h2", "admin-chat-title", title));
    var close = el("button", "btn btn-secondary btn-small", t("admin.memory.close"));
    close.type = "button";
    close.addEventListener("click", function () { clear(parent); });
    head.appendChild(close);
    box.appendChild(head);
    var cards = [
      card("admin.watcher.runTrigger", t("admin.watcher.runTrigger_" + run.trigger) || run.trigger || "—"),
      card("admin.watcher.runDuration", runDuration(run)),
      card("admin.watcher.runStatus", run.status || "—"),
      card("admin.watcher.runVerdict", runVerdictText(run)),
      card("admin.watcher.created", run.task_id ? linkTask(run.task_id) : "—"),
      card("admin.watcher.conversationId", run.conversation_id || "—"),
      card("admin.watcher.runSessionId", run.session_id || "—"),
      card("admin.watcher.runMessages", fmtNumber((run.messages || []).length)),
      card("admin.usage.turns", run.turns),
      card("admin.usage.tools", run.tool_calls),
      card("admin.usage.cost", fmtCost(run.cost_usd, run.currency)),
      card("admin.watcher.notes", run.notes_written)
    ];
    box.appendChild(grid(cards));
    if (run.error) {
      box.appendChild(el("p", "error", run.error));
    }
    if (run.verdict_task) {
      box.appendChild(el("p", "hint", t("admin.watcher.runTaskText") + ": " + run.verdict_task));
    }
    if (run.system_prompt) {
      var details = el("details", "admin-run-details");
      details.appendChild(el("summary", "", t("admin.watcher.runSystemPrompt")));
      details.appendChild(el("pre", "admin-result", run.system_prompt));
      box.appendChild(details);
    }
    box.appendChild(el("h3", "admin-subtitle", t("admin.watcher.runTranscript")));
    if (!(run.messages || []).length) {
      box.appendChild(el("p", "hint", t("admin.chats.emptyChat")));
    }
    (run.messages || []).forEach(function (message) {
      var msg = el("div", "admin-chat-message");
      msg.appendChild(el("span", "admin-chat-role", message.role));
      (message.parts || []).forEach(function (part) {
        var wrap = renderChatPart(part);
        if (wrap.childNodes.length) msg.appendChild(wrap);
      });
      box.appendChild(msg);
    });
    parent.appendChild(box);
  }

  function journalFiltered(data) {
    var task = (document.getElementById("admin-journal-task") || {}).value || "";
    var actor = (document.getElementById("admin-journal-actor") || {}).value || "";
    var type = (document.getElementById("admin-journal-type") || {}).value || "";
    var text = ((document.getElementById("admin-journal-text") || {}).value || "").toLowerCase();
    var events = (data.journal.events || []).slice().reverse();
    return events.filter(function (ev) {
      if (task && String(ev.task) !== task.trim()) return false;
      if (actor && ev.actor !== actor) return false;
      if (type && ev.type !== type) return false;
      if (text) {
        var haystack = [ev.content, ev.output, ev.task, ev.actor, ev.type].join(" ").toLowerCase();
        if (haystack.indexOf(text) === -1) return false;
      }
      return true;
    });
  }

  function renderJournal(data) {
    var parent = document.getElementById("admin-journal");
    if (!parent) return;
    clear(parent);
    parent.appendChild(el("p", "hint", t("admin.journal.total", { total: data.journal.total })));
    if (data.journal.error) parent.appendChild(el("p", "error", data.journal.error));
    var events = journalFiltered(data);
    if (!events.length) {
      parent.appendChild(el("p", "hint", t("admin.journal.empty")));
      return;
    }
    var rows = events.slice(0, 500).map(function (ev) {
      var content = el("div", "admin-content");
      content.appendChild(el("code", "", ev.content));
      var meta = [];
      if (ev.preflight) meta.push(t("admin.journal.preflight"));
      if (ev.exit_code !== undefined && ev.exit_code !== null) meta.push(t("admin.journal.exit", { code: ev.exit_code }));
      if (ev.output) meta.push(ev.output);
      if (ev.text) meta.push(t("admin.journal.text", { text: ev.text }));
      if (meta.length) content.appendChild(el("div", "admin-meta", meta.join(" · ")));
      var taskCell = String(ev.task) === "0" ? "0" : linkTask(ev.task);
      return [fmtTime(ev.ts), taskCell, ev.actor, ev.type, content];
    });
    parent.appendChild(table([
      t("admin.journal.time"), t("admin.journal.task"), t("admin.journal.actor"),
      t("admin.journal.type"), t("admin.journal.content")
    ], rows));
  }

  function renderData(data) {
    var gate = document.getElementById("admin-gate");
    if (gate) {
      clear(gate);
      gate.appendChild(el("h2", "admin-title", t("admin.gate.title")));
      var warnings = data.gate.warnings || [];
      gate.appendChild(el("p", "admin-value", t("admin.gate.warnings") + ": " + (warnings.join(", ") || t("admin.metrics.none"))));
      gate.appendChild(el("p", "admin-value", t("admin.gate.lastError") + ": " + (data.gate.last_error || t("admin.metrics.none"))));
    }
    var config = document.getElementById("admin-config");
    if (config) {
      clear(config);
      config.appendChild(el("h2", "admin-title", t("admin.config.title")));
      config.appendChild(el("p", "hint", t("admin.config.hint")));
      var pre = el("pre", "admin-result");
      pre.textContent = JSON.stringify(data.config, null, 2);
      config.appendChild(pre);
    }
  }

  function chatMatches(item, filter) {
    if (!filter) return true;
    var haystack = [item.task, item.task_text, item.kind, item.state, item.conversation_id].join(" ").toLowerCase();
    return haystack.indexOf(filter) !== -1;
  }

  function renderChats(data) {
    var parent = document.getElementById("admin-chats");
    if (!parent) return;
    clear(parent);
    if (data.chats && data.chats.error) parent.appendChild(el("p", "error", data.chats.error));
    var filterNode = document.getElementById("admin-chat-filter");
    var filter = filterNode ? filterNode.value.trim().toLowerCase() : "";
    var items = ((data.chats && data.chats.items) || []).filter(function (item) { return chatMatches(item, filter); });
    if (!items.length) {
      parent.appendChild(el("p", "hint", t("admin.chats.empty")));
      return;
    }
    parent.appendChild(el("p", "hint", t("admin.chats.total", { total: items.length })));
    var rows = items.map(function (item) {
      var open = el("button", "btn btn-secondary btn-small", t("admin.chats.open"));
      open.type = "button";
      open.addEventListener("click", function () { openChat(item.conversation_id); });
      return [linkTask(item.task), item.kind, item.task_text || "—", item.state || "—", fmtTime(item.updated_at), el("code", "", item.conversation_id), open];
    });
    parent.appendChild(table([
      t("admin.journal.task"), t("admin.chats.kind"), t("admin.tasks.text"),
      t("admin.tasks.state"), t("admin.tasks.updated"), t("admin.chats.conversation"), ""
    ], rows));
  }

  function openChat(id) {
    var parent = document.getElementById("admin-chat-view");
    if (!parent) return;
    clear(parent);
    parent.appendChild(el("p", "hint", t("admin.chats.loading")));
    request("/api/admin/chats/" + encodeURIComponent(id), { cache: "no-store" }).then(function (chat) {
      renderChat(chat);
    }).catch(function (err) {
      clear(parent);
      parent.appendChild(el("p", "error", t("admin.error", { error: String(err.message || err) })));
    });
  }

  function renderChat(chat) {
    var parent = document.getElementById("admin-chat-view");
    if (!parent) return;
    clear(parent);
    var box = el("section", "admin-chat-box");
    var head = el("div", "admin-chat-head");
    var title = el("h2", "admin-chat-title", t("admin.chats.title") + " · " + t("admin.journal.task") + " " + chat.task + " · " + chat.kind + " · " + chat.conversation_id);
    head.appendChild(title);
    var close = el("button", "btn btn-secondary btn-small", t("admin.memory.close"));
    close.type = "button";
    close.addEventListener("click", function () { clear(parent); });
    head.appendChild(close);
    box.appendChild(head);
    if (chat.task_text) box.appendChild(el("p", "hint", chat.task_text));
    box.appendChild(el("p", "hint", t("admin.chats.messages", { count: (chat.messages || []).length })));
    if (!(chat.messages || []).length) {
      box.appendChild(el("p", "hint", t("admin.chats.emptyChat")));
    }
    (chat.messages || []).forEach(function (message) {
      var msg = el("div", "admin-chat-message");
      msg.appendChild(el("span", "admin-chat-role", message.role));
      (message.parts || []).forEach(function (part) {
        var wrap = renderChatPart(part);
        if (wrap.childNodes.length) msg.appendChild(wrap);
      });
      box.appendChild(msg);
    });
    parent.appendChild(box);
  }

  var openNoteId = null;

  function memoryNoteId(note) {
    return note.name
      ? ["named", note.scope, note.host || "", note.name].join("\u0000")
      : ["anonymous", note.key || "", note.ts || ""].join("\u0000");
  }

  function memoryMatches(note, filter) {
    if (!filter) return true;
    var haystack = [note.name, note.description, note.text, note.task, note.host, note.scope, note.source].join(" ").toLowerCase();
    return haystack.indexOf(filter) !== -1;
  }

  function notePreview(text, limit) {
    var value = String(text || "");
    if (value.length <= limit) return value;
    return value.slice(0, limit) + "…";
  }

  function memoryLabel(note) {
    return note.name ? note.name : t("admin.memory.anonymous");
  }

  function deleteMemoryNote(note, button) {
    if (!window.confirm(t("admin.memory.deleteConfirm", { name: memoryLabel(note) }))) return;
    var body = note.name
      ? { scope: note.scope, host: note.host || "", name: note.name }
      : { key: note.key || "" };
    withButton(button, function () {
      return postJSON("/api/admin/notes/delete", body).then(function () {
        if (openNoteId === memoryNoteId(note)) openNoteId = null;
        return loadState();
      });
    });
  }

  function renderNoteDetail(note) {
    var parent = document.getElementById("admin-note-view");
    if (!parent) return;
    clear(parent);
    if (!note) return;
    var box = el("section", "admin-chat-box");
    var head = el("div", "admin-chat-head");
    head.appendChild(el("h2", "admin-chat-title", t("admin.memory.detailTitle") + ": " + memoryLabel(note)));
    var close = el("button", "btn btn-secondary btn-small", t("admin.memory.close"));
    close.type = "button";
    close.addEventListener("click", function () {
      openNoteId = null;
      clear(parent);
    });
    head.appendChild(close);
    box.appendChild(head);
    var meta = el("div", "admin-meta", [
      t("admin.memory.updated") + ": " + fmtTime(note.updated || note.ts),
      t("admin.memory.name") + ": " + (note.name || "—") + " · " + t("admin.memory.scope") + ": " + note.scope + " · " + t("admin.memory.source") + ": " + note.source,
      t("admin.memory.host") + ": " + (note.host || "—") + " · " + t("admin.journal.task") + ": " + (note.task || "—"),
      t("admin.memory.description") + ": " + (note.description || "—")
    ].join("\n"));
    box.appendChild(meta);
    box.appendChild(el("h3", "admin-subtitle", t("admin.memory.text")));
    box.appendChild(el("pre", "admin-note-text", note.text));
    parent.appendChild(box);
  }

  function renderMemory(data) {
    var parent = document.getElementById("admin-memory");
    if (!parent) return;
    clear(parent);
    if (data.memory_error) parent.appendChild(el("p", "error", data.memory_error));
    var filterNode = document.getElementById("admin-memory-filter");
    var filter = filterNode ? filterNode.value.trim().toLowerCase() : "";
    var allNotes = data.memory || [];
    var notes = allNotes.filter(function (note) { return memoryMatches(note, filter); });
    var openNote = openNoteId ? allNotes.filter(function (note) { return memoryNoteId(note) === openNoteId; })[0] : null;
    if (!openNote) openNoteId = null;
    renderNoteDetail(openNote);
    if (!notes.length) {
      parent.appendChild(el("p", "hint", t("admin.memory.empty")));
      return;
    }
    parent.appendChild(el("p", "hint", t("admin.memory.count", { count: notes.length })));
    var rows = notes.map(function (n) {
      var edit = el("div", "admin-row-actions");
      var open = el("button", "btn btn-secondary btn-small", t("admin.memory.open"));
      open.type = "button";
      open.addEventListener("click", function () {
        openNoteId = memoryNoteId(n);
        renderMemory(data);
        var view = document.getElementById("admin-note-view");
        if (view && view.scrollIntoView) view.scrollIntoView({ behavior: "smooth", block: "nearest" });
      });
      var del = el("button", "btn btn-secondary btn-small", t("admin.memory.delete"));
      del.type = "button";
      del.addEventListener("click", function () { deleteMemoryNote(n, del); });
      edit.appendChild(open);
      edit.appendChild(del);
      return [
        fmtTime(n.updated || n.ts), n.name || "—", n.scope, n.source,
        n.host || "—", n.task || "—", n.description || "—", notePreview(n.text, 160), edit
      ];
    });
    parent.appendChild(table([
      t("admin.memory.updated"), t("admin.memory.name"), t("admin.memory.scope"),
      t("admin.memory.source"), t("admin.memory.host"), t("admin.journal.task"),
      t("admin.memory.description"), t("admin.memory.text"), ""
    ], rows));
  }

  function renderAgent(data) {
    renderChats(data);
    renderMemory(data);
  }

  function render() {
    if (!state) return;
    renderOverview(state);
    renderWatcher(state);
    renderJournal(state);
    renderAgent(state);
    renderData(state);
  }

  function request(url, opts) {
    return fetch(url, opts).then(function (resp) {
      return resp.json().catch(function () { return {}; }).then(function (data) {
        if (!resp.ok) throw new Error(data.error || ("HTTP " + resp.status));
        return data;
      });
    });
  }

  function postJSON(url, body) {
    return request(url, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body || {})
    });
  }

  function loadState() {
    return request("/api/admin/state", { cache: "no-store" }).then(function (data) {
      state = data;
      setError(null);
      render();
    }).catch(function (err) {
      setError(err);
    });
  }

  function withButton(button, fn) {
    if (button) button.disabled = true;
    Promise.resolve().then(fn).catch(setError).then(function () {
      if (button && !(button.id === "admin-pause" && state && !state.watcher.enabled)) {
        button.disabled = false;
      }
    });
  }

  function setupTabs() {
    var tabs = root.querySelectorAll(".admin-tab");
    var panels = root.querySelectorAll(".admin-panel");
    tabs.forEach(function (tab) {
      tab.addEventListener("click", function () {
        var name = tab.getAttribute("data-tab");
        tabs.forEach(function (other) {
          var active = other === tab;
          other.classList.toggle("is-active", active);
          other.setAttribute("aria-selected", active ? "true" : "false");
        });
        panels.forEach(function (panel) {
          panel.hidden = panel.getAttribute("data-panel") !== name;
        });
      });
    });
  }

  function setupActions() {
    var refresh = document.getElementById("admin-refresh");
    if (refresh) refresh.addEventListener("click", function () { loadState(); });

    var collectMetrics = document.getElementById("admin-metrics-collect");
    if (collectMetrics) collectMetrics.addEventListener("click", function () {
      withButton(collectMetrics, function () {
        setStatus(t("admin.metrics.collecting"));
        return postJSON("/api/admin/metrics/collect", {}).then(function () {
          return loadState();
        }).then(function () { setStatus(""); });
      });
    });

    var pause = document.getElementById("admin-pause");
    if (pause) pause.addEventListener("click", function () {
      if (!state) return;
      withButton(pause, function () {
        return postJSON("/api/admin/watcher/paused", { paused: !state.watcher.paused }).then(function () {
          return loadState();
        });
      });
    });

    var runCheck = document.getElementById("admin-watcher-run");
    if (runCheck) runCheck.addEventListener("click", function () {
      withButton(runCheck, function () {
        setStatus(t("admin.watcher.runningNow"));
        return postJSON("/api/admin/watcher/run", {}).then(function (res) {
          setStatus(res.created
            ? t("admin.watcher.runCreated", { task: res.task_id || "—" })
            : t("admin.watcher.runDone"));
          return loadState();
        });
      });
    });

    var intervalForm = document.getElementById("admin-interval-form");
    if (intervalForm) intervalForm.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var input = document.getElementById("admin-interval");
      var save = document.getElementById("admin-interval-save");
      withButton(save, function () {
        return postJSON("/api/admin/watcher/interval", {
          interval: input ? input.value.trim() : ""
        }).then(function () {
          if (input) input.value = "";
          return loadState();
        });
      });
    });

    var reset = document.getElementById("admin-reset-cooldown");
    if (reset) reset.addEventListener("click", function () {
      withButton(reset, function () {
        return postJSON("/api/admin/watcher/cooldown/reset", {}).then(function () {
          return loadState();
        });
      });
    });

    var gateCheck = document.getElementById("admin-gate-check");
    if (gateCheck) gateCheck.addEventListener("click", function () {
      var command = document.getElementById("admin-gate-command");
      var result = document.getElementById("admin-gate-result");
      withButton(gateCheck, function () {
        return postJSON("/api/admin/gate/check", { command: command ? command.value : "" }).then(function (res) {
          if (result) {
            result.hidden = false;
            result.textContent = t("admin.gate.result", {
              class: res.class,
              rule: res.rule || "—",
              cause: res.cause || "—"
            });
          }
        });
      });
    });

    var gateReload = document.getElementById("admin-gate-reload");
    if (gateReload) gateReload.addEventListener("click", function () {
      withButton(gateReload, function () {
        return postJSON("/api/admin/gate/reload", {}).then(function () {
          return loadState();
        });
      });
    });

    ["admin-journal-task", "admin-journal-actor", "admin-journal-type", "admin-journal-text"].forEach(function (id) {
      var node = document.getElementById(id);
      if (node) node.addEventListener("input", function () { if (state) renderJournal(state); });
      if (node) node.addEventListener("change", function () { if (state) renderJournal(state); });
    });
    ["admin-chat-filter", "admin-memory-filter"].forEach(function (id) {
      var node = document.getElementById(id);
      if (node) node.addEventListener("input", function () { if (state) renderAgent(state); });
    });
    var clearFilters = document.getElementById("admin-journal-clear");
    if (clearFilters) clearFilters.addEventListener("click", function () {
      ["admin-journal-task", "admin-journal-actor", "admin-journal-type", "admin-journal-text"].forEach(function (id) {
        var node = document.getElementById(id);
        if (node) node.value = "";
      });
      if (state) renderJournal(state);
    });
  }

  setupTabs();
  setupActions();
  window.addEventListener("night-shift:langchange", function () {
    if (state) render();
  });
  window.setInterval(function () {
    if (document.hidden) return;
    var active = document.activeElement;
    if (active && (active.tagName === "INPUT" || active.tagName === "TEXTAREA" || active.tagName === "SELECT")) return;
    loadState();
  }, 10000);
  loadState();
})();
