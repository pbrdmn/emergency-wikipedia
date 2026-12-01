(function () {
  const root = document.documentElement;
  const toggle = document.getElementById("theme-toggle");

  function applyTheme(theme) {
    root.dataset.theme = theme;
    if (toggle) {
      toggle.textContent = theme === "dark" ? "☀" : "☾";
      toggle.setAttribute("aria-label", theme === "dark" ? "Switch to light theme" : "Switch to dark theme");
      toggle.setAttribute("title", theme === "dark" ? "Switch to light theme" : "Switch to dark theme");
    }
  }

  const saved = localStorage.getItem("ew-theme");
  if (saved === "light" || saved === "dark") {
    applyTheme(saved);
  } else if (toggle) {
    const dark = window.matchMedia("(prefers-color-scheme: dark)").matches;
    applyTheme(dark ? "dark" : "light");
  }

  function toast(text) {
    let el = document.querySelector(".toast");
    if (!el) {
      el = document.createElement("div");
      el.className = "toast";
      document.body.appendChild(el);
    }
    el.textContent = text;
    el.classList.add("show");
    clearTimeout(el._timer);
    el._timer = setTimeout(() => el.classList.remove("show"), 1800);
  }

  document.addEventListener("click", async (e) => {
    const t = e.target.closest("#theme-toggle");
    if (t) {
      const next = root.dataset.theme === "dark" ? "light" : "dark";
      applyTheme(next);
      localStorage.setItem("ew-theme", next);
      return;
    }
    const copy = e.target.closest("[data-copy-slug]");
    if (copy) {
      const slug = copy.getAttribute("data-copy-slug");
      const format = copy.getAttribute("data-copy-format") || "txt";
      try {
        const res = await fetch(`/export/${encodeURIComponent(slug)}/${format}`);
        if (!res.ok) throw new Error("export failed");
        const text = await res.text();
        await navigator.clipboard.writeText(text);
        toast(format === "md" ? "Markdown copied" : "Text copied");
      } catch (err) {
        toast("Could not copy to clipboard");
      }
      return;
    }
  });

  if ("serviceWorker" in navigator) {
    navigator.serviceWorker.register("/sw.js").catch(() => {});
  }

  if (window.htmx) {
    htmx.config.allowEval = false;
    document.addEventListener("htmx:afterRequest", (e) => {
      if (!e.detail || !e.detail.xhr) return;
      const replace = e.detail.xhr.getResponseHeader("X-Wiki-Replace");
      if (replace) {
        window.location.replace(replace);
        return;
      }
      const target = e.detail.xhr.getResponseHeader("HX-Redirect");
      if (target) window.location.assign(target);
    });
  }

  document.addEventListener("keydown", (e) => {
    if (e.key === "/" && !e.target.matches("input,textarea,select")) {
      const input = document.querySelector('input[type="search"]');
      if (input) {
        e.preventDefault();
        input.focus();
        input.select();
      }
    }
  });
})();
