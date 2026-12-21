const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const assert = require('node:assert/strict'), {test} = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const source = web('prompts.js');
function fixture() {
  let scope = 'project/conversation', language = 'en';
  const document = {body:{}}; document.activeElement = document.body;
  const control = () => ({focuses:0, listeners:{}, focus(options){this.focuses++;this.options=options;document.activeElement=this;},addEventListener(type,fn){this.listeners[type]=fn;}});
  const title=control(), hide=control(), resume=control(), timeline=control(), hint=control(), listeners={};
  document.getElementById=id=>({'btn-return-question':resume,'chat-timeline':timeline})[id];
  const dialog = {open:false, shows:0, closes:0, querySelector:id=>({h2:title,'#question-dialog-hint':hint,'#btn-defer-question':hide})[id], addEventListener:(type,fn)=>listeners[type]=fn,
    showModal() {this.open=true;this.shows++;}, close() {this.open=false;this.closes++;document.activeElement=document.body;}};
  const questions={hidden:true,children:[]}, pending=new Map(), context={window:{},document};
  vm.createContext(context);vm.runInContext(source,context);
  const prompts = context.window.BotsTeamPrompts;
  const controller = new prompts.QuestionDialog(dialog, questions, {scope:()=>scope,language:()=>language,pending:id=>pending.get(id)});
  const render = (ids,all=ids,run='run') => {
    pending.clear();for (const id of all) pending.set(id,{id,project_id:'p',task_id:'t',run_id:run});
    questions.hidden=!ids.length;questions.children=ids.map(requestId=>({dataset:{requestId}}));controller.refresh();
  };
  return {document,dialog,title,hide,resume,timeline,listeners,controller,prompts,render,scope:value=>scope=value,language:value=>language=value};
}
test('first question is modal; View conversation and Escape defer only on request; return reopens original', () => {
  const f=fixture();assert.equal(f.dialog.shows,0);assert.equal(f.resume.hidden,true);
  f.render(['a']);assert.equal(f.dialog.open,true);assert.equal(f.title.textContent,'Question from your Bot');assert.equal(f.title.options.preventScroll,true);
  for(let i=0;i<5;i++)f.render(['a']);assert.equal(f.dialog.shows,1);assert.equal(f.title.focuses,1);
  f.hide.listeners.click();assert.equal(f.dialog.open,false);assert.equal(f.document.activeElement,f.resume);assert.equal(f.resume.hidden,false);
  f.language('zh');f.render(['a']);assert.equal(f.title.textContent,'Bot 的问题');assert.equal(f.resume.textContent,'返回待答问题');assert.equal(f.dialog.shows,1);
  f.resume.listeners.click();assert.equal(f.dialog.open,true);assert.equal(f.resume.hidden,true);assert.equal(f.document.activeElement,f.title);
  const event={preventDefault(){this.prevented=true;}};f.listeners.cancel(event);assert.equal(event.prevented,true);assert.equal(f.dialog.open,false);
  f.render([]);assert.equal(f.resume.hidden,true);assert.equal(f.document.activeElement,f.timeline);
  f.render(['b']);assert.equal(f.dialog.open,true);f.controller.reset();assert.equal(f.dialog.open,false);assert.equal(f.resume.hidden,true);
});
test('concurrent questions join a deferred stack; reorders, settlements and snapshots never steal reading focus', () => {
  const f=fixture();f.render(['a']);f.hide.listeners.click();f.timeline.focus();
  f.render(['b','a']);assert.equal(f.resume.textContent,'Return to questions (2)');f.render(['a','b']);f.render(['b']);
  assert.equal(f.resume.textContent,'Return to question');assert.equal(f.document.activeElement,f.timeline);assert.equal(f.dialog.shows,1);
  f.render(['c']);assert.equal(f.dialog.shows,2,'disjoint new question, no intervening empty snapshot');assert.equal(f.resume.hidden,true);
  f.hide.listeners.click();f.render(['c'],['c'],'retry');assert.equal(f.dialog.shows,3,'a new Run never inherits the old deferral');
});
test('other scopes are independent; an offscreen question cannot leave a stale return action', () => {
  const f=fixture();f.render(['a']);f.hide.listeners.click();
  f.scope('project/other');f.render([],['a']);assert.equal(f.resume.hidden,true);assert.equal(f.dialog.open,false);
  f.render(['b'],['a','b']);assert.equal(f.dialog.open,true);f.scope('project/conversation');f.render(['a'],['a','b']);assert.equal(f.dialog.open,false);assert.equal(f.resume.hidden,false);
  f.scope('project/other');f.render(['b']);f.scope('project/conversation');f.render([],['b']);assert.equal(f.resume.hidden,true);assert.equal(f.dialog.open,false);
  f.render(['a']);assert.equal(f.dialog.open,true,'offscreen settlement cleared the old mark');
  assert.doesNotMatch(source,/\bfetch\s*\(|\/api\/|innerHTML|cloneNode|\.inert\s*=/);
});
test('approval display keeps full redacted resource/reason and actual owner; no combined action', () => {
  const f=fixture(),ref={title:{},resource:{},card:{dataset:{}},attribution:{},reason:{}};
  f.prompts.describeApproval(ref,{employee_id:'bot',task_id:'task',capability:'file_read',resource:'/project/src/file.js',reason:'Inspect contract'},{root:'/project',capability:'Read files',name:'Engineer',taskTitle:'Actual task'});
  assert.equal(ref.resource.textContent,'src/file.js');assert.equal(ref.resource.title,'/project/src/file.js');assert.equal(ref.reason.textContent,'Inspect contract');assert.equal(ref.card.dataset.taskId,'task');assert.equal(ref.attribution.textContent,'Engineer · Actual task');
});
// Typing, IME composition and approvals: a richer fixture with a composer, timers and a dock.
function typingFixture({approvals = false} = {}) {
  let now = 1000, scope = 'project/conversation', pendingApprovals = approvals;
  const timers = [], listeners = {}, document = {body:{tagName:'BODY'}, addEventListener:(type, fn) => { listeners[type] = fn; }};
  document.activeElement = document.body;
  const control = (tag = 'BUTTON') => ({tagName:tag, focuses:0, listeners:{}, focus(options){this.focuses++;this.options=options;document.activeElement=this;}, addEventListener(type,fn){this.listeners[type]=fn;}});
  const composer = control('TEXTAREA'), title = control('H2'), hide = control(), resume = control(), timeline = control('DIV'), hint = control('P');
  const dock = {children:[], insertBefore(child){this.children.push(child);child.parentNode=this;}}, approvalsBanner = {parentNode:dock};
  const questions = {hidden:true, children:[], parentNode:null, nextSibling:null, contains:n=>n===questions, classList:{toggle(cls,on){questions.docked=on;}}};
  const dialog = {open:false, shows:0, contains:() => false, querySelector:id=>({h2:title,'#question-dialog-hint':hint,'#btn-defer-question':hide})[id], addEventListener:(type,fn)=>dialog[type]=fn,
    showModal(){this.open=true;this.shows++;}, close(){this.open=false;document.activeElement=document.body;}, insertBefore(child){child.parentNode=dialog;}};
  questions.parentNode = dialog;
  document.getElementById = id => ({'btn-return-question':resume,'chat-timeline':timeline})[id];
  const pending = new Map(), context = {window:{}, document, setTimeout:(fn, ms) => { const t = {fn, at: now + ms, live: true}; timers.push(t); return t; }, clearTimeout: t => { if (t) t.live = false; }};
  vm.createContext(context); vm.runInContext(source, context);
  const controller = new context.window.BotsTeamPrompts.QuestionDialog(dialog, questions, {scope:()=>scope, language:()=>'en', pending:id=>pending.get(id), now:()=>now, approvals:()=>pendingApprovals, dock:()=>({parent:dock, before:approvalsBanner})});
  const render = ids => { pending.clear(); for (const id of ids) pending.set(id, {id, project_id:'p', task_id:'t', run_id:'run'}); questions.hidden = !ids.length; questions.children = ids.map(requestId => ({dataset:{requestId}})); controller.refresh(); };
  const advance = ms => { now += ms; for (const t of timers.filter(t => t.live && t.at <= now)) { t.live = false; t.fn(); } };
  const type = () => { document.activeElement = composer; listeners.keydown({target:composer}); };
  return {controller, dialog, composer, title, hide, resume, timeline, questions, dock, listeners, render, advance, type, document, timers,
    setApprovals:v=>{pendingApprovals=v;}, now:()=>now};
}
test('typing in the composer holds a new question once: count on the return button, modal after a 1.5 s pause', () => {
  const f = typingFixture();
  f.type(); f.render(['a']);
  assert.equal(f.dialog.shows, 0, 'no modal while the user is typing'); assert.equal(f.document.activeElement, f.composer, 'focus stays in the composer');
  assert.equal(f.resume.hidden, false); assert.equal(f.resume.textContent, 'Return to question');
  f.advance(700); f.type(); f.render(['a', 'b']); assert.equal(f.resume.textContent, 'Return to questions (2)'); assert.equal(f.dialog.shows, 0);
  f.advance(1400); assert.equal(f.dialog.shows, 0, 'keys within 1.5 s keep holding');
  f.advance(200); assert.equal(f.dialog.shows, 1, 'opens after 1.5 s without a key'); assert.equal(f.resume.hidden, true); assert.equal(f.document.activeElement, f.title);
  // Escape gives focus back to the composer, not to some other control.
  f.dialog.cancel({preventDefault(){}}); assert.equal(f.dialog.open, false); assert.equal(f.document.activeElement, f.composer); assert.equal(f.resume.hidden, false);
});
test('continuous typing is held at most 3 s; an IME composition is never cut and opens at compositionend', () => {
  const f = typingFixture(); f.type(); f.render(['a']);
  for (let i = 0; i < 5; i++) { f.advance(500); f.type(); }
  assert.equal(f.dialog.shows, 0); f.advance(500); assert.equal(f.dialog.shows, 1, 'the 3 s cap opens it even while typing');
  const ime = typingFixture(); ime.document.activeElement = ime.composer; ime.listeners.compositionstart({target:ime.composer}); ime.render(['a']);
  ime.advance(5000); ime.controller.refresh(); assert.equal(ime.dialog.shows, 0, 'composition in progress keeps the candidate window and focus');
  assert.equal(ime.document.activeElement, ime.composer); assert.equal(ime.resume.hidden, false);
  ime.listeners.compositionend({target:ime.composer}); assert.equal(ime.dialog.shows, 1, 'opens once the composition ends, past the cap');
  const click = typingFixture(); click.type(); click.render(['a']); click.resume.listeners.click(); assert.equal(click.dialog.shows, 1, 'the return button opens it at once');
  const away = typingFixture(); away.type(); away.render(['a']); away.document.activeElement = away.timeline; away.controller.refresh(); assert.equal(away.dialog.shows, 1, 'leaving the field ends the hold');
  const idle = typingFixture(); idle.document.activeElement = idle.composer; idle.render(['a']); assert.equal(idle.dialog.shows, 1, 'a focused but idle composer is not held');
});
test('with a pending approval the question docks inline above the composer, never as a modal over the approval', () => {
  const f = typingFixture({approvals:true}); f.render(['a']);
  assert.equal(f.dialog.shows, 0); assert.equal(f.questions.parentNode, f.dock); assert.equal(f.questions.docked, true); assert.equal(f.resume.hidden, true);
  f.setApprovals(false); f.render(['a', 'b']); assert.equal(f.dialog.shows, 0, 'once inline it stays inline'); assert.equal(f.questions.parentNode, f.dock);
  f.render([]); f.render(['c']); assert.equal(f.dialog.shows, 1, 'a fresh stack without approvals is modal again'); assert.equal(f.questions.parentNode, f.dialog); assert.equal(f.questions.docked, false);
  // An approval arriving while the modal is open moves the questions inline and closes it.
  f.setApprovals(true); f.controller.refresh(); assert.equal(f.dialog.open, false); assert.equal(f.questions.parentNode, f.dock);
  f.controller.reset(); assert.equal(f.questions.parentNode, f.dialog, 'leaving the chat puts the stack back');
});
test('Todo uses original dock above composer; Bot details remain in right workbench; pending dashboard gone', () => {
  const html=web('index.html'),app=web('app.js'),long=web('long-conversation.js'),css=web('long-conversation.css');
  assert.ok(html.indexOf('id="todo-dock"')<html.indexOf('id="chat-input-text"'));
  assert.match(html,/<div class="composer-inbox">\s*<section class="todo-dock"/);
  assert.match(app,/todoDock\.render\(window\.BotsTeamTodos\.select\(filtered, lists\)\)/);
  assert.match(html,/<aside class="files-drawer"[^]*?id="workbench-member-container"[^]*?<\/aside>/);
  assert.doesNotMatch(html+app+long,/pending-inbox|pendingInbox|task-inline-todo|renderTodos|checklists/);
  assert.doesNotMatch(css,/#todo-dock\s*\{[^}]*display:\s*none/);
});
