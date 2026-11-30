(function () {
  const root = document.documentElement;
  const saved = localStorage.getItem("ew-theme");
  if (saved === "light" || saved === "dark") root.dataset.theme = saved;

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
      const dark = root.dataset.theme ? root.dataset.theme === "dark" : window.matchMedia("(prefers-color-scheme: dark)").matches;
      root.dataset.theme = dark ? "light" : "dark";
      localStorage.setItem("ew-theme", root.dataset.theme);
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

  if (window.htmx) {
    htmx.config.allowEval = false;
    document.addEventListener("htmx:afterRequest", (e) => {
      const target = e.detail && e.detail.xhr ? e.detail.xhr.getResponseHeader("HX-Redirect") : null;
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
