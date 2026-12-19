// app.js: live task card — SSE stream, API state sync, usage, limits and event log.
(function () {
  "use strict";

  function text(el, value) {
    if (el) el.textContent = value;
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

    function setStatus(value) { text(document.getElementById("stream-status"), value); }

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
        stateEl.textContent = state;
        stateEl.className = "state state-" + state;
      }
      var current = document.getElementById("task-card");
      if (current) current.setAttribute("data-state", state);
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
          text(document.getElementById("task-message"), view.message || "");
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

    function showUsage(data) {
      text(document.getElementById("usage"), [
        "input_tokens=" + (data.input_tokens || 0),
        "output_tokens=" + (data.output_tokens || 0),
        "cost_usd=" + (data.cost_usd || 0),
        "turns=" + (data.turns || 0),
        "tool_calls=" + (data.tool_calls || 0)
      ].join("\n"));
    }

    function showLimits(data) {
      var parts = [];
      if (data.warning_code) parts.push("warning_code=" + data.warning_code);
      if (data.budget) {
        var budget = ["resource=" + data.budget.resource];
        if (data.budget.limit !== undefined) budget.push("limit=" + data.budget.limit);
        if (data.budget.used !== undefined) budget.push("used=" + data.budget.used);
        parts.push(budget.join(" "));
      }
      if (parts.length) text(document.getElementById("limits"), parts.join("\n"));
    }

    function describe(data) {
      switch (data.event) {
      case "state":
        return "state=" + data.state;
      case "tool":
        return [data.tool, data.phase, data.status, data.error].filter(Boolean).join(" ");
      case "command":
        return [data.command, "exit_code=" + data.exit_code, data.status,
          data.timed_out ? "timed_out=true" : "", data.truncated ? "truncated=true" : ""]
          .filter(Boolean).join(" ");
      case "usage":
        return "input_tokens=" + (data.input_tokens || 0) +
          " output_tokens=" + (data.output_tokens || 0) +
          " cost_usd=" + (data.cost_usd || 0);
      case "warning":
        if (data.budget) {
          return [data.warning_code, "resource=" + data.budget.resource,
            "limit=" + data.budget.limit, "used=" + data.budget.used]
            .filter(Boolean).join(" ");
        }
        return data.warning_code || data.detail || "warning";
      case "plan":
        return [data.plan_id, "risk=" + data.risk, "actions=" + data.actions].filter(Boolean).join(" ");
      case "verdict":
        return "ok=" + (data.verdict && data.verdict.ok) +
          " round=" + (data.verdict && data.verdict.round);
      default:
        return data.detail || "";
      }
    }

    function appendEvent(data) {
      var body = document.querySelector("#event-log tbody");
      if (!body) return;
      var empty = body.querySelector(".event-empty");
      if (empty) body.removeChild(empty);
      var row = document.createElement("tr");
      var cells = [data.ts || "", data.event || "", describe(data)];
      cells.forEach(function (value) {
        var cell = document.createElement("td");
        cell.textContent = value;
        row.appendChild(cell);
      });
      body.appendChild(row);
      while (body.rows.length > 100) body.deleteRow(0);
    }

    function handleEvent(name, event) {
      var data;
      try { data = JSON.parse(event.data); } catch (err) { return; }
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
      ["state", "tool", "command", "plan", "verdict", "usage", "warning"].forEach(function (name) {
        source.addEventListener(name, function (event) { handleEvent(name, event); });
      });
    }

    terminal = isTerminal(card.getAttribute("data-state") || "");
    if (terminal) {
      setStatus("complete");
      return;
    }
    connect();
  }

  setupCard();
})();
