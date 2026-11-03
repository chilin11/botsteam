'use strict';
// No reply cache, logging or renderer API: plaintext lives only for one request.
class CredentialBridge {
  constructor({ bridge, vault }) { this.bridge = bridge; this.vault = vault; this.running = false; }
  async start() {
    this.running = true;
    while (this.running) {
      let command, reply;
      try {
        const response = await this.bridge.request('/api/credential-host/poll');
        if (response.status === 204) continue;
        if (response.status !== 200) { await response.body?.cancel(); throw Error(); }
        command = await response.json();
        if (!command || !/^[a-f0-9]{48}$/.test(command.id)) throw Error();
        reply = { id: command.id, ok: false };
        try {
          if (command.action === 'get') reply.secret = this.vault.get(command.scope) || '';
          else if (command.action === 'set') this.vault.set(command.scope, command.secret);
          else if (command.action === 'forget') this.vault.forget(command.scope);
          else if (command.action === 'delete') this.vault.delete(command.scope);
          else throw Error();
          reply.ok = true;
        } catch { /* Report failure, never copy a crypto/OS error or secret. */ }
        command.secret = '';
        // Lost responses do not trigger retries of get/set/delete.
        const posted = await this.bridge.request('/api/credential-host/result', reply, 5000);
        await posted.body?.cancel();
      } catch { if (this.running) await new Promise(resolve => setTimeout(resolve, 500)); }
      finally { if (command) command.secret = ''; if (reply) reply.secret = ''; }
    }
  }
  stop() { this.running = false; }
}
module.exports = { CredentialBridge };
