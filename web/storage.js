// Settings > Storage: local SQLite size and old tool output cleanup. Reads once when
// the tab opens and after a user action; no timer, and a write is never resent.
(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const count = value => Number.isSafeInteger(value) && value >= 0;
  const MODES = { incremental: ["增量 · 清理时分批归还磁盘", "Incremental · returned to disk in batches during cleanup"], full: ["自动 · 空闲空间随写入归还磁盘", "Full · free space returns to disk on commit"], none: ["未启用 · 空闲空间留给新数据复用", "Off · free space is reused by new data"] };
  function size(bytes) {
    for (const [unit, name] of [[1024 ** 3, "GB"], [1024 ** 2, "MB"], [1024, "KB"]]) if (bytes >= unit) return `${(bytes / unit).toFixed(1).replace(/\.0$/, "")} ${name}`;
    return `${bytes} B`;
  }
  const validResult = r => !!r && Number.isFinite(Date.parse(r.at)) && typeof r.automatic === "boolean" && typeof r.batch_full === "boolean" && [r.pruned_count, r.saved_bytes, r.reclaimed_bytes].every(count);
  const validStatus = s => !!s && [s.db_bytes, s.wal_bytes, s.reclaimable_bytes, s.prunable_count, s.prunable_bytes, s.auto_threshold_bytes].every(count) && typeof s.auto_prune === "boolean" && Object.hasOwn(MODES, s.auto_vacuum) && (s.last_prune === null || validResult(s.last_prune));

  class Storage {
    constructor(options) { this.options = options; this.state = null; this.pending = ""; this.note = null; this.denied = false; this.active = false; this.sequence = 0; this.parts = null; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    mount(container) {
      this.container = container;
      window.addEventListener("botsteam-language", () => { if (this.active) this.render(); });
    }
    local() { return document.documentElement.dataset.remote === "false" && !this.denied; }
    show() {
      this.active = true; this.denied = false;
      if (!this.pending) this.note = null;
      this.render();
      return this.local() && !this.pending ? this.read() : undefined;
    }
    hide() { this.active = false; this.sequence++; this.reading = false; }
    async request(path, options) {
      const response = await this.options.api(path, options);
      if (response.ok) return response.json();
      if (response.status === 403) this.denied = true;
      throw Object.assign(new Error(`HTTP ${response.status}`), { status: response.status });
    }
    async read() {
      const sequence = ++this.sequence;
      this.reading = true; this.render();
      let data = null;
      try { data = await this.request("/api/storage", { cache: "no-store" }); } catch { /* reported below */ }
      if (sequence !== this.sequence) return;
      this.reading = false;
      if (validStatus(data)) this.state = data;
      else {
        this.state = null;
        const before = this.note;
        this.note = { error: true, text: () => [before?.text(), this.text("无法读取存储状态，请点「刷新」重试。", "Could not read the storage status. Use Refresh to try again.")].filter(Boolean).join(" ") };
      }
      this.render();
    }
    refresh() { if (this.pending || this.reading || !this.local()) return; this.note = null; return this.read(); }
    // One write at a time; afterwards the shown figures always come from a fresh read.
    async write(kind, action) {
      if (this.pending || !this.state || !this.local()) return;
      this.sequence++; this.reading = false;
      this.pending = kind; this.note = null; this.render();
      try { this.note = await action(); }
      catch (error) { this.note = { error: true, text: () => this.failure(kind, error.status) }; }
      this.pending = "";
      if (this.active && this.local()) await this.read(); else if (this.active) this.render();
    }
    failure(kind, status) {
      if (status === 409) return this.text("正在进行存储维护，这次没有执行；请稍后再点一次。", "Storage maintenance is already running, so nothing was done. Try again shortly.");
      if (kind === "auto") return this.text("未能确认设置已保存，开关显示的是当前实际状态。", "Could not confirm the change; the switch shows the current setting.");
      return this.text("未能确认清理是否完成，没有自动重试。", "Could not confirm the cleanup; it was not retried.");
    }
    prune() {
      return this.write("prune", async () => {
        const result = await this.request("/api/storage/prune", { method: "POST", body: {} });
        if (!validResult(result)) throw new Error("Invalid cleanup receipt");
        return { text: () => this.receipt(result) };
      });
    }
    setAuto(enabled) {
      return this.write("auto", async () => {
        const data = await this.request("/api/storage/settings", { method: "PUT", body: { auto_prune: enabled } });
        if (data?.auto_prune !== enabled) throw new Error("Invalid settings receipt");
        return { text: () => enabled ? this.text("已开启自动清理。", "Automatic cleanup is on.") : this.text("已关闭自动清理。", "Automatic cleanup is off.") };
      });
    }
    totals(result) {
      return [this.text(`裁剪 ${result.pruned_count} 条`, `${result.pruned_count} trimmed`), this.text(`释放 ${size(result.saved_bytes)}`, `${size(result.saved_bytes)} freed`), ...(result.reclaimed_bytes ? [this.text(`归还磁盘 ${size(result.reclaimed_bytes)}`, `${size(result.reclaimed_bytes)} returned to disk`)] : [])].join(" · ");
    }
    receipt(result) {
      const more = result.batch_full ? this.text("还有可清理的内容，可再次点击继续下一批。", "More can be cleaned; click again for the next batch.") : "";
      const done = result.pruned_count || result.reclaimed_bytes ? this.text(`清理完成：${this.totals(result)}。`, `Cleanup finished: ${this.totals(result)}.`) : more ? "" : this.text("没有需要清理的旧工具输出。", "No old tool output to clean up.");
      return [done, more].filter(Boolean).join(" ");
    }
    build() {
      const facts = node("dl", "storage-facts"), values = {};
      for (const key of ["db", "wal", "free", "prunable", "vacuum", "last"]) {
        const row = node("div"), label = node("dt"), value = node("dd");
        row.append(label, value); facts.append(row); values[key] = { label, value };
      }
      const row = (id, control) => { const el = node("div", "setting-row"), copy = node("div"), label = node("label"), hint = node("p", "field-hint"); label.htmlFor = control.id = id; hint.id = `${id}-hint`; control.setAttribute("aria-describedby", hint.id); copy.append(label, hint); el.append(copy, control); return { el, label, hint, control }; };
      const prune = row("storage-prune", node("button", "grok-btn grok-btn-subtle")), auto = row("storage-auto-prune", node("input", "switch-input"));
      prune.control.type = "button"; prune.control.addEventListener("click", () => this.prune());
      auto.control.type = "checkbox"; auto.control.addEventListener("change", () => this.setAuto(auto.control.checked));
      const status = node("p", "field-hint storage-status"), refresh = node("button", "text-btn"), footer = node("div", "storage-footer");
      status.setAttribute("role", "status"); refresh.type = "button"; refresh.addEventListener("click", () => this.refresh());
      footer.append(status, refresh);
      this.parts = { values, prune, auto, status, refresh };
      this.container.replaceChildren(facts, prune.el, auto.el, footer);
    }
    render() {
      if (!this.container) return;
      if (!this.local()) {
        this.parts = null;
        this.container.replaceChildren(node("p", "field-hint", this.text("存储维护仅在运行 BotsTeam 的电脑上可用，请在那台电脑的设置中操作。", "Storage maintenance is only available on the computer running BotsTeam. Open Settings there.")));
        return;
      }
      if (!this.parts) this.build();
      const { values, prune, auto, status, refresh } = this.parts, s = this.state, last = s?.last_prune;
      const set = (key, zh, en, value) => { values[key].label.textContent = this.text(zh, en); values[key].value.textContent = s ? value() : "—"; };
      set("db", "数据库", "Database", () => size(s.db_bytes));
      set("wal", "预写日志（WAL）", "Write-ahead log (WAL)", () => size(s.wal_bytes));
      set("free", "可回收空闲空间", "Reclaimable free space", () => size(s.reclaimable_bytes));
      set("prunable", "可裁剪的旧工具输出", "Old tool output to trim", () => this.text(`${s.prunable_count} 条 · ${size(s.prunable_bytes)}`, `${s.prunable_count} item${s.prunable_count === 1 ? "" : "s"} · ${size(s.prunable_bytes)}`));
      set("vacuum", "空间回收方式", "Space reclaim mode", () => this.text(...MODES[s.auto_vacuum]));
      set("last", "上次清理", "Last cleanup", () => last ? `${new Date(last.at).toLocaleString(this.text("zh-CN", "en-GB"), { hour12: false })} · ${last.automatic ? this.text("自动", "automatic") : this.text("手动", "manual")} · ${this.totals(last)}` : this.text("尚未清理", "Never"));
      const idle = !!s && !this.pending;
      prune.label.textContent = this.text("清理旧工具输出", "Clean up old tool output");
      prune.hint.textContent = this.text("裁剪 30 天前（成员任务为 7 天前）已成功任务的命令与读取输出，每次一小批，裁剪后不可恢复。聊天正文、计划、失败诊断和每条输出末尾 2 KB 都会保留。", "Trims command and read output of successful tasks older than 30 days (7 days for member tasks), one small batch at a time. This can't be undone. Chat text, plans, failure diagnostics and the last 2 KB of each output are kept.");
      prune.control.textContent = this.pending === "prune" ? this.text("正在清理…", "Cleaning up…") : this.text("立即清理", "Clean up now");
      prune.control.disabled = !idle; prune.control.setAttribute("aria-busy", String(this.pending === "prune"));
      auto.label.textContent = this.text("自动清理旧工具输出", "Clean up old tool output automatically");
      const limit = size(s?.auto_threshold_bytes || 512 * 1024 ** 2);
      auto.hint.textContent = this.text(`默认关闭。开启后，仅当数据库达到 ${limit} 时，在应用启动或任务结束后按同样规则清理一小批，每小时最多一次。`, `Off by default. When on, one small batch is cleaned by the same rules after app start or when a task ends, only once the database reaches ${limit} and at most once an hour.`);
      auto.control.checked = !!s?.auto_prune; auto.control.disabled = !idle;
      status.textContent = this.note?.text() || (this.reading && !s ? this.text("正在读取…", "Loading…") : "");
      status.classList.toggle("is-error", !!this.note?.error);
      refresh.textContent = this.text("刷新", "Refresh"); refresh.disabled = !!this.pending || !!this.reading;
    }
  }
  window.BotsTeamStorage = Storage;
})();
