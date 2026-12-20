// app.js: live task view — SSE stream, API state sync, usage, limits, model activity and event timeline.
(function () {
  "use strict";

  function text(el, value) {
    if (el) el.textContent = value;
  }

  function tr(key, vars) {
    return window.NightShiftI18n ? window.NightShiftI18n.t(key, vars) : key;
  }

  function formatCost(value, currency) {
    var amount = Number(value || 0);
    var code = String(currency || "").toUpperCase();
    if (code === "RUB") return amount.toFixed(4) + "\u00a0₽";
    if (code === "USD") return "$" + amount.toFixed(4);
    if (code === "EUR") return "€" + amount.toFixed(4);
    if (!code) return amount.toFixed(4);
    return amount.toFixed(4) + " " + code;
  }

  function eventCategory(kind) {
    if (kind === "model") return "model";
    if (kind === "tool" || kind === "command") return "tools";
    return "events";
  }

  function setupCard() {
    var card = document.getElementById("task-card");
    if (!card) return;
    var taskId = card.getAttribute("data-task-id");
    var terminal = false;
    var source = null;
    var retryTimer = null;
    var pollTimer = null;
    var syncTimer = null;
    var refreshing = false;
    var modelText = "";
    var events = [];
    var streamState = "connecting";
    var lastWarning = null;
    var defaultCurrency = card.getAttribute("data-currency") || "";

    function setStatus(value) {
      streamState = value;
      var el = document.getElementById("stream-status");
      if (!el) return;
      el.textContent = tr("stream." + value);
      el.setAttribute("data-state", value);
    }

    function isTerminal(state) { return state === "done" || state === "failed"; }

    function stopTimers() {
      if (retryTimer) window.clearTimeout(retryTimer);
      if (pollTimer) window.clearInterval(pollTimer);
      retryTimer = null;
      pollTimer = null;
    }

    function stopStream() {
      if (source) { source.close(); source = null; }
    }

    function setCardState(state) {
      var stateEl = document.getElementById("task-state");
      if (stateEl) {
        stateEl.textContent = humanState(state);
        stateEl.className = "state state-" + state;
        stateEl.setAttribute("data-i18n-state", state);
      }
      var message = document.getElementById("task-message");
      if (message) message.hidden = state !== "failed";
      var current = document.getElementById("task-card");
      if (current) current.setAttribute("data-state", state);
      var view = document.getElementById("task-view");
      if (view) view.setAttribute("data-state", state);
    }

    function finish() {
      terminal = true;
      stopTimers();
      stopStream();
      setStatus("complete");
    }

    function refreshCard() {
      if (refreshing) return Promise.resolve();
      refreshing = true;
      return fetch("/ui/tasks/" + encodeURIComponent(taskId), {
        headers: { "X-Requested-With": "fetch" },
        cache: "no-store"
      })
        .then(function (resp) { return resp.ok ? resp.text() : null; })
        .then(function (html) {
          if (!html) return;
          var doc = new DOMParser().parseFromString(html, "text/html");
          var next = doc.getElementById("task-card");
          var current = document.getElementById("task-card");
          if (next && current) current.replaceWith(next);
          if (window.NightShiftI18n) window.NightShiftI18n.translate(document);
        })
        .catch(function () {})
        .then(function () { refreshing = false; });
    }

    function syncFromApi() {
      return fetch("/tasks/" + encodeURIComponent(taskId), {
        headers: { "Accept": "application/json" },
        cache: "no-store"
      })
        .then(function (resp) { return resp.ok ? resp.json() : null; })
        .then(function (view) {
          if (!view) return;
          setCardState(view.state);
          var message = document.getElementById("task-message");
          if (message && view.message) message.textContent = view.message;
          if (view.usage) showUsage(view.usage);
          if (isTerminal(view.state)) finish();
          return refreshCard();
        })
        .catch(function () {});
    }

    function scheduleSync() {
      if (syncTimer) window.clearTimeout(syncTimer);
      syncTimer = window.setTimeout(function () {
        syncTimer = null;
        syncFromApi();
      }, 100);
    }

    function startPolling() {
      if (pollTimer || terminal) return;
      pollTimer = window.setInterval(syncFromApi, 2000);
    }

    function setUsage(key, value) {
      var el = document.querySelector('[data-usage="' + key + '"]');
      if (el) el.textContent = value;
    }

    function showUsage(data) {
      var grid = document.getElementById("usage");
      if (grid) {
        grid.hidden = false;
        if (data.currency) grid.setAttribute("data-currency", data.currency);
      }
      if (data.currency) defaultCurrency = data.currency;
      setUsage("input", data.input_tokens || 0);
      setUsage("output", data.output_tokens || 0);
      setUsage("cost", formatCost(data.cost, data.currency || defaultCurrency));
      setUsage("turns", data.turns || 0);
      setUsage("tools", data.tool_calls || 0);
    }

    function showLimits(data) {
      var el = document.getElementById("limits");
      if (!el) return;
      var parts = [];
      if (data.warning_code) parts.push(data.warning_code);
      if (data.budget) {
        var budget = [data.budget.resource];
        if (data.budget.limit !== undefined) budget.push("limit " + data.budget.limit);
        if (data.budget.used !== undefined) budget.push("used " + data.budget.used);
        parts.push(budget.join(" / "));
      }
      lastWarning = data;
      if (!parts.length) return;
      el.textContent = parts.join(" — ");
      el.hidden = false;
    }

    function eventEmpty() {
      var body = document.getElementById("event-log");
      if (!body) return;
      var empty = document.createElement("p");
      empty.className = "event-empty";
      empty.textContent = tr(terminal ? "live.emptyDone" : "live.empty");
      body.appendChild(empty);
    }

    function loadHistory() {
      return fetch("/tasks/" + encodeURIComponent(taskId) + "/events/history", {
        headers: { "Accept": "application/json" }, cache: "no-store"
      })
        .then(function (resp) { return resp.ok ? resp.json() : { events: [] }; })
        .then(function (data) {
          var items = data.events || [];
          items.forEach(function (item) {
            if (item.event === "model") {
              appendModel(item);
              return;
            }
            events.push(item);
          });
          while (events.length > 60) events.shift();
          renderActivity();
        })
        .catch(function () { renderActivity(); });
    }

    function clearEmpty() {
      var body = document.getElementById("event-log");
      if (!body) return null;
      var empty = body.querySelector(".event-empty");
      if (empty) body.removeChild(empty);
      return body;
    }

    function activityRow(kind, title, detail, ok, raw, ts, outcome) {
      var body = clearEmpty();
      if (!body) return;
      var item = document.createElement("article");
      item.className = "activity-item";
      item.setAttribute("data-kind", kind);
      item.setAttribute("data-category", eventCategory(kind));
      if (ok !== null && ok !== undefined) item.setAttribute("data-ok", ok ? "true" : "false");
      if (outcome) item.setAttribute("data-outcome", outcome);

      var dot = document.createElement("span");
      dot.className = "activity-dot";
      dot.setAttribute("aria-hidden", "true");

      var content = document.createElement("div");
      content.className = "activity-body";
      var top = document.createElement("div");
      top.className = "activity-top";
      var titleEl = document.createElement("span");
      titleEl.className = "activity-title";
      titleEl.textContent = title;
      var timeEl = document.createElement("span");
      timeEl.className = "activity-time";
      timeEl.textContent = ts ? String(ts).slice(11, 19) : "";
      top.appendChild(titleEl);
      top.appendChild(timeEl);
      content.appendChild(top);

      if (detail) {
        var detailEl = document.createElement("p");
        detailEl.className = "activity-detail";
        detailEl.textContent = detail;
        content.appendChild(detailEl);
      }
      if (raw) {
        var more = document.createElement("details");
        more.className = "activity-more";
        var summary = document.createElement("summary");
        summary.textContent = tr("event.raw");
        var pre = document.createElement("pre");
        pre.textContent = JSON.stringify(raw, null, 2);
        more.appendChild(summary);
        more.appendChild(pre);
        content.appendChild(more);
      }

      item.appendChild(dot);
      item.appendChild(content);
      body.appendChild(item);
    }

    function humanState(state) {
      var value = String(state || "");
      var key = "state." + value;
      var label = tr(key);
      return label === key ? value.replace(/_/g, " ") : label;
    }

    function renderEvent(data) {
      switch (data.event) {
      case "state":
        activityRow("state", tr("event.state"), humanState(data.state), null, data, data.ts);
        break;
      case "tool":
        activityRow("tool", tr("event.tool", { tool: data.tool || "call", phase: data.phase || "" }),
          [data.args, data.status, data.error].filter(Boolean).join(" · "),
          data.status !== "error", data, data.ts);
        break;
      case "command":
        activityRow("command", tr("event.command", { code: String(data.exit_code) }),
          [data.command, data.status, data.duration_ms ? tr("trace.duration", { ms: data.duration_ms }) : "",
            data.timed_out ? tr("event.timedOut") : "",
            data.truncated ? tr("event.truncated") : ""].filter(Boolean).join(" · "),
          data.exit_code === 0 && !data.timed_out, data, data.ts);
        break;
      case "usage":
        activityRow("usage", tr("event.usage"),
          [ "in " + (data.input_tokens || 0),
            "out " + (data.output_tokens || 0),
            formatCost(data.cost, data.currency || defaultCurrency) ].join(" · "), null, data, data.ts);
        break;
      case "warning":
        activityRow("warning", tr("event.warning"),
          [data.warning_code, data.detail,
            data.budget ? [data.budget.resource, "limit=" + data.budget.limit,
              "used=" + data.budget.used].join(" ") : ""].filter(Boolean).join(" · "),
          false, data, data.ts);
        break;
      case "plan":
        activityRow("plan", tr("event.plan", { id: data.plan_id || "" }),
          "risk=" + (data.risk || "?") + " · actions=" + (data.actions || 0), null, data, data.ts);
        break;
      case "verdict":
        var verdict = data.verdict || {};
        var outcome = verdict.outcome || (verdict.ok ? "passed" : "failed");
        var outcomeLabel = tr("verify." + outcome);
        if (outcomeLabel === "verify." + outcome) outcomeLabel = outcome;
        activityRow("verdict",
          tr("event.verdict", {
            round: verdict.round || "?",
            status: outcomeLabel
          }),
          [ "outcome=" + outcome,
            verdict.checks ? tr("event.checks", { n: verdict.checks.length }) : "",
            verdict.remarks || "" ].filter(Boolean).join(" · "),
          !!verdict.ok, data, data.ts, outcome);
        break;
      default:
        activityRow("event", data.event || "event", data.detail || "", null, data, data.ts);
      }
    }

    function renderActivity() {
      var body = document.getElementById("event-log");
      if (!body) return;
      body.innerHTML = "";
      var count = document.getElementById("event-count");
      if (count) count.textContent = events.length ? String(events.length) : "";
      if (!events.length) {
        eventEmpty();
        return;
      }
      // В маленькой панели новые события сверху, чтобы не улетали за пределы окна.
      events.slice().reverse().forEach(renderEvent);
    }

    function appendEvent(data) {
      if (data.event === "model") return;
      events.push(data);
      while (events.length > 60) events.shift();
      renderActivity();
    }

    function appendModel(data) {
      var wrap = document.getElementById("model-stream-wrap");
      var pre = document.getElementById("model-stream");
      var phase = document.getElementById("model-stream-phase");
      if (!wrap || !pre) return;
      if (data.phase === "thinking") return;
      var chunk = data.detail || "";
      if (!chunk) return;
      modelText += chunk;
      if (modelText.length > 2000) modelText = modelText.slice(-2000);
      if (phase) phase.textContent = tr("live.output");
      pre.textContent = modelText;
      wrap.hidden = false;
      pre.scrollTop = pre.scrollHeight;
    }

    function handleEvent(name, event) {
      var data;
      try { data = JSON.parse(event.data); } catch (err) { return; }
      if (name === "model") {
        appendModel(data);
        return;
      }
      appendEvent(data);
      if (name === "usage") showUsage(data);
      if (name === "warning") showLimits(data);
      if (name === "state") {
        setCardState(data.state);
        if (isTerminal(data.state)) finish();
      }
      if (name === "state" || name === "plan" || name === "verdict") scheduleSync();
    }

    function connect() {
      if (terminal) { setStatus("complete"); return; }
      if (!window.EventSource) {
        setStatus("polling");
        syncFromApi();
        startPolling();
        return;
      }
      setStatus("connecting");
      source = new EventSource("/tasks/" + encodeURIComponent(taskId) + "/events");
      source.onopen = function () {
        setStatus("connected");
        syncFromApi();
      };
      source.onerror = function () {
        if (terminal) return;
        stopStream();
        setStatus("reconnecting");
        startPolling();
        if (retryTimer) window.clearTimeout(retryTimer);
        retryTimer = window.setTimeout(connect, 1000);
      };
      ["state", "tool", "command", "plan", "verdict", "usage", "warning", "model"].forEach(function (name) {
        source.addEventListener(name, function (event) { handleEvent(name, event); });
      });
    }

    window.addEventListener("night-shift:langchange", function () {
      setStatus(streamState);
      renderActivity();
      var phase = document.getElementById("model-stream-phase");
      if (phase && modelText) phase.textContent = tr("live.output");
      if (lastWarning) {
        var el = document.getElementById("limits");
        if (el) {
          var parts = [];
          if (lastWarning.warning_code) parts.push(lastWarning.warning_code);
          if (lastWarning.budget) {
            var budget = [lastWarning.budget.resource];
            if (lastWarning.budget.limit !== undefined) budget.push("limit " + lastWarning.budget.limit);
            if (lastWarning.budget.used !== undefined) budget.push("used " + lastWarning.budget.used);
            parts.push(budget.join(" / "));
          }
          el.textContent = parts.join(" — ");
        }
      }
    });

    terminal = isTerminal(card.getAttribute("data-state") || "");
    if (terminal) setStatus("complete");
    loadHistory().then(function () {
      if (terminal) return;
      connect();
    });
  }

  setupCard();
})();
