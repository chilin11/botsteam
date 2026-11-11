const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
const assert = require('node:assert/strict'), {test} = require('node:test');
const web = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const source = web('prompts.js');
function fixture() {
  let scope = 'project/conversation', language = 'en';
  const title = {focuses:0, focus(options) {this.focuses++;this.options=options;}}, listeners = {};
  const dialog = {open:false, shows:0, closes:0, querySelector:()=>title, addEventListener:(type,fn)=>listeners[type]=fn,
    showModal() {this.open=true;this.shows++;}, close() {this.open=false;this.closes++;}};
  const questions = {hidden:true}, context = {window:{}};
  vm.createContext(context);vm.runInContext(source,context);
  const prompts = context.window.BotsTeamPrompts;
  const controller = new prompts.QuestionDialog(dialog, questions, {scope:()=>scope,language:()=>language});
  return {dialog,questions,title,listeners,controller,prompts,scope:value=>scope=value,language:value=>language=value};
}
test('questions auto-open directly, unchanged refresh never refocuses; empty/reset closes', () => {
  const f=fixture();assert.equal(f.dialog.shows,0);
  f.questions.hidden=false;f.controller.refresh();assert.equal(f.dialog.open,true);assert.equal(f.title.textContent,'Question from your Bot');assert.equal(f.title.options.preventScroll,true);
  for(let i=0;i<5;i++)f.controller.refresh();assert.equal(f.dialog.shows,1);assert.equal(f.title.focuses,1,'draft focus belongs to the original question Inbox');
  f.language('zh');f.controller.refresh();assert.equal(f.title.textContent,'Bot 的问题');assert.equal(f.title.focuses,1);
  f.questions.hidden=true;f.controller.refresh();assert.equal(f.dialog.open,false);
  f.questions.hidden=false;f.controller.refresh();f.controller.reset();assert.equal(f.dialog.open,false);
});
test('scope-filtered source hides old questions before new conversation can open', () => {
  const f=fixture();f.questions.hidden=false;f.controller.refresh();
  f.scope('project/other');f.questions.hidden=true;f.controller.refresh();assert.equal(f.dialog.open,false);
  f.questions.hidden=false;f.controller.refresh();assert.equal(f.dialog.shows,2);
  const event={preventDefault(){this.prevented=true;}};f.listeners.cancel(event);
  assert.equal(event.prevented,true);assert.equal(f.dialog.open,true,'Escape cannot silently answer or abandon the actual question; original Cancel this item remains available');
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
