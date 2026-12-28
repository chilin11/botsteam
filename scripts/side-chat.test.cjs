'use strict';
// Read-only side chat: the request/stream/reconcile protocol on a small DOM, plus the real
// workbench tab and stylesheets in Chromium. No backend, network or user data.
const fs = require('node:fs'), path = require('node:path');
const root = path.resolve(__dirname, '..'), web = file => fs.readFileSync(path.join(root, 'web', file), 'utf8');

if (process.versions.electron) {
  const { app, BrowserWindow } = require('electron'), assert = require('node:assert/strict');
  app.setPath('userData', process.env.BOTSTEAM_SIDE_TEST_HOME);
  const drawer = web('index.html').match(/<aside class="files-drawer"[\s\S]*?<\/aside>/)[0];
  const sheets = ['style.css', 'long-conversation.css', 'message-selection.css', 'side-chat.css'].map(web).join('\n');
  const html = `<!doctype html><html data-theme="dark"><head><style>${sheets}</style></head><body class="grok-app"><div class="app-viewport"><main class="chat-workspace"><div class="chat-body"><div class="chat-column"><div class="chat-scroll-container" id="chat-timeline"></div><div class="dispatcher-island-wrapper"><div class="dispatcher-island"><textarea class="grok-textarea composer-input" id="chat-input-text"></textarea><button id="btn-context-files"></button></div></div></div></div></main><button id="workbench-backdrop" hidden></button>${drawer}</div></body></html>`;
  app.whenReady().then(async () => {
    const win = new BrowserWindow({ width: 1280, height: 760, show: false, webPreferences: { backgroundThrottling: false } });
    const file = path.join(process.env.BOTSTEAM_SIDE_TEST_HOME, 'page.html'); fs.writeFileSync(file, html); await win.loadFile(file); // a file page: layout.js needs localStorage
    const wait = ms => new Promise(resolve => setTimeout(resolve, ms)), js = code => win.webContents.executeJavaScript(code).catch(error => { throw new Error(`${code.slice(0, 300)}\n${error.message}`); });
    for (const name of ['dom.js', 'vendor/marked.umd.js', 'markdown-dom.js', 'file-actions.js', 'chat-state.js', 'remote.js', 'chat-scroll.js', 'layout.js', 'workbench.js', 'message-selection.js', 'side-chat.js']) await js(web(name) + ';0');
    await js(`(() => {
      window.posts = []; window.cancels = []; window.picks = 0; window.lang = 'zh'; window.key = 'p:project:c1'; window.reads = 0;
      const enc = new TextEncoder(), json = data => new Response(JSON.stringify(data), {headers:{'Content-Type':'application/json'}});
      const api = async (url, o = {}) => {
        if (url.startsWith('/api/side-chat/status')) { reads++; return json({available:true, busy:false, files:true, request:null}); }
        if (url === '/api/side-chat/cancel') { cancels.push(o.body.request_id); window.emit('stopped', {usage:{known:false}}); window.stream.close(); return json({accepted:true}); }
        posts.push(o.body); return new Response(new ReadableStream({start(c) { window.stream = c; window.emit = (event, data) => c.enqueue(enc.encode('event: ' + event + '\\ndata: ' + JSON.stringify(data) + '\\n\\n')); }}));
      };
      const layout = window.layout = new BotsTeamLayout(); layout.init();
      const project = {id:'p', root_path:'/work'};
      window.bench = new BotsTeamWorkbench({api, project:()=>project, language:()=>lang, refreshFiles(){}, openFile(){}, notice(){}, layout, activity:()=>null});
      bench.init(); bench.nativeBrowser = {cancelPick(){ picks++; }}; 
      window.side = BotsTeamSideChat.create({api, language:()=>lang, notice(){}, workbench:()=>bench, input:()=>document.getElementById('chat-input-text'), markdown:()=>bench.messageOptions(),
        scope:()=>({key, project_id:'p', channel:'project', conversation_id:key.split(':')[2], assigned_employee_id:'lead', mode:'leader', name:'协调'})});
      window.q = s => document.querySelector(s);
      window.tabs = () => [...document.querySelectorAll('.workbench-tabs button')].map(b => b.id.slice(14) + (b.getAttribute('aria-selected') === 'true' ? '*' : ''));
      window.overflow = () => { const d = q('#files-drawer'), box = d.getBoundingClientRect(); return [...d.querySelectorAll('.side-chat, .side-chat *')].filter(e => { const r = e.getBoundingClientRect(); return r.width && !e.closest('pre, .sr-only') && (r.right > box.right + 1 || r.left < box.left - 1); }).map(e => e.className).concat(document.documentElement.scrollWidth > innerWidth ? 'page' : []); };
    })()`);
    const key = async (keyCode, modifiers = []) => { for (const type of ['keyDown', 'char', 'keyUp']) if (type !== 'char' || keyCode === 'Enter') win.webContents.sendInputEvent({ type, keyCode, modifiers }); await wait(60); };
    const type = async text => { await win.webContents.insertText(text); await wait(30); };

    // The tab appears only with a side chat; opening it leaves the browser through select().
    assert.deepEqual(await js('tabs()'), ['preview*', 'files', 'member']); const saved = await js(`localStorage.getItem('botsteam_workbench_layout')`);
    await js(`q('#chat-input-text').value = '这轮在改什么？'; side.openFromComposer()`); await wait(80);
    assert.deepEqual(await js('tabs()'), ['preview', 'files', 'member', 'side*']); assert.equal(await js('picks'), 1, 'an element pick is cancelled');
    assert.deepEqual(await js(`[q('#chat-input-text').value, q('.side-chat-input').value, document.activeElement === q('.side-chat-input'), q('#workbench-pane-preview').hidden, layout.tab, q('#files-drawer').classList.contains('open')]`), ['', '这轮在改什么？', true, true, 'preview', true]);
    assert.equal(JSON.parse(await js(`localStorage.getItem('botsteam_workbench_layout')`)).tab, JSON.parse(saved)?.tab ?? 'preview', 'never saved as the last tab');
    assert.equal(await js(`q('.side-chat-basis').textContent`), '依据提问时的对话');

    // Shift+Enter is a new line, Enter asks; the stream renders as Markdown and the reader can stop.
    await key('Enter', ['shift']); await type('补充'); assert.equal(await js('posts.length'), 0); await key('Enter');
    assert.equal(await js('posts.length'), 1); assert.match(await js('posts[0].question'), /这轮在改什么？\n+补充/); assert.equal(await js(`q('.side-chat-state').textContent`), '正在查看对话…');
    await js(`emit('meta', {as_of:'2026-12-25T06:32:00Z', running:true, omitted_turns:2, files:false}); emit('delta', {text:'正在改 **登录**。\\n\\n\`\`\`js\\n' + 'x'.repeat(300) + '\\n\`\`\`\\n' + '很长的连续内容'.repeat(60) + 'https://example.com/' + 'a'.repeat(200)})`); await wait(150);
    assert.match(await js(`q('.side-chat-basis').textContent`), /^依据截至 \d\d:32 的对话 · 当前轮仍在进行 · 较早 2 轮未带入$/); assert.equal(await js(`q('.side-chat-note').hidden`), false);
    assert.equal(await js(`q('.side-chat-answer strong').textContent`), '登录'); assert.deepEqual(await js('overflow()'), []);
    if (process.env.BOTSTEAM_SIDE_SHOT) for (const theme of ['dark', 'light']) { await js(`document.documentElement.dataset.theme='${theme}'`); await wait(200); fs.writeFileSync(`${process.env.BOTSTEAM_SIDE_SHOT}-${theme}.png`, (await win.webContents.capturePage()).toPNG()); }

    // Other tabs, a collapsed workbench and another chat never interrupt the answer.
    await js(`q('#workbench-tab-files').click()`); assert.deepEqual(await js('tabs()'), ['preview', 'files*', 'member', 'side']);
    await js(`q('#workbench-tab-side').click(); layout.setOpen(false); key = 'p:project:c2'; side.sync(); emit('delta', {text:'后台继续'})`); await wait(120);
    assert.deepEqual(await js('tabs()'), ['preview', 'files*', 'member'], 'hidden, back to the previous tab'); assert.equal(await js(`q('.side-chat')`), null);
    await js(`key = 'p:project:c1'; side.sync(); layout.setOpen(true)`); await wait(60);
    assert.deepEqual(await js('tabs()'), ['preview', 'files', 'member', 'side*']); assert.match(await js(`q('.side-chat-answer').textContent`), /后台继续/); assert.equal(await js('cancels.length'), 0);

    // 390px: ask, stop, quote and close without horizontal scrolling, in both languages.
    win.setContentSize(390, 700); for (let n = 0; n < 100 && await js('innerWidth') !== 390; n++) await wait(10); await wait(80);
    for (const lang of ['en', 'zh']) { await js(`lang = '${lang}'; bench.localize(); side.localize()`); assert.deepEqual(await js('overflow()'), [], lang); }
    const click = async selector => { const at = await js(`(() => { const r = q(${JSON.stringify(selector)}).getBoundingClientRect(); return {x:Math.round(r.x + r.width / 2), y:Math.round(r.y + r.height / 2)}; })()`); for (const type of ['mouseDown', 'mouseUp']) win.webContents.sendInputEvent({ type, ...at, button: 'left', clickCount: 1 }); await wait(120); };
    await click('.side-chat-row .grok-btn-subtle'); assert.equal(await js('cancels.length'), 1);
    assert.equal(await js(`q('.side-chat-state').textContent`), '已停止 · 回答不完整'); assert.match(await js(`q('.side-chat-answer').textContent`), /后台继续/); assert.deepEqual(await js('overflow()'), []);
    // A passage of the answer is a quotable source of its own.
    assert.deepEqual(await js(`(() => { const s = BotsTeamMessageSelection.init({scope:()=>key}), r = document.createRange(); r.selectNodeContents(q('.side-chat-answer strong')); getSelection().removeAllRanges(); getSelection().addRange(r); const c = s.capture(); getSelection().removeAllRanges(); return [c.kind, c.text, c.name, c.turn]; })()`), ['side', '登录', '协调', 0]);
    await js(`q('.side-chat-log').scrollTop = 1e6`); await click('.side-chat-actions .text-btn:nth-of-type(2)');
    assert.match(await js(`q('#chat-input-text').value`), /^> 旁问 · 协调：\n> 正在改/); assert.deepEqual(await js(`[document.activeElement.id, q('#files-drawer').classList.contains('open')]`), ['chat-input-text', false], 'the composer is uncovered and focused');
    await js(`q('#chat-input-text').value = ''; side.open({text:'没问完'})`); await wait(80); await click('.side-chat-close');
    assert.deepEqual(await js(`[tabs().join(), q('.side-chat'), q('#chat-input-text').value, layout.tab, posts.length]`), ['preview,files*,member', null, '没问完', 'files', 1]);
    win.close(); app.quit();
  }).catch(error => { console.error(error); app.exit(1); });
} else {
  const vm = require('node:vm'), assert = require('node:assert/strict'), os = require('node:os'), { test } = require('node:test'), { spawnSync } = require('node:child_process');
  class El {
    constructor(tag) { this.tagName = tag; this.children = []; this.dataset = {}; this.attributes = {}; this.listeners = {}; this.style = {}; this._text = ''; this.hidden = false; this.value = ''; this.scrollTop = 0; this.scrollHeight = 0; this.clientHeight = 0; this.events = []; }
    get textContent() { return this._text + this.children.map(child => child.textContent).join(''); }
    set textContent(value) { this.children = []; this._text = String(value); }
    append(...kids) { for (const kid of kids) { kid.parent = this; this.children.push(kid); } }
    replaceChildren(...kids) { this.children = []; this._text = ''; this.append(...kids); }
    setAttribute(key, value) { this.attributes[key] = value; }
    addEventListener(key, fn) { this.listeners[key] = fn; }
    dispatchEvent(event) { this.events.push(event.type); this.listeners[event.type]?.(event); }
    contains(node) { for (; node; node = node.parent) if (node === this) return true; return false; }
    focus() { document.activeElement = this; }
    click() { if (!this.disabled && !this.hidden) this.listeners.click?.({}); }
  }
  const document = { createElement: tag => new El(tag), activeElement: null };
  const json = (data, status = 200) => ({ ok: status < 400, status, json: async () => data });
  const flush = async (n = 12) => { for (let i = 0; i < n; i++) await new Promise(resolve => setImmediate(resolve)); };
  function fixture(extra = {}) {
    const timers = new Set(), page = {}, requests = [], notices = [], f = { requests, notices, language: 'zh', chat: 'c1', blockedReason: '', state: () => json({ available: true, busy: false, files: true, request: null }), cancel: () => json({ accepted: true }) };
    const context = { window: { addEventListener: (name, fn) => { page[name] = fn; } }, document, TextEncoder, TextDecoder, URLSearchParams, AbortController, Event, console, navigator: { clipboard: { writeText: async text => { f.copied = text; } } }, crypto: globalThis.crypto,
      setTimeout: (fn, ms) => { const timer = { fn, ms }; timers.add(timer); return timer; }, clearTimeout: timer => timers.delete(timer) };
    vm.createContext(context); for (const file of ['dom.js', 'message-selection.js', 'side-chat.js']) vm.runInContext(web(file), context);
    // Fires the pending timers of one delay (paints are 50 ms).
    f.tick = async (...delays) => { for (const ms of delays) { for (const timer of [...timers]) if (timer.ms === ms) { timers.delete(timer); timer.fn(); } await flush(); } };
    f.pagehide = () => page.pagehide(); f.drop = timer => timers.delete(timer);
    f.api = (url, options = {}) => {
      const request = { url, ...options }; requests.push(request);
      if (url.startsWith('/api/side-chat/status')) return Promise.resolve().then(() => f.state(new URLSearchParams(url.split('?')[1])));
      if (url === '/api/side-chat/cancel') return Promise.resolve().then(() => f.cancel(options.body));
      if (f.post) return Promise.resolve().then(() => f.post(request));
      let controller; const body = new ReadableStream({ start(c) { controller = c; } }), encoder = new TextEncoder();
      options.signal.addEventListener('abort', () => { request.aborted = true; try { controller.error(new Error('aborted')); } catch { /* closed */ } });
      const raw = f.raw = async text => { controller.enqueue(encoder.encode(text)); await flush(); };
      f.emit = (event, data) => raw(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`); f.end = async () => { controller.close(); await flush(); };
      return Promise.resolve({ ok: true, status: 200, body });
    };
    f.input = new El('textarea'); f.bench = { pane: null, calls: [], open() { this.calls.push('open'); }, select(tab) { this.calls.push(tab); }, setSidePane(content, selected) { const had = this.selected; this.pane = content; this.selected = !!content && selected; return !!had; } };
    f.side = context.window.BotsTeamSideChat.create({ api: f.api, language: () => f.language, notice: text => notices.push(text), workbench: () => f.bench, input: () => f.input, blocked: () => f.blockedReason,
      scope: () => ({ key: `p:project:${f.chat}`, project_id: 'p', channel: 'project', conversation_id: f.chat, assigned_employee_id: 'lead', mode: 'leader', name: '协调', ...extra }) });
    Object.assign(f, { posts: () => requests.filter(r => r.url === '/api/side-chat'), cancels: () => requests.filter(r => r.url.endsWith('/cancel')), reads: () => requests.filter(r => r.url.includes('/status')),
      session: () => f.side.sessions.get(`p:project:${f.chat}`), last: () => f.session().pairs.at(-1), stateText: () => f.last().view.state.textContent,
      start: async question => { f.side.open(); await flush(); await f.ask(question); }, ask: async question => { const s = f.session(); s.input.value = question; s.input.listeners.input(); s.composer.listeners.submit({ preventDefault() {} }); await flush(); },
      answer: async text => { await f.emit('meta', { as_of: '2026-12-25T06:32:00Z', running: false, omitted_turns: 0, files: true }); await f.emit('done', { answer: text, usage: { known: true, tokens: { total: 1234, input: 1000, output: 234 } } }); } });
    return f;
  }

  test('one question is one POST with only the agreed fields; the final event owns the answer and usage', async () => {
    const f = fixture({ folder: false, workspace_expectation: { mode: 'managed_worktree', binding_id: 'b', generation: 1, selection_revision: 2 } });
    f.side.ask({ excerpt: '选中的原文', name: '后端', turn: 3 }); await flush(); assert.equal(f.posts().length, 0, 'opening asks nothing');
    assert.equal(f.session().quoteLabel.textContent, '引用 · 第 3 轮 · 后端'); await f.ask('  为什么这样改？ ');
    const [post] = f.posts(), { request_id, ...body } = JSON.parse(JSON.stringify(post.body)); assert.match(request_id, /^side_[0-9a-f]{32}$/);
    assert.deepEqual(body, { project_id: 'p', channel: 'project', conversation_id: 'c1', assigned_employee_id: 'lead', mode: 'leader', question: '为什么这样改？', quote: '选中的原文', previous: [], workspace_expectation: { mode: 'managed_worktree', binding_id: 'b', generation: 1, selection_revision: 2 } });
    assert.equal(f.stateText(), '正在查看对话…'); assert.equal(f.session().input.value, ''); assert.equal(f.session().quote, null);
    await f.emit('meta', { as_of: '2026-12-25T06:32:00Z', running: true, omitted_turns: 4, files: false });
    assert.match(f.session().basis.textContent, /^依据截至 \d\d:32 的对话 · 当前轮仍在进行 · 较早 4 轮未带入$/); assert.equal(f.session().note.textContent, '没有工作目录，仅根据对话回答'); assert.equal(f.session().note.hidden, false);
    await f.emit('delta', { text: '草' }); await f.raw(': heartbeat\n\n'); await f.raw('event: delta\r\ndata: {"text":'); await f.raw('"稿"}\r\n\r\n'); await f.tick(50); assert.equal(f.last().view.body.textContent, '草稿');
    assert.equal(f.last().view.actions.hidden, true, 'no actions on an unfinished answer');
    await f.emit('done', { answer: '最终答案', usage: { known: true, tokens: { total: 1234, input: 1000, output: 234 } } });
    const { view, state } = f.last(); assert.equal(state, 'done'); assert.equal(view.body.textContent, '最终答案'); assert.equal(view.usage.textContent, '本次用量 1,234 tokens（输入 1,000 · 输出 234）');
    assert.deepEqual({ ...view.body.dataset }, { quoteSource: 'side', quoteMessage: request_id, quoteEmployee: 'lead', quoteName: '协调' });
    view.copy.click(); await flush(); assert.equal(f.copied, '最终答案'); assert.equal(f.posts().length, 1); assert.equal(f.cancels().length, 0); assert.match(f.session().basis.textContent, /当前轮仍在进行/, 'the basis stays at the moment of the question');
  });
  test('the request and every answer match the Go contract', () => {
    const engine = fs.readFileSync(path.join(root, 'internal/engine/side_chat.go'), 'utf8'), api = fs.readFileSync(path.join(root, 'internal/api/side_chat.go'), 'utf8'), source = web('side-chat.js');
    const tags = (text, type) => [...text.match(new RegExp(`type ${type} struct \\{([\\s\\S]*?)\\n\\}`))[1].matchAll(/json:"([a-z_]+)/g)].map(match => match[1]);
    assert.deepEqual(tags(engine, 'SideChatTarget'), ['request_id', 'project_id', 'channel', 'conversation_id', 'assigned_employee_id']);
    assert.deepEqual(tags(engine, 'SideChatRequest'), ['mode', 'workspace_expectation', 'question', 'quote', 'previous']);
    assert.deepEqual(tags(engine, 'SideChatMeta'), ['as_of', 'running', 'history_disabled', 'files', 'total_turns', 'omitted_turns', 'truncated_turns']);
    assert.deepEqual([tags(engine, 'SideChatReceipt'), tags(engine, 'SideChatStatus'), tags(engine, 'SideChatResult')], [['state', 'code', 'usage'], ['mode', 'available', 'code', 'busy', 'files', 'request'], ['answer']]);
    assert.match(api, /`json:"lease_seconds"`/); assert.match(source, /data\.lease_seconds/);
    const codes = new Set([...engine.matchAll(/ErrSideChat\w+\s+= errors\.New\("(\w+)"\)/g)].map(match => match[1])); assert.equal(codes.size, 10);
    for (const code of [...codes, 'timeout', 'stopped', 'cleanup_unknown']) { assert.ok(engine.includes(`"${code}"`) || api.includes(`"${code}"`), code); assert.match(source, new RegExp(`^    ${code}: \\["[^"]+", "[^"]+"\\]`, 'm'), `${code} has Chinese and English copy`); }
  });
  test('the answering Bot, mode and workspace follow the server rule and are never guessed', () => {
    const context = { window: { addEventListener() {} } }; vm.createContext(context); for (const file of ['dom.js', 'side-chat.js']) vm.runInContext(web(file), context);
    const of = options => JSON.parse(JSON.stringify(context.window.BotsTeamSideChat.target(options))), team = { id: 'p', mode: 'leader', leader_employee_id: 'lead', default_employee_id: 'solo' }, base = { project_id: 'p', channel: 'project', conversation_id: 'c' };
    assert.equal(of({ project: null }), null);
    assert.deepEqual(of({ project: team, bot: 'be', conversationID: 'c', managed: { mode: 'managed_worktree' } }), { project_id: 'p', channel: 'direct', conversation_id: '', assigned_employee_id: 'be', mode: 'direct' });
    assert.deepEqual(of({ project: team, conversationID: 'c', latest: { assigned_employee_id: 'lead' }, conversation: { id: 'c', turn_count: 3 } }), { ...base, assigned_employee_id: 'lead', mode: 'leader' });
    assert.deepEqual(of({ project: team, conversationID: 'c', latest: { assigned_employee_id: 'be' } }), { ...base, assigned_employee_id: 'be', mode: 'direct' });
    assert.deepEqual(of({ project: team, conversationID: 'c', conversation: { id: 'c', turn_count: 0 } }), { ...base, assigned_employee_id: 'lead', mode: 'leader' }); assert.equal(of({ project: { ...team, mode: 'direct' }, conversationID: 'c', conversation: { id: 'c', turn_count: 0 } }).assigned_employee_id, 'solo');
    for (const conversation of [undefined, null, { id: 'c', turn_count: 2 }, { id: 'other', turn_count: 0 }]) assert.equal(of({ project: team, conversationID: 'c', conversation }).assigned_employee_id, '', 'not loaded yet');
    assert.equal(of({ project: team, conversationID: 'c', latest: { assigned_employee_id: 'lead' }, directoryless: true }).mode, 'direct', 'a fork is never a team turn');
    const latest = { assigned_employee_id: 'lead' }, managed = { mode: 'managed_worktree', binding_id: 'b', generation: 2, selection_revision: 3 };
    assert.deepEqual(of({ project: team, conversationID: 'c', latest, managed, execution: { mode: 'managed_worktree', selection_revision: 3 } }).workspace_expectation, managed);
    assert.deepEqual(of({ project: team, conversationID: 'c', latest, execution: { mode: 'shared', selection_revision: 4 } }).workspace_expectation, { mode: 'shared', binding_id: '', generation: 0, selection_revision: 4 });
    assert.equal(of({ project: team, conversationID: 'c', latest, execution: { mode: 'shared', selection_revision: 0 } }).workspace_expectation, undefined);
    const f = fixture({ assigned_employee_id: '' }); assert.match(f.side.blocked(), /正在读取这个对话/); assert.equal(f.requests.length, 0);
    const g = fixture(); g.blockedReason = 'acp_unsupported'; assert.equal(g.side.blocked(), '当前引擎无法保证只读，不能旁问', 'the page may name a server code');
  });
  test('a fork of the coordinator\'s own chat in a folder project is asked as direct, with or without turns', async () => {
    const context = { window: { addEventListener() {} } }; vm.createContext(context); for (const file of ['dom.js', 'side-chat.js']) vm.runInContext(web(file), context);
    const target = context.window.BotsTeamSideChat.target, project = { id: 'p', mode: 'leader', root_path: '/work', leader_employee_id: 'lead', default_employee_id: 'solo' }, of = options => { const { assigned_employee_id, mode, channel } = target({ project, conversationID: 'c1', ...options }); return [assigned_employee_id, mode, channel]; };
    const fork = (turn_count, extra) => ({ id: 'c1', turn_count, forked: true, fork_employee_id: 'lead', ...extra }), turn = (mode, assigned_employee_id = 'lead') => ({ assigned_employee_id, mode });
    assert.deepEqual(of({ conversation: fork(0) }), ['lead', 'direct', 'project'], 'no turns yet'); assert.deepEqual(of({ conversation: fork(3), latest: turn('direct') }), ['lead', 'direct', 'project'], 'several turns');
    assert.deepEqual(of({ conversation: fork(3) }), ['lead', 'direct', 'project'], 'its Bot is known before the turns are loaded');
    for (const turns of [0, 2]) assert.deepEqual(of({ conversation: fork(turns, { fork_employee_id: 'be' }) }), ['be', 'direct', 'project'], 'never the project default');
    assert.deepEqual(of({ conversation: { id: 'c1', turn_count: 2 }, latest: turn('direct') }), ['lead', 'leader', 'project'], 'an ordinary chat stays a team chat, as on the server');
    assert.deepEqual(of({ latest: turn('direct') }), ['lead', 'direct', 'project'], 'without its record the newest turn decides'); assert.deepEqual(of({ latest: turn('leader') }), ['lead', 'leader', 'project']);
    assert.deepEqual(of({ conversation: { ...fork(0), id: 'other' }, latest: turn('leader') }), ['lead', 'leader', 'project'], 'another chat\'s record is ignored');
    for (const [turns, latest] of [[0, null], [3, turn('direct')]]) {
      const f = fixture({ ...target({ project, conversationID: 'c1', conversation: fork(turns), latest }) }); await f.start('为什么？'); const { body } = f.posts()[0];
      assert.deepEqual([body.mode, body.channel, body.conversation_id, body.assigned_employee_id], ['direct', 'project', 'c1', 'lead']); await f.answer('答'); assert.equal(f.last().state, 'done'); assert.equal(f.posts().length, 1);
    }
  });
  test('the mode the server just reported for this Bot wins over the derived one', async () => {
    const extra = { mode: 'leader' }, f = fixture(extra), asked = () => f.posts().at(-1).body.mode; f.state = () => json({ available: true, mode: 'direct', busy: false, files: true }); await f.start('一'); assert.equal(asked(), 'direct'); await f.answer('答');
    f.side.facts.get('p:project:c1').bot = 'be'; await f.ask('二'); assert.equal(asked(), 'leader', 'reported for another Bot'); await f.answer('答');
    Object.assign(f.side.facts.get('p:project:c1'), { bot: 'lead', at: Date.now() - 60000 }); await f.ask('三'); assert.equal(asked(), 'leader', 'too old');
  });
  test('a remote answer is kept alive by reading its exact request every 10 s, until it ends, stops or closes', async () => {
    const meta = { as_of: '2026-12-25T06:32:00Z', running: false, omitted_turns: 0, files: true }, leased = { ...meta, lease_seconds: 25 };
    const f = fixture(); f.state = () => json({ available: true, busy: true, files: true, request: { state: 'running', usage: { known: false } } }); await f.start('远程'); const before = f.reads().length, renewals = x => x.reads().length - before;
    await f.tick(10000); assert.equal(renewals(f), 0, 'nothing before the server asks for it'); await f.emit('meta', leased);
    await f.tick(10000); assert.equal(renewals(f), 1); const query = new URLSearchParams(f.reads().at(-1).url.split('?')[1]);
    assert.deepEqual(Object.fromEntries(query), { project_id: 'p', channel: 'project', conversation_id: 'c1', assigned_employee_id: 'lead', request_id: f.posts()[0].body.request_id });
    const ok = f.state; f.state = () => { throw new TypeError('offline'); }; await f.tick(10000); f.state = ok; await f.tick(10000); assert.equal(renewals(f), 3, 'one failed read does not end the renewals'); assert.equal(f.last().run !== null, true);
    f.chat = 'c2'; f.side.sync(); await f.tick(10000); f.chat = 'c1'; f.side.sync(); assert.equal(renewals(f), 4, 'another chat on screen keeps it alive');
    await f.emit('done', { state: 'done', answer: '完', usage: { known: false } }); await f.tick(10000, 10000); assert.equal(renewals(f), 4); assert.equal(f.posts().length, 1);
    for (const [how, act] of Object.entries({ error: x => x.emit('error', { state: 'error', code: 'timeout', usage: { known: false } }), stopped: x => x.emit('stopped', { state: 'stopped', usage: { known: false } }), stop: async x => { x.session().stop.click(); await flush(); }, close: async x => { x.session().closeButton.click(); await flush(); }, forget: async x => { x.side.forget('p:', true); await flush(); } })) {
      const x = fixture(); await x.start('远程'); await x.emit('meta', leased); await x.tick(10000); const pair = x.last(), run = pair.run, count = x.reads().length; await act(x); if (how === 'stop') x.drop(run.timer); await x.tick(10000, 10000); assert.equal(x.reads().length, count, how);
    }
    const local = fixture(); await local.start('本地'); await local.emit('meta', meta); const reads = local.reads().length; await local.tick(10000, 10000); assert.equal(local.reads().length, reads, 'a local request starts no timer'); assert.equal(local.last().run.lease, null);
  });
  test('an unconfirmed cleanup is said plainly and blocks another question here', async () => {
    const f = fixture(); await f.start('问'); await f.emit('meta', { as_of: '2026-12-25T06:32:00Z', files: false, truncated_turns: 2, omitted_turns: 3, history_disabled: false }); assert.match(f.session().basis.textContent, /较早 3 轮未带入 · 2 轮内容过长已截短/); assert.equal(f.session().note.textContent, '当前权限不能读取文件，仅根据对话回答');
    await f.emit('error', { state: 'unknown', code: 'cleanup_unknown', usage: { known: false } }); assert.match(f.stateText(), /^没有完成：未确认这次旁问已完全结束/); assert.equal(f.last().view.again.disabled, true); await f.ask('再问'); assert.equal(f.posts().length, 1); assert.equal(f.session().input.value, '再问');
    const g = fixture(); g.post = () => json({ code: 'cleanup_unknown', error: 'cleanup_unknown' }, 409); g.state = () => json({ available: true, busy: true, files: true, request: { state: 'unknown', code: 'cleanup_unknown', usage: { known: false } } }); await g.start('问'); assert.equal(g.last().state, 'error'); assert.match(g.stateText(), /重启 BotsTeam/);
    const h = fixture(); h.post = () => json({ code: 'stopped', error: 'stopped' }, 409); h.state = () => json({ available: true, busy: false, files: true, request: { state: 'stopped', usage: { known: false } } }); await h.start('问'); assert.equal(h.stateText(), '已停止 · 回答不完整');
    const k = fixture(); await k.start('q1'); await k.answer('   '); await k.ask('q2'); await k.answer('x'.repeat(97 * 1024)); await k.ask('q3'); assert.equal(k.posts()[2].body.previous.length, 0, 'answers the server would refuse are not sent'); await k.answer('a3'); assert.match(k.session().basis.textContent, /较早 1 组旁问未带入/);
  });
  test('quoting an answer only fills the composer', async () => {
    const f = fixture(); await f.start('问'); await f.answer('第一行\n第二行');
    f.input.value = '草稿'; f.input.selectionEnd = 2; f.input.setRangeText = function (text, a, b) { this.value = this.value.slice(0, a) + text + this.value.slice(b); }; f.input.setSelectionRange = () => {};
    const count = f.requests.length; f.last().view.cite.click(); assert.equal(f.input.value, '草稿\n> 旁问 · 协调：\n> 第一行\n> 第二行\n\n'); assert.equal(f.requests.length, count);
    f.input.readOnly = true; f.last().view.cite.click(); assert.match(f.notices[0], /不能输入/);
  });
  test('follow-ups carry at most four finished answers and a sixth question needs a new side chat', async () => {
    const f = fixture(); await f.start('q1');
    for (let i = 1; i <= 5; i++) { if (i > 1) await f.ask(`q${i}`); if (i === 2) { await f.emit('delta', { text: '半句' }); await f.emit('stopped', { usage: { known: false } }); assert.equal(f.stateText(), '已停止 · 回答不完整'); assert.equal(f.last().view.usage.textContent, '本次用量未知'); } else await f.answer(`a${i}`); }
    assert.deepEqual(JSON.parse(JSON.stringify(f.posts()[4].body.previous)), [{ question: 'q1', answer: 'a1' }, { question: 'q3', answer: 'a3' }, { question: 'q4', answer: 'a4' }], 'an incomplete answer is not context');
    const s = f.session(); assert.equal(s.composer.hidden, true); assert.equal(s.fresh.hidden, false); await f.ask('q6'); assert.equal(f.posts().length, 5);
    s.fresh.click(); await flush(); assert.equal(s.pairs.length, 0); assert.equal(s.composer.hidden, false); await f.ask('new'); assert.equal(f.posts().length, 6); assert.equal(f.posts()[5].body.previous.length, 0);
  });
  test('oversized context drops the oldest answers visibly; an oversized question is not sent', async () => {
    const f = fixture(); await f.start('q1'); await f.answer('长'.repeat(30000)); await f.ask('q2'); await f.answer('长'.repeat(30000)); await f.ask('q3');
    assert.equal(f.posts()[2].body.previous.length, 1); assert.equal(f.posts()[2].body.previous[0].question, 'q2'); await f.answer('a3'); assert.match(f.session().basis.textContent, /较早 1 组旁问未带入/);
    await f.ask('问'.repeat(3000)); assert.equal(f.posts().length, 3); assert.match(f.session().problemLine.textContent, /8 KB/); assert.equal(f.session().input.value.length, 3000);
  });
  test('a refusal keeps the question and is retried only by the user, under a new request ID', async () => {
    const f = fixture(); for (const [status, body, text] of [[400, { error: 'bad quote' }, /bad quote/], [403, { error: 'no', code: 'loop_unsupported' }, /Loop 会话暂不支持旁问/], [429, { error: 'full', code: 'capacity' }, /没有空闲的执行位/], [503, { error: 'offline', code: 'ssh_disconnected' }, /SSH 连接已断开，请先重连/]]) {
      f.post = () => json(body, status); const before = f.posts().length, reads = f.reads().length; if (!f.session()) await f.start('原问题'); else { f.last().view.again.click(); await flush(); }
      assert.equal(f.posts().length, before + 1); assert.match(f.stateText(), text); assert.equal(f.last().question, '原问题'); assert.equal(f.session().pairs.length, 1); if (before) assert.equal(f.reads().length, reads, 'a clear refusal needs no reconciliation');
    }
    await f.tick(1000, 3000, 6000, 30000); assert.equal(f.posts().length, 4); assert.equal(new Set(f.posts().map(post => post.body.request_id)).size, 4);
    f.post = null; f.last().view.again.click(); await flush(); await f.emit('delta', { text: '部分' }); await f.emit('error', { code: 'timeout', error: 'x' }); assert.equal(f.stateText(), '没有完成：回答超时'); assert.equal(f.last().view.body.textContent, '部分');
  });
  test('409, a lost connection, a missing end and a silent stream only read the state, never post again', async () => {
    const cases = { conflict: f => { f.post = () => json({ error: 'conflict' }, 409); }, network: f => { f.post = () => { throw new TypeError('Failed to fetch'); }; }, gateway: f => { f.post = () => json({}, 502); }, bareUnavailable: f => { f.post = () => ({ ok: false, status: 503, json: async () => { throw Error('html'); } }); } };
    for (const [name, prepare] of Object.entries(cases)) {
      const f = fixture(); prepare(f); f.state = () => json({ available: true, busy: true, request: null }); await f.start('问');
      assert.match(f.stateText(), /^未确认是否已开始，未自动重发/, name); assert.equal(f.session().send.disabled, true); await f.ask('抢问'); assert.equal(f.posts().length, 1, name);
      await f.tick(1000, 3000, 6000); assert.match(f.stateText(), /请重新读取状态后再提问$/); assert.equal(f.last().view.again.hidden, true); assert.equal(f.last().view.probe.hidden, false);
      f.state = () => json({ available: true, busy: false, request: null }); f.last().view.probe.click(); await flush(); assert.match(f.stateText(), /现在可以重新提问$/); assert.equal(f.last().view.again.hidden, false);
      assert.equal(f.posts().length, 1, name); assert.equal(f.cancels().length, 0); assert.ok(f.reads().some(read => read.url.includes(`request_id=${f.posts()[0].body.request_id}`)));
    }
    for (const [how, state, text] of [['end', 'done', /内容没有完整收到/], ['end', 'stopped', /^已停止/], ['garbage', 'error', /^没有完成/], ['silent', null, /^连接中断，未确认是否完成，未自动重发/]]) {
      const f = fixture(); await f.start('问'); await f.emit('meta', { as_of: '2026-12-25T06:32:00Z' }); await f.emit('delta', { text: '半句' });
      f.state = () => json({ available: true, busy: false, request: state && { state } });
      if (how === 'end') await f.end(); else if (how === 'garbage') await f.raw('event: delta\ndata: {oops\n\n'); else await f.tick(30000);
      assert.match(f.stateText(), text, how); assert.equal(f.posts().length, 1); assert.equal(f.posts()[0].aborted, true); assert.equal(f.last().answer, '半句', 'received text is kept');
    }
  });
  test('stop waits for the server to confirm and never claims it early', async () => {
    const f = fixture(); await f.start('问'); await f.emit('delta', { text: '半句' }); f.session().stop.click(); f.session().stop.click(); await flush();
    assert.equal(f.cancels().length, 1); assert.deepEqual(JSON.parse(JSON.stringify(f.cancels()[0].body)), { request_id: f.posts()[0].body.request_id, project_id: 'p', channel: 'project', conversation_id: 'c1', assigned_employee_id: 'lead' });
    assert.equal(f.stateText(), '正在停止…'); f.state = () => json({ available: true, busy: true, request: { state: 'running' } }); await f.tick(10000);
    assert.doesNotMatch(f.stateText(), /已停止/); assert.equal(f.last().state, 'unknown'); f.state = () => json({ available: true, busy: false, request: { state: 'stopped', usage: { known: false } } }); await f.tick(1000); assert.equal(f.stateText(), '已停止 · 回答不完整');
    const g = fixture(); g.cancel = () => { throw new TypeError('offline'); }; await g.start('问'); g.session().stop.click(); await flush(); assert.equal(g.last().checked, true); assert.equal(g.posts()[0].aborted, true, 'an undelivered cancel still drops the connection');
    const h = fixture(); await h.start('问'); h.session().stop.click(); await flush(); await h.answer('刚好答完'); assert.equal(h.last().state, 'done', 'a real final answer wins');
  });
  test('switching chats hides the tab, isolates the state and keeps answering', async () => {
    const f = fixture(); await f.start('一'); const first = f.session(); f.bench.selected = true; f.chat = 'c2'; f.side.sync(); assert.equal(f.bench.pane, null); assert.equal(f.posts()[0].aborted, undefined);
    await f.emit('delta', { text: '后台' }); await f.tick(50); assert.equal(first.pairs[0].answer, '后台'); assert.equal(f.session(), undefined);
    const emit = f.emit; await f.start('二'); assert.equal(f.posts().length, 2, 'each chat has its own'); assert.equal(f.bench.pane, f.session().root); await f.answer('答二');
    f.chat = 'c1'; f.side.sync(); assert.equal(f.bench.pane, first.root); assert.equal(f.bench.selected, true); await emit('done', { answer: '答一', usage: null }); assert.equal(first.pairs[0].answer, '答一'); assert.equal(first.pairs[0].state, 'done'); assert.equal(f.cancels().length, 0);
  });
  test('closing cancels at once, drops late events and never loses the unsent question', async () => {
    const f = fixture(); await f.start('问'); const old = f.session(), emit = f.emit; let release; f.cancel = () => new Promise(resolve => { release = () => resolve(json({ ok: true })); });
    old.input.value = '还没发'; old.closeButton.click(); assert.equal(f.bench.pane, null); await flush(); assert.equal(f.posts()[0].aborted, true); assert.equal(f.cancels().length, 1); assert.equal(f.cancels()[0].keepalive, true);
    assert.equal(f.input.value, '还没发'); assert.deepEqual(f.input.events, ['input']); await emit('done', { answer: '迟到' }).catch(() => {}); assert.equal(old.pairs[0].answer, '');
    await f.start('再问'); assert.equal(f.posts().length, 1, 'waits for the closed one to let go'); release(); await flush(); assert.equal(f.posts().length, 2); assert.equal(f.last().question, '再问');
    f.input.value = '主草稿'; f.session().input.value = '旁问草稿'; f.session().quote = { text: 'q', name: '', turn: 0 }; f.session().closeButton.click(); assert.equal(f.input.value, '主草稿'); f.side.open(); assert.equal(f.session().input.value, '旁问草稿'); assert.equal(f.session().quote.text, 'q'); assert.equal(f.session().pairs.length, 0);
  });
  test('leaving the page or deleting a chat ends its side chat', async () => {
    const f = fixture(); await f.start('一'); f.chat = 'c2'; await f.start('二'); f.side.forget('p:project:c1'); await flush(); assert.equal(f.cancels().length, 1); assert.equal(f.posts()[0].aborted, true); assert.equal(f.posts()[1].aborted, undefined);
    f.pagehide(); await flush(); assert.equal(f.cancels().length, 2); assert.ok(f.cancels().every(cancel => cancel.keepalive)); assert.equal(f.posts()[1].aborted, true); assert.equal(f.side.sessions.size, 0); assert.equal(f.bench.pane, null);
  });
  test('an unavailable engine, chat or connection disables the entry with its reason', async () => {
    const f = fixture(); f.blockedReason = '当前引擎无法保证只读'; f.input.value = '主草稿'; assert.equal(f.side.blocked(), f.blockedReason); assert.equal(f.side.commands()[0].available(), false); assert.equal(f.side.openFromComposer(), false); assert.equal(f.input.value, '主草稿'); assert.deepEqual(f.notices, [f.blockedReason]); assert.equal(f.requests.length, 0);
    const g = fixture({ conversation_id: '' }); assert.match(g.side.blocked(), /先在这个对话里发送一条消息/);
    const h = fixture(); h.state = () => json({ available: false, code: 'acp_unsupported' }); h.side.open(); await flush(); assert.match(h.session().problemLine.textContent, /无法保证只读/); assert.equal(h.session().recheck.hidden, false); await h.ask('问'); assert.equal(h.posts().length, 0); assert.equal(h.session().input.value, '问'); assert.match(h.side.blocked(), /无法保证只读/);
    h.state = () => json({ available: true, files: true }); h.session().recheck.click(); await flush(); assert.equal(h.side.blocked(), ''); await h.ask('问'); assert.equal(h.posts().length, 1);
    h.blockedReason = 'SSH 已断开，请先重连'; h.side.sync(); assert.equal(h.session().problemLine.textContent, 'SSH 已断开，请先重连'); await h.answer('答'); await h.ask('再问'); assert.equal(h.posts().length, 1);
  });
  test('input methods, Shift+Enter and the language switch', async () => {
    const f = fixture(); f.input.value = '主框里的问题'; f.side.openFromComposer(); await flush(); const s = f.session(); assert.equal(s.input.value, '主框里的问题'); assert.equal(f.input.value, ''); assert.equal(document.activeElement, s.input);
    const press = extra => { let stopped = false; s.input.listeners.keydown({ key: 'Enter', preventDefault() { stopped = true; }, ...extra }); return stopped; };
    for (const extra of [{ shiftKey: true }, { isComposing: true }, { keyCode: 229 }]) assert.equal(press(extra), false); await flush(); assert.equal(f.posts().length, 0); assert.equal(press({}), true); await flush(); assert.equal(f.posts().length, 1);
    await f.answer('答'); f.language = 'en'; f.side.localize(); assert.equal(s.title.textContent, 'Side chat · read-only'); assert.equal(s.closeButton.attributes['aria-label'], 'Close side chat'); assert.match(s.basis.textContent, /^Based on the chat up to \d\d:32$/); assert.equal(f.last().view.copy.textContent, 'Copy'); assert.match(f.last().view.usage.textContent, /1,234 tokens \(in 1,000 · out 234\)/); assert.doesNotMatch(s.root.textContent, /旁问|依据|复制|引用/);
  });
  test('the module opens no EventSource, stores nothing and stays apart from the main task', () => {
    const source = web('side-chat.js'); assert.doesNotMatch(source, /EventSource|localStorage|sessionStorage|innerHTML|insertAdjacentHTML|\/api\/tasks|activeTaskIDs|setInterval/);
    assert.doesNotMatch(web('layout.js'), /"side"/); const declared = new Set([...web('style.css').matchAll(/(--[\w-]+)\s*:/g)].map(match => match[1])), css = web('side-chat.css');
    for (const [, name] of css.matchAll(/var\((--[\w-]+)/g)) assert.ok(declared.has(name), name); assert.doesNotMatch(css, /animation|transition/, 'nothing to reduce');
  });
  test('tab, streaming, stop, quote and close in Chromium at desktop width and 390px', { skip: !!process.env.CI || (process.platform === 'linux' && !process.env.DISPLAY && !process.env.WAYLAND_DISPLAY) }, () => {
    const home = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-side-'));
    try {
      const env = { ...process.env, BOTSTEAM_SIDE_TEST_HOME: home }; delete env.ELECTRON_RUN_AS_NODE;
      const result = spawnSync(require('electron'), [__filename], { cwd: root, env, encoding: 'utf8', timeout: 45000 });
      assert.equal(result.status, 0, result.stderr || String(result.error));
    } finally { fs.rmSync(home, { recursive: true, force: true }); }
  });
}
