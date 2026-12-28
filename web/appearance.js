/* Local, CSP-safe visual primitives. Application state and settings live in app/settings.js. */
(function () {
  "use strict";
  const NS = "http://www.w3.org/2000/svg";
  const icons = {
    mark: ["M4 7h10a6 6 0 0 1 0 12H4V7Z", "M8 7V3h6a4 4 0 0 1 0 8H8", "M8 15h6"],
    sidebar: ["M4 3h16a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1Z", "M9 3v18"],
    search: ["M21 21l-5-5", "M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0"],
    plus: ["M12 5v14", "M5 12h14"],
    paperclip: ["m8 12 6-6a3 3 0 0 1 4 4l-8 8a5 5 0 0 1-7-7l9-9", "m8 12-2 2a2 2 0 0 0 3 3l8-8"],
    close: ["m6 6 12 12", "M18 6 6 18"],
    folder: ["M3 7V5a1 1 0 0 1 1-1h5l2 3h9a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V7Z"],
    file: ["M14 3H5v18h14V8l-5-5Z", "M14 3v5h5", "M8 12h8", "M8 16h6"],
    book: ["M12 6C8 3 5 4 3 5v15c3-2 6-1 9 1 3-2 6-3 9-1V5c-2-1-5-2-9 1Z", "M12 6v15"],
    plug: ["M8 3v5", "M16 3v5", "M6 8h12v3a6 6 0 0 1-12 0V8Z", "M12 17v4"],
    settings: ["m9 3-1 3-3 1-2 3 2 2-1 3 2 3 3-1 3 2 3-2 3 1 2-3-1-3 2-2-2-3-3-1-1-3H9Z", "M15 11a3 3 0 1 1-6 0 3 3 0 0 1 6 0"],
    flow: ["M3 4h6v5H3z", "M15 4h6v5h-6z", "M15 15h6v5h-6z", "M9 6.5h6", "M12 6.5v11h3"],
    sliders: ["M5 3v8m0 4v6", "M12 3v2m0 4v12", "M19 3v11m0 4v3", "M2 11h6v4H2z", "M9 5h6v4H9z", "M16 14h6v4h-6z"],
    bot: ["M5 7h14a2 2 0 0 1 2 2v10H3V9a2 2 0 0 1 2-2Z", "M12 3v4", "M8 11v2", "M16 11v2", "M9 16h6"],
    palette: ["M21 12a9 9 0 1 0-9 9h1a2 2 0 0 0 2-2c0-1-1-1-1-2s1-2 2-2h2a3 3 0 0 0 3-3Z", "M7 9h.01", "M11 6h.01", "M16 8h.01", "M6 14h.01"],
    arrowUp: ["M12 19V5", "m6 11 6-6 6 6"],
    steer: ["M5 20v-6a5 5 0 0 1 5-5h9", "m14 4 5 5-5 5"],
    queueNext: ["M4 6h13", "M4 11h9", "M4 16h5", "M13 17h7", "m17 14 3 3-3 3"],
    arrowRight: ["M5 12h14", "m13 6 6 6-6 6"],
    chevronDown: ["m6 9 6 6 6-6"],
    "chevron-left": ["m15 6-6 6 6 6"],
    "chevron-right": ["m9 6 6 6-6 6"],
    home: ["m3 10 9-7 9 7", "M5 9v12h14V9", "M9 21v-8h6v8"],
    stop: ["M6 6h12v12H6z"],
    eye: ["M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12Z", "M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0"],
    eyeOff: ["m3 3 18 18", "M10 5a12 12 0 0 1 12 7s-1 3-4 5", "M6 6a19 19 0 0 0-4 6s4 7 10 7c2 0 3 0 5-1", "M9 9a4 4 0 0 0 6 6"],
    check: ["m5 12 4 4L19 6"],
    "pull-request": ["M6 3a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z", "M18 15a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z", "M6 9v12", "M13 6h3a2 2 0 0 1 2 2v7"],
    refresh: ["M20 7v5h-5", "M4 17v-5h5", "M6 6a8 8 0 0 1 14 6", "M18 18a8 8 0 0 1-14-6"],
    trash: ["M3 6h18", "M9 6V3h6v3", "M5 6l1 15h12l1-15", "M10 10v7", "M14 10v7"],
    shield: ["m12 3 8 3v6c0 4-4 7-8 9-4-2-8-5-8-9V6l8-3Z", "m8 12 3 3 5-6"],
    warning: ["m12 3 10 18H2L12 3Z", "M12 9v5", "M12 17h.01"],
    image: ["M3 3h18v18H3z", "m3 17 6-6 4 4 3-3 5 5", "M16 7h.01"],
    monitor: ["M3 4h18v13H3z", "M8 21h8", "M12 17v4"],
    moon: ["M20 14A9 9 0 0 1 10 3a9 9 0 1 0 10 11Z"],
    sun: ["M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0", "M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1"],
    globe: ["M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0", "M3 12h18", "M12 3c5 5 5 13 0 18-5-5-5-13 0-18Z"],
    code: ["m8 7-5 5 5 5", "m16 7 5 5-5 5", "m14 4-4 16"],
    chat: ["M4 5h16v11H9l-5 4V5Z"],
    pencil: ["m15 5 4 4", "M4 20l1-5L16 4l4 4L9 19l-5 1Z"],
    archive: ["M3 4h18v4H3z", "M5 8v12h14V8", "M10 12h4"],
    download: ["M12 4v11", "m7 10 5 5 5-5", "M5 20h14"],
    copy: ["M9 9h11v11H9z", "M5 15H4V4h11v1"],
    layers: ["m12 3 9 5-9 5-9-5 9-5Z", "m3 12 9 5 9-5", "m3 16 9 5 9-5"],
    puzzle: ["M10 3h4v3h4a1 1 0 0 1 1 1v4h2v4h-2v5a1 1 0 0 1-1 1h-5v-2h-4v2H5a1 1 0 0 1-1-1v-5H2v-4h2V7a1 1 0 0 1 1-1h5V3Z"],
    database: ["M4 6a8 3 0 1 0 16 0a8 3 0 1 0-16 0", "M4 6v12a8 3 0 0 0 16 0V6", "M4 12a8 3 0 0 0 16 0"],
    server: ["M4 4h16v6H4z", "M4 14h16v6H4z", "M8 7h.01", "M8 17h.01"],
    bell: ["M6 16v-5a6 6 0 0 1 12 0v5l2 2H4l2-2Z", "M10 20a2 2 0 0 0 4 0"]
  };
  const aliases = { send: "arrowUp", square: "stop", "arrow-up": "arrowUp", "arrow-right": "arrowRight", "chevron-down": "chevronDown", "eye-off": "eyeOff", x: "close", knowledge: "book", plugins: "plug", providers: "plug", appearance: "palette", team: "bot", files: "folder", menu: "sidebar", delete: "trash", attach: "plus" };
  function node(tag, attrs = {}) {
    const el = document.createElementNS(NS, tag);
    Object.entries(attrs).forEach(([key, value]) => el.setAttribute(key, String(value)));
    return el;
  }
  function dimension(size, fallback) {
    const parsed = Number(size);
    return Number.isFinite(parsed) && parsed > 0 ? Math.min(parsed, 256) : fallback;
  }
  function mountIcon(container, name, size = 18) {
    if (!container) return null;
    const svg = node("svg", { viewBox: "0 0 24 24", width: dimension(size, 18), height: dimension(size, 18), fill: "none", stroke: "currentColor", "stroke-width": 1.65, "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true", focusable: "false", class: "ui-icon" });
    (icons[aliases[name] || name] || icons.bot).forEach(d => svg.appendChild(node("path", { d })));
    container.replaceChildren(svg);
    return svg;
  }

  // Seven quiet, complementary personas. All share the same friendly ceramic head.
  const personas = {
    leader: { light: "#f4dfb3", mid: "#cfad72", dark: "#8a6c43", face: "#342f29", accent: "#e8ce96", detail: "leader" },
    architect: { light: "#d6e3ef", mid: "#97b5cc", dark: "#57748e", face: "#24323f", accent: "#bcdbec", detail: "architect" },
    backend_senior: { light: "#d1e6d9", mid: "#94b6a2", dark: "#527460", face: "#25382e", accent: "#bee4c9", detail: "senior" },
    backend_junior: { light: "#d4e9e7", mid: "#91bdb7", dark: "#547f7b", face: "#243a39", accent: "#bee8df", detail: "junior" },
    frontend: { light: "#e5def2", mid: "#b4a1cf", dark: "#796791", face: "#332b41", accent: "#ddd0f3", detail: "frontend" },
    frontend_junior: { light: "#f2dfdc", mid: "#d0aaa4", dark: "#936c68", face: "#41302f", accent: "#f0cbc2", detail: "junior" },
    reviewer: { light: "#e0e4eb", mid: "#acb5c2", dark: "#717e91", face: "#2e3542", accent: "#d5e0f2", detail: "reviewer" },
    operator: { light: "#cde9f6", mid: "#82b3d6", dark: "#3c6d94", face: "#1f2d3a", accent: "#99d1f2", detail: "operator" }
  };
  let avatarSequence = 0;
  function roleName(roleKey) {
    const source = typeof roleKey === "object" && roleKey ? (roleKey.id || roleKey.role) : roleKey;
    const key = String(source || "leader").replace(/^bot_/, "");
    return personas[key] ? key : key === "backend" ? "backend_senior" : key === "operator" ? "operator" : "architect";
  }
  function mountAvatar(container, roleKey, size = 36) {
    if (!container) return null;
    const role = roleName(roleKey), p = personas[role], uid = `bt-avatar-${++avatarSequence}`;
    const svg = node("svg", { viewBox: "0 0 64 64", width: dimension(size, 36), height: dimension(size, 36), class: `bot-avatar-svg role-${role}`, "aria-hidden": "true", focusable: "false" });
    const defs = node("defs");
    const shell = node("radialGradient", { id: `${uid}-shell`, cx: "30%", cy: "15%", r: "90%" });
    [["0%", p.light], ["56%", p.mid], ["100%", p.dark]].forEach(([offset, color]) => shell.appendChild(node("stop", { offset, "stop-color": color })));
    const visor = node("linearGradient", { id: `${uid}-visor`, x1: "0", y1: "0", x2: "0", y2: "1" });
    visor.append(node("stop", { offset: "0", "stop-color": p.face }), node("stop", { offset: "1", "stop-color": "#171d23" }));
    defs.append(shell, visor); svg.appendChild(defs);
    svg.appendChild(node("ellipse", { cx: 32, cy: 58, rx: 19, ry: 3, fill: "#080b10", opacity: .16 }));
    svg.appendChild(node("path", { d: "M22 53v-5h20v5l4 3H18l4-3Z", fill: p.dark }));
    svg.appendChild(node("rect", { x: 5, y: 27, width: 9, height: 16, rx: 4.5, fill: p.dark }));
    svg.appendChild(node("rect", { x: 50, y: 27, width: 9, height: 16, rx: 4.5, fill: p.dark }));
    svg.appendChild(node("path", { d: "M32 17V9", stroke: p.mid, "stroke-width": 3, "stroke-linecap": "round" }));
    svg.appendChild(node("circle", { cx: 32, cy: 8, r: 3, fill: p.light }));
    svg.appendChild(node("rect", { x: 9, y: 15, width: 46, height: 39, rx: 16, fill: `url(#${uid}-shell)` }));
    svg.appendChild(node("path", { d: "M16 24c2-5 7-7 14-7h8", fill: "none", stroke: "#fff", "stroke-opacity": .45, "stroke-width": 1.5, "stroke-linecap": "round" }));
    svg.appendChild(node("rect", { x: 14, y: 25, width: 36, height: 23, rx: 10, fill: `url(#${uid}-visor)` }));
    svg.appendChild(node("path", { d: "M18 30c5-4 21-4 28 0", fill: "none", stroke: "#fff", "stroke-opacity": .09, "stroke-width": 2, "stroke-linecap": "round" }));
    if (p.detail === "reviewer") {
      svg.appendChild(node("rect", { x: 18, y: 31, width: 12, height: 9, rx: 4, fill: "none", stroke: p.accent, "stroke-width": 1.3 }));
      svg.appendChild(node("rect", { x: 34, y: 31, width: 12, height: 9, rx: 4, fill: "none", stroke: p.accent, "stroke-width": 1.3 }));
      svg.appendChild(node("path", { d: "M30 35h4", stroke: p.accent, "stroke-width": 1.2 }));
    }
    [[24, 34], [40, 34]].forEach(([cx, cy]) => {
      if (p.detail === "junior") svg.appendChild(node("path", { d: `m${cx - 2} ${cy + 2}q2-5 4 0`, fill: "none", stroke: p.accent, "stroke-width": 2.5, "stroke-linecap": "round" }));
      else svg.appendChild(node("rect", { x: cx - 1.8, y: cy - 2, width: 3.6, height: 6, rx: 1.8, fill: p.accent }));
    });
    svg.appendChild(node("path", { d: p.detail === "senior" ? "M29 43h6" : "M29 42q3 3 6 0", fill: "none", stroke: p.accent, "stroke-opacity": .85, "stroke-width": 1.5, "stroke-linecap": "round" }));
    if (p.detail === "leader") svg.appendChild(node("path", { d: "m26 20 3 2 3-3 3 3 3-2", fill: "none", stroke: p.dark, "stroke-width": 1.5, "stroke-linecap": "round", "stroke-linejoin": "round" }));
    if (p.detail === "architect") svg.appendChild(node("path", { d: "m28 21 4-3 4 3", fill: "none", stroke: p.dark, "stroke-width": 1.5, "stroke-linecap": "round" }));
    if (p.detail === "frontend") svg.appendChild(node("circle", { cx: 42, cy: 21, r: 2, fill: p.light }));
    if (p.detail === "operator") svg.appendChild(node("rect", { x: 26, y: 19, width: 12, height: 3, rx: 1.5, fill: p.accent }));
    container.replaceChildren(svg);
    return svg;
  }
  function initStatic(root = document) {
    root.querySelectorAll("[data-icon]").forEach(el => mountIcon(el, el.dataset.icon, el.dataset.iconSize || 18));
    root.querySelectorAll("[data-avatar]").forEach(el => mountAvatar(el, el.dataset.avatar, el.dataset.avatarSize || 36));
  }
  window.BotsTeamAppearance = Object.freeze({ mountAvatar, mountIcon, initStatic });

  function init() {
    initStatic();
    // Only shell navigation belongs here; no provider, theme or language persistence.
    const toggle = document.getElementById("btn-sidebar-toggle");
    const backdrop = document.getElementById("btn-sidebar-backdrop");
    const narrow = window.matchMedia("(max-width: 640px)");
    const setSidebar = open => {
      document.body.classList.toggle("sidebar-open", narrow.matches && open);
      document.body.classList.toggle("sidebar-collapsed", !narrow.matches && !open);
      toggle?.setAttribute("aria-expanded", String(open));
    };
    toggle?.addEventListener("click", () => setSidebar(toggle.getAttribute("aria-expanded") !== "true"));
    backdrop?.addEventListener("click", () => { setSidebar(false); toggle?.focus(); });
    document.addEventListener("keydown", event => {
      if (event.key === "Escape" && document.body.classList.contains("sidebar-open")) { setSidebar(false); toggle?.focus(); }
    });
    document.getElementById("app-sidebar")?.addEventListener("click", event => {
      if (narrow.matches && event.target.closest(".sidebar-item, .sidebar-nav-item")) setSidebar(false);
    });
    narrow.addEventListener("change", () => setSidebar(!narrow.matches));
    setSidebar(!narrow.matches);
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", init, { once: true });
  else init();
})();
