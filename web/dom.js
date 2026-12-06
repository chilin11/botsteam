// Shared DOM builders for the IIFE modules; loaded before every module that uses it.
// Text goes through textContent only (no HTML sinks).
(function () {
  "use strict";
  const SVG_NS = "http://www.w3.org/2000/svg";
  function node(tag, cls, text) {
    const el = document.createElement(tag);
    el.className = cls || "";
    if (text !== undefined) el.textContent = text;
    return el;
  }
  function svg(tag, attrs = {}) {
    const el = document.createElementNS(SVG_NS, tag);
    for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value);
    return el;
  }
  const pick = (english, zh, en) => english ? en : zh;
  window.BotsTeamDom = Object.freeze({ node, svg, pick });
})();
