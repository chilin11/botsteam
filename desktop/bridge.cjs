'use strict';
// Private main-process transport. The token never crosses a renderer boundary.
class HostBridge {
  #token;
  constructor({ baseURL, token, host }) {
    this.baseURL = baseURL;
    this.#token = token;
    this.host = host;
    this.running = false;
    this.completed = new Map();
    this.states = new Map();
    this.controllers = new Set();
  }
  async request(path, body, timeout = 22000) {
    const controller = new AbortController();
    this.controllers.add(controller);
    const timer = setTimeout(() => controller.abort(), timeout);
    try {
      return await fetch(this.baseURL + path, {
        method: body === undefined ? 'GET' : 'POST',
        headers: { Authorization: `Bearer ${this.#token}`, ...(body === undefined ? {} : { 'Content-Type': 'application/json' }) },
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: controller.signal, redirect: 'error',
      });
    } finally { clearTimeout(timer); this.controllers.delete(controller); }
  }
  state(state) {
    this.states.set(state.scope, state);
    if (this.stateTimer) return;
    this.stateTimer = setTimeout(() => {
      this.stateTimer = null;
      const pending = [...this.states.values()];
      this.states.clear();
      for (const value of pending) this.request('/api/browser-host/state', value, 3000).then(r => r.body?.cancel()).catch(() => {});
    }, 100);
  }
  async start() {
    this.running = true;
    while (this.running) {
      try {
        const response = await this.request('/api/browser-host/poll');
        if (response.status === 204) { await new Promise(r => setTimeout(r, 30)); continue; }
        if (response.status !== 200) { await response.body?.cancel(); throw new Error('Host poll not ready'); }
        const command = await response.json();
        if (!command || typeof command.id !== 'string' || !command.id || command.id.length > 256) throw new Error('Invalid host command id');
        let reply = this.completed.get(command.id);
        if (!reply) {
          try { reply = { id: command.id, result: await this.host.command(command) }; }
          catch (error) { reply = { id: command.id, error: String(error.message || 'Browser command failed').slice(0, 4096) }; }
          this.completed.set(command.id, reply);
          if (this.completed.size > 256) this.completed.delete(this.completed.keys().next().value);
        }
        // POST once only. A lost reply MUST NOT cause an automatic action replay.
        const posted = await this.request('/api/browser-host/result', reply, 5000);
        await posted.body?.cancel();
      } catch {
        if (this.running) await new Promise(r => setTimeout(r, 500));
      }
    }
  }
  stop() {
    this.running = false;
    clearTimeout(this.stateTimer);
    for (const controller of this.controllers) controller.abort();
  }
}
module.exports = { HostBridge };
