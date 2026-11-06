// Shared preview helpers: which project files can be previewed and which
// loopback dev-server URLs appear in observed Shell output. Pure functions; no
// navigation happens here — callers only offer an explicit button.
(function () {
  "use strict";
  const KINDS = [
    [/\.(?:html?)$/i, "html"], [/\.svg$/i, "svg"], [/\.(?:png|jpe?g|gif|webp|avif|bmp|ico)$/i, "image"],
    [/\.pdf$/i, "pdf"], [/\.(?:md|markdown)$/i, "markdown"],
  ];
  // previewKind returns html | svg | image | pdf | markdown | "" for a project path.
  function previewKind(path) {
    const value = typeof path === "string" ? path.split(/[?#]/)[0] : "";
    for (const [pattern, kind] of KINDS) if (pattern.test(value)) return kind;
    return "";
  }
  // Rendered in the Browser panel (html/svg/image/pdf); Markdown renders in Files.
  const browserPreviewable = path => ["html", "svg", "image", "pdf"].includes(previewKind(path));

  // Dev servers print the address they listen on: Vite "Local: http://localhost:5173/",
  // Next "- Local: http://localhost:3000", python "Serving HTTP on 0.0.0.0 port 8000
  // (http://0.0.0.0:8000/)", or "listening on port 3000". Only loopback/wildcard
  // hosts are offered: those are the ones the app can reach (through the SSH
  // forward for remote projects). The URL is normalised to localhost.
  const URL_PATTERN = /\bhttps?:\/\/(?:localhost|127(?:\.\d{1,3}){3}|0\.0\.0\.0|\[::1?\])(?::(\d{1,5}))?(\/[^\s"'<>)\]`]*)?/gi;
  const PORT_PATTERN = /\b(?:listening|listen|running|serving|started|server|available)\b[^\n]{0,48}?\bport\s*[:=]?\s*(\d{2,5})\b/gi;
  function localUrls(text, limit = 3) {
    const out = [], seen = new Set();
    const add = (port, path = "/", scheme = "http") => {
      const n = Number(port);
      if (!Number.isInteger(n) || n < 1 || n > 65535) return;
      const clean = (path || "/").replace(/[.,;:!?]+$/, "") || "/";
      const url = `${scheme}://localhost:${n}${clean}`;
      if (seen.has(n) || out.length >= limit) return;
      seen.add(n); out.push(url);
    };
    const value = typeof text === "string" ? text.slice(0, 64 * 1024) : "";
    let match;
    URL_PATTERN.lastIndex = 0;
    while ((match = URL_PATTERN.exec(value))) { const https = /^https/i.test(match[0]); add(match[1] || (https ? 443 : 80), match[2], https ? "https" : "http"); }
    PORT_PATTERN.lastIndex = 0;
    while ((match = PORT_PATTERN.exec(value))) add(match[1]);
    return out;
  }
  const portLabel = url => { try { const u = new URL(url); return `localhost:${u.port || (u.protocol === "https:" ? 443 : 80)}${u.pathname === "/" ? "" : u.pathname}`; } catch { return url; } };
  window.BotsTeamPreviewKit = Object.freeze({ previewKind, browserPreviewable, localUrls, portLabel });
})();
