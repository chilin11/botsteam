// Dedicated secret input: no chat, task events, localStorage or model answers.
(function () {
  'use strict';
  const el = (tag, text) => { const node = document.createElement(tag); if (text !== undefined) node.textContent = text; return node; };
  class Credentials {
    constructor({ api, language, notice }) {
      this.api = api; this.language = language; this.notice = notice;
      this.busy = false; this.loading = null; this.resolved = new Set();
    }
    text(zh, en) { return this.language() === 'en' ? en : zh; }
    refresh() {
      if (this.loading) return this.loading;
      this.loading = (async () => {
        try {
          const response = await this.api('/api/ssh/credentials/pending');
          if (!response.ok) return;
          const data = await response.json();
          if (!Array.isArray(data)) return;
          const prompts = data.filter(p => !this.resolved.has(p.id));
          if (this.current && !prompts.some(p => p.id === this.current.id)) this.close();
          if (!this.current && prompts.length) this.show(prompts[0]);
        } catch { /* Keep input stable during temporary network failures. */ }
      })().finally(() => { this.loading = null; });
      return this.loading;
    }
    close() {
      if (this.input) this.input.value = '';
      this.dialog?.remove(); this.dialog = this.input = this.current = null;
      this.busy = false; this.returnFocus?.focus?.();
    }
    show(prompt) {
      this.current = prompt; this.returnFocus = document.activeElement;
      const dialog = this.dialog = el('dialog'); dialog.className = 'ssh-dialog ssh-credential-dialog';
      dialog.setAttribute('aria-label', this.text('SSH sudo 密码', 'SSH sudo password'));
      const form = el('form'); form.className = 'ssh-dialog-body ssh-form';
      const heading = el('h2', this.text('需要 sudo 密码', 'Sudo password required')); heading.className = 'ssh-wide';
      const scope = prompt.scope || {};
      const identity = el('p', `${scope.user}@${scope.host}:${scope.port}`); identity.className = 'ssh-note ssh-wide';
      const command = el('pre', prompt.command); command.className = 'ssh-fingerprint ssh-wide';
      const note = el('p', this.text((prompt.rejected ? '已保存密码被拒绝。' : '') + '验证成功后自动安全保存；系统保险库不可用时仅当前 App 会话使用。不进入聊天或模型。取消会停止此次提权。', (prompt.rejected ? 'The saved password was rejected. ' : '') + 'Saved securely after verification; session-only if secure storage is unavailable. Never sent to chat or the model. Cancel stops this elevation.')); note.className = 'ssh-note ssh-wide';
      const label = el('label', this.text('sudo 密码', 'Sudo password')); label.className = 'ssh-field ssh-wide';
      const input = this.input = el('input'); input.type = 'password'; input.className = 'grok-input'; input.autocomplete = 'new-password'; input.required = true; input.maxLength = 1024; label.append(input);
      const error = this.error = el('p'); error.className = 'ssh-error ssh-wide'; error.setAttribute('role', 'alert');
      const actions = el('div'); actions.className = 'ssh-actions ssh-wide';
      const submit = el('button', this.text('继续', 'Continue')); submit.type = 'submit'; submit.className = 'ssh-primary';
      const cancel = el('button', this.text('取消', 'Cancel')); cancel.type = 'button'; cancel.className = 'text-btn';
      cancel.addEventListener('click', () => this.answer(true)); actions.append(submit, cancel);
      form.append(heading, identity, command, note, label, error, actions); dialog.append(form); document.body.append(dialog);
      form.addEventListener('submit', event => { event.preventDefault(); this.answer(false); });
      dialog.addEventListener('cancel', event => { event.preventDefault(); this.answer(true); });
      dialog.showModal(); input.focus();
    }
    async answer(cancel) {
      if (this.busy || !this.current || (!cancel && !this.input.value)) return;
      this.busy = true;
      const id = this.current.id, dialog = this.dialog;
      const controls = [...dialog.querySelectorAll('input, button')]; controls.forEach(c => c.disabled = true);
      const body = { secret: cancel ? '' : this.input.value, cancel }; this.input.value = '';
      try {
        const response = await this.api(`/api/ssh/credentials/requests/${encodeURIComponent(id)}`, { method: 'POST', body });
        if (!response.ok) throw Error();
        this.resolved.add(id);
        if (this.resolved.size > 128) this.resolved.delete(this.resolved.values().next().value);
        if (this.current?.id === id) this.close();
        window.BotsTeamNotifications?.sync()?.poll(); // the handled credential prompt leaves the inbox now
      } catch {
        if (this.current?.id === id) this.error.textContent = this.text('提交结果未确认。正在查询提示是否仍有效；不会自动重复提交。', 'Submission not confirmed. Checking whether the prompt is still active; no automatic resubmission.');
      } finally {
        body.secret = '';
        await this.refresh();
        if (this.current?.id === id) { this.busy = false; controls.forEach(c => c.disabled = false); }
      }
    }
  }
  window.BotsTeamCredentials = Credentials;
})();
