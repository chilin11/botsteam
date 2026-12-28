'use strict';
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
test('Persistent accepts only exact leading command tokens and preserves multiline goals',()=>{
  const c={window:{}};vm.createContext(c);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/context.js'),'utf8'),c);
  const parse=c.window.BotsTeamContext.persistentGoal;
  for(const prefix of ['/persistent ', '/persist ', '/goal\n']) assert.equal(parse(prefix+'fix\nand verify'), 'fix\nand verify');
  assert.equal(parse('/persistent'), '');
  for(const draft of ['ordinary', '/goals', '/persist-file', 'explain /goal'])assert.equal(parse(draft),null);
});
function fixture(){
  const elements=new Map(),el=id=>{if(!elements.has(id))elements.set(id,{style:{},value:'',textContent:'',classList:{toggle(){}},addEventListener(){},setAttribute(){},removeAttribute(){}});return elements.get(id);};
  let state={enabled:true,scope:'conversation',employee:{id:'leader',provider_id:'p',model_id:'model'},model:{contextWindow:100000},tasks:[{id:'first',assigned_employee_id:'leader',status:'completed',created_at:'1'}]};
  const c={window:{},document:{getElementById:el}};vm.createContext(c);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/context.js'),'utf8'),c);
  const ui=new c.window.BotsTeamContext.Context({state:()=>state,language:()=>'en',api:async()=>({ok:false})});ui.refresh();
  return {ui,el,state,next(task){state.tasks.push({id:task,assigned_employee_id:'leader',status:'pending',created_at:String(state.tasks.length+1)});ui.refresh();}};
}
test('remaining capacity and compaction threshold distinguish stale, estimated and missing readings',()=>{
  const f=fixture(),value=id=>f.el('main-context-'+id).textContent;
  Object.assign(f.state.employee,{auto_compact:true,compact_threshold:75});
  f.ui.ingest('first',{tokens:{total:900000},contextUsage:{tokens:74999,contextWindow:100000}});
  assert.equal(value('left'),'25.0K');assert.equal(value('target'),'75%');
  assert.equal(f.el('main-context-marker').style.left,'75%');
  assert.equal(value('used'),'Used <75%');assert.equal(value('state'),'1 token to the threshold');
  f.ui.ingest('first',{contextUsage:{tokens:75000,contextWindow:100000}});
  assert.match(value('state'),/Threshold reached/);
  f.next('second');assert.equal(value('source'),'Previous turn');assert.doesNotMatch(value('state'),/reached/);
  f.state.tasks.at(-1).status='completed';f.ui.compacted('second',{estimatedTokensAfter:12000});
  assert.equal(value('left'),'~88.0K');assert.equal(value('state'),'');
  f.ui.ingest('second',{contextUsage:{tokens:null,contextWindow:100000}});assert.equal(value('left'),'~88.0K');
  f.ui.ingest('second',{contextUsage:{tokens:120000,contextWindow:100000}});assert.equal(value('left'),'0');
  f.state.employee.auto_compact=false;f.ui.refresh();assert.equal(value('target'),'Off');assert.equal(f.el('main-context-marker').hidden,true);
  f.ui.ingest('second',{contextUsage:{tokens:null}});assert.equal(value('left'),'—');assert.equal(value('state'),'');
  f.ui.ingest('second',{contextUsage:{tokens:0}});assert.equal(value('left'),'~100.0K');assert.equal(value('source'),'Configured window');
  f.state.model={};f.ui.refresh();assert.equal(value('left'),'—');
});

test('the ring and popover agree at threshold boundaries, including default thresholds and estimated windows',()=>{
  const f=fixture(),value=id=>f.el('main-context-'+id).textContent;
  Object.assign(f.state.employee,{auto_compact:true,compact_threshold:0});
  f.ui.ingest('first',{contextUsage:{tokens:74999,contextWindow:100000}});
  assert.equal(value('target'),'75%');assert.equal(value('percent'),'<75%');assert.equal(value('used'),'Used <75%');
  f.ui.ingest('first',{contextUsage:{tokens:70000}});assert.equal(value('percent'),'~70%');assert.equal(value('used'),'Used ~70%');
  f.ui.ingest('first',{contextUsage:{tokens:99999,contextWindow:100000}});assert.equal(value('percent'),'<100%');assert.equal(value('left'),'1');
  assert.equal(value('tokens'),'99999 / 100000');assert.equal(value('free'),'token left');
});

test('new turns retain whole-session occupancy until the next native snapshot, never accumulate token usage',()=>{
  const f=fixture();f.ui.ingest('first',{sessionId:'main',tokens:{total:500000},contextUsage:{tokens:25000,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'25%');
  f.next('second');assert.equal(f.el('main-context-percent').textContent,'25%');assert.equal(f.el('main-context-tokens').textContent,'25.0K / 100.0K');
  f.ui.ingest('second',{sessionId:'main',tokens:{total:1000},contextUsage:{tokens:27000,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'27%');
  f.next('third');f.ui.ingest('third',{sessionId:'main',tokens:{total:9000000},contextUsage:{tokens:82000,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'82%');
});
test('compaction unknown does not revive old context; exact next reading can decrease',()=>{
  const f=fixture();f.ui.ingest('first',{contextUsage:{tokens:80000,contextWindow:100000}});f.next('second');
  f.ui.ingest('second',{contextUsage:{tokens:null,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'—');
  f.ui.compacted('second',{estimatedTokensAfter:12000});assert.equal(f.el('main-context-percent').textContent,'~12%');
  f.ui.ingest('second',{contextUsage:{tokens:13000,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'13%');
});
test('child readings and out-of-order old root readings cannot replace the latest main context',()=>{
  const f=fixture();f.ui.ingest('first',{contextUsage:{tokens:25000,contextWindow:100000}});f.next('second');f.ui.ingest('second',{contextUsage:{tokens:30000,contextWindow:100000}});
  f.state.tasks.push({id:'worker',parent_id:'second',assigned_employee_id:'member'});f.ui.ingest('worker',{contextUsage:{tokens:99000,contextWindow:100000}});f.ui.ingest('first',{contextUsage:{tokens:4000,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'30%');
  f.state.scope='different-conversation';f.state.tasks=[];f.ui.refresh();assert.equal(f.el('main-context-percent').textContent,'—');
});
test('main context shows only the ring until hover or focus, without explanatory copy',()=>{
  const read=file=>fs.readFileSync(path.join(__dirname,'../web',file),'utf8');
  const html=read('index.html'),css=read('style.css'),script=read('context.js');
  const section=html.match(/<section class="main-context"[\s\S]*?<\/section>/)?.[0];assert.ok(section);
  assert.match(section,/<div class="context-ring"[^>]*aria-describedby="main-context-tokens"[^>]*><span class="context-meter-percent"[^>]*>—<\/span><\/div>\s*<div class="main-context-popover"/);
  assert.match(section,/<span id="main-context-tokens">— \/ —<\/span>/);
  for(const source of [html,css,script])assert.doesNotMatch(source,/main-context-(?:readout|detail)/);
  assert.match(css,/\.main-context-popover\s*\{[^}]*visibility:\s*hidden;[^}]*pointer-events:\s*none/);
  assert.match(css,/\.main-context-meter:hover \.main-context-popover, \.main-context-meter:focus-within \.main-context-popover\s*\{[^}]*visibility:\s*visible;[^}]*pointer-events:\s*auto/);
  const f=fixture();f.ui.ingest('first',{contextUsage:{tokens:25000,contextWindow:100000}});
  assert.equal(f.el('main-context-percent').textContent,'25%');assert.equal(f.el('main-context-tokens').textContent,'25.0K / 100.0K');assert.equal(f.el('main-context-tokens').title,undefined);
});
test('Stop ends execution but preserves main Context while the next task starts',()=>{
  const f=fixture();f.ui.ingest('first',{sessionId:'same-main',contextUsage:{tokens:25000,contextWindow:100000}});
  f.state.tasks[0].status='cancelled';f.ui.refresh();assert.equal(f.el('main-context-percent').textContent,'25%');
  f.next('after-stop');assert.equal(f.el('main-context-percent').textContent,'25%');
  f.ui.ingest('after-stop',{sessionId:'same-main',contextUsage:{tokens:28000,contextWindow:100000}});assert.equal(f.el('main-context-percent').textContent,'28%');
});
