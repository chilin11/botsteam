// Queue UX polish:
// 1. Alt+Up on empty composer recalls the latest queued turn back into the draft for editing.
// 2. Cmd/Ctrl+Shift+Enter (or button) promotes the head queued turn to Steer without touching the current draft.
(function () {
  "use strict";

  class QueuePolish {
    constructor(options = {}) {
      this.o = options;
      this.busy = false;
      this.bind();
    }

    english() { return this.o.language?.() === "en"; }
    text(zh, en) { return this.english() ? en : zh; }

    bind() {
      const input = document.getElementById("chat-input-text");
      if (!input) return;
      input.addEventListener("keydown", e => {
        if (e.isComposing || e.keyCode === 229) return;
        // Cmd/Ctrl+Shift+Enter: promote head queued turn directly to Steer without touching draft.
        if ((e.metaKey || e.ctrlKey) && e.shiftKey && e.key === "Enter") {
          const pair = this.promotablePair();
          if (pair) {
            e.preventDefault();
            e.stopImmediatePropagation?.();
            this.promoteHeadToSteer(pair);
          }
          return;
        }
        // Alt+Up when composer is empty: recall latest queued turn for in-place editing.
        if (e.altKey && !e.metaKey && !e.ctrlKey && !e.shiftKey && e.key === "ArrowUp" && !input.value.trim()) {
          const latest = this.latestQueuedTask();
          if (latest) {
            e.preventDefault();
            e.stopImmediatePropagation?.();
            this.recallQueuedTask(latest);
          }
        }
      }, true);
    }

    queuedRootTasks() {
      const tasks = this.o.tasks?.() || [];
      return tasks
        .filter(t => t && !t.parent_id && t.status === "pending" && !t.control?.user_interrupted)
        .sort((a, b) => String(a.created_at || "").localeCompare(String(b.created_at || "")) || String(a.id).localeCompare(String(b.id)));
    }

    latestQueuedTask() {
      const q = this.queuedRootTasks();
      return q.length ? q[q.length - 1] : null;
    }

    promotablePair() {
      const running = this.o.runningRoot?.();
      const q = this.queuedRootTasks();
      if (!running || !q.length) return null;
      const head = q.find(t => t.id !== running.id);
      return head ? { running, head } : null;
    }

    async recallQueuedTask(task) {
      if (this.busy || !task?.id) return false;
      const input = document.getElementById("chat-input-text");
      if (!input) return false;
      const initialScope = this.o.scope?.();
      this.busy = true;
      try {
        const res = await this.o.api(`/api/tasks/${encodeURIComponent(task.id)}/cancel`, { method: "POST" });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          throw new Error(data.error || `HTTP ${res.status}`);
        }
        const recalled = String(task.description || task.title || "");
        // Never overwrite new text the user typed while cancel was in flight, or write into another chat scope.
        if (input.value.trim() || (initialScope !== undefined && this.o.scope?.() !== initialScope)) {
          this.o.refreshTasks?.();
          this.o.notice?.(this.text("原排队消息已取消，因输入框已有新内容或已切换会话，未覆盖当前草稿。", "Queued message cancelled; current draft was not overwritten."));
          return true;
        }
        input.value = recalled;
        window.BotsTeamChatState?.resizeInput?.(input);
        input.focus();
        this.o.onDraftChanged?.();
        this.o.refreshTasks?.();
        this.o.notice?.(this.text("已取回排队消息到输入框，可继续编辑。", "Recalled queued message into the composer."));
        return true;
      } catch (err) {
        this.o.notice?.(this.text("取回排队消息失败：", "Failed to recall queued message: ") + err.message, true);
        return false;
      } finally {
        this.busy = false;
      }
    }

    async promoteHeadToSteer(pair = this.promotablePair()) {
      if (this.busy || !pair?.running?.id || !pair?.head?.id) return false;
      const message = String(pair.head.description || pair.head.title || "").trim();
      if (!message) return false;
      this.busy = true;
      try {
        const steerRes = await this.o.api(`/api/tasks/${encodeURIComponent(pair.running.id)}/steer`, {
          method: "POST",
          body: { message, expected_run_id: pair.running.run_id || "" }
        });
        const steerData = await steerRes.json().catch(() => ({}));
        if (!steerRes.ok) throw new Error(steerData.error || `HTTP ${steerRes.status}`);
        // Cancel the promoted queued turn after Steer is durably accepted; report explicitly if cancel fails.
        let cancelOK = false, cancelStatus = 0;
        try {
          const cancelRes = await this.o.api(`/api/tasks/${encodeURIComponent(pair.head.id)}/cancel`, { method: "POST" });
          cancelOK = !!cancelRes?.ok;
          cancelStatus = cancelRes?.status || 0;
        } catch { cancelOK = false; }
        this.o.refreshTasks?.();
        if (!cancelOK) {
          this.o.notice?.(this.text(
            `已提权为 Steer，但原排队任务未能确认取消${cancelStatus ? `（HTTP ${cancelStatus}）` : ""}，请手动检查队列。`,
            `Promoted to Steer, but the queued entry could not be cancelled${cancelStatus ? ` (HTTP ${cancelStatus})` : ""}; please check the queue.`
          ), true);
          return false;
        }
        this.o.notice?.(this.text("已将队首消息提权为 Steer（当前草稿未改动）。", "Promoted queued turn to Steer (draft untouched)."));
        return true;
      } catch (err) {
        this.o.notice?.(this.text("提权为 Steer 失败：", "Failed to promote queued turn: ") + err.message, true);
        return false;
      } finally {
        this.busy = false;
      }
    }
  }

  window.BotsTeamQueuePolish = { QueuePolish };
})();
