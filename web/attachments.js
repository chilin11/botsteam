/* Chat attachments stay in their originating scope; writes are never replayed automatically. */
(() => {
  "use strict";
  const MAX_FILES = 4, MAX_BYTES = 100 * 1024 * 1024;
  const node = (tag, cls, text) => { const el = document.createElement(tag); if (cls) el.className = cls; if (text) el.textContent = text; return el; };
  const size = n => n < 1024 ? `${n} B` : n < 1048576 ? `${Math.ceil(n / 1024)} KB` : `${(n / 1048576).toFixed(1)} MB`;
  const url = (item, project, download = false) => `/api/attachments/${encodeURIComponent(item.id)}?${new URLSearchParams({project_id:project, ...(download ? {download:"1"} : {})})}`;
  // One message (or one draft group) is one viewer group; the clicked thumbnail gets focus back.
  const viewerItem = (item, project) => ({src:url(item, project), name:item.name || "attachment", downloadURL:url(item, project, true), downloadName:item.name || "attachment"});
  function preview(group, item, project, english, opener) {
    const images = group.filter(entry => entry?.kind === "image" && typeof entry.id === "string" && entry.id);
    window.BotsTeamImageLightbox?.open({items:images.map(entry => viewerItem(entry, project)), index:Math.max(0, images.indexOf(item)), opener, english});
  }
  function renderMessage(container, task, english) {
    const signature = JSON.stringify([task.project_id, task.attachments || [], english]);
    if (container._attachmentSignature === signature) return;
    container._attachmentSignature = signature; container._attachmentList?.remove(); container._attachmentList = null;
    if (!Array.isArray(task.attachments) || !task.attachments.length) return;
    const list = node("div", "chat-attachments");
    for (const item of task.attachments) {
      if (!item || typeof item.id !== "string" || !item.id || !task.project_id) continue;
      const card = node("div", "chat-attachment"), link = node("a", "attachment-name", `${item.name} · ${size(item.size || 0)}`);
      link.href = url(item, task.project_id, true); link.download = item.name || "attachment";
      if (item.kind === "image") {
        const button = node("button", "attachment-thumbnail"), image = node("img"); button.type = "button";
        image.src = url(item, task.project_id); image.alt = item.name; image.loading = "lazy";
        button.setAttribute("aria-label", `${english ? "Preview" : "预览"} ${item.name}`);
        button.onclick = () => preview(task.attachments, item, task.project_id, english, button); button.append(image); card.append(button);
      }
      if (item.workspace_path) { const saved = node("small", "attachment-path", item.workspace_path); saved.title = (english ? "Saved in the project at " : "已保存到工程：") + item.workspace_path; card.append(link, saved); } else card.append(link);
      list.append(card);
    }
    container._attachmentList = list; container.append(list);
  }
  class Attachments {
    constructor(options) {
      this.o = options; this.groups = new Map();
      this.button = document.getElementById("btn-upload-attachment");
      this.input = document.getElementById("chat-attachment-input");
      this.list = document.getElementById("chat-attachment-drafts");
      this.hint = document.getElementById("chat-attachment-hint");
      this.input.accept = ""; // any file: it is saved into the project workspace
      this.button.addEventListener("click", () => this.input.click());
      this.input.addEventListener("change", () => { const files = [...this.input.files]; this.input.value = ""; this.add(files); });
      const composer = document.getElementById("chat-input-text"), drop = document.getElementById("attachment-drop-zone");
      const LARGE_PASTE_BYTES = 32 * 1024;
      composer.addEventListener("paste", event => {
        if (event.defaultPrevented || composer.disabled || composer.readOnly || this.disabled()) return;
        const clipboard = event.clipboardData;
        const fileItems = [...(clipboard?.items || [])].filter(item => item.kind === "file");
        const files = fileItems.map(item => item.getAsFile()).filter(Boolean);
        if (files.length) { event.preventDefault(); this.add(files); return; }
        if (fileItems.length || [...(clipboard?.types || [])].includes("Files") || this.o.allowLargePaste?.() === false) return;
        const text = clipboard?.getData?.("text/plain") || "";
        if (!text) return;
        const blob = new Blob([text], {type:"text/plain"});
        if (blob.size < LARGE_PASTE_BYTES) return;
        const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
        const name = `pasted-${stamp}.txt`;
        const file = typeof File === "function" ? new File([blob], name, {type:"text/plain"}) : Object.assign(blob, {name});
        if (!this.holdPaste(file)) return; // If the chip cannot be created, preserve native paste.
        event.preventDefault();
        this.o.notice?.(this.text("已将长文本放入本地 .txt 草稿。点发送前不会上传，可点 × 移除。", "Long text is now a local .txt draft. It will not upload until you send; remove it with ×."));
      });
      drop.addEventListener("dragover", event => {
        if ([...(event.dataTransfer?.types || [])].includes("Files")) { event.preventDefault(); event.dataTransfer.dropEffect = this.disabled() ? "none" : "copy"; }
      });
      drop.addEventListener("drop", event => {
        const files = [...(event.dataTransfer?.files || [])]; if (!files.length) return;
        event.preventDefault(); if (!this.disabled()) this.add(files);
      });
      this.refresh();
    }
    text(zh, en) { return this.o.language() === "en" ? en : zh; }
    scope() {
      const scope = this.o.scope();
      return {...scope, key: `${scope.key}:${scope.employee_id || ""}`};
    }
    disabled() { return !this.scope().project_id || !!this.o.disabled?.(); }
    group(scope = this.scope()) { return this.groups.get(scope.key) || []; }
    has() { return this.group().length > 0; }
    changed() { this.refresh(); this.o.change?.(); }
    hasLocalDrafts() { return this.group().some(item => item.status === "local"); }
    holdPaste(file) {
      const scope = this.scope(), group = this.group(scope);
      if (!file.size || file.size > MAX_BYTES || group.length >= MAX_FILES) return false;
      // Unlike an explicit file picker, a clipboard paste is not consent to
      // upload. Keep generated text bytes in memory; no API or filesystem yet.
      this.groups.set(scope.key, group);
      group.push({file, name:file.name, size:file.size, status:"local", scope});
      this.changed();
      return true;
    }
    async add(files) {
      if (this.disabled()) return;
      const scope = this.scope(), group = this.group(scope);
      if (group.length + files.length > MAX_FILES) { this.o.notice(this.text("每条消息最多 4 个附件。", "At most 4 attachments per message."), true); return; }
      this.groups.set(scope.key, group);
      const added = files.map(file => ({file, name:file.name, size:file.size, status:"uploading", scope}));
      group.push(...added); this.changed();
      for (const item of added) await this.upload(item);
    }
    async upload(item) {
      item.status = "uploading"; item.error = ""; this.changed();
      try {
        if (!item.size || item.size > MAX_BYTES) throw new Error(this.text("文件须非空且不超过 100 MB。", "Files must be nonempty and at most 100 MB."));
        const params = new URLSearchParams({project_id:item.scope.project_id, conversation_id:item.scope.conversation_id || "", channel:item.scope.channel, employee_id:item.scope.employee_id || "", name:item.name});
        const result = await this.o.api(`/api/attachments?${params}`, {method:"POST", headers:{"Content-Type":"application/octet-stream"}, body:item.file});
        const data = await result.json();
        if (!result.ok) throw new Error(data.error || `HTTP ${result.status}`);
        if (!data || typeof data.id !== "string" || !data.id || !["image", "text", "document", "file"].includes(data.kind)) throw new Error(this.text("上传回执无效；未自动重试。", "Invalid upload receipt; not retried."));
        item.meta = data; item.status = "ready"; item.file = null;
      } catch (error) { item.status = "error"; item.error = error.message; }
      this.changed();
    }
    async remove(item) {
      if (this.o.disabled?.() || ["uploading", "removing"].includes(item.status)) return;
      const previous = item.status; item.status = "removing"; this.changed();
      try {
        if (item.meta) {
          const params = new URLSearchParams({project_id:item.scope.project_id, conversation_id:item.scope.conversation_id || "", channel:item.scope.channel, employee_id:item.scope.employee_id || ""});
          const response = await this.o.api(`/api/attachments/${encodeURIComponent(item.meta.id)}?${params}`, {method:"DELETE"});
          if (!response.ok) { const data = await response.json(); throw new Error(data.error || `HTTP ${response.status}`); }
        }
        const group = this.group(item.scope), index = group.indexOf(item); if (index >= 0) group.splice(index, 1);
        if (!group.length) this.groups.delete(item.scope.key);
      } catch (error) { item.status = previous; item.error = error.message; }
      this.changed();
    }
    capture() {
      const scope = this.scope(), group = this.group(scope);
      if (group.some(item => item.status !== "ready")) { this.o.notice(this.text("请等待附件上传完成，或移除上传失败的文件；草稿已保留。", "Wait for uploads or remove failed files; draft kept."), true); return null; }
      return {key:scope.key, ids:group.map(item => item.meta.id)};
    }
    async prepareForSend(current) {
      const scope = this.scope();
      const applies = () => current() && scope.key === this.scope().key;
      const group = this.group(scope).slice();
      const ready = item => (item.status === "ready" && item.meta?.id) || item.status === "local";
      if (!group.every(ready) || !applies()) return null;
      for (const item of group) {
        if (!applies()) return null;
        if (item.status === "local") {
          await this.upload(item);
          // The pasted text exists only in this draft. Keep it local (with the
          // error shown) so the next explicit send retries instead of losing it.
          if (item.status === "error" && item.file) { item.status = "local"; this.changed(); }
        }
        if (item.status !== "ready") {
          if (applies()) this.o.notice?.(this.text("消息未发送。已保留粘贴的草稿，请检查附件。", "Message was not sent. The pasted draft was kept; check the attachment."), true);
          return null;
        }
      }
      return applies() ? this.capture() : null;
    }
    allowSend(text, running = false) {
      if (!this.has()) return true;
      const message = running ? this.text("Steer 不发送附件。请选「排队到下一轮」；文字和附件已保留。", "Steer cannot send files. Choose Queue for next turn; text and files are kept.")
        : /^\/(?:compact(?:\s|$)|$)/i.test(text) ? this.text("请先移除附件再执行压缩命令；附件仍在草稿中。", "Remove attachments before compacting; files remain in the draft.") : "";
      if (message) { this.o.notice(message, true); return false; }
      if (this.group().every(item => (item.status === "ready" && item.meta?.id) || item.status === "local")) return true;
      this.capture(); // Explain why an unfinished upload prevents the explicit send.
      return false;
    }
    sent(snapshot) {
      if (!snapshot) return;
      const group = this.groups.get(snapshot.key) || [], sent = new Set(snapshot.ids);
      const rest = group.filter(item => !sent.has(item.meta?.id));
      if (rest.length) this.groups.set(snapshot.key, rest); else this.groups.delete(snapshot.key);
      this.changed();
    }
    refresh() {
      const group = this.group(), disabled = this.disabled();
      const signature = JSON.stringify([this.scope().key, disabled, !!this.o.running?.(), this.o.language(), group.map(item => [item.name, item.size, item.status, item.error, item.meta?.id])]);
      if (signature === this.signature) return; this.signature = signature;
      this.button.disabled = disabled; this.button.title = this.button.ariaLabel = this.text("添加文件（最多 4 个，每个 100 MB，发送时保存到工程里）", "Attach files (up to 4, 100 MB each; saved into the project when sent)");
      this.input.disabled = disabled; this.list.hidden = !group.length; this.hint.hidden = !group.length;
      this.hint.textContent = this.o.running?.() ? this.text("附件可随下一轮发送，不会加入当前任务。", "Files can be queued for the next turn, not added to the current task.") : this.text("发送时文件会保存到工程的 .botsteam-uploads/ 里（SSH 工程保存到远端），Bot 可以直接读取、解压或移动。图片（合计 ≤ 4 MB）和文本 / Office（≤ 128 KB）还会直接交给模型。草稿附件仅在本页保留。", "When sent, files are saved into the project's .botsteam-uploads/ folder (on the remote host for SSH projects) so the Bot can read, unpack or move them. Images (≤ 4 MB total) and text / Office files (≤ 128 KB) also go straight to the model. Draft files are kept in this page only.");
      this.list.replaceChildren();
      for (const item of group) {
        const card = node("div", "attachment-draft"), info = node("div", "attachment-info"), name = node("span", "attachment-name", item.name);
        card.setAttribute("role", "listitem");
        name.title = item.name; info.append(name);
        const labels = {local:this.text("仅本地草稿 · 发送时上传", "Local draft · uploads when sent"), uploading:this.text("上传中…", "Uploading…"), removing:this.text("移除中…", "Removing…"), ready:this.text("待发送", "Ready"), error:this.text("上传失败", "Upload failed")};
        const status = node("small", item.error ? "attachment-error" : "", `${size(item.size)} · ${item.error || labels[item.status]}`); info.append(status);
        if (item.meta?.kind === "image") {
          const button = node("button", "attachment-thumbnail"), image = node("img"); button.type = "button"; image.src = url(item.meta, item.scope.project_id); image.alt = item.name;
          button.setAttribute("aria-label", `${this.text("预览", "Preview")} ${item.name}`);
          button.onclick = () => preview(group.filter(entry => entry.meta && entry.scope.project_id === item.scope.project_id).map(entry => entry.meta), item.meta, item.scope.project_id, this.o.language() === "en", button); button.append(image); card.append(button);
        }
        const remove = node("button", "icon-btn", "×"); remove.type = "button"; remove.title = this.text("移除附件", "Remove attachment"); remove.setAttribute("aria-label", `${remove.title} ${item.name}`);
        remove.disabled = disabled || ["uploading", "removing"].includes(item.status); remove.onclick = () => this.remove(item);
        remove.addEventListener("keydown", event => {
          if (event.key !== "Escape" || item.status !== "local" || remove.disabled) return;
          event.preventDefault(); event.stopPropagation?.(); this.remove(item); document.getElementById("chat-input-text")?.focus?.();
        });
        card.append(info, remove); this.list.append(card);
      }
    }
  }
  window.BotsTeamAttachments = {Attachments, renderMessage};
})();
