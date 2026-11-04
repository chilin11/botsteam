// Sidebar "AI running" dot for projects. /api/status lists live_project_ids
// (queued/running/waiting tasks and compactions); app.js mounts one dot per
// project row and feeds each status poll here, so other projects show it too.
(function () {
  "use strict";
  let live = new Set(), english = () => false;

  function title() { return english() ? "AI is running in this project" : "该项目有 AI 正在运行"; }

  function paint(item) {
    const on = live.has(item.dataset.projectId), dot = item.querySelector(".sidebar-project-live");
    item.classList.toggle("is-live", on);
    if (!dot) return;
    dot.title = on ? title() : "";
    dot.setAttribute("aria-label", on ? title() : "");
    dot.setAttribute("aria-hidden", String(!on));
  }

  // Appends the dot to a freshly rendered project row and paints its state.
  function mount(item) {
    const dot = document.createElement("span");
    dot.className = "sidebar-project-live";
    dot.setAttribute("role", "img");
    item.appendChild(dot);
    paint(item);
  }

  // Replaces the live set from a status payload; malformed data clears it.
  function update(ids, isEnglish) {
    if (typeof isEnglish === "function") english = isEnglish;
    live = new Set(Array.isArray(ids) ? ids.filter(id => typeof id === "string" && id) : []);
    document.querySelectorAll("#sidebar-project-list .sidebar-item[data-project-id]").forEach(paint);
  }

  window.BotsTeamProjectLive = { mount, update, has: id => live.has(id) };
})();
