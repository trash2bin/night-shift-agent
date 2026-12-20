// trace.js: detailed in-memory task trace page with history replay, SSE, filters and follow mode.
(function () {
  "use strict";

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

  function timeOf(ts) {
    if (!ts) return "";
    var date = new Date(ts);
    if (isNaN(date.getTime())) return String(ts).slice(11, 19);
    return date.toLocaleTimeString([], { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
  }

  function make(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function categoryOf(kind) {
    if (kind === "model") return "model";
    if (kind === "tool" || kind === "command") return "tools";
    return "events";
  }

  function humanState(state) {
    var value = String(state || "");
    var key = "state." + value;
    var label = tr(key);
    return label === key ? value.replace(/_/g, " ") : label;
  }

  function parseJSON(text) {
    if (!text) return null;
    try { return JSON.parse(text); } catch (err) { return null; }
  }

  function setupTrace() {
    var root = document.getElementById("live-page");
    if (!root) return;
    var taskId = root.getAttribute("data-task-id");
    var log = document.getElementById("trace-log");
    if (!log) return;
    var stateEl = document.getElementById("trace-state");
    var messageEl = document.getElementById("task-message");
    var statusEl = document.getElementById("stream-status");
    var followBtn = document.getElementById("trace-follow");
    var filterButtons = document.querySelectorAll("[data-trace-filter]");

    var terminal = isTerminal(root.getAttribute("data-state") || "");
    var blocks = [];
    var lastModel = null;
    var source = null;
    var retryTimer = null;
    var pollTimer = null;
    var syncTimer = null;
    var streamState = "connecting";
    var lastID = 0;
    var follow = true;
    var filter = "events";
    var defaultCurrency = root.getAttribute("data-currency") || "";
    var scrollGuard = false;

    function isTerminal(state) {
      return state === "done" || state === "failed";
    }

    function setStatus(value) {
      streamState = value;
      if (!statusEl) return;
      statusEl.textContent = tr("stream." + value);
      statusEl.setAttribute("data-state", value);
    }

    function updateOutcome(view) {
      var failed = view && view.state === "failed" ? String(view.failed || "") : "";
      var outcome = failed === "unachievable" || failed === "refused" ? failed : "";
      var existing = document.getElementById("trace-outcome");
      if (!outcome) {
        if (existing && existing.parentNode) existing.parentNode.removeChild(existing);
        return;
      }
      if (!existing) {
        existing = make("span", "outcome-badge", "");
        existing.id = "trace-outcome";
        if (stateEl && stateEl.parentNode) stateEl.parentNode.insertBefore(existing, stateEl.nextSibling);
        else return;
      }
      existing.className = "outcome-badge outcome-badge-" + outcome;
      existing.setAttribute("data-outcome", outcome);
      existing.setAttribute("data-i18n", "verify." + outcome);
      existing.textContent = tr("verify." + outcome);
    }

    function setFollow(value) {
      follow = value;
      if (!followBtn) return;
      followBtn.classList.toggle("is-active", follow);
      followBtn.setAttribute("aria-pressed", follow ? "true" : "false");
    }

    function followScroll() {
      if (!follow || !blocks.length) return;
      scrollGuard = true;
      log.scrollTop = log.scrollHeight;
      if (window.matchMedia && window.matchMedia("(max-width: 860px)").matches) {
        window.scrollTo(0, document.body.scrollHeight);
      }
      window.setTimeout(function () { scrollGuard = false; }, 0);
    }

    function stopTimers() {
      if (retryTimer) window.clearTimeout(retryTimer);
      if (pollTimer) window.clearInterval(pollTimer);
      retryTimer = null;
      pollTimer = null;
    }

    function stopStream() {
      if (source) { source.close(); source = null; }
    }

    function finish() {
      terminal = true;
      stopTimers();
      stopStream();
      setStatus("complete");
    }

    function showEmpty(textKey) {
      var existing = log.querySelector(".event-empty");
      if (existing) {
        existing.setAttribute("data-i18n", textKey);
        existing.textContent = tr(textKey);
        return;
      }
      var empty = make("p", "event-empty", tr(textKey));
      empty.setAttribute("data-i18n", textKey);
      log.appendChild(empty);
    }

    function clearEmpty() {
      var empty = log.querySelector(".event-empty");
      if (empty) log.removeChild(empty);
    }

    function updateEmpty() {
      if (blocks.length) {
        clearEmpty();
        return;
      }
      showEmpty(terminal ? "trace.noHistory" : "trace.empty");
    }

    function addKV(parent, label, value) {
      if (value === undefined || value === null || value === "") return;
      var row = make("div", "trace-kv");
      row.appendChild(make("dt", "", label));
      row.appendChild(make("dd", "", value));
      parent.appendChild(row);
    }

    function addPre(parent, className, text) {
      if (!text) return;
      parent.appendChild(make("pre", className, text));
    }

    function addDetails(parent, raw) {
      if (!raw) return;
      var details = make("details", "trace-item-details");
      details.appendChild(make("summary", "", tr("event.raw")));
      addPre(details, "", JSON.stringify(raw, null, 2));
      parent.appendChild(details);
    }

    function addOutput(parent, raw) {
      if (!raw) return;
      var parsed = parseJSON(raw);
      if (!parsed || typeof parsed !== "object") {
        addPre(parent, "trace-output", raw);
        return;
      }
      if (typeof parsed.source === "string" && parsed.source) {
        parent.appendChild(make("p", "trace-meta", tr("trace.args") + ": " + parsed.source));
      }
      if (typeof parsed.exit_code === "number") {
        addKV(parent, "exit_code", String(parsed.exit_code));
      }
      if (typeof parsed.stdout === "string" && parsed.stdout) {
        parent.appendChild(make("p", "trace-meta", tr("trace.stdout")));
        addPre(parent, "trace-output", parsed.stdout);
      }
      if (typeof parsed.stderr === "string" && parsed.stderr) {
        parent.appendChild(make("p", "trace-meta", tr("trace.stderr")));
        addPre(parent, "trace-output", parsed.stderr);
      }
      var flags = [];
      if (parsed.timed_out) flags.push(tr("trace.timedOut"));
      if (parsed.truncated) flags.push(tr("trace.truncated"));
      if (flags.length) parent.appendChild(make("p", "trace-meta", flags.join(" · ")));
      if (parsed.stdout === undefined && parsed.stderr === undefined) {
        addPre(parent, "trace-output", JSON.stringify(parsed, null, 2));
      }
    }

    function renderChecks(parent, checks) {
      if (!checks || !checks.length) return;
      var list = make("ul", "trace-check-list");
      checks.forEach(function (check) {
        var item = make("li", "trace-check");
        item.setAttribute("data-pass", check.pass ? "true" : "false");
        item.textContent = (check.pass ? "✓ " : "✗ ") + (check.name || "") +
          " · " + tr("verify.expected") + ": " + (check.expected || "") +
          " → " + tr("verify.actual") + ": " + (check.actual || "");
        list.appendChild(item);
      });
      var details = make("details", "trace-item-details");
      details.open = parent.getAttribute("data-ok") === "false";
      details.appendChild(make("summary", "", tr("verify.showChecks", { count: checks.length })));
      details.appendChild(list);
      parent.appendChild(details);
    }

    function eventNode(ev) {
      var kind = ev.event || "event";
      var node = make("article", "trace-item");
      node.setAttribute("data-kind", kind);
      node.setAttribute("data-category", categoryOf(kind));

      var head = make("header", "trace-item-head");
      var title = make("span", "trace-item-title");
      var time = make("span", "trace-item-time", timeOf(ev.ts));
      head.appendChild(title);
      head.appendChild(time);
      node.appendChild(head);

      if (kind === "state") {
        title.textContent = tr("trace.state");
        node.appendChild(make("p", "trace-text", humanState(ev.state)));
        addDetails(node, ev);
        return node;
      }

      if (kind === "plan") {
        title.textContent = tr("trace.plan");
        var kv = make("div", "trace-kv-list");
        addKV(kv, tr("trace.risk"), ev.risk ? tr("risk." + ev.risk) : "");
        addKV(kv, tr("trace.actions"), ev.actions);
        node.appendChild(kv);
        addDetails(node, ev);
        return node;
      }

      if (kind === "verdict") {
        var verdict = ev.verdict || {};
        var outcome = verdict.outcome || (verdict.ok ? "passed" : "failed");
        var outcomeLabel = tr("verify." + outcome);
        if (outcomeLabel === "verify." + outcome) outcomeLabel = outcome;
        node.setAttribute("data-ok", verdict.ok ? "true" : "false");
        node.setAttribute("data-outcome", outcome);
        title.textContent = tr("trace.verdict", { round: verdict.round || "?" });
        var badge = make("p", "trace-text", outcomeLabel + " · " + outcome);
        badge.setAttribute("data-outcome", outcome);
        node.appendChild(badge);
        renderChecks(node, verdict.checks);
        if (verdict.remarks) {
          var remarks = make("details", "trace-item-details");
          remarks.appendChild(make("summary", "", tr("trace.remarks")));
          remarks.appendChild(make("p", "trace-meta", verdict.remarks));
          node.appendChild(remarks);
        }
        addDetails(node, ev);
        return node;
      }

      if (kind === "command") {
        var ok = ev.exit_code === 0 && !ev.timed_out;
        node.setAttribute("data-ok", ok ? "true" : "false");
        title.textContent = tr("trace.command", { code: String(ev.exit_code) });
        addPre(node, "trace-command", ev.command || "");
        if (ev.stdout) {
          node.appendChild(make("p", "trace-meta", tr("trace.stdout")));
          addPre(node, "trace-output", ev.stdout);
        }
        if (ev.stderr) {
          node.appendChild(make("p", "trace-meta", tr("trace.stderr")));
          addPre(node, "trace-output", ev.stderr);
        }
        var meta = [];
        if (ev.duration_ms) meta.push(tr("trace.duration", { ms: ev.duration_ms }));
        if (ev.timed_out) meta.push(tr("trace.timedOut"));
        if (ev.truncated) meta.push(tr("trace.truncated"));
        if (meta.length) node.appendChild(make("p", "trace-meta", meta.join(" · ")));
        addDetails(node, ev);
        return node;
      }

      if (kind === "tool") {
        var failed = ev.status === "error" || (ev.phase && ev.phase.indexOf("error") >= 0);
        node.setAttribute("data-ok", failed ? "false" : "true");
        var phase = ev.phase === "started" ? tr("trace.toolStarted") :
          ev.phase === "finished" ? tr("trace.toolFinished") : (ev.phase || "");
        title.textContent = tr("trace.tool", { tool: ev.tool || "tool" }) + (phase ? " · " + phase : "");
        if (ev.args) node.appendChild(make("p", "trace-meta", tr("trace.args") + ": " + ev.args));
        if (ev.error) node.appendChild(make("p", "trace-meta", tr("trace.error") + ": " + ev.error));
        addOutput(node, ev.output);
        addDetails(node, ev);
        return node;
      }

      if (kind === "usage") {
        title.textContent = tr("trace.usage");
        var usageGrid = make("div", "trace-kv-list");
        addKV(usageGrid, tr("live.inputTokens"), ev.input_tokens || 0);
        addKV(usageGrid, tr("live.outputTokens"), ev.output_tokens || 0);
        addKV(usageGrid, tr("live.cost"), formatCost(ev.cost, ev.currency || defaultCurrency));
        addKV(usageGrid, tr("live.turns"), ev.turns || 0);
        addKV(usageGrid, tr("live.toolCalls"), ev.tool_calls || 0);
        node.appendChild(usageGrid);
        addDetails(node, ev);
        return node;
      }

      if (kind === "warning") {
        title.textContent = tr("trace.warning");
        var parts = [];
        if (ev.warning_code) parts.push(ev.warning_code);
        if (ev.detail) parts.push(ev.detail);
        if (ev.budget) {
          parts.push([ev.budget.resource, "limit=" + ev.budget.limit, "used=" + ev.budget.used].join(" "));
        }
        node.appendChild(make("p", "trace-text", parts.join(" · ")));
        addDetails(node, ev);
        return node;
      }

      title.textContent = ev.event || tr("trace.event");
      node.appendChild(make("p", "trace-text", ev.detail || ""));
      addDetails(node, ev);
      return node;
    }

    function createModelBlock(phase, ts, initial) {
      var block = { kind: "model", phase: phase, text: initial || "", ts: ts, open: true };
      var node = make("article", "trace-item");
      node.setAttribute("data-kind", "model");
      node.setAttribute("data-category", "model");
      node.setAttribute("data-phase", phase);
      var head = make("header", "trace-item-head");
      var title = make("span", "trace-item-title",
        tr(phase === "thinking" ? "trace.modelThinking" : "trace.modelText"));
      var time = make("span", "trace-item-time", timeOf(ts));
      head.appendChild(title);
      head.appendChild(time);
      node.appendChild(head);
      var body = make("pre", "trace-text", block.text);
      node.appendChild(body);
      log.appendChild(node);
      block.node = node;
      block.textEl = body;
      blocks.push(block);
      lastModel = { block: block, phase: phase, textEl: body };
      return block;
    }

    function ingest(ev, id) {
      if (id && id > lastID) lastID = id;
      if (ev.event === "model") {
        var chunk = ev.detail || "";
        if (!chunk) return;
        var phase = ev.phase === "thinking" ? "thinking" : "text";
        if (!lastModel || lastModel.phase !== phase) {
          clearEmpty();
          createModelBlock(phase, ev.ts, chunk);
        } else {
          lastModel.block.text += chunk;
          lastModel.textEl.textContent = lastModel.block.text;
        }
        followScroll();
        return;
      }
      if (lastModel) {
        lastModel.block.open = false;
        lastModel = null;
      }
      clearEmpty();
      var node = eventNode(ev);
      blocks.push({ kind: "event", ev: ev, node: node, open: false });
      log.appendChild(node);
      followScroll();
    }

    function rebuildBlocks() {
      clearEmpty();
      blocks.forEach(function (block) {
        if (block.kind === "model") {
          var built = createModelBlockBuilt(block);
          block.node = built.node;
          block.textEl = built.textEl;
        } else {
          block.node = eventNode(block.ev);
        }
        log.appendChild(block.node);
      });
      var last = blocks.length ? blocks[blocks.length - 1] : null;
      if (last && last.kind === "model" && last.open) {
        lastModel = { block: last, phase: last.phase, textEl: last.textEl };
      } else {
        lastModel = null;
      }
      updateEmpty();
      followScroll();
    }

    function createModelBlockBuilt(block) {
      var node = make("article", "trace-item");
      node.setAttribute("data-kind", "model");
      node.setAttribute("data-category", "model");
      node.setAttribute("data-phase", block.phase);
      var head = make("header", "trace-item-head");
      head.appendChild(make("span", "trace-item-title",
        tr(block.phase === "thinking" ? "trace.modelThinking" : "trace.modelText")));
      head.appendChild(make("span", "trace-item-time", timeOf(block.ts)));
      node.appendChild(head);
      var body = make("pre", "trace-text", block.text);
      node.appendChild(body);
      return { node: node, textEl: body };
    }

    function applyFilter() {
      log.setAttribute("data-filter", filter);
      filterButtons.forEach(function (button) {
        var active = button.getAttribute("data-trace-filter") === filter;
        button.classList.toggle("is-active", active);
      });
    }

    function syncTask() {
      return fetch("/tasks/" + encodeURIComponent(taskId), {
        headers: { "Accept": "application/json" }, cache: "no-store"
      })
        .then(function (resp) { return resp.ok ? resp.json() : null; })
        .then(function (view) {
          if (!view) return;
          if (view.state) {
            root.setAttribute("data-state", view.state);
            if (stateEl) {
              stateEl.textContent = humanState(view.state);
              stateEl.className = "state state-" + view.state;
              stateEl.setAttribute("data-i18n-state", view.state);
            }
            updateOutcome(view);
            if (isTerminal(view.state)) finish();
          }
          if (messageEl) {
            if (view.state === "done") {
              messageEl.hidden = false;
              var checks = view.verdict && Array.isArray(view.verdict.checks) ? view.verdict.checks.length : null;
              var summaryKey = checks === null ? "summary.verified" : "summary.passedChecks";
              var summary = messageEl.querySelector("[data-i18n]");
              if (!summary) {
                while (messageEl.firstChild) messageEl.removeChild(messageEl.firstChild);
                summary = document.createElement("span");
                messageEl.appendChild(summary);
              }
              summary.setAttribute("data-i18n", summaryKey);
              if (checks === null) summary.removeAttribute("data-i18n-count");
              else summary.setAttribute("data-i18n-count", String(checks));
              summary.textContent = checks === null ? tr(summaryKey) :
                tr(summaryKey, { count: String(checks) });
            } else if (view.state === "awaiting_approval") {
              messageEl.hidden = false;
              while (messageEl.firstChild) messageEl.removeChild(messageEl.firstChild);
              var planLabel = document.createElement("span");
              planLabel.setAttribute("data-i18n", "live.planReady");
              planLabel.textContent = tr("live.planReady");
              messageEl.appendChild(planLabel);
              if (view.plan && view.plan.summary) {
                messageEl.appendChild(document.createTextNode(": " + view.plan.summary));
              }
            } else if (view.state === "awaiting_reply") {
              messageEl.hidden = !view.await_text;
              messageEl.textContent = view.await_text || "";
            } else if (view.state === "failed") {
              messageEl.hidden = false;
              messageEl.textContent = view.message;
            } else {
              messageEl.hidden = true;
              messageEl.textContent = "";
            }
          }
          if (view.usage && view.usage.currency) defaultCurrency = view.usage.currency;
          refreshWorkflow();
        })
        .catch(function () {});
    }

    function refreshWorkflow() {
      return fetch("/ui/tasks/" + encodeURIComponent(taskId), {
        headers: { "X-Requested-With": "fetch" }, cache: "no-store"
      })
        .then(function (resp) { return resp.ok ? resp.text() : null; })
        .then(function (html) {
          if (!html) return;
          var doc = new DOMParser().parseFromString(html, "text/html");
          var next = doc.querySelector(".workflow-panel");
          var current = root.querySelector(".workflow-panel");
          if (next && current) current.replaceWith(next);
          if (window.NightShiftI18n) window.NightShiftI18n.translate(root);
        })
        .catch(function () {});
    }

    function scheduleSync() {
      if (syncTimer) window.clearTimeout(syncTimer);
      syncTimer = window.setTimeout(function () {
        syncTimer = null;
        syncTask();
      }, 120);
    }

    function ingestHistory() {
      return fetch("/tasks/" + encodeURIComponent(taskId) + "/events/history", {
        headers: { "Accept": "application/json" }, cache: "no-store"
      })
        .then(function (resp) { return resp.ok ? resp.json() : { events: [] }; })
        .then(function (data) {
          (data.events || []).forEach(function (item) {
            if (!item.id || item.id > lastID) ingest(item, item.id || 0);
          });
          updateEmpty();
        })
        .catch(function () { updateEmpty(); });
    }

    function startPolling() {
      if (pollTimer || terminal) return;
      pollTimer = window.setInterval(function () {
        if (terminal) return;
        ingestHistory().then(function () {
          if (terminal) return;
          syncTask();
        });
      }, 2000);
    }

    function connect() {
      if (terminal) { setStatus("complete"); return; }
      if (!window.EventSource) {
        setStatus("polling");
        startPolling();
        syncTask();
        return;
      }
      setStatus("connecting");
      source = new EventSource("/tasks/" + encodeURIComponent(taskId) + "/events?after=" + encodeURIComponent(String(lastID)));
      source.onopen = function () {
        setStatus("connected");
        syncTask();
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
        source.addEventListener(name, function (event) {
          var data;
          try { data = JSON.parse(event.data); } catch (err) { return; }
          var id = parseInt(event.lastEventId, 10);
          ingest(data, isNaN(id) ? 0 : id);
          if (name === "state") {
            if (stateEl) {
              stateEl.textContent = humanState(data.state);
              stateEl.className = "state state-" + data.state;
              stateEl.setAttribute("data-i18n-state", data.state);
            }
            root.setAttribute("data-state", data.state);
            updateOutcome(data);
            if (isTerminal(data.state)) finish();
            scheduleSync();
          }
          if (name === "usage" && data.currency) defaultCurrency = data.currency;
          if (name === "plan" || name === "verdict") scheduleSync();
        });
      });
    }

    filterButtons.forEach(function (button) {
      button.addEventListener("click", function () {
        filter = button.getAttribute("data-trace-filter") || "all";
        applyFilter();
      });
    });

    if (followBtn) {
      followBtn.addEventListener("click", function () {
        setFollow(!follow);
        if (follow) followScroll();
      });
    }
    log.addEventListener("scroll", function () {
      if (scrollGuard || !follow) return;
      if (log.scrollHeight - log.scrollTop - log.clientHeight > 60) setFollow(false);
    });

    window.addEventListener("night-shift:langchange", function () {
      setStatus(streamState);
      if (blocks.length) rebuildBlocks();
      else updateEmpty();
    });

    applyFilter();
    setFollow(true);
    if (terminal) setStatus("complete");
    ingestHistory().then(function () {
      if (terminal) {
        setStatus("complete");
        return;
      }
      connect();
    });
  }

  setupTrace();
})();
