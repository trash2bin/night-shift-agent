// list.js: refreshes the task list on demand and by polling while the list page is open.
(function () {
  "use strict";

  function setupList() {
    var table = document.getElementById("task-list");
    if (!table) return;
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
        })
        .catch(function () {})
        .then(function () { busy = false; });
    }

    if (refresh) refresh.addEventListener("click", reload);
    window.setInterval(reload, 3000);
  }

  setupList();
})();
