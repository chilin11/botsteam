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
test('Todo uses original dock above composer; Bot details remain in right workbench; pending dashboard gone', () => {
  const html=web('index.html'),app=web('app.js'),long=web('long-conversation.js'),css=web('long-conversation.css');
  assert.ok(html.indexOf('id="todo-dock"')<html.indexOf('id="chat-input-text"'));
  assert.match(html,/<div class="composer-inbox">\s*<section class="todo-dock"/);
  assert.match(app,/todoDock\.render\(window\.BotsTeamTodos\.select\(filtered, lists\)\)/);
  assert.match(html,/<aside class="files-drawer"[^]*?id="workbench-member-container"[^]*?<\/aside>/);
  assert.doesNotMatch(html+app+long,/pending-inbox|pendingInbox|task-inline-todo|renderTodos|checklists/);
  assert.doesNotMatch(css,/#todo-dock\s*\{[^}]*display:\s*none/);
});
