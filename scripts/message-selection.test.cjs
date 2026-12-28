'use strict';
// Quote / side-chat selection: pure formatting and selection rules on a small DOM, plus
// the real module, team block and stylesheets in Chromium. No backend or user data.
const fs = require('node:fs'), path = require('node:path');
const root = path.resolve(__dirname, '..'), web = file => fs.readFileSync(path.join(root, 'web', file), 'utf8');

if (process.versions.electron) {
  const { app, BrowserWindow } = require('electron'), assert = require('node:assert/strict');
  app.setPath('userData', process.env.BOTSTEAM_SELECTION_TEST_HOME);
  const card = (id, body) => `<div class="chat-card speech-only" data-message-id="assistant:${id}" data-task-id="${id}"><div class="chat-card-header">Bot</div><div class="chat-summary-box"><div class="chat-summary-content"><div class="message-markdown" id="${id}">${body}</div></div></div></div>`;
  const html = `<!doctype html><html data-theme="dark"><head><style>${web('style.css')}${web('team-block.css')}${web('message-selection.css')}</style></head><body class="grok-app"><div class="app-viewport"><main class="chat-workspace"><div class="chat-body"><div class="chat-column"><div class="chat-scroll-container" id="chat-timeline" data-view="project">
    <div class="chat-user-message"><span class="chat-user-bubble" id="user">用户自己的消息内容</span></div>
    ${card('t1', '<p id="p1">第一段公开回答，足够长可以选中。</p><p id="p2">第二段<strong>重点</strong>内容。</p><div class="message-code-toolbar"><button class="message-code-copy">复制代码</button></div><pre class="message-code"><code id="code">a = 1\n  b = 2</code></pre><p id="tail">流式尾段</p>')}
    <div id="team"></div>${card('t2', '<p id="q1">另一条回复的正文。</p>')}<div style="height:1600px;flex-shrink:0"></div></div>
    <div class="dispatcher-island-wrapper"><div class="dispatcher-island"><textarea class="composer-input" id="chat-input-text"></textarea></div></div></div></div></main></div></body></html>`;
  app.whenReady().then(async () => {
    const win = new BrowserWindow({ width: 1000, height: 760, show: false, webPreferences: { backgroundThrottling: false } });
    await win.loadURL('data:text/html;charset=utf-8,' + encodeURIComponent(html));
    const js = code => win.webContents.executeJavaScript(code).catch(error => { throw new Error(`${code.slice(0, 300)}\n${error.message}`); }), wait = ms => new Promise(resolve => setTimeout(resolve, ms));
    for (const file of ['dom.js', 'activity.js', 'messages.js', 'pipeline.js', 'todos.js', 'team-block.js', 'message-selection.js']) await js(web(file) + ';0');
    await js(`(() => {
      window.scopeKey = 'p:project:c1'; window.lang = 'zh'; window.asked = []; window.notes = []; window.requests = 0; window.inputs = 0; window.blocked = '';
      window.fetch = () => { requests++; return Promise.reject(Error('no network')); };
      const names = {lead:'协调', fe:'前端', be:'后端'}, tasks = {t1:{assigned_employee_id:'lead'}, t2:{assigned_employee_id:'lead'}};
      const input = document.getElementById('chat-input-text'); input.addEventListener('input', () => inputs++);
      window.sel = BotsTeamMessageSelection.init({language:()=>lang, scope:()=>scopeKey, task:id=>tasks[id], name:id=>names[id], turn:id=>({t1:3, m1:3, m2:3})[id] || 0,
        input:()=>input, notice:text=>notes.push(text), sideChat:snapshot=>asked.push(snapshot), sideChatBlocked:()=>blocked});
      const block = new BotsTeamTeamBlock.UI({employee:id=>({id}), name:emp=>names[emp.id], avatar(){}, refresh(){}, runs:id=>[{text:id==='m1'?'前端的交付结论。':'后端的交付结论。', savedReply:id==='m1'?'前端的交付结论。':'后端的交付结论。', terminal:true, speech:[], tools:new Map()}]});
      const task = (id, who) => ({id, assigned_employee_id:who, title:id, status:'completed', parent_id:'t1', created_at:'2026-01-01T00:00:00Z', updated_at:'2026-01-01T00:01:00Z'}), list = [task('m1','fe'), task('m2','be')];
      const el = block.create(); document.getElementById('team').append(el);
      block.update(el, {plan:{tasks:[{key:'a',task_id:'m1',assigned_employee_id:'fe',title:'A'},{key:'b',task_id:'m2',assigned_employee_id:'be',title:'B'}]}, tasksByID:new Map(list.map(t=>[t.id,t])), rootID:'t1', latest:true, startedAt:'2026-01-01T00:00:00Z', english:false});
      window.text = node => { const walk = document.createTreeWalker(node, 4); while (walk.nextNode()) if (walk.currentNode.data.trim()) return walk.currentNode; throw Error('no text in ' + node.outerHTML); };
      window.pick = (a, from, b, to) => { const r = document.createRange(); r.setStart(a, from); r.setEnd(b, to); const s = getSelection(); s.removeAllRanges(); s.addRange(r); };
      window.pickAll = id => { const n = document.getElementById(id), last = document.createTreeWalker(n, 4); let end; while (last.nextNode()) end = last.currentNode; pick(text(n), 0, end, end.data.length); };
      window.bar = () => { const b = document.querySelector('.message-selection-bar'); return b && !b.hidden ? {labels:[...b.querySelectorAll('button:not([hidden])')].map(x=>x.textContent), rect:b.getBoundingClientRect().toJSON()} : null; };
      window.act = i => document.querySelectorAll('.message-selection-action')[i].click();
    })()`);
    const settle = () => wait(160), bar = () => js('bar()');

    // One reply: both actions appear, clear of the selection; other text stays out.
    await js(`pickAll('p1')`); await settle();
    let shown = await bar(); assert.deepEqual(shown?.labels, ['引用', '旁问']);
    const p1 = await js(`document.getElementById('p1').getBoundingClientRect().toJSON()`);
    assert.ok(shown.rect.bottom <= p1.top + 4 || shown.rect.top >= p1.bottom - 4, 'the bar does not cover the selected line');
    if (process.env.BOTSTEAM_SELECTION_SHOT) { for (const theme of ['dark', 'light']) { await js(`document.documentElement.dataset.theme='${theme}'`); await wait(200); fs.writeFileSync(`${process.env.BOTSTEAM_SELECTION_SHOT}-${theme}.png`, (await win.webContents.capturePage()).toPNG()); } }
    await js(`pick(text(document.getElementById('p2')), 1, document.getElementById('code').firstChild, 5)`); await settle();
    assert.equal(await js('sel.capture().text'), '二段重点内容。\n\na = 1', 'the copy button is not quoted');
    for (const [why, code] of [['user message', `pickAll('user')`], ['two replies', `pick(text(document.getElementById('p1')), 0, text(document.getElementById('q1')), 3)`],
      ['member and coordinator', `pick(text(document.getElementById('p1')), 0, text(document.querySelector('.team-chat-reply')), 2)`],
      ['two members', `(() => { const r = document.querySelectorAll('.team-chat-reply'); pick(text(r[0]), 0, text(r[1]), 3); })()`],
      ['member task line', `pick(text(document.querySelector('.team-chat-task')), 0, text(document.querySelector('.team-chat-task')), 1)`]]) {
      await js(code); await settle(); assert.equal(await bar(), null, why); assert.equal(await js('sel.capture()'), null, why);
    }
    // A member's speech keeps that member's identity.
    await js(`pickAll('team') || 0`); await settle(); assert.equal(await bar(), null, 'whole team block');
    const member = await js(`(() => { const r = [...document.querySelectorAll('.team-chat-reply')].find(x => x.dataset.quoteEmployee === 'be'), body = r.querySelector('.transcript-speech-body'); pick(text(body), 0, text(body), 2); const {name, taskID, turn, kind, text:words} = sel.capture(); return {name, taskID, turn, kind, words}; })()`);
    assert.deepEqual(member, { name: '后端', taskID: 'm2', turn: 3, kind: 'member', words: '后端' });
    // Triple click ends the range at the start of the next message; nothing there is covered.
    await js(`pick(text(document.getElementById('tail')), 0, document.getElementById('team'), 0)`); await settle();
    assert.equal(await js('sel.capture()?.text'), '流式尾段');

    // Real mouse drag, then a streaming redraw replaces the selected block.
    const drag = await js(`(() => { const r = document.createRange(), t = text(document.getElementById('tail')); r.setStart(t, 0); r.setEnd(t, 4); return r.getBoundingClientRect().toJSON(); })()`);
    await js('getSelection().removeAllRanges()'); await settle();
    const mouse = (type, x, y) => win.webContents.sendInputEvent({ type, x: Math.round(x), y: Math.round(y), button: 'left', clickCount: 1 });
    const y = drag.top + drag.height / 2;
    mouse('mouseDown', drag.left + 1, y); for (const step of [.3, .6, 1]) { mouse('mouseMove', drag.left + drag.width * step, y); await wait(20); }
    await wait(120); assert.equal(await bar(), null, 'not while dragging');
    mouse('mouseUp', drag.right, y); await settle();
    assert.ok(await bar()); assert.equal(await js('sel.capture().text'), '流式尾段');
    await js(`(() => { const p = document.createElement('p'); p.id = 'tail'; p.textContent = '流式尾段已经继续增长'; document.getElementById('tail').replaceWith(p); })()`); await settle();
    assert.ok(await bar(), 'a redraw keeps the bar');
    await js(`document.getElementById('chat-input-text').value = '我的草稿'`);
    mouse('mouseDown', (await bar()).rect.left + 12, (await bar()).rect.top + 14); mouse('mouseUp', (await bar()).rect.left + 12, (await bar()).rect.top + 14); await settle();
    const after = await js(`(() => { const i = document.getElementById('chat-input-text'); return {value:i.value, caret:i.selectionStart, focus:document.activeElement === i, inputs, requests}; })()`);
    assert.equal(after.value, '我的草稿\n> @第3轮 · 协调：\n> 流式尾段\n\n');
    assert.deepEqual([after.caret, after.focus, after.inputs, after.requests], [after.value.length, true, 1, 0]);
    assert.equal(await bar(), null);

    // Hidden by Esc, a click elsewhere, scrolling, a cleared selection and a chat switch.
    const open = async () => { await js('getSelection().removeAllRanges()'); await settle(); await js(`pickAll('p1')`); await settle(); assert.ok(await bar(), 'shown again'); };
    await open(); for (const type of ['keyDown', 'keyUp']) win.webContents.sendInputEvent({ type, keyCode: 'Escape' }); await wait(60); assert.equal(await bar(), null, 'Esc');
    await wait(120); assert.equal(await bar(), null, 'Esc is not undone while the text stays selected');
    await open(); mouse('mouseDown', 500, 700); mouse('mouseUp', 500, 700); await wait(60); assert.equal(await bar(), null, 'click elsewhere');
    await open(); await js(`document.getElementById('chat-timeline').scrollBy(0, 40)`); await settle(); assert.equal(await bar(), null, 'scroll');
    await js(`document.getElementById('chat-timeline').scrollTo(0, 0)`);
    await open(); await js('getSelection().removeAllRanges()'); await settle(); assert.equal(await bar(), null, 'cleared selection');
    await open(); await js(`scopeKey = 'p:project:c2'; act(0)`); assert.equal(await bar(), null);
    assert.equal(await js(`document.getElementById('chat-input-text').value`), after.value, 'an old passage never lands in another chat'); assert.equal((await js('notes')).length, 1);
    await js(`scopeKey = 'p:project:c1'`); await open(); await js(`scopeKey = 'p:project:c2'; sel.sync()`); assert.equal(await bar(), null, 'chat switch');
    await js(`scopeKey = 'p:project:c1'`);

    // ⌘K: the passage is captured before the palette takes focus, and still works after.
    await open(); await js(`window.held = sel.capture(); const box = document.createElement('input'); document.body.append(box); box.focus(); box.remove(); getSelection().removeAllRanges()`); await settle();
    assert.equal(await bar(), null); assert.deepEqual(await js('sel.commands(held).map(row => [row.id, row.available()])'), [['quote-selection', true], ['side-chat-selection', true]]);
    await js('sel.commands(held)[1].run()'); assert.deepEqual(await js('asked.map(({text, name, turn, scope}) => [text, name, turn, scope])'), [['第一段公开回答，足够长可以选中。', '协调', 3, 'p:project:c1']]);
    await js(`blocked = '当前引擎无法保证只读'`); await open();
    assert.deepEqual(await js(`(() => { const b = document.querySelectorAll('.message-selection-action')[1]; return [b.disabled, b.title]; })()`), [true, '旁问不可用：当前引擎无法保证只读']);

    // Narrow window: inside the viewport. A selection taller than the view still gets a reachable bar.
    win.setContentSize(390, 700); for (let n = 0; n < 100 && await js('innerWidth') !== 390; n++) await wait(10); await wait(50);
    await open(); shown = await bar(); assert.ok(shown.rect.left >= 8 && shown.rect.right <= 382 && shown.rect.top >= 0, JSON.stringify(shown.rect));
    await js(`document.getElementById('t2').style.height = '1400px'; document.getElementById('q1').textContent = '很长的回复。'.repeat(2000); document.getElementById('chat-timeline').scrollTo(0, 900); pickAll('q1')`); await settle();
    shown = await bar(); const area = await js(`document.getElementById('chat-timeline').getBoundingClientRect().toJSON()`);
    assert.ok(shown && shown.rect.top >= area.top && shown.rect.bottom <= area.bottom, 'within the timeline, not over the composer');
    assert.equal(await js('sel.capture().omitted'), 12000 - 1100); assert.equal(await js('sel.capture().turn'), 0);
    win.close(); app.quit();
  }).catch(error => { console.error(error); app.exit(1); });
} else {
  const vm = require('node:vm'), assert = require('node:assert/strict'), os = require('node:os'), { test } = require('node:test'), { spawnSync } = require('node:child_process');

  class Txt { constructor(data) { this.nodeType = 3; this.data = data; this.childNodes = []; } get isConnected() { return !!this.parentElement; } }
  class El {
    constructor(tag, attrs = {}, ...kids) {
      this.nodeType = 1; this.tagName = tag.toUpperCase(); this.dataset = {}; this.attributes = attrs; this.childNodes = [];
      for (const [key, value] of Object.entries(attrs)) if (key.startsWith('data-')) this.dataset[key.slice(5).replace(/-(\w)/g, (_, c) => c.toUpperCase())] = value;
      for (const kid of kids) { const node = typeof kid === 'string' ? new Txt(kid) : kid; node.parentElement = this; this.childNodes.push(node); }
    }
    get previousElementSibling() { const all = this.parentElement?.childNodes.filter(node => node.nodeType === 1) || []; return all[all.indexOf(this) - 1] || null; }
    // Compound selectors joined by ">", and comma lists: all this module uses.
    matches(selector) { return selector.split(',').some(part => { let node = this; for (const simple of part.trim().split(/\s*>\s*/).reverse()) { if (!node || !node.simple(simple)) return false; node = node.parentElement; } return true; }); }
    simple(selector) {
      const not = selector.match(/:not\((.+?)\)/), base = selector.replace(/:not\(.+?\)/, ''), classes = String(this.attributes.class || '').split(' ');
      if (not && this.simple(not[1])) return false;
      const attr = name => name.startsWith('data-') ? this.dataset[name.slice(5).replace(/-(\w)/g, (_, c) => c.toUpperCase())] : this.attributes[name];
      return [...base.matchAll(/\.([\w-]+)|\[([\w-]+)(?:="([^"]*)")?\]|^([\w-]+)/g)].every(([, cls, name, value, tag]) => cls ? classes.includes(cls) : name ? (value === undefined ? attr(name) !== undefined : attr(name) === value) : tag.toUpperCase() === this.tagName);
    }
    closest(selector) { for (let node = this; node; node = node.parentElement) if (node.matches(selector)) return node; return null; }
  }
  const h = (tag, attrs, ...kids) => new El(tag, attrs, ...kids);
  const leaves = node => node.nodeType === 3 ? [node] : node.childNodes.flatMap(leaves);
  const contains = (outer, node) => { for (; node; node = node.parentElement) if (node === outer) return true; return false; };
  function range(top, start, from, end, to) {
    const order = node => [node, ...node.childNodes.flatMap(order)], all = order(top), a = all.indexOf(start), b = all.indexOf(end);
    let common = start; while (!contains(common, end)) common = common.parentElement;
    return { startContainer: start, startOffset: from, endContainer: end, endOffset: to, commonAncestorContainer: common,
      intersectsNode: node => { const i = all.indexOf(node); return i <= b && i + order(node).length > a; } };
  }
  const whole = (top, node = top) => { const all = leaves(node), last = all.at(-1); return range(top, all[0], 0, last, last.data.length); };
  const context = { window: { BotsTeamDom: { node: () => null, pick: (english, zh, en) => english ? en : zh } }, Event: class { constructor(type, init) { Object.assign(this, { type }, init); } } };
  vm.createContext(context); vm.runInContext(web('message-selection.js'), context);
  const S = context.window.BotsTeamMessageSelection;
  const composer = (value, start = value.length, end = start) => ({ value, selectionStart: start, selectionEnd: end, events: [], focused: 0,
    setRangeText(text, a, b) { this.value = this.value.slice(0, a) + text + this.value.slice(b); }, setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; }, focus() { this.focused++; }, dispatchEvent(event) { this.events.push(event.type); } });

  test('long passages keep 800 + 300 code points and state the exact number left out', () => {
    assert.deepEqual({ ...S.excerpt('字'.repeat(1200)) }, { text: '字'.repeat(1200), omitted: 0 });
    const chars = Array.from({ length: 1201 }, (_, i) => String.fromCodePoint(0x1F300 + i % 200)), cut = S.excerpt(chars.join(''));
    assert.equal(cut.omitted, 101); assert.equal(cut.text, `${chars.slice(0, 800).join('')}\n（省略 101 字）\n${chars.slice(-300).join('')}`); assert.ok(cut.text.isWellFormed());
    assert.match(S.excerpt('a'.repeat(5000), true).text, /\n\(3900 characters omitted\)\n/);
  });
  test('a quote names its confirmed turn and Bot on every-line-prefixed plain text', () => {
    assert.equal(S.formatQuote({ text: '原文\n\n  第二行', turn: 3, name: '后端' }), '> @第3轮 · 后端：\n> 原文\n>\n>   第二行');
    assert.equal(S.formatQuote({ text: 'hi', turn: 3, name: 'Backend' }, true), '> @turn-3 · Backend:\n> hi');
    for (const turn of [0, -1, NaN, undefined, 1.5, '3']) assert.equal(S.formatQuote({ text: 'x', turn, name: '后端' }), '> 后端：\n> x', String(turn));
    assert.equal(S.formatQuote({ text: 'x', turn: 2, name: '坏\n\n名 字' }), '> @第2轮 · 坏 名 字：\n> x');
    assert.equal(S.formatQuote({ text: 'x', name: '后端', kind: 'side' }), '> 旁问 · 后端：\n> x');
    assert.equal(S.formatQuote({ text: 'x' }), '> 引用：\n> x');
    assert.ok(S.formatQuote({ text: '行\n'.repeat(3000), name: 'B' }).split('\n').every(line => line.startsWith('>')), 'the omission note is quoted too');
  });
  test('inserting keeps every draft character, the leading command and only signals an edit', () => {
    const q = '> B：\n> x', run = (...args) => { const input = composer(...args); S.insertQuote(input, q); assert.deepEqual(input.events, ['input']); assert.equal(input.focused, 1); assert.equal(input.selectionStart, input.selectionEnd); return [input.value, input.value.slice(0, input.selectionStart)]; };
    assert.deepEqual(run(''), [`${q}\n\n`, `${q}\n\n`]);
    assert.deepEqual(run('草稿'), [`草稿\n${q}\n\n`, `草稿\n${q}\n\n`]);
    assert.deepEqual(run('前后', 1), [`前\n${q}\n\n后`, `前\n${q}\n\n`]);
    assert.deepEqual(run('前\n\n后', 1), [`前\n${q}\n\n后`, `前\n${q}\n\n`], 'existing blank lines are reused');
    assert.deepEqual(run('选中的字', 0, 2), [`选中\n${q}\n\n的字`, `选中\n${q}\n\n`], 'selected draft text is not replaced');
    for (const command of ['/compact 保留接口', '/goal 目标\n细节', '/', '  /plan']) assert.equal(run(command, 0)[0], `${command}\n${q}\n\n`);
    assert.equal(run('/Users/me/a.txt 看这个', 0)[0], `${q}\n\n/Users/me/a.txt 看这个`, 'a path is not a command');
  });
  test('a chat title comes from the user, never from the quoted passage', () => {
    assert.equal(S.titleFromDraft('> @第3轮 · 后端：\n> 原文\n\n请改成流式'), '请改成流式');
    assert.equal(S.titleFromDraft('先看\n> 后端：\n> 原文\n\n再改'), '先看\n再改');
    assert.equal(S.titleFromDraft('  > 后端：\n>\n> 原文\n'), '引用回复'); assert.equal(S.titleFromDraft('> B:\n> x', true), 'Quoted reply');
    assert.equal(S.titleFromDraft('😀'.repeat(80)), '😀'.repeat(60)); assert.equal(S.titleFromDraft('a > b\n第二行'), 'a > b\n第二行'); assert.equal(S.titleFromDraft(''), '');
  });
  const reply = (id, ...kids) => h('div', { class: 'chat-card', 'data-message-id': id, 'data-task-id': id }, h('div', { class: 'chat-summary-box' }, h('div', { class: 'chat-summary-content' }, h('div', { class: 'message-markdown' }, ...kids), h('button', {}, '展开全文'))));
  test('only one public container can own a selection', () => {
    const member = (name, text) => h('div', { class: 'team-chat-reply message-markdown', 'data-quote-source': 'member', 'data-quote-name': name }, h('div', { class: 'transcript-speech-body message-markdown' }, text));
    const lead = reply('t1', h('p', {}, '协调开场')), team = h('div', { class: 'chat-card-pipelines' }, h('div', { class: 'team-chat-task' }, '任务名'), member('前端', '前端说'), member('后端', '后端说'));
    const tail = h('div', { class: 'chat-summary-box chat-plan-tail' }, h('div', { class: 'message-markdown' }, '协调收尾'));
    for (const part of [team, tail]) { part.parentElement = lead; lead.childNodes.push(part); }
    const user = h('div', { class: 'chat-user-message' }, h('div', { class: 'chat-user-bubble' }, '用户的话')), other = reply('t2', h('p', {}, '另一条'));
    const detail = h('details', { class: 'member-fold member-fold-reply' }, h('summary', {}, '完整回复'), h('div', { class: 'member-inspector-body message-markdown' }, '完整正文'));
    const trace = h('div', { class: 'member-transcript' }, h('div', { class: 'activity-row activity-thinking' }, '思考'), h('div', { class: 'activity-assistant' }, h('div', { class: 'message-markdown' }, '过程')), h('pre', { class: 'activity-output' }, '工具输出'));
    const diff = h('div', { class: 'diff-line' }, '+ 改动'), side = h('div', {}, h('p', {}, '旁问答案')); S.mark(side, { kind: 'side', name: '协调' });
    const top = h('main', {}, user, lead, other, detail, trace, diff, side), all = leaves(top), at = text => all.find(node => node.data === text);
    const kindOf = (a, b = a) => { const found = S.read(range(top, at(a), 0, at(b), at(b).data.length)); return found && `${found.kind}:${found.text}`; };
    for (const [a, kind] of [['协调开场', 'reply'], ['协调收尾', 'reply'], ['前端说', 'member'], ['后端说', 'member'], ['完整正文', 'detail'], ['旁问答案', 'side']]) assert.equal(kindOf(a), `${kind}:${a}`);
    for (const text of ['用户的话', '任务名', '完整回复', '思考', '过程', '工具输出', '+ 改动', '展开全文']) assert.equal(kindOf(text), null, text);
    for (const [a, b] of [['协调开场', '前端说'], ['前端说', '后端说'], ['协调开场', '协调收尾'], ['协调收尾', '另一条'], ['用户的话', '协调开场']]) assert.equal(kindOf(a, b), null, `${a} → ${b}`);
    assert.equal(S.read(range(top, at('协调收尾'), 0, at('另一条'), 0)).text, '协调收尾', 'a range that only touches the next message');
    S.mark(side, null); assert.equal(kindOf('旁问答案'), null); assert.deepEqual(side.dataset, {});
  });
  test('selected text keeps its lines and code, without controls or workbench notices', () => {
    const body = reply('t', h('p', {}, '一  段\n', h('strong', {}, '重点'), h('br'), '换行'), h('ul', {}, h('li', {}, h('p', {}, '甲')), h('li', {}, '乙')),
      h('div', { class: 'message-code-toolbar' }, h('button', {}, '复制代码')), h('pre', {}, h('code', {}, 'if x:\n    y')), h('div', { class: 'transcript-continuation' }, h('time', {}, '12:00:00')),
      h('table', {}, h('tr', {}, h('th', {}, 'A'), h('th', {}, 'B')), h('tr', {}, h('td', {}, '1'), h('td', {}, '2'))), h('p', {}, h('button', { class: 'message-file-link' }, 'web/app.js'), h('span', { 'aria-hidden': 'true' }, '↓')));
    const markdown = body.childNodes[0].childNodes[0].childNodes[0];
    assert.equal(S.read(whole(body, markdown)).text, '一 段 重点\n换行\n\n甲\n乙\n\nif x:\n    y\n\nA\tB\n1\t2\n\nweb/app.js');
    const code = leaves(body).find(node => node.data.startsWith('if x')); assert.equal(S.read(range(body, code, 6, code, 11)).text, '    y', 'code indentation');
    const notice = reply('n', h('section', { class: 'transcript-speech model-fallback-notice' }, '已切换模型'), h('p', {}, '正文')), words = leaves(notice);
    assert.equal(S.read(range(notice, words[0], 0, words[0], 3)), null); assert.equal(S.read(range(notice, words[0], 0, words[1], 2)), null); assert.equal(S.read(range(notice, words[1], 0, words[1], 2)).text, '正文');
    assert.equal(S.read(range(notice, words[1], 1, words[1], 1)), null, 'nothing covered');
  });
  test('the module stays request-free, uses theme colours only and supports reduced motion', () => {
    assert.doesNotMatch(web('message-selection.js'), /innerHTML|insertAdjacentHTML|fetch\(|localStorage|\.submit\(/);
    const css = web('message-selection.css').replace(/\/\*[\s\S]*?\*\//g, '');
    assert.doesNotMatch(css, /#[0-9a-f]{3,8}\b|\b(?:rgb|hsl|hwb|lab|lch|oklab|oklch|color)a?\(|:\s*(?:white|black|red|blue|gr[ae]y)\b/i);
    const declared = new Set([...web('style.css').matchAll(/(--[\w-]+)\s*:/g)].map(match => match[1]));
    for (const [, name] of css.matchAll(/var\((--[\w-]+)/g)) assert.ok(declared.has(name), name);
    assert.match(css, /prefers-reduced-motion: reduce\) \{ \.message-selection-bar \{ animation: none/);
  });
  test('selection, redraw, dismissal, draft insertion and ⌘K capture in Chromium', { skip: !!process.env.CI || (process.platform === 'linux' && !process.env.DISPLAY && !process.env.WAYLAND_DISPLAY) }, () => {
    const home = fs.mkdtempSync(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-selection-'));
    try {
      const env = { ...process.env, BOTSTEAM_SELECTION_TEST_HOME: home }; delete env.ELECTRON_RUN_AS_NODE;
      const result = spawnSync(require('electron'), [__filename], { cwd: root, env, encoding: 'utf8', timeout: 45000 });
      assert.equal(result.status, 0, result.stderr || String(result.error));
    } finally { fs.rmSync(home, { recursive: true, force: true }); }
  });
}
