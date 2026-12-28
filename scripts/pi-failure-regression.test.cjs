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

test('ACP inactivity is an agent stop, not a retry, quota or generic provider error',()=>{
  const p=new Projection(),failure={source:'agent',code:'acp_no_progress',detail:'private',status:503,reset_seconds:60};
  p.ingest(event(1,'run_starting',{}));p.ingest(event(2,'task_failed',{summary:'private',pi_failure:failure}));
  const reply=p.project([task]).find(x=>x.kind==='reply'),container=new Element('div');
  Projection.renderSpeech(container,reply.speech,{english:false});
  assert.match(text(container),/Antigravity 长时间没有响应.*未自动重发/s);
  assert.doesNotMatch(text(container),/private|503|重置/);
  assert.match(Projection.failureText(reply.failure,true),/Check completed actions before retrying/);
  assert.equal(Projection.failureText({...failure,source:'model'}),'');
});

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

test('long pool cooldown is an immediate rate-limit failure, not a quota or retry notice',()=>{
  const p=new Projection(), failure={source:'model',code:'rate_limit',status:429,detail:'upstream_pool_cooldown',raw:'secret-token'};
  p.ingest(event(1,'task_failed',{pi_failure:failure}));
  const reply=p.project([task]).find(x=>x.kind==='reply');
  assert.match(Projection.failureText(reply.failure,false),/HTTP 429 · 模型的上游账号均在冷却.*本次未等待/s);
  assert.match(Projection.failureText(reply.failure,true),/cooling down.*beyond the retry window/s);
  assert.doesNotMatch(Projection.failureText(reply.failure,true),/Last automatic retry|secret-token/);
  assert.doesNotMatch(Projection.failureText({...failure,status:503},true),/cooling/);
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

const startupCases=[
  ['session','handover_failed','无法核验此前的对话历史，请新建对话，以免丢失上下文。','Could not verify the previous conversation history. Start a new conversation to avoid losing context.','cannot verify the previous conversation history; start a new conversation to avoid losing context'],
  ['session','busy','对话正忙，请等待清理完成后重试。','The conversation is busy. Wait for cleanup to finish, then retry.','conversation is busy; wait for cleanup and retry'],
  ['runtime','check_failed','运行环境检查未通过，请检查所选 Bot 和工作区。','Runtime checks failed. Check the selected Bot and workspace.','runtime checks failed; check the selected Bot and workspace'],
  ['prompt','prepare_failed','无法准备任务提示词，请检查对话输入后重试。','Could not prepare the task prompt. Check the conversation inputs and retry.','could not prepare the task prompt; check conversation inputs and retry'],
];
const renderStartup=(cause,english)=>{
  const p=new Projection();p.ingest({...event(1,'task_failed',{summary:'PRIVATE_SUMMARY',pre_run_failure:cause}),run_id:''});
  const container=new Element('div');Projection.renderSpeech(container,p.project([task]).find(x=>x.kind==='reply').speech,{english});return text(container);
};

test('session, runtime and prompt startup failures have fixed copy in both languages',()=>{
  for(const [stage,reason,zh,en] of startupCases){
    const cause={stage,reason,detail:'PRIVATE_TOKEN'},shown=[renderStartup(cause,false),renderStartup(cause,true)];
    assert.ok(shown[0].includes(`任务未启动：${zh}`),shown[0]);
    assert.ok(shown[1].includes(`Task did not start: ${en}`),shown[1]);
    for(const line of shown)assert.doesNotMatch(line,/PRIVATE|原因未知|Cause unknown/);
  }
  for(const [stage,reason] of [['session','PRIVATE_TOKEN'],['PRIVATE_TOKEN','busy'],['session','check_failed'],['runtime','busy'],['prompt','handover_failed'],['session',''],['session',['busy']],['session:busy',undefined]]){
    const zh=renderStartup({stage,reason},false),en=renderStartup({stage,reason},true);
    assert.match(zh,/任务未启动：原因未知。/);assert.match(en,/Task did not start: Cause unknown\./);
    assert.doesNotMatch(zh+en,/PRIVATE/);
  }
});

test('startup failure summaries without an event are localized by exact match only',()=>{
  const render=(summary,english)=>{
    const container=new Element('div');Projection.renderSpeech(container,new Projection().project([{...task,result_summary:summary}]).find(x=>x.kind==='reply').speech,{english});return text(container);
  };
  for(const [,,zh,,message] of startupCases){
    const summary=`Task did not start: ${message}`;
    assert.ok(render(summary,false).includes(`任务未启动：${zh}`),summary);
    assert.ok(render(summary,true).includes(summary),summary);
    assert.ok(render(`${summary}, model said`,false).includes(`${summary}, model said`),summary);
  }
});

test('a preparation failure after an earlier Run never claims the task did not start',()=>{
  for(const [,,zh,,message] of startupCases){
    const summary=`Could not continue the task: ${message}`,p=new Projection(),container=new Element('div');
    p.ingest(event(1,'run_starting',{}));p.ingest({...event(2,'task_failed',{summary}),run_id:''});
    const reply=p.project([{...task,result_summary:summary}]).filter(x=>x.kind==='reply').at(-1);
    Projection.renderSpeech(container,reply.speech,{english:false});
    assert.ok(text(container).includes(`无法继续任务：${zh}`),text(container));assert.doesNotMatch(text(container),/任务未启动/);
    Projection.renderSpeech(container,reply.speech,{english:true});assert.ok(text(container).includes(summary),summary);
    const own=new Projection(),ownContainer=new Element('div');own.ingest(event(1,'run_starting',{}));own.ingest(event(2,'task_failed',{summary,reply:summary}));
    Projection.renderSpeech(ownContainer,own.project([{...task,result_summary:summary}]).find(x=>x.kind==='reply').speech,{english:false});
    assert.ok(text(ownContainer).includes(summary),'a Run’s own reply is never rewritten');
  }
});

test('startup copy covers every pair and summary the Go engine emits',()=>{
  const read=path=>fs.readFileSync(require('node:path').join(__dirname,'..',path),'utf8');
  const pairs=[...read('internal/store/tasks.go').matchAll(/^\s*PreRun\w+:\s*\{"(\w+)", "(\w+)"\},/gm)].map(m=>[m[1],m[2]]);
  for(const [stage,reason] of startupCases)assert.ok(pairs.some(p=>p[0]===stage&&p[1]===reason),`${stage}/${reason}`);
  for(const [stage,reason] of pairs)if(stage!=='unknown')assert.doesNotMatch(renderStartup({stage,reason},true),/Cause unknown/,`${stage}/${reason}`);
  const go=['finish_execution','main_handover','attempt'].map(name=>read(`internal/engine/${name}.go`)).join('\n');
  for(const [,,,,message] of startupCases)assert.ok(go.includes(message),message);
  for(const prefix of ['Task did not start: ','Could not continue the task: '])assert.ok(read('internal/store/tasks.go').includes(`"${prefix}"`),prefix);
});

test('a same-Bot model fallback is visible on the failed Run, localized and allowlisted',()=>{
  const running={...task,status:'running'},ev=(id,type,run,payload)=>({id,type,task_id:task.id,run_id:run,payload:JSON.stringify(payload),created_at:'2026-01-01T00:00:00Z'});
  const p=new Projection();
  p.ingest(ev(1,'run_starting','run_a',{}));
  p.ingest(ev(2,'model_fallback','run_a',{from_provider:'cpa',from_model:'gpt-5',to_provider:'claude',to_model:'opus',code:'rate_limit',raw:'secret-token'}));
  p.ingest(ev(3,'run_starting','run_b',{}));
  const replies=p.project([running]).filter(x=>x.kind==='reply'),container=new Element('div');
  assert.equal(replies.length,2,'the failed Run keeps its own entry');
  Projection.renderSpeech(container,replies[0].speech,{english:false});
  assert.match(text(container),/cpa\/gpt-5 失败（服务商限流），此 Bot 已改用备用模型 claude\/opus 继续本任务/);assert.doesNotMatch(text(container),/secret-token/);
  Projection.renderSpeech(container,replies[0].speech,{english:true});
  assert.match(text(container),/cpa\/gpt-5 failed \(Provider rate limit\)\. This Bot continues the task on its fallback model claude\/opus/);
  const skipped=new Projection();
  skipped.ingest(ev(1,'run_starting','run_a',{}));
  skipped.ingest(ev(2,'model_fallback_skipped','run_a',{from_provider:'cpa',from_model:'gpt-5',to_provider:'claude',to_model:'gone',code:'quota',reason:'model_not_configured'}));
  skipped.ingest(ev(3,'task_failed','run_a',{summary:'failed',pi_failure:{source:'model',code:'quota'}}));
  const reply=skipped.project([task]).find(x=>x.kind==='reply');Projection.renderSpeech(container,reply.speech,{english:true});
  assert.match(text(container),/Fallback model claude\/gone not used: the fallback model is no longer configured/);
  const bad=new Projection();bad.ingest(ev(1,'run_starting','run_a',{}));bad.ingest(ev(2,'model_fallback','run_a',{from_provider:'cpa',from_model:'m',to_provider:'x',to_model:'y',code:'secret-token'}));
  assert.equal(bad.project([running]).find(x=>x.kind==='reply').speech.some(b=>b.fallback),false);
});

test('an automatic Antigravity account switch adds no chat text at all',()=>{
  const running={...task,status:'running'},ev=(id,type,run,payload)=>({id,type,task_id:task.id,run_id:run,payload:JSON.stringify(payload),created_at:'2026-01-01T00:00:00Z'});
  const p=new Projection();
  p.ingest(ev(1,'run_starting','run_a',{}));
  p.ingest(ev(2,'acp_account_switch','run_a',{from:'a@example.com',to:'b@example.com',code:'quota',raw:'secret-token'}));
  p.ingest(ev(3,'run_starting','run_b',{}));
  const container=new Element('div');
  for(const x of p.project([running]).filter(x=>x.kind==='reply')) Projection.renderSpeech(container,x.speech,{english:false});
  assert.equal(text(container),'','no addresses, no reason, nothing');
});

test('provider-stated quota reset is shown as a bounded duration, never raw text',()=>{
  const p=new Projection(), failure={source:'model',code:'quota',status:429,reset_seconds:282,raw:'secret-token'};
  p.ingest(event(1,'task_failed',{pi_failure:failure}));
  const reply=p.project([task]).find(x=>x.kind==='reply');
  assert.match(Projection.failureText(reply.failure,false),/约 4 分钟42 秒后重置/);
  assert.match(Projection.failureText(reply.failure,true),/resets in about 4 min 42 s/);
  assert.doesNotMatch(Projection.failureText({...failure,code:'network'},true),/resets/);
  assert.doesNotMatch(Projection.failureText({...failure,reset_seconds:'282'},true),/resets/);
  assert.doesNotMatch(Projection.failureText({...failure,reset_seconds:999999999},true),/resets/);
});
