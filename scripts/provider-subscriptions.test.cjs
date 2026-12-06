const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');
const root = path.resolve(__dirname, '..');

class Element {
  constructor(tag = 'div') { this.tagName = tag; this.children = []; this.value = ''; this.style = {}; this.dataset = {}; this.attrs = {}; this.listeners = {}; this.disabled = false; this.hidden = false; const classes = new Set(); this.classes = classes; this.classList = { add: key => classes.add(key), remove: key => classes.delete(key), toggle: (key, on) => on ? classes.add(key) : classes.delete(key), contains: key => classes.has(key) }; }
  set className(value) { this.classes.clear(); String(value).split(/\s+/).filter(Boolean).forEach(key => this.classes.add(key)); }
  get className() { return [...this.classes].join(' '); }
  appendChild(child) { this.children.push(child); return child; }
  append(...children) { this.children.push(...children); }
  prepend(child) { this.children.unshift(child); }
  replaceChildren(...children) { this.children = children; this._text = ''; }
  set textContent(value) { this._text = value; this.children = []; }
  get textContent() { return (this._text || '') + this.children.map(child => child.textContent).join(''); }
  setAttribute(key, value) { this.attrs[key] = value; }
  addEventListener(key, callback) { const previous = this.listeners[key]; this.listeners[key] = previous ? (...args) => { previous(...args); return callback(...args); } : callback; }
  querySelectorAll() { return []; }
  click() { return this.listeners.click?.({ preventDefault() {} }); }
  all(predicate, out = []) { for (const child of this.children) { if (child instanceof Element) { if (predicate(child)) out.push(child); child.all(predicate, out); } } return out; }
  find(predicate) { return this.all(predicate)[0]; }
}

function fixture({ desktop = false, locks } = {}) {
  const elements = new Map(), requests = [], timers = new Map(), opened = [];
  let timerID = 0;
  const document = { documentElement: new Element(), createElement: tag => new Element(tag), getElementById(id) { if (!elements.has(id)) elements.set(id, new Element()); return elements.get(id); } };
  let handler = async () => ({ ok: true, json: async () => ({}) });
  const window = { navigator: { locks }, addEventListener() {}, open: url => opened.push(['window', url]) };
  if (desktop) window.webkit = { messageHandlers: { openWebExternal: { postMessage: async value => { opened.push(['desktop', value.url]); } } } };
  const context = { window, document, URL, localStorage: { getItem() {}, setItem() {} }, confirm: () => true, getComputedStyle: () => ({}), requestAnimationFrame: () => 0, cancelAnimationFrame() {}, setTimeout: fn => { timers.set(++timerID, fn); return timerID; }, clearTimeout: id => timers.delete(id) };
  vm.createContext(context);
  for (const file of ['theme.js', 'provider-presets.js', 'provider-wizard.js', 'provider-subscriptions.js', 'provider-workbuddy.js', 'settings.js']) vm.runInContext(fs.readFileSync(path.join(root, 'web', file), 'utf8'), context);
  const providersSeen = [];
  const controller = new window.BotsTeamSettings({ api: (url, options) => { requests.push({ url, options }); return handler(url, options); }, language: () => 'zh', onProviders: list => providersSeen.push(list), onLanguage() {} });
  controller.init();
  const flushTimers = async () => { const due = [...timers.values()]; timers.clear(); for (const fn of due) await fn(); };
  return { controller, document, requests, timers, flushTimers, opened, providersSeen, panel: () => document.getElementById('provider-subscription'), setHandler: value => { handler = value; } };
}

const settle = () => new Promise(resolve => setImmediate(resolve));
const plain = value => JSON.parse(JSON.stringify(value));
const reply = data => ({ ok: true, json: async () => data });
const subscriptions = (overrides = {}) => ({ supported: true, login: null, providers: ['openai-codex', 'anthropic', 'github-copilot', 'kimi-coding', 'xai'].map(id => ({ id, signedIn: false, conflict: false, models: [], ...overrides[id] })) });

test('the chooser lists subscription sign-ins first and blocks same-ID key providers', async () => {
  const f = fixture();
  f.setHandler(async url => reply(url === '/api/subscriptions' ? subscriptions({ anthropic: { conflict: true } }) : url === '/api/providers' ? [] : {}));
  await f.controller.load();
  f.controller.openChooser();
  const groups = f.document.getElementById('provider-chooser-groups');
  const first = groups.children[0];
  assert.match(first.textContent, /用订阅登录/);
  const tiles = first.all(el => el.dataset.subscription);
  assert.deepEqual(tiles.map(tile => tile.dataset.subscription), ['openai-codex', 'anthropic', 'github-copilot', 'kimi-coding', 'xai']);
  assert.equal(tiles[1].disabled, true, 'a same-ID API-key provider would receive the OAuth token');
  assert.match(tiles[1].textContent, /已有同名 API Key 服务商/);
  f.document.getElementById('prov-chooser-search').value = 'claude';
  f.controller.renderChooser();
  assert.deepEqual(groups.children[0].all(el => el.dataset.subscription).map(tile => tile.dataset.subscription), ['anthropic']);
});

test('unsupported platforms explain instead of offering a broken sign-in', async () => {
  const f = fixture();
  f.setHandler(async url => reply(url === '/api/subscriptions' ? { ...subscriptions(), supported: false } : url === '/api/providers' ? [] : {}));
  await f.controller.load();
  f.controller.openChooser();
  const group = f.document.getElementById('provider-chooser-groups').children[0];
  assert.match(group.textContent, /暂不支持订阅登录/);
  assert.ok(group.all(el => el.dataset.subscription).every(tile => tile.disabled));
});

test('sign-in relays the URL and prompt, then preselects recommended models for an explicit save', async () => {
  const f = fixture({ desktop: true });
  let info = subscriptions(), state = { id: 'login_1', provider: 'openai-codex', status: 'running', lines: [] }, saved = null, inputs = [];
  const catalog = [{ id: 'gpt-6-sol', name: 'GPT-6 Sol', contextWindow: 272000, reasoning: true }, { id: 'gpt-6-luna', name: 'GPT-6 Luna', contextWindow: 272000, reasoning: true }];
  f.setHandler(async (url, options) => {
    if (url === '/api/subscriptions') return reply(info);
    if (url === '/api/providers') return reply(saved ? [{ id: 'openai-codex', kind: 'subscription', models: saved }] : []);
    if (url === '/api/subscriptions/openai-codex/login') return reply(state);
    if (url === '/api/subscription-logins/login_1') return reply(state);
    if (url === '/api/subscription-logins/login_1/input') { inputs.push(options.body.text); return reply(state); }
    if (url === '/api/subscriptions/openai-codex/catalog') return reply({ models: catalog });
    if (url === '/api/models/metadata') return reply({ hints: { 'gpt-6-sol': { family: 'gpt-6', released: '2026-10-01', textOutput: true, toolCall: true } } });
    if (url === '/api/subscriptions/openai-codex/models') { saved = options.body.models; info = subscriptions({ 'openai-codex': { signedIn: true, models: saved } }); return reply({ ok: true }); }
    return reply({});
  });
  await f.controller.load();
  assert.equal(f.controller.openSubscription('openai-codex'), true);
  assert.equal(f.panel().hidden, false);
  assert.ok(f.document.getElementById('pane-providers').classList.contains('is-subscription'), 'the key form and its Save/Delete are hidden');
  const signIn = f.panel().find(el => el.tagName === 'button' && el.textContent === '登录');
  await signIn.click();
  assert.equal(f.requests.find(r => r.url === '/api/subscriptions/openai-codex/login').options.body.browser, true);
  state = { ...state, authUrl: 'https://auth.openai.com/oauth/authorize?state=x', prompt: 'Complete login in your browser, or paste the authorization code / redirect URL here: (http://localhost:1455/auth/callback):', lines: ['A browser window should open. Complete login to finish.'] };
  await f.flushTimers();
  await f.flushTimers();
  assert.deepEqual(f.opened, [['desktop', state.authUrl]], 'the desktop opens the sign-in page once');
  const link = f.panel().find(el => el.tagName === 'a');
  assert.equal(link.href, state.authUrl);
  assert.match(f.panel().textContent, /localhost 页面/);
  const input = f.panel().find(el => el.id === 'subscription-prompt-input');
  assert.equal(input.placeholder, 'http://localhost:1455/auth/callback');
  input.value = 'http://localhost:1455/auth/callback?code=abc&state=x';
  await f.panel().find(el => el.tagName === 'form').listeners.submit({ preventDefault() {} });
  assert.deepEqual(inputs, ['http://localhost:1455/auth/callback?code=abc&state=x']);
  await f.flushTimers();
  assert.equal(f.opened.length, 1, 'polling never reopens the page');
  state = { ...state, status: 'succeeded', prompt: '' };
  info = subscriptions({ 'openai-codex': { signedIn: true } });
  await f.flushTimers();
  assert.deepEqual([...f.controller.subscription.chosen], ['gpt-6-sol'], 'only hinted models are recommended');
  assert.equal(f.controller.dirty, true, 'recommendations still need an explicit save');
  assert.equal(saved, null);
  await f.panel().find(el => el.tagName === 'button' && el.textContent === '保存模型').click();
  assert.deepEqual(plain(saved.map(model => model.id)), ['gpt-6-sol']);
  assert.equal(f.controller.dirty, false);
  assert.equal(f.providersSeen.at(-1)[0].kind, 'subscription', 'Bot pickers receive the subscription provider');
  const card = f.document.getElementById('providers-cards-list').children[0];
  assert.match(card.textContent, /ChatGPT Plus\/Pro.*订阅登录 · 1 个模型/);
});

test('a provider card for a subscription opens its panel and sign-out keeps the key form closed', async () => {
  const f = fixture();
  let info = subscriptions({ xai: { signedIn: true, models: [{ id: 'grok-5' }] } }), loggedOut = false;
  f.setHandler(async (url, options) => {
    if (url === '/api/subscriptions') return reply(info);
    if (url === '/api/providers') return reply(loggedOut ? [] : [{ id: 'xai', kind: 'subscription', models: [{ id: 'grok-5' }] }]);
    if (url === '/api/subscriptions/xai/catalog') return reply({ models: [{ id: 'grok-5', contextWindow: 1000000 }, { id: 'grok-5-mini' }] });
    if (url === '/api/subscriptions/xai/logout') { loggedOut = true; info = subscriptions({ xai: { models: [{ id: 'grok-5' }] } }); return reply({ ok: true }); }
    return reply({});
  });
  await f.controller.load();
  const pane = f.document.getElementById('pane-providers');
  assert.ok(pane.classList.contains('is-list'), 'settings open on the provider list');
  assert.notEqual(f.panel().hidden, false);
  await f.document.getElementById('providers-cards-list').children[0].click();
  assert.equal(f.panel().hidden, false, 'clicking the subscription row opens its panel');
  assert.ok(pane.classList.contains('is-editing'));
  await settle();
  const boxes = f.panel().all(el => el.tagName === 'input' && el.type === 'checkbox');
  assert.deepEqual(boxes.map(box => box.checked), [true, false], 'saved selection is shown, nothing new auto-selected');
  assert.match(f.panel().textContent, /1M ctx/);
  await f.panel().find(el => el.tagName === 'button' && el.textContent === '退出登录').click();
  assert.ok(f.requests.some(r => r.url === '/api/subscriptions/xai/logout'));
  assert.match(f.panel().textContent, /未登录/);
  assert.equal(f.panel().find(el => el.tagName === 'button' && el.textContent === '保存模型'), undefined);
  f.controller.edit(null, true);
  assert.equal(f.panel().hidden, true);
  assert.equal(f.document.getElementById('pane-providers').classList.contains('is-subscription'), false);
});

test('device-code and Copilot Enterprise prompts get plain-language guidance', async () => {
  const f = fixture();
  f.setHandler(async url => reply(url === '/api/subscriptions' ? subscriptions() : url === '/api/providers' ? [] : {}));
  await f.controller.load();
  f.controller.openSubscription('github-copilot');
  f.controller.subscription.login = { id: 'l', provider: 'github-copilot', status: 'running', prompt: 'GitHub Enterprise URL/domain (blank for github.com) (company.ghe.com):', lines: [] };
  f.controller.renderSubscription();
  assert.match(f.panel().textContent, /个人 GitHub 账号直接留空提交/);
  f.controller.subscription.login = { id: 'l', provider: 'github-copilot', status: 'running', verificationUri: 'https://github.com/login/device', userCode: 'ABCD-1234', lines: ['Waiting for authentication...'] };
  f.controller.renderSubscription();
  assert.equal(f.panel().find(el => el.tagName === 'code').textContent, 'ABCD-1234');
  assert.equal(f.panel().find(el => el.tagName === 'a').href, 'https://github.com/login/device');
  f.controller.subscription.login = { id: 'l', provider: 'github-copilot', status: 'failed', error: 'Failed to log in to GitHub Copilot: expired', lines: [] };
  f.controller.renderSubscription();
  assert.match(f.panel().textContent, /登录失败.*expired/);
  assert.equal(f.panel().find(el => el.tagName === 'a'), undefined, 'no stale sign-in link after failure');
});

test('a late sign-in start for a panel the user left never stops the current panel polling', async () => {
  const f = fixture();
  let releaseA;
  const gateA = new Promise(resolve => { releaseA = resolve; });
  const polls = [];
  f.setHandler(async url => {
    if (url === '/api/subscriptions') return reply(subscriptions());
    if (url === '/api/providers') return reply([]);
    if (url === '/api/subscriptions/openai-codex/login') { await gateA; return reply({ id: 'login_a', provider: 'openai-codex', status: 'running', lines: [] }); }
    if (url === '/api/subscriptions/xai/login') return reply({ id: 'login_b', provider: 'xai', status: 'running', lines: [] });
    if (url.startsWith('/api/subscription-logins/')) { polls.push(url); return reply({ id: url.split('/').pop(), provider: 'xai', status: 'running', userCode: 'CODE', verificationUri: 'https://x.example/device', lines: [] }); }
    return reply({});
  });
  await f.controller.load();
  f.controller.openSubscription('openai-codex');
  const startA = f.controller.startSubscriptionLogin();
  f.controller.openSubscription('xai');
  await f.controller.startSubscriptionLogin();
  releaseA(); await startA; await settle();
  assert.equal(f.controller.subscription.id, 'xai');
  assert.equal(f.controller.subscription.login.id, 'login_b');
  assert.ok(f.timers.size > 0, 'B keeps a poll scheduled');
  await f.flushTimers();
  assert.deepEqual(plain(polls), ['/api/subscription-logins/login_b']);
  assert.equal(f.panel().find(el => el.tagName === 'code').textContent, 'CODE');
});

test('provider cards are clickable again after saving models', async () => {
  const f = fixture();
  const info = subscriptions({ xai: { signedIn: true, models: [{ id: 'grok-5' }] } });
  f.setHandler(async url => {
    if (url === '/api/subscriptions') return reply(info);
    if (url === '/api/providers') return reply([{ id: 'xai', kind: 'subscription', models: [{ id: 'grok-5' }] }, { id: 'gateway', api: 'openai-responses', baseUrl: 'https://g.example/v1', apiKey: '••', models: [] }]);
    if (url === '/api/subscriptions/xai/catalog') return reply({ models: [{ id: 'grok-5' }] });
    return reply({ ok: true });
  });
  await f.controller.load();
  f.controller.edit({ id: 'xai', kind: 'subscription' }, true);
  await settle();
  await f.controller.saveSubscriptionModels();
  const cards = f.document.getElementById('providers-cards-list').children;
  assert.equal(cards.length, 2);
  assert.ok([...cards].every(card => card.disabled === false), 'cards re-enabled once busy clears');
});

test('the provider list has one prominent add button, an empty state and a back button from the editor', async () => {
  const f = fixture();
  f.setHandler(async url => reply(url === '/api/subscriptions' ? subscriptions() : url === '/api/providers' ? [] : {}));
  await f.controller.load();
  const pane = f.document.getElementById('pane-providers'), list = f.document.getElementById('providers-cards-list');
  assert.ok(pane.classList.contains('is-list'));
  assert.equal(f.document.getElementById('provider-count').textContent, '');
  const add = list.find(el => el.tagName === 'button');
  assert.match(add.textContent, /添加服务商/);
  add.click();
  assert.ok(pane.classList.contains('is-editing') && pane.classList.contains('is-choosing'), 'adding opens the chooser in the editor view');
  assert.equal(f.document.getElementById('provider-editing-label').textContent, '添加服务商');
  f.document.getElementById('btn-prov-back').listeners.click();
  assert.ok(pane.classList.contains('is-list'));
  assert.equal(f.document.getElementById('provider-chooser').hidden, true);
  f.document.getElementById('btn-provider-new').listeners.click();
  f.document.getElementById('prov-chooser-search').listeners.keydown({ key: 'Escape', preventDefault() {} });
  assert.ok(pane.classList.contains('is-list'), 'Escape in the chooser returns to the list');
});

const wbState = patch => ({ accounts: [], active: '', rotate: false, pending: false, models: [], catalog: [], ...patch });
const findButton = (root, label) => root.find(el => el.tagName === 'button' && el.textContent === label);
const wbHandler = (f, providers, handler) => f.setHandler(async (url, options) => {
  const match = /^\/api\/workbuddy\/(cn|global)(?:\/(\w+))?$/.exec(url);
  if (!match) return reply(url === '/api/providers' ? providers() : {});
  assert.equal(options?.method || 'GET', match[2] ? 'POST' : 'GET');
  return reply(plain(await handler(match[1], match[2] || 'read', options?.body)));
});

test('WorkBuddy chooser signs in via an explicit external link and polls until completion without enabling models', async () => {
  const f = fixture({ desktop: true }), state = wbState(), auth = 'https://auth.example/authorize?state=test';
  let done = false;
  wbHandler(f, () => [], (region, action) => {
    assert.equal(region, 'cn');
    if (action === 'read') return state;
    if (action === 'login') { state.pending = true; return { url: auth }; }
    assert.equal(action, 'poll');
    if (done) Object.assign(state, { pending: false, accounts: [{ id: 'a', name: 'Alice' }], active: 'a', catalog: [{ id: 'm1' }] });
    return { done };
  });
  await f.controller.load();
  f.controller.openChooser();
  const groups = f.document.getElementById('provider-chooser-groups');
  f.document.getElementById('prov-chooser-search').value = 'workbuddy'; f.controller.renderChooser();
  const tiles = groups.all(el => el.tagName === 'button' && /WorkBuddy/.test(el.textContent));
  assert.equal(tiles.length, 2); tiles[0].click(); await settle();
  assert.ok(f.document.getElementById('pane-providers').classList.contains('is-subscription'));
  await findButton(f.panel(), '添加 WorkBuddy 账号').click();
  assert.equal(f.opened.length, 0, 'no popup outside a user gesture');
  const link = f.panel().find(el => el.tagName === 'a'); assert.equal(link.href, auth);
  link.click(); assert.deepEqual(f.opened, [['desktop', auth]]);
  await f.flushTimers(); assert.equal(f.panel().find(el => el.tagName === 'a'), link, 'a pending poll preserves keyboard focus');
  done = true; await f.flushTimers();
  assert.match(f.panel().textContent, /Alice当前账号/);
  assert.equal(f.panel().find(el => el.tagName === 'a'), undefined);
  assert.ok(findButton(f.panel(), '保存模型').disabled);
  assert.ok(!f.requests.some(r => r.url.endsWith('/models')));
});

test('WorkBuddy saved provider manages accounts, refreshes catalog and saves only explicit model edits', async () => {
  const f = fixture(), spec = { id: 'm1', name: 'One', contextWindow: 96000, maxTokens: 8192, reasoning: true };
  const keep = { id: 'legacy', name: 'Legacy' }, other = { id: 'added-elsewhere' };
  const state = wbState({ accounts: [{ id: 'a', name: 'Alice' }, { id: 'b', name: 'Bob' }], active: 'a', models: [keep] });
  const actions = [];
  wbHandler(f, () => [{ id: 'workbuddy-ai', kind: 'workbuddy', models: state.models }], (region, action, body) => {
    assert.equal(region, 'global');
    if (action === 'read') return state;
    actions.push([action, plain(body)]);
    if (action === 'select') state.active = body.id;
    if (action === 'rotation') state.rotate = body.enabled;
    if (action === 'remove') state.accounts = state.accounts.filter(a => a.id !== body.id);
    if (action === 'catalog') return { models: state.catalog = [spec] };
    if (action === 'models') state.models = body.models;
    return { ok: true };
  });
  f.controller.options.language = () => 'en'; await f.controller.load();
  const card = f.document.getElementById('providers-cards-list').children[0];
  assert.match(card.textContent, /WorkBuddy GlobalOAuth/); card.click(); await settle();
  assert.match(f.panel().textContent, /Active runs keep their original account/);
  await findButton(f.panel(), 'Switch to Bob').click();
  const rotation = f.panel().find(el => el.tagName === 'input'); rotation.checked = true; await rotation.listeners.change();
  await findButton(f.panel(), 'Remove Alice').click();
  await findButton(f.panel(), 'Refresh catalog').click();
  const boxes = f.panel().all(el => el.tagName === 'input'); assert.deepEqual(boxes.map(b => b.checked), [true, false, true]);
  assert.deepEqual(actions, [['select', { id: 'b' }], ['rotation', { enabled: true }], ['remove', { id: 'a' }], ['catalog', {}]]);
  boxes[1].checked = true; boxes[1].listeners.change();
  state.models.push(other); // another pane saves after this one was opened
  await findButton(f.panel(), 'Save models').click(); await settle();
  assert.deepEqual(actions.at(-1), ['models', { models: [keep, other, spec] }]);
  assert.deepEqual(plain(f.providersSeen.at(-1)[0].models), [keep, other, spec]); assert.equal(f.controller.dirty, false);
});

test('WorkBuddy late login never touches another region, and reopened orphaned sign-in can be cancelled', async () => {
  const f = fixture(), cn = wbState(), global = wbState({ pending: true }), polls = [];
  let release; const gate = new Promise(resolve => { release = resolve; });
  wbHandler(f, () => [], async (region, action) => {
    const state = region === 'cn' ? cn : global;
    if (action === 'read') return state;
    if (action === 'login') { await gate; state.pending = true; return { url: 'https://auth.example/cn' }; }
    if (action === 'poll') { polls.push(region); return { done: false }; }
    assert.equal(action, 'cancel'); state.pending = false; return { ok: true };
  });
  await f.controller.load(); f.controller.openWorkBuddy('workbuddy-cn'); await settle();
  const start = findButton(f.panel(), '添加 WorkBuddy 账号').click(); await settle();
  f.controller.openWorkBuddy('workbuddy-ai'); await settle(); release(); await start;
  await f.flushTimers(); assert.deepEqual(polls, ['global']);
  assert.equal(f.panel().find(el => el.tagName === 'a'), undefined); assert.match(f.panel().textContent, /国际版/);
  f.controller.openWorkBuddy('workbuddy-cn'); await settle(); assert.match(f.panel().textContent, /之前的登录/);
  await findButton(f.panel(), '取消登录').click(); assert.ok(findButton(f.panel(), '添加 WorkBuddy 账号'));
  await f.flushTimers(); assert.deepEqual(polls, ['global']); assert.equal(cn.pending, false);
});

test('WorkBuddy does not send a stale models POST if the panel changes during the pre-save read', async () => {
  const f = fixture(), state = wbState({ accounts: [{ id: 'a', name: 'Alice' }], active: 'a', catalog: [{ id: 'cn-model' }] });
  let release, wait = false; const gate = new Promise(resolve => { release = resolve; });
  wbHandler(f, () => [], async (region, action) => {
    assert.equal(action, 'read'); if (region === 'global') return wbState();
    if (wait) await gate; return state;
  });
  await f.controller.load(); f.controller.openWorkBuddy('workbuddy-cn'); await settle();
  const model = f.panel().all(el => el.tagName === 'input').at(-1); model.checked = true; model.listeners.change();
  wait = true; const save = findButton(f.panel(), '保存模型').click(); await settle();
  f.controller.openWorkBuddy('workbuddy-ai'); await settle(); release(); await save;
  assert.match(f.panel().textContent, /国际版/); assert.equal(f.controller.dirty, false);
  assert.ok(!f.requests.some(r => r.url.endsWith('/models')));
});

test('simultaneous saves by same-origin WorkBuddy panes merge distinct model edits', async () => {
  let queued = Promise.resolve(); const keys = [];
  const locks = { request(key, fn) { keys.push(key); return queued = queued.then(fn); } };
  const panes = [fixture({ locks }), fixture({ locks })], state = wbState({ accounts: [{ id: 'a', name: 'Alice' }], active: 'a', catalog: [{ id: 'x' }, { id: 'y' }] });
  for (const [i, f] of panes.entries()) {
    wbHandler(f, () => [], async (region, action, body) => {
      if (action === 'read') return state;
      assert.equal(action, 'models'); await settle(); state.models = body.models; return { ok: true };
    });
    await f.controller.load(); f.controller.openWorkBuddy('workbuddy-ai'); await settle();
    const model = f.panel().all(el => el.tagName === 'input')[1 + i]; model.checked = true; model.listeners.change();
  }
  await Promise.all(panes.map(f => findButton(f.panel(), '保存模型').click()));
  assert.deepEqual(keys, ['/api/workbuddy/global', '/api/workbuddy/global']);
  assert.deepEqual(plain(state.models), [{ id: 'x' }, { id: 'y' }]);
});
