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
    if (e.target.closest("[data-print]")) {
      window.print();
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

  document.addEventListener("click", async (e) => {
    const btn = e.target.closest("[data-cache-bookmarks]");
    if (!btn) return;
    const links = [...document.querySelectorAll('.results a[href^="/wiki/"]')].map(a => a.href);
    btn.disabled = true;
    btn.textContent = `Caching ${links.length} articles…`;
    let done = 0;
    for (const url of links) {
      try {
        const res = await fetch(url);
        const html = await res.text();
        const doc = new DOMParser().parseFromString(html, "text/html");
        const imgs = [...doc.querySelectorAll(".lead-image img")].map(i => i.src);
        await Promise.all(imgs.map(src => fetch(src).catch(() => {})));
      } catch (_) {}
      done++;
      btn.textContent = `Caching ${done}/${links.length}…`;
    }
    btn.textContent = "Bookmarks cached";
  });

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

(function () {
  const article = document.querySelector(".article-body");
  if (article) {
    const key = "wiki-scroll:" + location.pathname;
    const saved = parseInt(localStorage.getItem(key) || "0", 10);
    if (saved > 0) setTimeout(() => window.scrollTo(0, saved), 60);
    let timer;
    window.addEventListener("scroll", () => {
      clearTimeout(timer);
      timer = setTimeout(() => localStorage.setItem(key, String(window.scrollY)), 150);
    }, { passive: true });
  }

  function closeCitation() {
    const old = document.querySelector(".citation-popover");
    if (old) old.remove();
  }
  document.addEventListener("click", (e) => {
    const link = e.target.closest('a[href^="#cite_note-"]');
    if (!link) {
      if (!e.target.closest(".citation-popover")) closeCitation();
      return;
    }
    const id = decodeURIComponent(link.getAttribute("href").slice(1));
    const target = document.getElementById(id);
    if (!target) return;
    e.preventDefault();
    closeCitation();
    const pop = document.createElement("div");
    pop.className = "citation-popover";
    const text = document.createElement("div");
    text.textContent = target.textContent.replace(/\s+/g, " ").trim();
    const go = document.createElement("a");
    go.href = "#" + id;
    go.textContent = "Go to reference";
    go.addEventListener("click", closeCitation);
    pop.appendChild(text);
    pop.appendChild(go);
    document.body.appendChild(pop);
    const r = link.getBoundingClientRect();
    const width = Math.min(420, window.innerWidth - 32);
    pop.style.width = width + "px";
    pop.style.left = Math.max(16, Math.min(r.left, window.innerWidth - width - 16)) + "px";
    pop.style.top = (window.scrollY + r.bottom + 8) + "px";
  });
  document.addEventListener("click", async (e) => {
    const btn = e.target.closest("[data-cache-bookmarks]");
    if (!btn) return;
    const links = [...document.querySelectorAll('.results a[href^="/wiki/"]')].map(a => a.href);
    btn.disabled = true;
    btn.textContent = `Caching ${links.length} articles…`;
    let done = 0;
    for (const url of links) {
      try {
        const res = await fetch(url);
        const html = await res.text();
        const doc = new DOMParser().parseFromString(html, "text/html");
        const imgs = [...doc.querySelectorAll(".lead-image img")].map(i => i.src);
        await Promise.all(imgs.map(src => fetch(src).catch(() => {})));
      } catch (_) {}
      done++;
      btn.textContent = `Caching ${done}/${links.length}…`;
    }
    btn.textContent = "Bookmarks cached";
  });

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") closeCitation();
  });
})();
