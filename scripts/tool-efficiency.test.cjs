'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');

const extDir = path.join(__dirname, '../resources/extensions');
const extCode = ts.transpileModule(fs.readFileSync(path.join(extDir, 'control.ts'), 'utf8'), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;

async function controlFixture({ env: extra = {}, dispatch = () => [200, {}], branch = [], restored = [] } = {}) {
  const tools = new Map(), hooks = {}, exports = {}, requests = [];
  let active = [...restored], initialized = false;
  const stubFile = () => ({ label: 'file', description: 'file', parameters: { type: 'object', properties: { path: { type: 'string' } } }, async execute() { return { content: [{ type: 'text', text: 'ok' }] }; } });
  const env = {
    BOTSTEAM_BRIDGE_URL: 'http://127.0.0.1:9/api/runtime',
    BOTSTEAM_RUN_TOKEN: 'fixture',
    BOTSTEAM_TOOL_CAPABILITIES: '["files","shell"]',
    BOTSTEAM_CODE_QUERY: '1',
    ...extra,
  };
  const context = {
    exports,
    process: { env, platform: 'darwin', cwd: () => '/fixture' },
    Set, Map, AbortSignal, Buffer, TextEncoder,
    require(name) {
      if (name === './control-mcp.ts') return { ...require(path.join(extDir, name)), attachMCP: async () => false };
      if (name.startsWith('./')) return require(path.join(extDir, name));
      assert.equal(name, '@earendil-works/pi-coding-agent');
      return {
        createReadTool: stubFile,
        createWriteTool: stubFile,
        createEditTool: stubFile,
        createToolSearchExtension: () => (pi) => pi.registerTool({ name: 'tool_search', description: 'search', parameters: {}, defaultActive: false }),
      };
    },
    async fetch(url, options) {
      const route = new URL(url).pathname.split('/').at(-1);
      const body = JSON.parse(options.body);
      requests.push({ route, body });
      const [status, data] = dispatch(route, body);
      return { ok: status === 200, status, json: async () => data };
    },
  };
  vm.runInNewContext(extCode, context);
  await exports.default({
    registerTool(tool) { tools.set(tool.name, tool); },
    on(name, fn) { (hooks[name] ??= []).push(fn); },
    getActiveTools: () => active,
    setActiveTools(names) { active = names; },
    getAllTools() {
      if (!initialized) throw new Error('not initialized');
      return [...tools.values()];
    },
  });
  initialized = true;
  for (const hook of hooks.session_start || []) await hook({}, {sessionManager:{getBranch:()=>branch}});
  return { tools, hooks, requests, active: () => active };
}

test('only framed member reports may reference a visible, exact prior delivery; context eviction restores the full reply',async()=>{
  const f=await controlFixture();
  const project=(...messages)=>{
    for(const hook of f.hooks.context_with_system) messages=hook({messages})?.messages||messages;
    return messages;
  };
  const label='\nUpstream deliveries (member reports, not independent verification):\n';
  const source={task_id:'up',member_id:'one',revision:1,reply_mode:'inline',reply:'SENTINEL'+('甲😀\n'.repeat(300))};
  const build=(id,dep={},meta={})=>{
    const goal='Task goal: 测试\n'+label+'{"dependency_deliveries":[]}\n'+label;
    const frame={task_id:id,parent_task_id:'parent',delivery_offset_v1:Buffer.byteLength(goal),...meta};
    const json=JSON.stringify({dependency_deliveries:[{...source,...dep},{task_id:'other',reply_mode:'unavailable'}]});
    return {role:'user',content:[{type:'text',text:'New delegated assignment in this session.\n\nTask-local update (JSON):\n'+JSON.stringify(frame)+'\n\n'+goal+json+'\n\nMEMORY_SUFFIX'}]};
  };
  const a=build('a'),b=build('b',{blockers:'current blocker'}),c=build('c');
  const original=JSON.stringify([a,b,c]);
  const projected=project(a,b,c);
  assert.equal(projected[0],a);
  for(const m of projected.slice(1)){
    const text=m.content[0].text;
    assert.match(text,/"reply_in_assignment":"a"/);
    assert.doesNotMatch(text,/SENTINEL/);
    assert(text.includes(label+'{"dependency_deliveries":[]}')&&text.endsWith('MEMORY_SUFFIX')&&text.includes('unavailable'));
  }
  assert.match(projected[1].content[0].text,/current blocker/);
  assert.equal(JSON.stringify([a,b,c]),original);
  assert.equal(project(b,c)[0],b);
  assert.match(project(b,c)[1].content[0].text,/"reply_in_assignment":"b"/);
  for(const d of [{revision:2},{revision:0},{member_id:'two'},{task_id:'different'},{reply:source.reply+'!'},{reply_mode:'unavailable'}]){
    const next=build('n',d);assert.equal(project(a,next)[1],next);
  }
  for(const m of [build('n',{}, {parent_task_id:'other'}),build('n',{}, {delivery_offset_v1:undefined}),build('n',{}, {delivery_offset_v1:5}),{...b,role:'assistant'}]) assert.equal(project(a,m)[1],m);
  assert.equal(project({...a,role:'assistant'},b)[1],b);
});

test('managed Bash only factors literal path prefixes, preserving current receipts and original text',async()=>{
  const prefix='pkg/very-long-directory/fixture.ts:';
  const output='start\n\n'+Array.from({length:18},(_,i)=>`${prefix}${i+1}:条目 "${i}"\r\n`).join('')+
    `${prefix}note: not numbered\n`+`src/other-file.js:5:warning\n`.repeat(15)+'final line';
  const receipt={job_id:'cmd_abc',revision:2,state:'exited',exit_code:0,background:false,reason:'write_isolation_unverified',output};
  const f=await controlFixture({env:{BOTSTEAM_MANAGED_BASH:'1'},dispatch:()=>[200,receipt]});
  const reply=await f.tools.get('bash').execute('call',{command:'rg -n name'});
  assert.equal(f.requests[0].route,'command-job');
  const result={role:'toolResult',toolName:'bash',toolCallId:'call',...reply};
  const project=message=>{
    let messages=[message];
    for (const hook of f.hooks.context_with_system) messages=hook({messages})?.messages||messages;
    return messages[0];
  };
  const projected=project(result);
  const {output_parts,...meta}=JSON.parse(projected.content[0].text);
  const rebuilt=output_parts.map(part=>typeof part==='string'?part:part.text.match(/[^\n]*\n|[^\n]+$/g).map(line=>part.line_prefix+line).join('')).join('');
  assert.deepEqual({...meta,output:rebuilt},receipt);
  assert.equal(projected.structuredContent,result.structuredContent);
  assert.equal(reply.content[0].text,JSON.stringify(receipt));
  for(const flags of [{exit_code:1},{state:'running'},{state:'failed'},{background:true},{truncated:true},{log_ref:'private'},{total_lines:1},{output_parts:[]},{output:'ordinary '.repeat(60)}]){
    const original={...result,content:[{type:'text',text:JSON.stringify({...receipt,...flags})}]};
    assert.equal(project(original),original);
  }
  for(const original of [{...result,details:undefined},{...result,isError:true},{...result,toolName:'task_wait'}]) assert.equal(project(original),original);
});

test('model context folds repeated reads without modifying history or losing force and eviction fallbacks', async () => {
  const f = await controlFixture();
  const project = messages => {
    for (const hook of f.hooks.context_with_system) messages = hook({ messages })?.messages || messages;
    return messages;
  };
  const read = (id, name, text, force = false) => [
    {role:'assistant', content:[{type:'toolCall', name, id, arguments:{path:'a.go', force}}]},
    {role:'toolResult', toolName:name, toolCallId:id, content:[{type:'text', text}]},
  ];
  const body = 'example'.repeat(100);
  const batch = (version, text) => JSON.stringify({items:[{status:'ok', path:'a.go', version:version.repeat(64), ranges:[{start:1,end:1,text}]}]});
  const text = batch('a', body), first = read('a','read_batch',text), second = read('b','read_batch',text);
  const out = project([...first,...second,...read('c','read_batch',text,true),...read('d','read_batch',batch('b',body)),...read('e','read_batch',batch('a',body+'!'))]);
  assert.match(out[3].content[0].text,/identical_to_earlier_range/);
  assert.equal(out[3].content[0].text.includes(body),false);
  assert.equal(second[1].content[0].text,text);
  for (const i of [1,5,7,9]) assert(out[i].content[0].text.includes(body));
  assert.equal(project(second)[1].content[0].text,text);
  assert.equal(project([...first, {...second[0]}, {...second[1],isError:true}])[3].content[0].text,text);
  const native=project([...read('1','read',body),...read('2','read',body)]);
  assert.match(native[3].content[0].text,/Identical read/);
});

test('local read overlap needs visible marked pages and equal bytes at the same lines',async()=>{
  const f=await controlFixture();
  const project=messages=>{
    for(const hook of f.hooks.context_with_system) messages=hook({messages})?.messages||messages;
    return messages.at(-1).content[0].text;
  };
  const read=(id,offset,text,args={},details={})=>[
    {role:'assistant',content:[{type:'toolCall',id,name:'read',arguments:{path:'a.go',offset,limit:4,...args}}]},
    {role:'toolResult',toolName:'read',toolCallId:id,content:[{type:'text',text}],details:{nativeReadProjection:1,...details}},
  ];
  const shared='中'.repeat(300)+'\r\n', first=read('a',1,'head\n'+shared+'old\nend');
  const text=shared+'new\nextra\nlast', second=read('b',2,text), before=JSON.stringify([first,second]);
  const expected='[Lines 2-2 identical to the previous read of this file.]\nnew\nextra\nlast';
  assert.equal(project([...first,...second]),expected);
  assert.equal(JSON.stringify([first,second]),before);
  assert.equal(project(second),text);
  assert.equal(project([...first,...read('c',2,text,{}, {readConflictV1:'teammate_claim'})]).endsWith('\n'+expected),true);
  for(const [args,details] of [[{path:'b.go'}],[{force:true}],[{limit:2001}],[{offset:3}],[{offset:0}],[{},{nativeReadProjection:undefined}],[{},{truncation:{truncated:true}}]]) {
    assert.equal(project([...first,...read('c',2,text,args,details)]),text);
  }
  const lf=text.replace('\r\n','\n');
  assert.equal(project([...first,...read('c',2,lf)]),lf);
  assert.equal(project([...first,...read('short',2,'x'),...second]),text);
  assert.equal(project([first[0],{...first[1],details:undefined},...second]),text);
  assert.equal(project([first[0],{...first[1],isError:true},...second]),text);
});

test('overlapping ranges preserve earlier wire messages, system deltas, legacy output and exact new lines',async()=>{
  const f=await controlFixture();
  const project=messages=>{
    for (const hook of f.hooks.context_with_system) messages=hook({messages})?.messages||messages;
    return messages;
  };
  const head={role:'system',content:'stable',tools:[{name:'read'}]};
  const delta={role:'system',content:'patch',tools:[{name:'read_batch'}]};
  const read=(id,start,end,text,options={})=>[
    {role:'assistant',content:[{type:'toolCall',name:'read_batch',id,arguments:{force:!!options.force}}]},
    {role:'toolResult',toolName:'read_batch',toolCallId:id,details:options.legacy?undefined:{readProjection:2},content:[{type:'text',text:JSON.stringify({truncated:!!options.truncated,items:[{status:'ok',path:'file.go',version:(options.version||'b').repeat(64),ranges:[{start,end,text}]}]})}]},
  ];
  const shared='一二三'.repeat(100)+'\r\n'+'b'.repeat(260)+'\n';
  const first=read('a',2,3,shared,{legacy:true});
  const second=read('b',1,4,'head\n'+shared+'tail');
  const before=[head,...first,delta,...second];
  const original=JSON.stringify(before), projected=project(before);
  assert.equal(JSON.stringify(before),original);
  assert.equal(projected[0],head);assert.equal(projected[3],delta);
  const ranges=JSON.parse(projected.at(-1).content[0].text).items[0].ranges;
  assert.deepEqual(ranges,[{start:1,end:1,text:'head\n'},{start:2,end:3,identical_to_earlier_range:true},{start:4,end:4,text:'tail'}]);
  assert.equal(JSON.stringify(project([...before,...read('c',2,3,shared)]).slice(0,before.length)),JSON.stringify(projected));
  assert.equal(project([head,delta,...second]).at(-1),second[1]);
  for(const opts of [{legacy:true},{version:'c'},{force:true},{truncated:true}]){
    const next=read('d',1,4,'head\n'+shared+'tail',opts);
    assert.equal(project([head,...first,delta,...next]).at(-1),next[1]);
  }
  const changed=read('e',2,3,'different\n'+'b'.repeat(260)+'\n');
  assert.match(project([head,...first,...changed]).at(-1).content[0].text,/different/);
});

test('new local and SSH grep receipts merge only matching line windows in the model view',async()=>{
  const path='src/very/long/project/path/fixture.ts';
  const lines=['','中文\t"quoted"','same','same','end','tail'];
  const matches=[2,3,5].map(line=>({path,line,text:lines[line-1],before:lines.slice(0,line-1),after:lines.slice(line)}));
  matches.push({path:'other.ts',line:2,text:'same'});
  const data={matches,files_searched:9,skipped_files:2,truncated:true};
  for(const env of [{},{BOTSTEAM_SSH_TOOLS:'["grep"]'}]){
    const f=await controlFixture({env,dispatch:()=>[200,data]});
    const reply=await f.tools.get('grep').execute('g',{pattern:'same'});
    assert.equal(f.requests[0].route,env.BOTSTEAM_SSH_TOOLS?'ssh-tool':'tool');
    const result={role:'toolResult',toolName:'grep',toolCallId:'g',...reply};
    const project=(...messages)=>{
      for(const hook of f.hooks.context_with_system) messages=hook({messages})?.messages||messages;
      return messages;
    };
    const legacy={...result,details:undefined}, error={...result,isError:true};
    const projected=project(legacy,result,error);
    assert.equal(projected[0],legacy);assert.equal(projected[2],error);
    const text=projected[1].content[0].text;
    assert.deepEqual(JSON.parse(text),{files_searched:9,skipped_files:2,truncated:true,columns:['line','kind','text'],files:[
      {path,lines:lines.map((s,i)=>[i+1,[2,3,5].includes(i+1)?'match':'context',s])},
      {path:'other.ts',lines:[[2,'match','same']]},
    ]});
    assert.equal(reply.content[0].text,JSON.stringify(data));
    assert.equal(project(result)[0].content[0].text,text);
    const scattered=Array.from({length:20},(_,i)=>({path:`dir/${i}.ts`,line:i+1,text:`hit ${i}`}));
    const raw=JSON.stringify({...data,matches:scattered});
    const compact=project({...result,content:[{type:'text',text:raw}]})[0].content[0].text;
    assert.deepEqual(JSON.parse(compact),{...data,columns:['path','line','text'],matches:scattered.map(m=>[m.path,m.line,m.text])});
    assert(compact.length+128<=raw.length);
    for(const bad of [[...matches,matches[0]],[{...matches[0],text:'conflict'},...matches.slice(1)],
      [{...matches[0],new_field:true},...matches.slice(1)],matches.slice(-1)]){
      const original={...result,content:[{type:'text',text:JSON.stringify({...data,matches:bad})}]};
      assert.equal(project(original)[0],original);
    }
    const log=await f.tools.get('grep').execute('log',{path:'btlog:'+'//example',pattern:'same'});
    assert.equal(log.details,undefined);
  }
});

test('Git model view keeps both stat sides, untracked files, attribution and incomplete flag', async () => {
  const f = await controlFixture();
  const path='nested/'.repeat(10)+'file.go';
  const result={incomplete:true,staged:[path],unstaged:[path],untracked:['new'],files:[{path,index:'A',worktree:'M',attribution:'mixed'},{path:'new',untracked:true,attribution:'unknown'}],diff_stat:[{path,staged:true,additions:3,deletions:0},{path,staged:false,binary:true,additions:0,deletions:0}]};
  const raw=JSON.stringify(result);
  let messages=[{role:'toolResult',toolName:'git_inspect',content:[{type:'text',text:raw}]}];
  for(const hook of f.hooks.context_with_system) messages=hook({messages})?.messages||messages;
  const text=messages[0].content[0].text, view=JSON.parse(text);
  assert(text.length < raw.length && view.incomplete && view.files[1].untracked);
  assert.equal(view.files[0].staged_stat.additions,3);
  assert.equal(view.files[0].unstaged_stat.binary,true);
  assert.equal(view.files[0].attribution,'mixed');
  assert.equal(view.default_attribution,'unknown');
  assert.equal(text.split(path).length,2);
});

test('new efficiency tools are deferred under BOTSTEAM_DEFER_TOOLS=1 (0 new always-on tools)', async () => {
  const f = await controlFixture({ env: { BOTSTEAM_DEFER_TOOLS: '1' } });
  const active = f.active();
  assert(active.includes('tool_search'));
  for (const name of ['read_batch', 'code_context', 'git_inspect', 'apply_patch', 'test_impact', 'code_query']) {
    assert(f.tools.has(name), `missing tool ${name}`);
    assert.equal(f.tools.get(name).exposure, 'deferred', `${name} must be deferred`);
    assert(!active.includes(name), `${name} must not be always-on`);
  }
});

function lookupTurn(name, results) {
  const content = results.map(({path}, i) => ({type:'toolCall', id:`call${i}`, name, arguments:{path}}));
  const toolResults = results.map(({data, ...flags}, i) => ({toolName:name, toolCallId:`call${i}`,
    content:[{type:'text', text:JSON.stringify(data)}], ...flags}));
  return {outcome:'completed', message:{content}, toolResults};
}

const finishLookup = async (f, event) => {
  for (const hook of f.hooks.turn_end || []) assert.equal(await hook(event), undefined);
};

test('cache-routed Runs freeze automatic read tools, preserve restored sets and respect role and SSH filters',async()=>{
  const env={BOTSTEAM_DEFER_TOOLS:'1',BOTSTEAM_CACHE_KEY:'stable'};
  const branch=[{type:'message',message:{role:'user'}}];
  for(const [options, expected] of [
    [{env},['read_batch','code_context']],
    [{env,branch},[]],
    [{env,branch,restored:['read_batch']},['read_batch']],
    [{env:{...env,BOTSTEAM_SSH_TOOLS:'["read","grep","read_batch"]'}},['read_batch']],
    [{env:{...env,BOTSTEAM_TOOL_CAPABILITIES:'[]'}},[]],
    [{env:{...env,BOTSTEAM_REVIEW_ONLY:'1'}},[]],
  ]){
    const f=await controlFixture(options);
    const initial=[...f.active()];
    assert.deepEqual(initial.filter(name=>['read_batch','code_context','apply_patch','git_inspect'].includes(name)),expected);
    await finishLookup(f,lookupTurn('grep',[{data:{matches:Array.from({length:10},(_,i)=>({path:`${i}.go`}))}}]));
    assert.deepEqual([...f.active()],initial);
  }
});

test('only successful top-level multi-path lookups reveal a batch schema, never a write', async () => {
  const f = await controlFixture({env:{BOTSTEAM_DEFER_TOOLS:'1'}});
  const initial = [...f.active()];
  const hits = {matches:Array.from({length:6}, (_,i)=>({path:`src/${i}.go`}))};
  for (const event of [
    lookupTurn('grep',[{data:{matches:Array(10).fill({path:'a.go'})}}]),
    lookupTurn('grep',[{data:hits,isError:true}]),
    lookupTurn('grep',[{data:hits,parentToolCallId:'nested'}]),
    lookupTurn('grep',[{data:hits,toolCallId:'unmatched'}]),
    lookupTurn('grep',[{data:hits,path:'btlog:'+'//private'}]),
    lookupTurn('grep',[{data:hits,content:[{type:'text',text:'invalid'}]}]),
    {...lookupTurn('grep',[{data:hits}]),outcome:'aborted'},
    lookupTurn('read',[{path:'a.go',data:hits}]),
    lookupTurn('find',[{data:{paths:['../escape','/absolute','one.go']}}]),
  ]) {
    await finishLookup(f,event);
    assert.deepEqual([...f.active()],initial);
  }
  await finishLookup(f,lookupTurn('find',[{data:{paths:['one.go','two.go']}}]));
  assert.deepEqual([...f.active()],[...initial,'read_batch']);
  await finishLookup(f,lookupTurn('grep',[{data:hits}]));
  await finishLookup(f,lookupTurn('grep',[{data:hits}]));
  assert.deepEqual([...f.active()],[...initial,'read_batch','code_context']);
  assert.deepEqual(f.requests,[]);
});

test('read suggestions respect the SSH intersection and do not bypass the bridge', async () => {
  const turn=lookupTurn('read',[{path:'a.go',data:'a'},{path:'b.go',data:'b'}]);
  const env={BOTSTEAM_DEFER_TOOLS:'1',BOTSTEAM_SSH_TOOLS:'["read","grep","read_batch"]'};
  const f=await controlFixture({env,dispatch:()=>[403,{error:'permission_denied'}]});
  await finishLookup(f,turn);
  await finishLookup(f,lookupTurn('grep',[{data:{matches:Array.from({length:10},(_,i)=>({path:`${i}.js`}))}}]));
  assert(f.active().includes('read_batch')&&!f.active().includes('code_context'));
  assert.equal(f.requests.length,0);
  await assert.rejects(f.tools.get('read_batch').execute('denied',{files:[{path:'a.go'}]}),/permission_denied/);
  assert.equal(f.requests.length,1);
  for(const extra of [{BOTSTEAM_TOOL_CAPABILITIES:'[]'},{BOTSTEAM_REVIEW_ONLY:'1'},{BOTSTEAM_READ_ONLY:'1'},{BOTSTEAM_SSH_TOOLS:'["read","task_history"]'}]){
    const restricted=await controlFixture({env:{...env,...extra}});
    const active=[...restricted.active()];
    await finishLookup(restricted,turn);
    assert.deepEqual([...restricted.active()],active);
  }
});

test('read_only exposes pure read tools and blocks apply_patch, git_inspect, tool_search', async () => {
  const f = await controlFixture({ env: { BOTSTEAM_READ_ONLY: '1', BOTSTEAM_DEFER_TOOLS: '1' } });
  const active = f.active();
  for (const allowed of ['read_batch', 'code_context', 'test_impact', 'code_query']) {
    assert(active.includes(allowed), `read_only should expose ${allowed}`);
  }
  for (const blocked of ['apply_patch', 'git_inspect', 'tool_search', 'write', 'edit', 'bash']) {
    assert(!f.tools.has(blocked) || !active.includes(blocked), `read_only must block ${blocked}`);
  }
});

test('review_only keeps closed allowlist without new efficiency tools', async () => {
  const f = await controlFixture({ env: { BOTSTEAM_REVIEW_ONLY: '1', BOTSTEAM_READ_ONLY: '1' } });
  const active = f.active();
  for (const blocked of ['read_batch', 'code_context', 'test_impact', 'git_inspect', 'apply_patch', 'code_query']) {
    assert(!active.includes(blocked), `review_only must not expose ${blocked}`);
  }
});

test('recheck suggestions require matching read versions for every stale path and never reissue tools',async()=>{
  const version='a'.repeat(64), other='b'.repeat(64);
  for (const variant of ['normal','different','truncated','partial','missing','budget','unobserved','ssh-denied']) {
    const paths=['a.go','b.go'], records=paths.map(path=>({path,status:'ok',version,ranges:[{start:20,end:variant==='budget'?160:40,text:'PRIVATE_SOURCE'}]}));
    const f=await controlFixture({dispatch:(_,body)=>body.name==='read_batch'?[200,{items:records,truncated:variant==='truncated'}]:[200,{status:variant==='partial'?'partial':'rejected',applied:[],error:'version_mismatch',recheck_path:'a.go',recheck_paths:paths}],env:variant==='ssh-denied'?{BOTSTEAM_SSH_TOOLS:'["apply_patch"]'}:{}});
    if(variant!=='unobserved'&&variant!=='ssh-denied')await f.tools.get('read_batch').execute('read',{files:paths.map(path=>({path}))});
    const expected_versions=paths.map(path=>({path,version:path==='a.go'?version:variant==='different'?other:variant==='missing'?'missing':version}));
    const before=f.requests.length, result=await f.tools.get('apply_patch').execute('patch',{expected_versions});
    assert.equal(f.requests.length,before+1);assert.doesNotMatch(result.content[0].text,/PRIVATE_SOURCE|a{64}/);
    const suggestion=JSON.parse(result.content[0].text).suggested_read_batch;
    if(variant==='normal')assert.deepEqual(suggestion,{files:paths.map(path=>({path,ranges:[[20,40]]})),force:true});
    else assert.equal(suggestion,undefined,variant);
  }
});

test('only the next matching forced batch can count as a successful conflict recheck',async()=>{
  for (const variant of ['ok','partial','changed','notForced','cancelled']) {
    const path='a.go',version='a'.repeat(64), item={path,version,status:'ok',ranges:[{start:8,end:9,text:'prior'}]};
    const f=await controlFixture({dispatch:(_,body)=>body.name==='apply_patch'?[409,{status:'rejected',applied:[],error:'version_mismatch',recheck_path:path}]:[200,{items:[item]}]});
    const read=(id,args)=>f.tools.get('read_batch').execute(id,args);
    await read('before',{files:[{path}]});
    const rejected=await f.tools.get('apply_patch').execute('patch',{expected_versions:[{path,version}]});
    assert.equal(rejected.details.recheckSuggested,true);
    const req=JSON.parse(rejected.content[0].text).suggested_read_batch;
    if(variant==='partial')item.truncated=true;
    if(variant==='changed')req.files[0].ranges=[[15,20]];
    if(variant==='notForced')req.force=false;
    if(variant==='cancelled')await read('different',{files:[{path:'other.go'}]});
    assert.equal((await read('after',req)).details.recheckMatched,variant==='ok'?true:undefined);
    assert.equal((await read('again',req)).details.recheckMatched,undefined);
  }
});

test('failed patches preserve rejection advice, skip automatic scans and do not retry', async () => {
  for (const [status, kind] of [[400,'invalid_patch'],[409,'context_not_found'],[409,'ambiguous_context'],[409,'version_mismatch'],[400,'invalid_expected_versions'],[200,'partial'],[200,'unknown']]) {
    const state = status === 200 ? kind : 'rejected';
    const f=await controlFixture({dispatch:()=>[status,{status:state,applied:[],error:kind,changed_paths:state==='partial'?['a.go']:[]}]});
    let scans=0;
    const result=await f.tools.get('apply_patch').execute('patch',{},undefined,undefined,{executeTool(){scans++;}});
    assert.equal(scans,0);
    assert.equal(f.requests.length,1);
    assert.equal(result.structuredContent.status,state);
    if(state==='rejected') {
      assert(result.isError);
      assert(JSON.parse(result.content[0].text).hint);
    }
  }
  const denied=await controlFixture({dispatch:()=>[403,{status:'rejected',applied:[],error:'permission_denied'}]});
  await assert.rejects(denied.tools.get('apply_patch').execute('denied',{}),/permission_denied/);
});

test('code_query advertises read_symbol and extended args; web_fetch supports urls+prompt; apply_patch forwards structuredContent', async () => {
  const f = await controlFixture({
    dispatch: (route, body) => {
      if (route === 'tool' && body.name === 'apply_patch') {
        return [200, { status: 'partial', applied: [{ path: 'a.go', kind: 'update' }], changed_paths: ['a.go'] }];
      }
      return [200, { ok: true }];
    },
  });
  const cq = f.tools.get('code_query').parameters;
  assert(cq.properties.operation.enum.includes('read_symbol'));
  const symbolArgs = cq.allOf.find(rule => rule.if.properties.operation.const === 'read_symbol').then.properties.args;
  assert.equal(symbolArgs.additionalProperties, false);
  assert.deepEqual(Array.from(symbolArgs.required), ['symbols']);
  assert(!('query' in symbolArgs.properties));
  assert(f.tools.get('apply_patch').parameters.required.includes('expected_versions'));
  for (const field of ['symbols', 'include_callers', 'include_callees', 'include_body', 'depth', 'max_matches', 'max_results', 'max_answer_chars', 'output_format', 'include_kinds', 'exclude_kinds']) {
    assert(field in cq.properties.args.properties, `code_query missing ${field}`);
  }
  const wf = f.tools.get('web_fetch').parameters;
  assert('url' in wf.properties && 'urls' in wf.properties && 'prompt' in wf.properties);
  assert(!Array.isArray(wf.required) || !wf.required.includes('url'), 'url must not be unconditionally required when urls is used');

  const res = await f.tools.get('apply_patch').execute('ap1', { patch: '*** Begin Patch\n*** End Patch' });
  assert.equal(res.structuredContent.status, 'partial');
  assert.deepEqual(res.structuredContent.changed_paths, ['a.go']);
});

test('teammate ownership seen at read time reaches the model once and never rewrites history', async () => {
  const f = await controlFixture();
  const project = messages => {
    for (const hook of f.hooks.context_with_system) messages = hook({ messages })?.messages || messages;
    return messages;
  };
  const batch = conflict => JSON.stringify({items:[{status:'ok',path:'a.go',version:'a'.repeat(64),...(conflict ? {write_conflict:conflict} : {}),ranges:[{start:1,end:1,text:'body'}]}]});
  const reply = (toolName,text,readConflictV1,isError=false) => ({role:'toolResult',toolName,toolCallId:'x',isError,details:readConflictV1 ? {readConflictV1} : undefined,content:[{type:'text',text}]});
  const messages = [reply('read','one','teammate_claim'),reply('read_batch',batch('teammate_scope'),'batch'),
    reply('read','two'),reply('read','three','SECRET'),reply('read','four','teammate_claim',true),reply('read_batch',batch(),'batch'),reply('grep','five','teammate_claim')];
  const before = JSON.stringify(messages), out = project(messages);
  assert.match(out[0].content[0].text,/^\[teammate_claim\].*Do not edit[^\n]*\none$/);
  const parsed = JSON.parse(out[1].content[0].text);
  assert.match(parsed.write_notice,/write_conflict/);
  assert.equal(parsed.items[0].ranges[0].text,'body');
  for (let i=2;i<messages.length;i++) assert.equal(out[i].content[0].text,messages[i].content[0].text);
  assert.equal(JSON.stringify(messages),before);
  assert.equal(JSON.stringify(project([...messages,reply('read','later')]).slice(0,messages.length)),JSON.stringify(out));
});

test('activity shows a teammate cue only for confirmed reads', () => {
  const window = {};
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/activity.js'), 'utf8'), {window, URL});
  const act = window.BotsTeamActivity;
  const end = extra => act.merge(null,{type:'tool_execution_end',payload:JSON.stringify({toolName:'read',args:{path:'a.go'},readConflict:true,...extra})});
  assert.equal(act.describe(end()).outcome,'队友负责中');
  assert.equal(act.describe(end()).quietOutcome,false);
  assert.equal(act.describe(end(),true).outcome,"Teammate's file");
  assert.equal(act.describe(end({resultIncomplete:true})).outcome,'结果不完整');
  for (const extra of [{isError:true},{toolName:'grep'},{readConflict:'yes'}]) assert.equal(end(extra).readConflict,false);
});

test('batch read replaces requested ranges with actual results without file content', () => {
  const window = {};
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/activity.js'), 'utf8'), {window, URL});
  const act = window.BotsTeamActivity;
  const start = act.merge(null, {type:'tool_execution_start', payload:JSON.stringify({toolName:'read_batch',toolItems:[{path:'a.go',lines:'1-99',status:'requested'}]})});
  const end = act.merge(start, {type:'tool_execution_end', payload:JSON.stringify({toolName:'read_batch',batchComplete:1,batchItems:2,resultIncomplete:true,
    toolItems:[{path:'a.go',lines:'1-4',status:'ok',text:'SECRET'},{path:'b.go',status:'error'},{path:'../private',status:'error'}],summary:'SECRET'})});
  assert.equal(end.items.length, 2);
  assert.equal(end.items[0].lines, '1-4');
  assert.equal(end.items[0].text, undefined);
  assert.equal(act.describe(end).output,'');
  assert.equal(act.describe(end).outcome,'1/2 完整');
  assert.ok(act.describe(end).detail.includes('a.go:1-4'));
  assert.equal(act.merge(end, {type:'tool_execution_start',payload:'{}'}),end);
});

test('web/activity.js renders new tool labels and partial apply_patch status safely', () => {
  const window = {
    BotsTeamTurnChanges: { receiptPath: (p) => p },
  };
  const ctx = { window, URL };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../web/activity.js'), 'utf8'), ctx);
  const act = window.BotsTeamActivity;
  const call = act.merge(null, {
    id: 1,
    task_id: 't1',
    run_id: 'r1',
    type: 'tool_execution_end',
    payload: JSON.stringify({
      toolCallId: 'ap1',
      toolName: 'apply_patch',
      isError: true,
      patchStatus: 'partial',
      changedPaths: ['pkg/a.go'],
      summary: '',
    }),
  });
  assert.equal(call.patchStatus, 'partial');
  assert.deepEqual([...call.changedPaths], ['pkg/a.go']);
  const zh = act.describe(call, false, 'completed');
  assert.equal(zh.title, '多文件补丁');
  assert.equal(zh.outcome, '部分应用');
  assert.equal(zh.changed, true);

  const cqCall = act.merge(null, {
    id: 2,
    task_id: 't1',
    run_id: 'r1',
    type: 'tool_execution_end',
    payload: JSON.stringify({
      toolCallId: 'cq1',
      toolName: 'code_query',
      args: { operation: 'read_symbol' },
      summary: '',
    }),
  });
  const en = act.describe(cqCall, true, 'completed');
  assert.equal(en.title, 'Code query');
  assert.equal(en.detail, 'read_symbol');
});
