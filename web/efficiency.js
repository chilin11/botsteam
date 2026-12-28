(function () {
  "use strict";
  const { node } = window.BotsTeamDom;
  const el = id => document.getElementById(id);
  const count = n => Number.isSafeInteger(n) && n >= 0;
  const presets = [
    [60, "较早 60%", "Early 60%", "更适合大段代码和日志，生成摘要更频繁。", "More headroom for code and logs, with more frequent summaries."],
    [75, "默认 75%", "Default 75%", "日常推荐，兼顾原文细节和后续空间。", "Recommended for everyday work, balancing detail and headroom."],
    [90, "较晚 90%", "Late 90%", "保留原文更久，大段返回可能用完剩余空间。", "Keeps more original text, but large results may fill the window."],
    [0, "关闭", "Off", "长对话可能触及模型上限。", "Long chats may reach the model limit."]
  ];
  class Efficiency {
    constructor(settings) {
      this.settings = settings;
      this.o = settings.options;
      this.text = settings.text.bind(settings);
      this.epoch = 0;
      this.target = 75;
      this.selected = new Set();
      el("usage-refresh").addEventListener("click", () => this.usage());
      el("team-apply").addEventListener("click", () => this.save());
      el("team-reload").addEventListener("click", () => this.reload());
      el("team-select").addEventListener("click", () => {
        this.selected = this.selected.size ? new Set() : new Set(this.available.map(e => e.id));
        this.team();
      });
    }
    show() {
      this.visible = true;
      this.slots(); this.usage(); this.resetTeam();
    }
    hide() {
      if (!this.visible) return;
      this.visible = false; this.epoch++;
      this.request?.abort();
      this.selected.clear(); this.members = []; this.available = [];
      el("efficiency-usage").replaceChildren(); el("team-targets").replaceChildren();
    }
    slots() {
      if (!this.visible) return;
      const t = this.text, s = this.o.scheduler();
      const info = s && [s.active,s.limit,s.queued,s.interactive_reserve].every(count) && s.limit > 0
        ? t(`全局并发 ${s.active} / ${s.limit}　排队 ${s.queued}　为交互预留 ${s.interactive_reserve}`, `Global slots ${s.active} / ${s.limit} · ${s.queued} queued · ${s.interactive_reserve} reserved for chat`)
        : t("全局并发状态暂不可用", "Global scheduler unavailable");
      el("efficiency-slots").textContent = info;
    }
    checkScope() {
      if (this.visible && (this.scope !== this.o.usageScope() || !this.root && this.o.usageRoot())) this.usage();
    }
    async usage() {
      const box = el("efficiency-usage"), t = this.text, epoch = ++this.epoch;
      this.request?.abort();
      this.scope = this.o.usageScope();
      const id = this.root = this.o.usageRoot();
      const note = text => box.replaceChildren(node("p", "field-hint", text));
      if (!id) return note(t("当前对话暂无任务。任务结束后可在这里查看用量。", "No tasks here yet. Usage appears once a turn ends."));
      note(t("正在读取当前对话用量…", "Reading conversation usage…"));
      const current = () => epoch === this.epoch && this.scope === this.o.usageScope();
      try {
        this.request = new AbortController();
        const data = await this.settings.json(`/api/tasks/${encodeURIComponent(id)}/conversation-usage?summary=1`, {signal:this.request.signal});
        if (!current()) return;
        const tok = data.tokens, format = new window.BotsTeamTurnUsage(this.o);
        if (!tok || ![tok.total,tok.input,tok.cache_read,tok.cache_write,tok.output].every(count)) {
          return note(t("当前对话还没有可用的已结算记录。运行中的轮次不计入。", "No settled usage available for this conversation. Live turns are excluded."));
        }
        const heading = node("div", "efficiency-line");
        heading.append(node("strong", "", t("当前对话", "This conversation")), node("span", "field-hint", t(`已统计 ${data.counted_rounds} / ${data.rounds} 轮`, `${data.counted_rounds} of ${data.rounds} turns counted`)));
        const totals = node("div", "efficiency-totals");
        totals.append(node("b", "", `${format.number(tok.total)} Tokens`), node("span", "", t(`缓存读取占比 ${format.cache(tok)}`, `Cache read share ${format.cache(tok)}`)));
        const bar = node("div", "usage-strip"), legend = node("div", "usage-legend");
        bar.setAttribute("aria-hidden", "true");
        for (const [key, zh, en] of [["cache_read","缓存读","Cache read"],["input","非缓存输入","Uncached input"],["cache_write","缓存写","Cache write"],["output","输出","Output"]]) {
          const segment = node("span", key), label = node("span", key, `${t(zh,en)} ${format.exact(tok[key])}`);
          segment.style.flexGrow = tok[key]; bar.appendChild(segment); legend.appendChild(label);
        }
        bar.hidden = !tok.total;
        const partial = !data.complete ? t("部分统计，未计入运行中或缺失的记录。", "Partial: live or unreported usage excluded. ") : "";
        box.replaceChildren(heading,totals,bar,legend,node("p", "field-hint", partial + t("色条为全部 Token。缓存占比仅按输入计算，包含缓存读写，不代表费用节省。", "The bar covers all tokens. Cache share uses input including cache reads and writes, not cost savings.")));
      } catch { if (current()) note(t("用量读取失败，请刷新重试。", "Usage unavailable. Refresh to retry.")); }
    }
    resetTeam() {
      this.selected.clear(); this.blocked = false;
      this.members = this.o.employees().filter(e => e.id && e.updated_at).map(e => ({id:e.id, updated_at:e.updated_at, label:this.o.employeeName(e), auto_compact:e.auto_compact, compact_threshold:e.compact_threshold}));
      this.team();
    }
    team() {
      const t = this.text, dirty = this.o.roleDirty();
      const modes = el("team-presets"), list = el("team-targets");
      modes.replaceChildren(); list.replaceChildren(); this.available = [];
      for (const [target,zh,en,tip,english] of presets) {
        const button = node("button", "choice-button", t(zh,en)); button.type = "button";
        button.setAttribute("aria-pressed", String(target === this.target)); button.disabled = this.busy || dirty;
        if (target === this.target) el("team-timing").textContent = t(tip,english);
        button.addEventListener("click", () => {
          this.target = target; this.selected.clear(); this.team();
          modes.querySelector('[aria-pressed="true"]').focus();
        });
        modes.appendChild(button);
      }
      for (const e of this.members) {
        const before = e.auto_compact ? e.compact_threshold || 75 : 0;
        const same = before === this.target;
        const row = node("label", "team-target"), input = node("input"); input.type = "checkbox";
        input.disabled = same || dirty || this.busy || this.blocked; input.checked = this.selected.has(e.id);
        if (!same) this.available.push(e);
        input.addEventListener("change", () => {
          if (input.checked) this.selected.add(e.id); else this.selected.delete(e.id);
          this.actions();
        });
        row.append(input,node("span", "", e.label),node("span", "",this.value(before) + (same ? t(" · 已一致", " · same") : ` → ${this.value(this.target)}`)));
        list.appendChild(row);
      }
      this.actions();
    }
    value(n) { return n ? `${n}%` : this.text("关闭", "Off"); }
    actions() {
      const t = this.text, n = this.selected.size, dirty = this.o.roleDirty();
      const select = el("team-select"), apply = el("team-apply");
      select.textContent = n ? t("取消选择", "Clear selection") : t("全选可调整成员", "Select eligible Bots");
      select.disabled = dirty || this.busy || this.blocked || !this.available.length || (!n && this.available.length > 128);
      apply.textContent = t(`应用到 ${n} 个 Bot`, `Apply to ${n} Bots`);
      apply.disabled = dirty || this.busy || this.blocked || !n || n > 128;
      el("team-reload").disabled = this.busy;
      el("team-feedback").textContent = this.busy ? t("正在核对成员设置…", "Checking member settings…")
        : dirty ? t("请先在「模型与角色」保存草稿。", "Save your draft in Models and roles first.")
        : !this.members.length ? t("未读到成员，请刷新成员列表。", "No members available. Reload the roster.")
        : this.blocked ? t("未确认更新，请刷新成员并核对后再操作。", "Update unconfirmed. Reload and review before retrying.")
        : n > 128 ? t("每批最多 128 个 Bot。", "Select up to 128 Bots.") : "";
    }
    async reload() {
      if (this.busy) return;
      this.busy = true; this.team();
      try { this.blocked = !(await this.o.reloadEmployees()); }
      catch { this.blocked = true; }
      finally { this.busy = false; if (this.blocked) this.team(); else this.resetTeam(); }
    }
    async save() {
      if (this.settings.busy || this.o.roleDirty() || this.blocked || !this.visible) return;
      const selected = this.available.filter(e => this.selected.has(e.id)), target = this.target, t = this.text;
      if (!selected.length || selected.length > 128) return;
      const names = selected.map(e => e.label).join(t("、", ", "));
      if (!confirm(t(`将 ${selected.length} 个 Bot 的自动压缩设为${this.value(target)}？所有项目共享。`, `Set auto-compaction to ${this.value(target)} for ${selected.length} Bots across all projects?`) + `\n\n${names}`)) return;
      this.busy = true; this.team();
      const members = selected.map(({id,updated_at}) => ({id,updated_at}));
      let saved = false, conflict = false;
      try {
        const res = await this.o.api("/api/employees/batch/compaction", {method:"POST",body:{members,target}});
        conflict = res.status === 409;
        const ack = await res.json();
        if (res.ok && ack.target === target && ack.updated_at && ack.members?.length === members.length && members.every((e,i) => ack.members[i]?.id === e.id && ack.members[i]?.updated_at === e.updated_at) && await this.o.reloadEmployees()) {
          const fresh = new Map(this.o.employees().map(e => [e.id,e]));
          saved = selected.every(e => {
            const row = fresh.get(e.id);
            return row?.updated_at === ack.updated_at && row.auto_compact === !!target && row.compact_threshold === (target || e.compact_threshold);
          });
        }
      } catch { saved = false; }
      finally { this.busy = false; }
      if (saved) {
        this.resetTeam();
        el("team-feedback").textContent = t(`已核对 ${members.length} 个 Bot 的设置，后续任务生效。`, `Verified ${members.length} Bots. Applies to future tasks.`);
      } else {
        this.blocked = true; this.team();
        if (conflict) el("team-feedback").textContent = t("成员设置已变化，整批未保存。请刷新成员后重新选择。", "Roles changed. Nothing saved. Reload members and select again.");
      }
    }
  }
  window.BotsTeamEfficiency = Efficiency;
})();
