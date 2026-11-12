/* Native plugin settings; no plugin-supplied HTML is rendered. */
(function () {
  "use strict";
  class BotsTeamPlugins {
    constructor(options) { this.options = options; }
    text(zh, en) { return this.options.language() === "en" ? en : zh; }
    feedback(message) {
      const node = document.getElementById("plugins-feedback");
      if (node) node.textContent = message;
      if (message) this.options.notice(message, true);
    }
    async load() {
      try {
        const res = await this.options.api("/api/plugins"), result = await res.json();
        if (!res.ok || !Array.isArray(result)) throw new Error(result?.error || `HTTP ${res.status}`);
        this.feedback(""); this.render(result);
      } catch (error) { this.feedback(this.text("无法加载插件：", "Could not load plugins: ") + error.message); }
    }
    async reload() {
      try {
        const res = await this.options.api("/api/plugins/reload", { method: "POST" }), result = await res.json();
        if (!res.ok || !Array.isArray(result)) throw new Error(result?.error || `HTTP ${res.status}`);
        this.feedback(""); this.render(result);
      } catch (error) { this.feedback(this.text("无法重新扫描插件：", "Could not rescan plugins: ") + error.message); }
    }
    render(plugins) {
      const tbody = document.getElementById("plugins-table-body");
      tbody.replaceChildren();
      const L = (zh, en) => this.text(zh, en);
      const hint = text => { const line = document.createElement("div"); line.className = "field-hint"; line.textContent = text; return line; };
      if (!plugins.length) {
        const row = document.createElement("tr"), cell = document.createElement("td");
        cell.colSpan = 4; cell.textContent = L("尚未发现本地插件", "No local native plugins discovered");
        row.appendChild(cell); tbody.appendChild(row); return;
      }
      plugins.forEach(p => {
        const tr = document.createElement("tr"), name = document.createElement("td"), description = document.createElement("td"), digest = document.createElement("td"), actions = document.createElement("td");
        const title = document.createElement("div"); title.textContent = p.name || p.id;
        const origin = p.bundled && p.update_available ? L("随包项（本地副本不同）", "Bundled ID (local copy differs)") : p.bundled === "official" ? L("官方随包", "Official") : p.bundled === "example" ? L("示例", "Example") : L("第三方", "Third-party");
        name.append(title, hint([p.id, p.version ? "v" + p.version : "", origin].filter(Boolean).join(" · ")));
        const summary = document.createElement("div"); summary.textContent = p.error || p.description || ""; description.appendChild(summary);
        if (!p.error) {
          const grants = ["plugin_execute", ...(p.capabilities || [])].map(this.options.capability);
          description.appendChild(hint(L("调用需授权：", "Each call needs: ") + [...new Set(grants)].join(L("、", ", "))));
          if (p.tools?.length) description.appendChild(hint(L("工具：", "Tools: ") + p.tools.map(tool => tool.name).join(L("、", ", "))));
        }
        digest.style.fontFamily = "var(--font-mono)"; digest.style.fontSize = "10.5px";
        digest.textContent = (p.digest || "").slice(0, 12); digest.title = p.digest || "";
        const toggle = document.createElement("button");
        let update;
        const busy = value => { toggle.disabled = value || !!p.error; if (update) update.disabled = value; };
        const label = () => { toggle.textContent = this.options.translate(p.enabled ? "pluginDisable" : "pluginEnable"); toggle.className = "grok-btn " + (p.enabled ? "grok-btn-danger" : "grok-btn-primary"); };
        label(); toggle.disabled = !!p.error;
        toggle.addEventListener("click", async () => {
          if (toggle.disabled) return; busy(true);
          try {
            const res = await this.options.api(`/api/plugins/${encodeURIComponent(p.id)}/enable`, { method: "POST", body: { enabled: !p.enabled } }), result = await res.json();
            if (!res.ok) throw new Error(result?.error || `HTTP ${res.status}`);
            p.enabled = !p.enabled; label(); await this.load();
          } catch (error) { this.feedback(L("无法更改插件：", "Could not update plugin: ") + error.message); }
          finally { busy(false); }
        });
        actions.appendChild(toggle);
        if (p.update_available) {
          update = document.createElement("button"); update.className = "grok-btn grok-btn-subtle"; update.style.marginTop = "6px";
          update.textContent = p.bundled_version && p.bundled_version !== p.version ? L(`替换为随包 v${p.bundled_version}`, `Use bundled v${p.bundled_version}`) : L("恢复随包版本", "Restore bundled copy");
          update.addEventListener("click", async () => {
            if (update.disabled || !confirm(L(`用应用随包的副本替换「${p.name || p.id}」？该插件目录的本地修改会丢失；已启用的插件保持启用。`, `Replace "${p.name || p.id}" with this app's bundled copy? Local changes in that plugin directory are lost; enabled plugins stay enabled.`))) return;
            busy(true);
            try {
              const res = await this.options.api(`/api/plugins/${encodeURIComponent(p.id)}/update`, { method: "POST" }), result = await res.json();
              if (!res.ok || !Array.isArray(result)) throw new Error(result?.error || `HTTP ${res.status}`);
              this.feedback(""); this.render(result);
            } catch (error) { this.feedback(L("无法更新插件：", "Could not update plugin: ") + error.message); }
            finally { busy(false); }
          });
          actions.appendChild(update);
        }
        tr.append(name, description, digest, actions); tbody.appendChild(tr);
      });
    }
  }
  window.BotsTeamPlugins = BotsTeamPlugins;
})();
