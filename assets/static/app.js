// The dropdown checklists of users, and on the library page the tabs, the
// search and the grid or list view. htmx does the requests.
(() => {
  "use strict";

  // Dropdown checklists (details.picker).
  const label = (picker) => {
    const names = [...picker.querySelectorAll("input:checked")].map((i) => i.parentElement.textContent.trim());
    const el = picker.querySelector(".picker-label");
    el.textContent = names.join(", ") || picker.dataset.empty;
    el.classList.remove("text-error");
  };

  // A picker with no options copies them from the template when it opens.
  document.addEventListener("toggle", (e) => {
    const picker = e.target;
    if (!(picker instanceof HTMLDetailsElement) || !picker.matches(".picker") || !picker.open) return;
    const list = picker.querySelector(".picker-options");
    const template = document.getElementById("user-options");
    if (list.children.length || !template) return;
    list.append(template.content.cloneNode(true));
    const selected = (picker.dataset.users || "").split(",");
    list.querySelectorAll("input").forEach((i) => { i.checked = selected.includes(i.value); });
  }, true);

  document.addEventListener("change", (e) => {
    const picker = e.target.closest(".picker");
    if (picker) label(picker);
  });

  // A click outside a picker, or Escape, closes it.
  const closePickers = (except) => {
    document.querySelectorAll("details.picker[open]").forEach((p) => { if (p !== except) p.open = false; });
  };
  document.addEventListener("click", (e) => closePickers(e.target.closest(".picker")));
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") closePickers(null); });

  // A save that failed must not look saved.
  document.addEventListener("htmx:afterRequest", (e) => {
    const picker = e.detail.elt.querySelector && e.detail.elt.querySelector(".picker");
    if (!picker || e.detail.successful) return;
    const el = picker.querySelector(".picker-label");
    el.textContent = "Not saved, try again";
    el.classList.add("text-error");
  });

  // The library page.
  const library = document.getElementById("library");
  if (!library) return;
  const search = document.getElementById("search");
  const sections = [...library.querySelectorAll("section[data-kind]")];
  const noMatch = document.getElementById("no-match");
  const stored = (key, fallback) => { try { return localStorage.getItem(key) || fallback; } catch { return fallback; } };
  const store = (key, value) => { try { localStorage.setItem(key, value); } catch { /* private mode */ } };

  // render shows the active tab, or each section with a match in a search.
  const render = () => {
    const q = search.value.trim().toLowerCase();
    let total = 0;
    for (const section of sections) {
      let n = 0;
      for (const title of section.querySelectorAll(".title")) {
        title.hidden = q !== "" && !title.dataset.name.includes(q);
        if (!title.hidden) n++;
      }
      total += n;
      library.querySelector(`[data-count="${section.dataset.kind}"]`).textContent = n;
      section.hidden = q ? n === 0 : section.dataset.kind !== library.dataset.tab;
      section.querySelector(".section-heading").hidden = !q;
    }
    noMatch.hidden = !q || total > 0;
    library.querySelectorAll("[data-set-tab]").forEach((b) => {
      b.classList.toggle("tab-active", !q && b.dataset.setTab === library.dataset.tab);
    });
    library.querySelectorAll("[data-set-view]").forEach((b) => {
      b.classList.toggle("btn-active", b.dataset.setView === library.dataset.view);
    });
  };

  library.dataset.view = stored("jellyseen.view", "grid");
  library.dataset.tab = stored("jellyseen.tab", "movie");
  library.addEventListener("click", (e) => {
    const tab = e.target.closest("[data-set-tab]");
    const view = e.target.closest("[data-set-view]");
    if (tab) {
      library.dataset.tab = tab.dataset.setTab;
      store("jellyseen.tab", library.dataset.tab);
      search.value = "";
    } else if (view) {
      library.dataset.view = view.dataset.setView;
      store("jellyseen.view", library.dataset.view);
    } else {
      return;
    }
    render();
  });
  search.addEventListener("input", render);
  search.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    search.value = "";
    search.blur();
    render();
  });
  // Cmd+K or Ctrl+K opens the search.
  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      search.focus();
      search.select();
    }
  });
  render();
})();
