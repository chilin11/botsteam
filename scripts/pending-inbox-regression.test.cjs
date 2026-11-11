const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');
const source = fs.readFileSync(path.join(__dirname, '../web/pending-inbox.js'), 'utf8');
const css = fs.readFileSync(path.join(__dirname, '../web/pending-inbox.css'), 'utf8');
const tick = () => new Promise(resolve => setImmediate(resolve));

// A bounded VM DOM, not a browser/native-dialog conformance test. Source moves
// blur descendants; observers receive only mutations inside their actual roots.
class Element {
  constructor(document, tag = 'div', nodeType = 1) {
    this.ownerDocument = document; this.tagName = tag; this.nodeType = nodeType;
    this.parentNode = null; this.childNodes = []; this.attributes = {}; this.listeners = {};
    this._text = ''; this.disabled = false; this.open = false; this.value = '';
    this.selectionStart = 0; this.selectionEnd = 0; this.selectionDirection = 'none';
    this.scrollTop = 0; this.top = 0; this.moves = 0; this.textWrites = 0; this.focusCalls = [];
    this.dataset = new Proxy({}, {set: (target, key, value) => {
      target[key] = String(value);
      this.setAttribute('data-' + key.replace(/[A-Z]/g, letter => '-' + letter.toLowerCase()), value);
      return true;
    }});
    const update = (name, on) => {
      const classes = new Set(this.className.split(/\s+/).filter(Boolean));
      if (on) classes.add(name); else classes.delete(name);
      this.className = [...classes].join(' ');
    };
    this.classList = {
      add: name => update(name, true), remove: name => update(name, false),
      contains: name => this.className.split(/\s+/).includes(name),
      toggle: (name, on) => update(name, on === undefined ? !this.classList.contains(name) : on)
    };
  }
  get children() { return this.childNodes.filter(child => child.nodeType === 1); }
  get className() { return this.getAttribute('class') || ''; }
  set className(value) { this.setAttribute('class', value); }
  get hidden() { return this.getAttribute('hidden') !== null; }
  set hidden(value) { if (value) this.setAttribute('hidden', ''); else this.removeAttribute('hidden'); }
  get nextSibling() { return this.parentNode?.childNodes[this.parentNode.childNodes.indexOf(this) + 1] || null; }
  get textContent() { return this._text + this.childNodes.map(child => child.textContent).join(''); }
  set textContent(value) {
    this.replaceChildren(); this._text = String(value); this.textWrites++;
    this.ownerDocument.notify({type: 'childList', target: this});
  }
  setAttribute(name, value) {
    this.attributes[name] = String(value);
    this.ownerDocument.notify({type: 'attributes', attributeName: name, target: this});
  }
  getAttribute(name) { return Object.hasOwn(this.attributes, name) ? this.attributes[name] : null; }
  removeAttribute(name) {
    if (!Object.hasOwn(this.attributes, name)) return;
    delete this.attributes[name]; this.ownerDocument.notify({type: 'attributes', attributeName: name, target: this});
  }
  contains(child) { return child === this || this.childNodes.some(node => node.contains(child)); }
  appendChild(child) { return this.insertBefore(child, null); }
  append(...children) { children.forEach(child => this.appendChild(child)); }
  insertBefore(child, before) {
    if (child === before) return child;
    if (child.parentNode) child.moves++;
    child.remove();
    const index = before ? this.childNodes.indexOf(before) : this.childNodes.length;
    assert.ok(index >= 0); this.childNodes.splice(index, 0, child); child.parentNode = this;
    this.ownerDocument.notify({type: 'childList', target: this}); return child;
  }
  remove() {
    if (!this.parentNode) return;
    const parent = this.parentNode;
    if (this.contains(this.ownerDocument.activeElement)) this.ownerDocument.activeElement = this.ownerDocument.body;
    parent.childNodes.splice(parent.childNodes.indexOf(this), 1); this.parentNode = null;
    this.ownerDocument.notify({type: 'childList', target: parent});
  }
  replaceChildren(...children) { [...this.childNodes].forEach(child => child.remove()); this._text = ''; this.append(...children); }
  querySelectorAll(selector) {
    assert.match(selector, /^\.[\w-]+$/);
    return this.children.flatMap(child => [...(child.classList.contains(selector.slice(1)) ? [child] : []), ...child.querySelectorAll(selector)]);
  }
  addEventListener(name, fn) { (this.listeners[name] ||= new Set()).add(fn); }
  removeEventListener(name, fn) { this.listeners[name]?.delete(fn); }
  dispatch(name, event = {}) {
    event.preventDefault ||= function () { this.defaultPrevented = true; };
    for (const fn of this.listeners[name] || []) fn(event);
    return event;
  }
  focus(options) {
    if (this.disabled) return;
    for (let el = this; el; el = el.parentNode) if (el.hidden || (el.tagName === 'dialog' && !el.open)) return;
    this.focusCalls.push(options); this.ownerDocument.activeElement = this;
  }
  click() { if (!this.disabled) { this.focus(); return this.dispatch('click'); } }
  setSelectionRange(start, end, direction = 'none') { this.selectionStart = start; this.selectionEnd = end; this.selectionDirection = direction; }
  getBoundingClientRect() { return {top: this.top}; }
  showModal() {
    assert.equal(this.tagName, 'dialog'); assert.ok(this.parentNode); this.open = true;
    this.beforeModal = this.ownerDocument.activeElement; this.showCount = (this.showCount || 0) + 1;
  }
  close() {
    if (!this.open) return;
    this.open = false; this.beforeModal?.focus({preventScroll: true});
    queueMicrotask(() => this.dispatch('close'));
  }
  escape() { if (!this.dispatch('cancel').defaultPrevented) this.close(); }
}

function fixture({observer = true, populated = true, language = 'zh'} = {}) {
  const document = {observers: [], deliveries: 0};
  document.notify = record => {
    for (const observer of document.observers) {
      if (observer.targets.some(({target, config}) => (target === record.target || (config.subtree && target.contains(record.target))) &&
          (record.type === 'childList' ? config.childList : config.attributes && config.attributeFilter.includes(record.attributeName)))) {
        observer.records.push(record);
        if (!observer.queued) {
          observer.queued = true;
          queueMicrotask(() => {
            observer.queued = false;
            if (!observer.records.length) return;
            assert.ok(++document.deliveries < 100, 'observer cannot self-trigger indefinitely');
            const records = observer.records.splice(0); observer.callback(records);
          });
        }
      }
    }
  };
  document.body = new Element(document, 'body'); document.activeElement = document.body;
  document.createElement = tag => new Element(document, tag);
  document.createComment = () => new Element(document, '#comment', 8);
  const make = (tag, cls, value) => {
    const el = document.createElement(tag); el.className = cls;
    if (value !== undefined) el.textContent = value;
    return el;
  };
  const outer = make('div', 'composer-inbox'), host = make('div', ''), questions = make('section', 'question-stack');
  const middle = make('div', 'unrelated'), approvals = make('section', 'approval-floating-container composer-approvals');
  const approvalInbox = make('div', 'approval-inbox'), composer = make('textarea', 'composer-input');
  outer.append(host, questions, middle, approvals); approvals.appendChild(approvalInbox); document.body.append(outer, composer);
  composer.value = 'untouched composer draft'; composer.setSelectionRange(2, 9, 'backward'); composer.scrollTop = 12; composer.focus();
  let scope = 'project-A/thread-A', lang = language;
  const calls = {question: 0, approval: 0};
  function addQuestion(id = 'q1', owner = 'Leader') {
    const card = make('article', 'question-card');
    Object.assign(card.dataset, {requestId: id, taskId: `task-${id}`, employeeId: 'leader', ownerName: owner, type: 'question'});
    const name = make('strong', '', 'Text is not metadata: 99 questions'), input = make('textarea', 'question-input');
    const button = make('button', 'question-option', 'Answer only this question');
    const error = make('p', 'question-error', '');
    button.addEventListener('click', () => { calls.question++; button.disabled = true; card.setAttribute('aria-busy', 'true'); });
    card.append(name, input, button, error); questions.appendChild(card); questions.hidden = false;
    return {card, input, button, error};
  }
  function addApproval(id = 'a1', owner = 'Frontend') {
    const card = make('div', 'approval-card');
    Object.assign(card.dataset, {requestId: id, taskId: `task-${id}`, ownerName: owner});
    const resource = make('code', 'approval-resource', 'literal command\n' + 'long/path/'.repeat(40));
    const attribution = make('small', 'approval-attribution', `${owner} · Task ${id} · once`);
    const button = make('button', 'approval-btn-allow', 'Allow once'), error = make('span', 'approval-error', '');
    button.addEventListener('click', () => { calls.approval++; button.disabled = true; card.setAttribute('aria-busy', 'true'); });
    card.append(resource, attribution, button, error); approvalInbox.appendChild(card); approvals.classList.add('active');
    return {card, resource, button, error};
  }
  questions.hidden = true;
  const q = populated ? addQuestion() : null, a = populated ? addApproval() : null;
  const window = {};
  if (observer) window.MutationObserver = class {
    constructor(callback) { this.callback = callback; this.records = []; this.targets = []; document.observers.push(this); }
    observe(target, config) { this.targets.push({target, config}); }
    disconnect() { this.targets = []; this.records = []; this.disconnected = true; }
  };
  const context = {window, document, fetch() { throw new Error('A DOM wrapper must never request data'); }};
  vm.createContext(context); vm.runInContext(source, context);
  const inbox = new window.BotsTeamPendingInbox(host, {questions, approvals, language: () => lang, scope: () => scope});
  return {inbox, context, document, host, outer, questions, middle, approvals, approvalInbox, composer, q, a, calls, addQuestion, addApproval,
    language: value => { lang = value; }, scope: value => { scope = value; }};
}
const selection = el => [el.value, el.selectionStart, el.selectionEnd, el.selectionDirection, el.scrollTop];

test('one compact, metadata-only entry; original inboxes move once and requests never auto-open/focus', async () => {
  const f = fixture(), {inbox} = f, button = inbox.button;
  assert.equal(button.textContent, '待你处理 · Leader 1 个问题 · Frontend 1 项授权');
  assert.equal(inbox.dialog.open, false); assert.equal(f.document.activeElement, f.composer);
  assert.equal(inbox.groups[0].source, f.questions); assert.equal(inbox.groups[1].source, f.approvals);
  assert.equal(f.q.card.parentNode, f.questions); assert.equal(f.a.card.parentNode, f.approvalInbox);
  assert.equal(f.questions.moves, 1); assert.equal(f.approvals.moves, 1);
  f.addQuestion('q2', '<img src=x onerror=alert(1)>'); await tick();
  assert.match(button.textContent, /<img src=x onerror=alert\(1\)> 1 个问题/);
  assert.equal(inbox.dialog.open, false); assert.equal(f.document.activeElement, f.composer);
  assert.equal(inbox.total, 3); assert.equal(inbox.button, button);
  assert.equal(inbox.status.getAttribute('aria-live'), 'polite');
  assert.equal(f.questions.moves, 1); assert.equal(f.approvals.moves, 1);
});

test('explicit dialog, independent source buttons, stable drafts/selections/focus/scroll on refresh and close', async () => {
  const f = fixture(), {inbox} = f, composerState = selection(f.composer);
  inbox.button.click(); assert.equal(inbox.dialog.open, true); assert.equal(inbox.dialog.showCount, 1);
  assert.equal(f.document.activeElement, inbox.closeButton); assert.equal(inbox.button.getAttribute('aria-expanded'), 'true');
  assert.equal(f.a.resource.textContent.length > 300, true); assert.equal(inbox.dialog.contains(f.a.resource), true);
  f.q.input.value = 'draft without input event'; f.q.input.setSelectionRange(1, 12, 'backward'); f.q.input.scrollTop = 22;
  f.q.input.focus(); inbox.scroller.scrollTop = 175;
  const draft = selection(f.q.input), moves = f.q.card.moves;
  f.addQuestion('q2', 'Backend'); await tick();
  for (let i = 0; i < 5; i++) inbox.refresh();
  assert.equal(f.document.activeElement, f.q.input); assert.deepEqual(selection(f.q.input), draft);
  assert.equal(inbox.scroller.scrollTop, 175); assert.equal(f.q.card.moves, moves);
  inbox.closeButton.click(); await tick();
  assert.equal(inbox.dialog.open, false); assert.equal(f.document.activeElement, inbox.button);
  assert.equal(inbox.button.focusCalls.at(-1).preventScroll, true);
  assert.deepEqual(selection(f.composer), composerState); assert.deepEqual(selection(f.q.input), draft);
  inbox.button.click(); assert.equal(inbox.scroller.scrollTop, 175); assert.equal(f.questions.moves, 1);
  inbox.dialog.escape(); await tick(); assert.equal(inbox.dialog.open, false); assert.equal(f.document.activeElement, inbox.button);
});

test('business click/busy/uncertain/error cannot decrement counts; only actual source removals do', async () => {
  const f = fixture(), {inbox} = f; inbox.button.click();
  f.q.button.click(); await tick();
  assert.deepEqual(f.calls, {question: 1, approval: 0}); assert.equal(inbox.total, 2);
  assert.equal(f.q.card.getAttribute('aria-busy'), 'true'); assert.equal(f.q.button.disabled, true);
  f.q.card.setAttribute('data-uncertain', 'true'); f.q.error.textContent = 'Unconfirmed answer; refresh before retry';
  f.a.button.click(); f.a.error.textContent = 'Denied by server; request is still pending'; await tick();
  assert.deepEqual(f.calls, {question: 1, approval: 1}); assert.equal(inbox.total, 2);
  assert.equal(inbox.dialog.contains(f.q.error), true); assert.equal(inbox.dialog.contains(f.a.error), true);
  f.q.card.remove(); f.questions.hidden = true; await tick(); assert.equal(inbox.total, 1);
  f.a.card.remove(); await tick(); assert.equal(inbox.total, 0); assert.equal(f.host.hidden, true);
  assert.equal(inbox.dialog.open, true); assert.equal(inbox.empty.hidden, false);
  assert.equal(inbox.status.textContent, '暂无待处理事项。');
  inbox.closeButton.click(); await tick(); assert.equal(inbox.dialog.open, false);
  assert.equal(f.document.body.getAttribute('inert'), null, 'wrapper never leaves body inert');
});

test('many items use typed counts but every real card remains in the single panel; language is keyed', async () => {
  const f = fixture({language: 'en'}), {inbox} = f, entry = inbox.button;
  for (let i = 2; i <= 12; i++) f.addQuestion(`q${i}`, `Bot ${i}`);
  for (let i = 2; i <= 5; i++) f.addApproval(`a${i}`, `Approver ${i}`);
  await tick(); assert.equal(entry.textContent, 'Needs you · 12 questions · 5 approvals');
  inbox.button.click(); assert.equal(inbox.dialog.querySelectorAll('.question-card').length, 12);
  assert.equal(inbox.dialog.querySelectorAll('.approval-card').length, 5);
  f.language('zh'); inbox.refresh(); assert.equal(inbox.button, entry);
  assert.equal(entry.textContent, '待你处理 · 12 个问题 · 5 项授权'); assert.equal(inbox.closeButton.textContent, '关闭');
  assert.equal(inbox.groups[0].heading.textContent, '问题 · 12');
});

test('counts respect source hidden/active and hidden actual cards, never button text or stale inactive DOM', async () => {
  const f = fixture(), {inbox} = f;
  f.questions.hidden = true; await tick(); assert.equal(inbox.total, 1);
  f.approvals.classList.remove('active'); await tick(); assert.equal(inbox.total, 0); assert.equal(f.host.hidden, true);
  f.questions.hidden = false; f.q.card.hidden = true; f.approvals.classList.add('active'); await tick(); assert.equal(inbox.total, 1);
  f.q.card.hidden = false; f.a.card.hidden = true; await tick(); assert.equal(inbox.total, 1);
  assert.equal(inbox.button.textContent, '待你处理 · Leader 1 个问题');
});

test('one bounded observer, no self-induced mutations, stable entry/live nodes on idempotent refresh', async () => {
  const f = fixture(), {inbox, document} = f; await tick();
  assert.equal(document.observers.length, 1); const observer = document.observers[0];
  assert.deepEqual(observer.targets.map(item => item.target), [f.questions, f.approvals]);
  assert.ok(observer.targets.every(item => item.config.subtree && item.config.childList));
  const entryWrites = inbox.button.textWrites, statusWrites = inbox.status.textWrites;
  for (let i = 0; i < 8; i++) inbox.refresh(); await tick();
  assert.equal(inbox.button.textWrites, entryWrites); assert.equal(inbox.status.textWrites, statusWrites);
  assert.equal(document.deliveries, 0, 'wrapper refresh never mutates observed inboxes');
  f.addQuestion('new', 'Backend'); await tick(); assert.equal(document.deliveries, 1); assert.equal(inbox.total, 3);
  f.a.error.textContent = 'Still pending'; await tick(); assert.equal(document.deliveries, 2);
  await tick(); assert.equal(document.deliveries, 2, 'no observer feedback loop');
});

test('explicit refresh supports environments without MutationObserver', () => {
  const f = fixture({observer: false, populated: false}), {inbox} = f;
  assert.equal(f.host.hidden, true); f.addQuestion(); assert.equal(f.host.hidden, true);
  inbox.refresh(); assert.equal(inbox.total, 1); assert.equal(f.host.hidden, false);
  assert.equal(inbox.dialog.open, false); assert.equal(f.document.activeElement, f.composer);
  f.questions.replaceChildren(); f.questions.hidden = true; inbox.refresh(); assert.equal(f.host.hidden, true);
});

test('scope change closes and barriers observer/late cards until host has re-rendered BOTH filtered sources', async () => {
  const f = fixture(), {inbox} = f; inbox.button.click(); f.q.input.value = 'kept in business storage';
  const oldQ = f.q.card, oldA = f.a.card;
  f.scope('project-A/thread-B'); f.addQuestion('late-old', 'Old Bot'); await tick();
  assert.equal(inbox.dialog.open, false); assert.equal(inbox.suspended, true); assert.equal(f.host.hidden, true);
  assert.equal(f.questions.contains(oldQ), true); assert.equal(f.approvalInbox.contains(oldA), true);
  f.addApproval('late-approval', 'Old Frontend'); await tick();
  inbox.button.dispatch('click'); assert.equal(inbox.dialog.open, false); assert.equal(f.host.hidden, true);
  // Host re-filters both containers; it may retain detached rows/drafts in its Maps.
  f.questions.replaceChildren(); f.approvalInbox.replaceChildren(); f.approvals.classList.remove('active');
  const newQ = f.addQuestion('new-scope', 'New Leader'); await tick(); assert.equal(f.host.hidden, true);
  inbox.refresh(); assert.equal(inbox.suspended, false); assert.equal(inbox.total, 1);
  assert.equal(inbox.button.textContent, '待你处理 · New Leader 1 个问题'); inbox.button.click();
  assert.equal(inbox.dialog.contains(oldQ), false); assert.equal(inbox.dialog.contains(oldA), false);
  assert.equal(inbox.dialog.contains(newQ.card), true); assert.equal(f.q.input.value, 'kept in business storage');
  inbox.reset(); await tick(); assert.equal(inbox.dialog.open, false); assert.equal(f.questions.contains(newQ.card), true);
  assert.equal(f.host.hidden, true); inbox.refresh(); assert.equal(f.host.hidden, false);
});

test('a changed scope first discovered by explicit refresh still closes before exposing any stale DOM', async () => {
  const f = fixture({observer: false}), {inbox} = f; inbox.button.click(); f.scope('project-B/thread-C');
  inbox.refresh(); await tick(); assert.equal(inbox.dialog.open, false); assert.equal(inbox.suspended, true);
  assert.equal(f.host.hidden, true); assert.equal(f.q.card.parentNode, f.questions);
  f.questions.replaceChildren(); f.approvalInbox.replaceChildren(); f.questions.hidden = true; f.approvals.classList.remove('active');
  inbox.refresh(); assert.equal(inbox.total, 0); assert.equal(inbox.suspended, false);
});

test('category jumps scroll only the panel and focus its category heading', () => {
  const f = fixture(), {inbox} = f; inbox.button.click(); inbox.scroller.scrollTop = 40;
  inbox.scroller.top = 100; inbox.groups[1].heading.top = 350;
  inbox.groups[1].jump.click(); assert.equal(inbox.scroller.scrollTop, 290);
  assert.equal(f.document.activeElement, inbox.groups[1].heading);
  assert.equal(inbox.groups[1].heading.focusCalls.at(-1).preventScroll, true);
  assert.equal(f.composer.scrollTop, 12); assert.equal(f.outer.scrollTop, 0);
});

test('destroy restores exact source placement/state and removes only its own nodes/listeners/observer', async () => {
  const f = fixture(), {inbox} = f; f.q.input.value = 'preserve'; inbox.button.click();
  inbox.destroy(); await tick(); assert.equal(f.document.observers[0].disconnected, true);
  assert.deepEqual(f.outer.children, [f.host, f.questions, f.middle, f.approvals]);
  assert.equal(f.q.card.parentNode, f.questions); assert.equal(f.a.card.parentNode, f.approvalInbox);
  assert.equal(f.q.input.value, 'preserve'); assert.equal(inbox.dialog.parentNode, null); assert.equal(inbox.status.parentNode, null);
  assert.equal(f.host.children.length, 0); assert.equal(f.host.hidden, false); assert.equal(f.host.classList.contains('pending-inbox'), false);
  inbox.refresh(); inbox.reset(); inbox.destroy(); assert.equal(f.questions.children.length, 1);
});

test('module has no business API/data source, clones or HTML injection; scoped CSS removes nested reading caps', () => {
  assert.doesNotMatch(source, /\bfetch\s*\(|XMLHttpRequest|innerHTML|insertAdjacentHTML|cloneNode|\/api\/|\.inert\s*=/);
  assert.match(source, /\.showModal\(\)/); assert.doesNotMatch(source, /addEventListener\(["']keydown/);
  assert.match(css, /\.pending-inbox-dialog :is\(\.question-stack, \.approval-floating-container, #approval-inbox\)[^{]*\{[^}]*max-height: none; overflow: visible/s);
  assert.match(css, /\.pending-inbox-dialog \.approval-resource\s*\{[^}]*max-height: none; overflow: visible/s);
  assert.match(css, /\.pending-inbox-dialog \.pending-inbox-scroll\s*\{[^}]*overflow: auto/s);
  assert.match(css, /max-width: 480px/); assert.match(css, /max-height: 520px/);
});

test('real question Inbox metadata, uncertain answer/retry and ACK keep their original card/draft semantics', async () => {
  const f = fixture({populated: false}), {inbox} = f;
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/questions.js'), 'utf8'), f.context);
  const q = {id: 'real-q', task_id: 'task-q', run_id: 'run-q', project_id: 'p', employee_id: 'leader', status: 'pending', question: 'Choose', options: [{label: 'One'}, {label: 'Two'}]};
  const calls = []; let recover = false, accepted = false;
  const business = new f.context.window.BotsTeamQuestions.Inbox(f.questions, {
    language: () => 'en', project: () => 'p', visible: () => true, name: () => 'Leader',
    fetch: async (url, options) => {
      calls.push({url, options});
      if (options ? !accepted : !recover) throw new Error('Offline fixture');
      return {ok: true, json: async () => options ? {...q, status: 'answered'} : [q]};
    }
  });
  business.event({type: 'question_pending', task_id: q.task_id, run_id: q.run_id, payload: JSON.stringify(q)}); await tick();
  const ref = business.rows.get(q.id);
  assert.deepEqual(JSON.parse(JSON.stringify(ref.card.dataset)), {requestId: 'real-q', taskId: 'task-q', employeeId: 'leader', ownerName: 'Leader', type: 'question'});
  assert.equal(inbox.total, 1); inbox.button.click(); ref.buttons[q.options.length].click();
  ref.input.value = 'keep this custom answer'; ref.input.setSelectionRange(2, 10, 'backward');
  const draft = selection(ref.input);
  await business.answer(q, {choice_index: 0}); await tick();
  assert.equal(ref.uncertain, true); assert.equal(ref.input.disabled, true); assert.equal(inbox.total, 1);
  assert.equal(business.rows.get(q.id), ref); assert.match(ref.error.textContent, /not resent/);
  await business.answer(q, {choice_index: 1}); assert.equal(calls.filter(call => call.options).length, 1, 'no uncertain replay');
  recover = true; await business.refresh(); await tick();
  assert.equal(ref.uncertain, false); assert.equal(ref.input.disabled, false); assert.equal(business.rows.get(q.id), ref);
  assert.deepEqual(selection(ref.input), draft); assert.equal(f.questions.moves, 1);
  accepted = true; await business.answer(q, {choice_index: 1}); await tick();
  assert.equal(inbox.total, 0); assert.equal(f.host.hidden, true); assert.equal(business.items.size, 0);
  assert.equal(calls.filter(call => call.options).length, 2); assert.equal(inbox.dialog.open, true);
});
