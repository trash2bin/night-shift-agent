// theme.js: header toggle for the light/dark palette, persisted in localStorage.
(function () {
  "use strict";

  var STORAGE_KEY = "night-shift-theme";
  var root = document.documentElement;
  var media = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;

  function storedTheme() {
    try {
      var value = window.localStorage.getItem(STORAGE_KEY);
      return value === "light" || value === "dark" ? value : null;
    } catch (err) {
      return null;
    }
  }

  function storeTheme(value) {
    try { window.localStorage.setItem(STORAGE_KEY, value); } catch (err) {}
  }

  function systemTheme() {
    return media && media.matches ? "dark" : "light";
  }

  function currentTheme() {
    var explicit = root.getAttribute("data-theme");
    if (explicit === "light" || explicit === "dark") return explicit;
    return systemTheme();
  }

  function applyTheme(theme) {
    root.setAttribute("data-theme", theme);
  }

  function tr(key) {
    return window.NightShiftI18n ? window.NightShiftI18n.t(key) : key;
  }

  function render(button) {
    var theme = currentTheme();
    var dark = theme === "dark";
    button.textContent = dark ? tr("theme.dark") : tr("theme.light");
    button.setAttribute("aria-label", tr("theme.label") + ": " + theme);
    button.setAttribute("aria-pressed", dark ? "true" : "false");
    button.setAttribute("data-active-theme", theme);
  }

  function setup() {
    var button = document.getElementById("theme-toggle");
    if (!button) return;
    render(button);

    button.addEventListener("click", function () {
      var next = currentTheme() === "dark" ? "light" : "dark";
      applyTheme(next);
      storeTheme(next);
      render(button);
    });

    if (media) {
      var onSystemChange = function () {
        if (!storedTheme()) render(button);
      };
      if (media.addEventListener) media.addEventListener("change", onSystemChange);
      else if (media.addListener) media.addListener(onSystemChange);
    }

    window.addEventListener("night-shift:langchange", function () {
      render(button);
    });

    window.addEventListener("storage", function (event) {
      if (event.key !== STORAGE_KEY) return;
      var value = storedTheme();
      if (value) applyTheme(value);
      else root.removeAttribute("data-theme");
      render(button);
    });
  }

  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", setup);
  else setup();
})();
