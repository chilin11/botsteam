const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');

const root = path.resolve(__dirname, '..');

function makeNode(tag) {
  const el = {
    tagName: String(tag).toLowerCase(),
    className: '',
    type: '',
    hidden: false,
    disabled: false,
    title: '',
    isConnected: true,
    dataset: {},
    attrs: {},
    children: [],
    listeners: {},
    setAttribute(k, v) { this.attrs[k] = String(v); },
    getAttribute(k) { return this.attrs[k]; },
    append(...nodes) { this.children.push(...nodes); },
    appendChild(child) { this.children.push(child); return child; },
    addEventListener(type, fn) { this.listeners[type] = fn; },
    focus() { el._focused = true; },
  };
  return el;
}

function loadBotFast() {
  const ctx = {
    window: {},
    document: {
      activeElement: null,
      body: { tagName: 'body' },
      createElement: tag => makeNode(tag),
      createElementNS: (_ns, tag) => makeNode(tag),
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'web/bot-fast.js'), 'utf8'), ctx, { filename: 'web/bot-fast.js' });
  return ctx.window.BotsTeamBotFast;
}

test('only GPT chat models on OpenAI Responses or Codex subscription are eligible for Fast mode', () => {
  const BotFast = loadBotFast();
  assert.equal(BotFast.isGPTFastModel('gpt-6.2-astra'), true);
  assert.equal(BotFast.isGPTFastModel('openai/gpt-5.4'), true);
  assert.equal(BotFast.isGPTFastModel('GPT-5.3-codex'), true);
  assert.equal(BotFast.isGPTFastModel('claude-opus-5-5'), false);
  assert.equal(BotFast.isGPTFastModel('gemini-4-neon-xhigh'), false);
  assert.equal(BotFast.isGPTFastModel('gpt-image-2.5'), false);
  assert.equal(BotFast.isGPTFastModel(''), false);

  const providers = [
    { id: 'cpa', api: 'openai-responses', models: [{ id: 'gpt-6.2-astra' }, { id: 'gemini-4-neon-xhigh' }, { id: 'gpt-chat', api: 'openai-completions' }] },
    { id: 'chat', api: 'openai-completions', models: [{ id: 'gpt-6.2-sol' }] },
    { id: 'claude', api: 'anthropic-messages', models: [{ id: 'claude-opus-5-5' }] },
    { id: 'openai-codex', kind: 'subscription', models: [{ id: 'gpt-5.4' }] },
  ];

  assert.equal(BotFast.capability({ provider_id: 'cpa', model_id: 'gpt-6.2-astra' }, providers).supported, true);
  assert.equal(BotFast.capability({ provider_id: 'openai-codex', model_id: 'gpt-5.4' }, providers).supported, true);
  assert.equal(BotFast.capability({ provider_id: 'cpa', model_id: 'gemini-4-neon-xhigh' }, providers).supported, false);
  assert.equal(BotFast.capability({ provider_id: 'cpa', model_id: 'gpt-chat' }, providers).supported, false);
  assert.equal(BotFast.capability({ provider_id: 'chat', model_id: 'gpt-6.2-sol' }, providers).supported, false);
  assert.equal(BotFast.capability({ provider_id: 'claude', model_id: 'claude-opus-5-5' }, providers).supported, false);
  // Before providers finish loading, server-provided fast_mode_supported is honored for GPT models only.
  assert.equal(BotFast.capability({ provider_id: 'cpa', model_id: 'gpt-6.2-astra', fast_mode_supported: true }, []).supported, true);
  assert.equal(BotFast.capability({ provider_id: 'cpa', model_id: 'gemini-4-neon-xhigh', fast_mode_supported: true }, []).supported, false);
});

test('sidebar toggle appears only beside GPT bots, lights up only after confirmed save, and handles failures cleanly', async () => {
  const BotFast = loadBotFast();
  let employees = [
    { id: 'bot_leader', name: 'Coordinator', provider_id: 'cpa', model_id: 'gemini-4-neon-xhigh', fast_mode: false },
    { id: 'bot_arch', name: 'Architect', provider_id: 'cpa', model_id: 'gpt-6.2-astra', fast_mode: false },
    { id: 'bot_chat', name: 'ChatGPT', provider_id: 'chat', model_id: 'gpt-6.2-sol', fast_mode: false },
    { id: 'bot_fe', name: 'Frontend', provider_id: 'claude', model_id: 'claude-opus-5-5', fast_mode: false },
  ];
  const providers = [
    { id: 'cpa', api: 'openai-responses', models: [{ id: 'gpt-6.2-astra' }, { id: 'gemini-4-neon-xhigh' }] },
    { id: 'chat', api: 'openai-completions', models: [{ id: 'gpt-6.2-sol' }] },
    { id: 'claude', api: 'anthropic-messages', models: [{ id: 'claude-opus-5-5' }] },
  ];
  const calls = [], notices = [];
  let responder;
  const manager = new BotFast({
    api: (url, opts) => {
      calls.push({ url, opts });
      return responder(url, opts);
    },
    employees: () => employees,
    providers: () => providers,
    language: () => 'zh',
    name: e => e.name,
    notice: (msg, isErr) => notices.push({ msg, isErr }),
    onSaved: saved => {
      employees = employees.map(e => e.id === saved.id ? { ...e, fast_mode: !!saved.fast_mode, fast_mode_supported: !!saved.fast_mode_supported } : e);
    },
  });

  // Non-GPT bots are never wrapped with a lightning button.
  const leaderItem = makeNode('button');
  assert.equal(manager.wrap(leaderItem, employees[0]), leaderItem);
  const feItem = makeNode('button');
  assert.equal(manager.wrap(feItem, employees[3]), feItem);

  // GPT on openai-completions gets a disabled, unlit toggle; clicking does nothing.
  const chatRow = manager.wrap(makeNode('button'), employees[2]);
  assert.equal(chatRow.className, 'sidebar-bot-row');
  const chatBtn = chatRow.children[1];
  assert.equal(chatBtn.className, 'bot-fast-toggle');
  assert.equal(chatBtn.disabled, true);
  assert.equal(chatBtn.dataset.available, 'false');
  assert.equal(chatBtn.dataset.state, 'off');
  await chatBtn.listeners.click({ preventDefault() {}, stopPropagation() {} });
  assert.equal(calls.length, 0);

  // GPT on openai-responses gets an enabled toggle, starts off, stays off until server confirms.
  const archItem = makeNode('button');
  const archRow = manager.wrap(archItem, employees[1]);
  assert.equal(archRow.children[0], archItem);
  const archBtn = archRow.children[1];
  assert.equal(archBtn.disabled, false);
  assert.equal(archBtn.dataset.available, 'true');
  assert.equal(archBtn.dataset.state, 'off');
  assert.equal(archBtn.getAttribute('aria-pressed'), 'false');

  let resolveSave;
  responder = () => new Promise(resolve => { resolveSave = resolve; });
  const pendingClick = archBtn.listeners.click({ preventDefault() {}, stopPropagation() {} });
  // Duplicate click while in flight is ignored (single-flight).
  await archBtn.listeners.click({ preventDefault() {}, stopPropagation() {} });
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/api/employees/bot_arch');
  assert.deepEqual(JSON.parse(JSON.stringify(calls[0].opts)), { method: 'POST', body: { fast_mode: true } });
  // No optimistic lighting before confirmation.
  assert.equal(archBtn.dataset.state, 'off');
  assert.equal(archBtn.dataset.saving, 'true');
  assert.equal(archBtn.disabled, true);

  resolveSave({ ok: true, json: async () => ({ id: 'bot_arch', fast_mode: true, fast_mode_supported: true }) });
  await pendingClick;
  assert.equal(archBtn.dataset.state, 'on');
  assert.equal(archBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(archBtn.dataset.saving, 'false');
  assert.equal(archBtn.disabled, false);
  assert.equal(notices.length, 0, 'no noisy success toast');

  // Failed turn-off keeps lit state, clears busy, and reports error.
  responder = async () => ({ ok: false, status: 500, json: async () => ({ error: 'disk busy' }) });
  await archBtn.listeners.click({ preventDefault() {}, stopPropagation() {} });
  assert.equal(archBtn.dataset.state, 'on');
  assert.equal(archBtn.disabled, false);
  assert.equal(notices.length, 1);
  assert.equal(notices[0].isErr, true);
  assert.match(notices[0].msg, /disk busy/);

  // Retry turn-off succeeds and turns unlit.
  responder = async () => ({ ok: true, json: async () => ({ id: 'bot_arch', fast_mode: false, fast_mode_supported: true }) });
  await archBtn.listeners.click({ preventDefault() {}, stopPropagation() {} });
  assert.equal(archBtn.dataset.state, 'off');
  assert.equal(archBtn.getAttribute('aria-pressed'), 'false');
});

test('bot-fast.css lights up only on confirmed active state and keeps off-state hover neutral', () => {
  const css = fs.readFileSync(path.join(root, 'web/bot-fast.css'), 'utf8');
  assert.match(css, /\.bot-fast-toggle\[data-state="on"\]\[data-available="true"\]\s+svg\s*\{\s*fill:\s*currentColor/);
  const hoverRule = css.match(/\.bot-fast-toggle:hover:not\(:disabled\)\s*\{[^}]*\}/)?.[0] || '';
  assert.ok(hoverRule);
  assert.doesNotMatch(hoverRule, /amber|#f5b|#d97/i, 'off-state hover must stay neutral');
});
