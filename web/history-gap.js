// Gap-preserving history window jump + on-demand CommandOutputHub live subscription.
(function () {
  "use strict";

  const el = (tag, cls, text) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = text;
    return node;
  };

  class HistoryGap {
    constructor(options = {}) {
      this.o = options;
      this.windowState = null; // { projectID, conversationID, firstID, lastID, gapBefore, gapAfter }
    }

    english() { return this.o.language?.() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }

    reset() {
      this.windowState = null;
    }

    async jumpToEvent(projectID, conversationID, aroundID, radius = 30) {
      if (!projectID || !aroundID) return null;
      let url = `/api/events/window?project_id=${encodeURIComponent(projectID)}&around_id=${encodeURIComponent(String(aroundID))}&radius=${encodeURIComponent(String(radius))}`;
      if (conversationID) url += `&conversation_id=${encodeURIComponent(conversationID)}`;
      const res = await this.o.api(url);
      if (!res.ok) return null;
      const data = await res.json();
      this.windowState = {
        projectID,
        conversationID: conversationID || "",
        firstID: data.first_id || 0,
        lastID: data.last_id || 0,
        gapBefore: Number(data.gap_before) || 0,
        gapAfter: Number(data.gap_after) || 0
      };
      return data;
    }

    renderBanner(direction, count, onLoad) {
      if (!count || count <= 0) return null;
      const banner = el("div", "history-gap-banner");
      const label = direction === "before"
        ? this.text(`前面还有 ${count} 条较早事件未加载`, `${count} earlier events skipped`)
        : this.text(`后面还有 ${count} 条较新事件未加载`, `${count} later events skipped`);
      const btn = el("button", "text-btn", this.text("加载此段", "Load gap"));
      btn.type = "button";
      btn.addEventListener("click", () => onLoad?.());
      banner.append(el("span", "", label), btn);
      return banner;
    }
  }

  // Subscribes to live command stdout/stderr ONLY when the user expands a running command card.
  class CommandOutputLive {
    constructor() {
      this.sources = new Map();
    }

    key(taskID, toolCallID) { return `${taskID}:${toolCallID}`; }

    subscribe(taskID, toolCallID, { onSnapshot, onDelta, onDone } = {}) {
      if (!taskID || !toolCallID || typeof EventSource !== "function") return () => {};
      const k = this.key(taskID, toolCallID);
      this.unsubscribe(taskID, toolCallID);
      const url = `/api/tasks/${encodeURIComponent(taskID)}/command-output?tool_call_id=${encodeURIComponent(toolCallID)}&stream=1`;
      const es = new EventSource(url);
      es.addEventListener("snapshot", e => {
        try { onSnapshot?.(JSON.parse(e.data)); } catch {}
      });
      es.addEventListener("delta", e => {
        try { const d = JSON.parse(e.data); if (d?.delta) onDelta?.(d.delta); } catch {}
      });
      es.addEventListener("done", () => {
        this.unsubscribe(taskID, toolCallID);
        onDone?.();
      });
      es.onerror = () => {
        this.unsubscribe(taskID, toolCallID);
      };
      this.sources.set(k, es);
      return () => this.unsubscribe(taskID, toolCallID);
    }

    unsubscribe(taskID, toolCallID) {
      const k = this.key(taskID, toolCallID);
      const es = this.sources.get(k);
      if (es) {
        try { es.close(); } catch {}
        this.sources.delete(k);
      }
    }

    closeAll() {
      for (const es of this.sources.values()) {
        try { es.close(); } catch {}
      }
      this.sources.clear();
    }
  }

  window.BotsTeamHistoryGap = { HistoryGap, CommandOutputLive };
})();
