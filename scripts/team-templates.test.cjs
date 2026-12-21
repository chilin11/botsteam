'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
class Element {
  constructor(tag) { this.tag = tag; this.children = []; this.handlers = {}; this.disabled = false; this.checked = false; this.textContent = ''; }
  append(...children) { this.children.push(...children); }
  appendChild(child) { this.append(child); }
  replaceChildren(...children) { this.children = children; }
  addEventListener(name, callback) { this.handlers[name] = callback; }
  setAttribute(name, value) { this[name] = value; }
}
function moduleContext() {
  const pane = new Element('section');
  const context = { window: {}, TextEncoder, TextDecoder, document: { createElement: tag => new Element(tag), getElementById: () => pane } };
  vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/team-templates.js'), 'utf8'), context);
  return context.window.BotsTeamTemplates;
}
const clean = value => JSON.parse(JSON.stringify(value));
const role = (name = 'Portable') => ({ name, role: 'backend', task_level: 'mid', avatar: '🤖', instructions: '<script>not executable</script>\nFull instructions.', tool_capabilities: ['files', 'review'] });
const template = () => ({ format: 'botsteam.team', version: 1, roles: [role()] });
function fixture(api) {
  const module = moduleContext();
  let employees = [{ ...role('Leader'), id: 'bot_leader', role: 'leader' }, { ...role('Worker'), id: 'bot_worker' }];
  let reloads = 0;
  const roles = { saving: false, editingID: 'draft', baseline: 'keep-baseline', newDraft: true, text: (zh, en) => en, isLeader: e => e.id === 'bot_leader' || e.role === 'leader', setBusy(value) { this.saving = value; }, o: { api, employees: () => employees, async reloadEmployees() { reloads++; employees = [...employees]; } } };
  const instance = module.init(roles);
  instance.renderSelection();
  return { module, instance, roles, reloads: () => reloads };
}
function fileOf(raw) { return { size: Buffer.byteLength(raw), async arrayBuffer() { return new TextEncoder().encode(raw).buffer; } }; }

test('export uses only portable whitelist and explicitly demotes selected Leader', () => {
  const module = moduleContext();
  const input = { ...role(), id: 'bot_leader', role: 'leader', provider_id: 'private', model_id: 'private', key: 'secret', permissions: ['all'], memory: 'private', skills: ['private'] };
  const output = clean(module.exportTemplate([input]));
  assert.deepEqual(Object.keys(output.roles[0]).sort(), Object.keys(role()).sort());
  assert.equal(output.roles[0].role, 'architect');
  assert.doesNotMatch(JSON.stringify(output), /private|secret|permissions|model_id|provider_id/);
  assert.equal(input.role, 'leader');
  const f = fixture();
  assert.equal(f.instance.choices[0].input.checked, false);
  assert.equal(f.instance.choices[1].input.checked, true);
});

test('strict local validation rejects fields, types, limits, duplicate names and capabilities', () => {
  const { validate } = moduleContext();
  for (const mutate of [
    t => { t.version = '1'; }, t => { t.roles = []; }, t => { t.permissions = []; },
    t => { t.roles[0].id = 'bot_leader'; }, t => { t.roles[0].role = 'leader'; },
    t => { t.roles[0].instructions = null; }, t => { t.roles[0].instructions = 'a'.repeat(32769); },
    t => { t.roles[0].name = '中'.repeat(43); }, t => { t.roles[0].name = ' spaced'; },
    t => { t.roles[0].tool_capabilities = null; }, t => { t.roles[0].tool_capabilities = ['files', 'files']; },
    t => { t.roles[0].tool_capabilities = ['permissions']; }, t => { t.roles.push(role('portable')); },
    t => { t.roles = Array.from({ length: 33 }, (_, i) => role('Bot '+i)); }
  ]) { const value = template(); mutate(value); assert.throws(() => validate(value)); }
  const value = template(); value.roles[0].instructions = 'x'.repeat(32768); value.roles[0].tool_capabilities = [];
  assert.equal(validate(value), value);
});

test('preview sends original JSON, renders full text, never writes until approval', async () => {
  const calls = [];
  const f = fixture(async (url, init) => { calls.push({ url, init }); return { ok: true, status: 200, json: async () => ({ template: template(), defaults: { model_id: 'local', provider_id: 'local', thinking_level: 'high', auto_compact: true, compact_threshold: 75 } }) }; });
  const raw = JSON.stringify(template(), null, 2);
  f.instance.file.files = [fileOf(raw)];
  await f.instance.previewFile();
  assert.equal(calls.length, 1); assert.match(calls[0].url, /\/preview$/); assert.equal(calls[0].init.body, raw);
  const card = f.instance.preview.children[1];
  assert.equal(card.children[3].textContent, role().instructions);
  assert.equal(f.instance.confirm.disabled, true);
  await f.instance.importPending(); assert.equal(calls.length, 1);
  assert.equal(f.roles.editingID, 'draft'); assert.equal(f.roles.baseline, 'keep-baseline'); assert.equal(f.roles.newDraft, true);
});

test('unknown write response is sent once, blocks another import until explicit roster refresh', async () => {
  let calls = 0;
  const f = fixture(async () => { calls++; throw new Error('network disconnected'); });
  f.instance.pending = JSON.stringify(template()); f.instance.approval.checked = true;
  await f.instance.importPending();
  assert.equal(calls, 1); assert.equal(f.instance.blocked, true); assert.equal(f.instance.pending, null);
  assert.match(f.instance.status.textContent, /Refresh and verify/);
  await f.instance.importPending(); assert.equal(calls, 1);
  await f.instance.refreshRoster(); assert.equal(f.instance.blocked, false); assert.equal(f.reloads(), 1);
  assert.equal(f.roles.baseline, 'keep-baseline'); assert.equal(f.roles.editingID, 'draft');
});

test('success refreshes roster without discarding editor draft; conflicts require new preview', async () => {
  const f = fixture(async () => ({ ok: true, status: 201, json: async () => ({ created_ids: ['bot_new'] }) }));
  f.instance.pending = JSON.stringify(template()); f.instance.approval.checked = true;
  await f.instance.importPending();
  assert.equal(f.reloads(), 1); assert.equal(f.instance.pending, null); assert.equal(f.roles.newDraft, true); assert.equal(f.roles.baseline, 'keep-baseline');
  const conflict = fixture(async () => ({ ok: false, status: 409, json: async () => ({ error: 'name conflict' }) }));
  conflict.instance.pending = JSON.stringify(template()); conflict.instance.approval.checked = true;
  await conflict.instance.importPending();
  assert.equal(conflict.instance.blocked, false); assert.equal(conflict.instance.pending, null); assert.equal(conflict.reloads(), 0);
  assert.match(conflict.instance.status.textContent, /Batch not imported/);
});

test('saving lock and oversized files prevent requests; invalid success is uncertain', async () => {
  let calls = 0;
  const f = fixture(async () => { calls++; return { ok: true, status: 200, json: async () => ({}) }; });
  f.roles.saving = true; f.instance.pending = JSON.stringify(template()); f.instance.approval.checked = true;
  await f.instance.importPending(); assert.equal(calls, 0);
  f.roles.saving = false; f.instance.file.files = [{ size: 262145 }];
  await f.instance.previewFile(); assert.equal(calls, 0); assert.equal(f.instance.pending, null);
  f.instance.pending = JSON.stringify(template()); f.instance.approval.checked = true;
  await f.instance.importPending(); assert.equal(calls, 1); assert.equal(f.instance.blocked, true);
});

test('swallowed roster read failures never clear the uncertain-write lock', async () => {
  const f = fixture();
  f.instance.blocked = true;
  f.roles.o.reloadEmployees = async () => {};
  await f.instance.refreshRoster();
  assert.equal(f.instance.blocked, true);
  assert.match(f.instance.status.textContent, /refresh was not confirmed/);
});

test('optional Explorer template is portable, files-only and leaves model selection local', () => {
  const source = fs.readFileSync(path.join(__dirname, '../internal/store/team_templates.go'), 'utf8');
  const raw = source.match(/const ExplorerTemplate = `([^`]+)`/)[1];
  const value = moduleContext().validate(JSON.parse(raw));
  assert.equal(value.roles.length, 1);
  const explorer = value.roles[0];
  assert.equal(explorer.role, 'explorer');
  assert.deepEqual(explorer.tool_capabilities, ['files']);
  assert.match(explorer.instructions, /read_only=true.*Pi or controlled SSH MCP, never local ACP/);
  assert.doesNotMatch(raw, /model_id|provider_id|thinking_level/);
});
