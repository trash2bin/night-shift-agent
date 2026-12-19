// list.js: refreshes the task list on demand and while the queue page is open.
(function () {
  "use strict";

  function setupList() {
    var list = document.getElementById("task-list");
    if (!list) return;
    var refresh = document.getElementById("refresh-list");
    var busy = false;

    function reload() {
      if (busy || document.hidden) return;
      busy = true;
      fetch("/", { cache: "no-store" })
        .then(function (resp) { return resp.ok ? resp.text() : null; })
        .then(function (html) {
          if (!html) return;
          var doc = new DOMParser().parseFromString(html, "text/html");
          var next = doc.getElementById("task-list");
          var current = document.getElementById("task-list");
          if (next && current) current.replaceWith(next);
          if (window.NightShiftI18n) window.NightShiftI18n.translate(document);
        })
        .catch(function () {})
        .then(function () { busy = false; });
    }

    if (refresh) refresh.addEventListener("click", reload);
    window.setInterval(reload, 3000);
  }

  setupList();
})();
