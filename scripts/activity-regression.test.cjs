const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
class Element {
  constructor(tag='div'){this.tagName=tag;this.children=[];this.parentNode=null;this.dataset={};this.attributes={};this.listeners={};this._text='';this.classList={add(){},toggle(){}};}
  get textContent(){return this._text+this.children.map(child=>child.textContent).join('');}
  set textContent(value){this.replaceChildren();this._text=String(value);}
  append(...children){children.forEach(child=>this.appendChild(child));}
  appendChild(child){return this.insertBefore(child,null);}
  insertBefore(child,before){if(child===before)return child;child.remove();const i=before?this.children.indexOf(before):this.children.length;this.children.splice(i,0,child);child.parentNode=this;return child;}
  remove(){if(this.parentNode){this.parentNode.children.splice(this.parentNode.children.indexOf(this),1);this.parentNode=null;}}
  replaceChildren(...children){for(const child of [...this.children])child.remove();this._text='';this.append(...children);}
  setAttribute(key,value){this.attributes[key]=value;}
  addEventListener(key,fn){this.listeners[key]=fn;}
}
const load=()=>{const c={window:{},document:{createElement:tag=>new Element(tag)}};vm.createContext(c);for(const file of ['dom.js','turn-changes.js','activity.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),c);return c.window.BotsTeamActivity;};
const obs=(call=1,extra={})=>({call,protocol:'anthropic-messages',system_sha256:'a'.repeat(64),tools_sha256:'b'.repeat(64),system_bytes:12,tools_bytes:20,gap_ms:call===1?null:50,requested_cache_policy:'ephemeral_5m',breakpoint_count:2,tokens:{input:4,cacheRead:30},settled:true,stop_reason:'stop',...extra});
const event=(type,payload,extra={})=>({task_id:'task',run_id:'run',type,payload:JSON.stringify(payload),...extra});
const session=(extra={})=>({mode:'resume',reason:'same_task',work_item_id:'SECRET DO NOT DISPLAY',baseline:'known',remote:false,prompt_bytes:50,...extra});
const entry=p=>p.tasks.get('task').runs.get('run').entries.find(e=>e.kind==='diagnostic');

test('memory errors show only recognized categories and never replay private args or result text',()=>{
  const A=load();
  const failure=code=>A.merge(null,event('tool_execution_end',{toolName:'memory_search',toolCallId:'c',isError:true,memoryErrorCode:code,args:{query:'PRIVATE query'},summary:'PRIVATE error',result:{content:[{type:'text',text:'PRIVATE body'}]}}));
  for(const en of [true,false]) {
    const view=A.describe(failure('invalid_cursor'),en);assert.match(view.output,en?/Invalid page cursor/:/分页游标无效/);
    for(const code of ['invalid_cursor','unclassified','PRIVATE code','__proto__',undefined])assert.doesNotMatch(JSON.stringify(A.describe(failure(code),en)),/PRIVATE/);
    assert.equal(A.describe(failure('arbitrary'),en).output,'');
  }
});

test('one Projection diagnostic per Run deduplicates replay and late calls do not replace latest',()=>{
  const A=load(),p=new A.Projection();
  p.ingest(event('model_observation',obs(3),{id:1}));p.ingest(event('model_observation',obs(1),{id:2}));p.ingest(event('model_observation',obs(3,{gap_ms:999}),{id:3}));
  assert.equal(entry(p).observations.size,2);assert.equal(entry(p).observations.get(3).gap_ms,50);assert.equal(p.tasks.get('task').runs.get('run').entries.length,1);
  assert.equal(p.ingest(event('model_observation',obs(2),{id:2})),false);
  p.ingest(event('model_observation',obs(1),{run_id:'other',id:4}));p.ingest(event('model_observation',obs(1),{task_id:'other-task',id:1}));
  assert.equal(entry(p).observations.size,2);assert.equal(p.tasks.get('task').runs.get('other').entries[0].observations.size,1);
  assert.match(A.diagnosticLines(entry(p),true).join('\n'),/Latest request #3/);
  p.clear();for(let i=1;i<=3;i++)p.ingest(event('model_observation',obs(i),{id:i}));assert.equal(entry(p).observations.size,3);
});

test('a valid deduplicated delivery keeps request diagnostics and reports bytes only for the settled first call',()=>{
  const A=load(),p=new A.Projection();
  p.ingest(event('model_observation',obs(1,{delivery_saved_bytes:15381}),{id:1}));
  p.ingest(event('model_observation',obs(2),{id:2}));
  const lines=A.diagnosticLines(entry(p),true).join('\n');
  assert.match(lines,/15381 B/);assert.match(lines,/Latest request #2/);assert.equal(entry(p).observations.size,2);
  for(const [i,value] of [0,33554433,'secret',1.5,12].entries()){
    p.ingest(event('model_observation',obs(i===4?2:1,{delivery_saved_bytes:value}),{id:3+i,run_id:'invalid'+i}));
    assert.equal(p.tasks.get('task').runs.get('invalid'+i)?.entries.length||0,0);
  }
});

test('run speed metadata does not replace or leak into existing request diagnostics',()=>{
  const p=new (load().Projection)(), speed={output_tokens:20,duration_ms:250,measured_calls:1,partial:false};
  assert.equal(p.ingest(event('model_observation',obs(1,{tokens:{output:20},response_duration_ms:250,run_speed:speed}))),true);
  const saved=entry(p).observations.get(1);assert.equal(saved.tokens.output,20);assert.equal(saved.run_speed,undefined);assert.equal(saved.response_duration_ms,undefined);
});

test('diagnostics stay hidden normally; explicit debug view preserves disclosure and retained data',()=>{
  const A=load(),p=new A.Projection(),root=new Element();
  p.ingest(event('session_context',session(),{id:1}));p.ingest(event('model_observation',obs(),{id:2}));p.render(root,'task','run',{english:true,status:'completed'});
  assert.doesNotMatch(root.textContent,/Request observation|not billing|Latest request/);assert.equal(entry(p).observations.size,1);
  p.render(root,'task','run',{english:true,status:'completed',showDiagnostics:true});
  assert.equal(root.children.length,1);const row=root.children[0];assert.match(row.textContent,/Request observation · not billing/);assert.equal(row.children.length,1);assert.equal(row.children[0].attributes['aria-expanded'],'false');
  row.children[0].listeners.click();assert.match(row.textContent,/Session: Resume · Same task/);assert.match(row.textContent,/30 \/ — \/ 4/);assert.doesNotMatch(row.textContent,/SECRET|DO NOT DISPLAY|50 bytes/);
  p.ingest(event('model_observation',obs(2,{system_sha256:'c'.repeat(64)}),{id:3}));p.render(root,'task','run',{english:false,status:'completed',showDiagnostics:true});
  assert.equal(root.children[0],row);assert.match(row.textContent,/请求观测·非账单/);assert.match(row.textContent,/会话：续聊 · 同一任务/);assert.match(row.textContent,/观察到变更/);
  p.clear();p.ingest(event('session_context',session(),{id:1}));p.ingest(event('model_observation',obs(),{id:2}));p.render(root,'task','run',{english:false,status:'completed',showDiagnostics:true});assert.equal(row.children[0].attributes['aria-expanded'],'true');
});

test('unknown values stay dashes and fixed enums never render arbitrary event text',()=>{
  const A=load(),p=new A.Projection();
  p.ingest(event('model_observation',obs(1,{protocol:'unknown',system_sha256:'',tools_sha256:'',system_bytes:null,tools_bytes:null,requested_cache_policy:'unknown',breakpoint_count:null,tokens:{},settled:false,stop_reason:'unknown'})));
  const text=A.diagnosticLines(entry(p),true).join('\n');assert.match(text,/— \/ — \/ —/);assert.match(text,/Requested cache policy: Unknown/);assert.match(text,/not real TTFT/);assert.doesNotMatch(text,/0 \/ 0/);
  for(const payload of [obs(129),obs(2,{prompt:'SECRET'}),obs(2,{tokens:{input:-1}}),obs(2,{tokens:{secret:'SECRET'}}),obs(2,{system_sha256:'SECRET'}),obs(2,{requested_cache_policy:'SECRET'}),obs(2,{protocol:'SECRET'})])assert.equal(p.ingest(event('model_observation',payload)),false);
  for(const payload of [session({reason:'SECRET'}),session({mode:'SECRET'}),session({baseline:'SECRET'}),session({reason:'__proto__'}),session({prompt:'SECRET'})])assert.equal(p.ingest(event('session_context',payload)),false);
  assert.equal(entry(p).observations.size,1);assert.equal(entry(p).session,null);
});

test('model diagnostics remain bounded with 128 calls and never add accounting state',()=>{
  const A=load(),p=new A.Projection();for(let call=1;call<=256;call++)p.ingest(event('model_observation',obs(call)));
  const run=p.tasks.get('task').runs.get('run');assert.equal(run.entries.length,1);assert.equal(entry(p).observations.size,128);assert.equal(run.tokens,undefined);assert.equal(run.usage,undefined);
  assert.doesNotMatch(A.diagnosticLines(entry(p),true).join('\n'),/Total tokens|Final usage:|896/);
});

test('configuration rollover has a fixed label rather than arbitrary payload text',()=>{
  const A=load(),p=new A.Projection();p.ingest(event('session_context',session({mode:'fresh',reason:'configuration_changed',baseline:'not_needed'})));
  assert.match(A.diagnosticLines(entry(p),true).join('\n'),/Run configuration changed/);
});

test('completed write trace offers one current file action per literal path, not a duplicate historical diff',()=>{
  const A=load(),root=new Element(),opens=[];
  const render=extra=>A.renderTool(root,A.merge(null,event('tool_execution_end',{toolName:'edit',toolCallId:'write',args:{path:'/work/src/a#b%25.txt'},changedPaths:['/work/src/a#b%25.txt','src/a#b%25.txt','../escape'],...extra})),{root:'/work',english:true,status:'completed',openWrittenFile:(...args)=>opens.push(args),openTurn:()=>assert.fail('tool rows must not open a historical diff')});
  render({});const action=root.children.at(-1).children[0];
  assert.equal(action.dataset.artifactPath,'src/a#b%25.txt');assert.equal(root.children.at(-1).children.length,1);
  assert.doesNotMatch(root.textContent,/View diff/);
  action.listeners.click({stopPropagation(){}});assert.deepEqual(opens,[['src/a#b%25.txt']]);
  root._open=true;render({});
  const links=el=>(el.dataset.artifactPath?1:0)+el.children.reduce((n,child)=>n+links(child),0);
  assert.equal(links(root),1,'expanded arguments must not repeat the file link');
  root._open=false;
  for(const extra of [{isError:true},{outcomeUnconfirmed:true},{toolName:'read'}]){render(extra);assert.equal(links(root),0);}
});

test('tool outcomes distinguish command exits and safe reasons without exposing arbitrary labels',()=>{
  const A=load();
  const view=(toolName,errorCode,extra={})=>A.describe(A.merge(null,event('tool_execution_end',{toolName,toolCallId:'c',isError:true,errorCode,...extra})),true);
  assert.match(view('grep','search_options').outcome,/File searches/);
  assert.match(view('web_search','rate_limited').outcome,/rate limited/);
  assert.match(view('bash','command_exit',{exitCode:1}).outcome,/Non-zero command exit · exit 1/);
  assert.match(view('memory_save','revision_pair_required').outcome,/ID and revision/);
  assert.doesNotMatch(JSON.stringify(view('read','PRIVATE',{summary:'PRIVATE'})),/PRIVATE/);
  assert.equal(view('grep','permission_denied',{isError:false}).outcome,'Completed');
});
