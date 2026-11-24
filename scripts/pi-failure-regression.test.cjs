const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
class Element {
  constructor(tag){this.tagName=tag;this.children=[];this.dataset={};this.textContent='';}
  append(...children){for(const c of children){c.parent=this;this.children.push(c);}}
  appendChild(child){this.append(child);return child;}
  replaceChildren(...children){this.children=[];this.append(...children);}
  insertBefore(child,ref){const i=this.children.indexOf(ref);child.parent=this;this.children.splice(i<0?this.children.length:i,0,child);}
  remove(){if(this.parent)this.parent.children=this.parent.children.filter(c=>c!==this);}
}
const c={window:{},document:{createElement:tag=>new Element(tag)}};vm.createContext(c);vm.runInContext(fs.readFileSync(require('node:path').join(__dirname,'../web/messages.js'),'utf8'),c);
const Projection=c.window.BotsTeamMessageProjection;
const task={id:'task1',title:'x',status:'failed',created_at:'2026-01-01T00:00:00Z'};
const event=(id,type,payload)=>({id,type,task_id:task.id,run_id:'run_123',payload:JSON.stringify(payload),created_at:'2026-01-01T00:00:00Z'});
const text=el=>[el.textContent,...el.children.map(text)].join(' ');

test('failure is localized with allowlisted diagnostics and actual retry observations',()=>{
  const p=new Projection();p.ingest(event(1,'run_starting',{}));p.ingest(event(2,'auto_retry_start',{attempt:2,max_attempts:10,delay_ms:4000,category:'rate_limit'}));
  p.ingest(event(3,'auto_retry_end',{success:false,attempt:2}));p.ingest(event(4,'task_failed',{summary:'safe old summary',pi_failure:{source:'model',code:'rate_limit',status:429,detail:'secret-token',raw:'secret-token'}}));
  const reply=p.project([task]).find(x=>x.kind==='reply'),container=new Element('div');
  Projection.renderSpeech(container,reply.speech,{english:false});let displayed=text(container);
  assert.match(displayed,/服务商限流/);assert.match(displayed,/HTTP: 429/);assert.match(displayed,/自动重试: 2\/10/);assert.match(displayed,/run_123/);assert.doesNotMatch(displayed,/secret-token/);
  assert.match(Projection.failureText(reply.failure,true),/Provider rate limit/);assert.doesNotMatch(Projection.failureText(reply.failure,true),/secret-token/);
  Projection.renderSpeech(container,reply.speech,{english:true});displayed=text(container);assert.match(displayed,/Provider rate limit/);assert.match(displayed,/Diagnostics/);
  const restored=new Projection();for(const e of [event(1,'run_starting',{}),event(2,'task_failed',{summary:'legacy',pi_failure:{source:'model',code:'bad secret-token'}})])restored.ingest(e);
  assert.equal(restored.project([task]).find(x=>x.kind==='reply').speech.at(-1).failure,null);
});

test('the pool diagnosis, retry budget and advice are visible without opening diagnostics',()=>{
  const p=new Projection(), live={attempt:10,max_attempts:10,delay_ms:21000,category:'overloaded',status:503,detail:'upstream_auth_unavailable'};
  p.ingest(event(1,'auto_retry_start',live));p.ingest(event(2,'auto_retry_end',{success:false,attempt:10}));
  p.ingest(event(3,'task_failed',{pi_failure:{source:'model',code:'unavailable',status:503,detail:live.detail,raw:'secret-token'}}));
  const reply=p.project([task]).find(x=>x.kind==='reply'),container=new Element('div');Projection.renderSpeech(container,reply.speech,{english:false});
  const body=container.children.at(-1)._body,visible=body.children.filter(c=>c.tagName!=='details').map(text).join(' ');
  assert.match(visible,/HTTP 503 · 网关暂无可用的上游账号/);assert.match(visible,/最后一次自动重试 10\/10 · 本次间隔 21 秒/);assert.match(visible,/再继续任务/);assert.doesNotMatch(visible,/secret-token/);
  assert.doesNotMatch(Projection.failureText({source:'model',code:'unavailable',detail:live.detail},false),/账号|503/);
});

test('a successful retry is not attributed to a later error',()=>{
  const p=new Projection();p.ingest(event(1,'run_starting',{}));p.ingest(event(2,'auto_retry_start',{attempt:1,max_attempts:10,delay_ms:2000,category:'network'}));p.ingest(event(3,'auto_retry_end',{success:true,attempt:1}));p.ingest(event(4,'task_failed',{summary:'failed',pi_failure:{source:'model',code:'unknown'}}));
  assert.equal(p.project([task]).find(x=>x.kind==='reply').speech.at(-1).retry,null);
});

test('a deleted provider is diagnosed as an unavailable model, not a broken local runtime',()=>{
  const p=new Projection();p.ingest(event(1,'run_starting',{}));p.ingest(event(2,'task_failed',{summary:'Execution failed: model configuration: the selected provider or model is no longer configured',pi_failure:{source:'process',code:'model_unavailable',status:1}}));
  const reply=p.project([task]).find(x=>x.kind==='reply'),container=new Element('div');
  Projection.renderSpeech(container,reply.speech,{english:false});const displayed=text(container);
  assert.match(displayed,/所选模型已不可用/);assert.match(displayed,/模型与角色/);assert.doesNotMatch(displayed,/Pi 进程意外退出/);
  assert.equal(Projection.failureText({source:'model',code:'model_unavailable'},false),'','model_unavailable is process-sourced only');
});

test('fixed engine summaries are localized only for failed tasks, never for model replies',()=>{
  const phrase='Execution failed before a final result',render=(t,events)=>{const p=new Projection();for(const e of events)p.ingest({...e,task_id:t.id});const reply=p.project([t]).find(x=>x.kind==='reply'),container=new Element('div');Projection.renderSpeech(container,reply.speech,{english:false});return text(container);};
  assert.match(render({...task,id:'pre_run',status:'failed',result_summary:phrase},[]),/执行未产生最终结果，已失败/);
  const replied={...task,id:'replied',status:'completed',result_summary:phrase};
  const shown=render(replied,[event(1,'run_starting',{}),{...event(2,'text_delta',{}),payload:phrase},event(3,'task_completed',{summary:phrase})]);
  assert.match(shown,/Execution failed before a final result/);assert.doesNotMatch(shown,/执行未产生最终结果/);
});

test('only a runless failure projects allowlisted startup diagnostics, in either language',()=>{
  const render=(type,runID,cause,english)=>{
    const p=new Projection();p.ingest({...event(1,type,{summary:'original summary',pre_run_failure:cause}),run_id:runID});
    const reply=p.project([{...task,status:type.slice(5)}]).find(x=>x.kind==='reply'),container=new Element('div');
    Projection.renderSpeech(container,reply.speech,{english});return text(container);
  };
  const f={stage:'workspace',reason:'prepare_failed',raw:'PRIVATE_TOKEN'};
  assert.match(render('task_failed','',f,false),/任务未启动：无法准备任务的工作目录/);
  assert.match(render('task_failed','',f,true),/Task did not start: Could not prepare/);
  const unknown=render('task_failed','',{stage:'model',reason:'PRIVATE_TOKEN'},true);
  assert.match(unknown,/Cause unknown/);assert.doesNotMatch(unknown,/PRIVATE_TOKEN|original summary/);
  assert.match(render('task_failed','run_123',f,true),/original summary/);
  assert.doesNotMatch(render('task_cancelled','',f,false),/任务未启动/);
  assert.match(render('task_failed','',null,true),/original summary/);
});
