'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const ts=require('typescript');
const directory=path.join(__dirname,'../resources/extensions');
const code=ts.transpileModule(fs.readFileSync(path.join(directory,'control.ts'),'utf8'),{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;

async function fixture({ssh=false,managed=false,restored=[],loader=true,mcpDefersTools=false,dispatch,env:extra={}}){
  const tools=new Map(),hooks={},exports={},requests=[],registrations=[];let active=[...restored],initialized=false;
  const definition=(_cwd,opts)=>({label:'file',description:'file',parameters:{type:'object',properties:{path:{type:'string'}}},
    async execute(_id,args){
      if(args.edits)await opts.operations.readFile(args.path);
      await opts.operations.writeFile(args.path,args.content??'fixture');
      return {content:[{type:'text',text:'ok'}]};
    }});
  const env={BOTSTEAM_BRIDGE_URL:'http://127.0.0.1:9/api/runtime',BOTSTEAM_RUN_TOKEN:'fixture',BOTSTEAM_TOOL_CAPABILITIES:'["files","shell"]',
    ...(ssh?{BOTSTEAM_SSH_TOOLS:'["read","bash"]'}:{}),...(managed?{BOTSTEAM_MANAGED_BASH:'1'}:{}),...extra};
  const context={exports,process:{env,platform:'darwin',cwd:()=>'/fixture'},Set,Map,AbortSignal,Buffer,TextEncoder,
    require(name){if(name==='./control-mcp.ts')return {...require(path.join(directory,name)),attachMCP:async()=>mcpDefersTools};if(name.startsWith('./'))return require(path.join(directory,name));assert.equal(name,'@earendil-works/pi-coding-agent');return{createReadTool:()=>({label:"read",parameters:{},execute:async()=>({content:[{type:"text",text:"native"}]})}),createWriteTool:definition,createEditTool:definition,createToolSearchExtension:!loader?undefined:()=>pi=>pi.registerTool({name:'tool_search',description:'search',parameters:{},defaultActive:false})};},
    async fetch(url, options){const route=new URL(url).pathname.split('/').at(-1),body=JSON.parse(options.body);requests.push({route,body});const [status,data]=dispatch(route,body);return {ok:status===200,status,json:async()=>data};}};
  vm.runInNewContext(code,context);
  await exports.default({registerTool(tool){tools.set(tool.name,tool);registrations.push(tool.name);},on(name,fn){(hooks[name]??=[]).push(fn)},getActiveTools:()=>active,setActiveTools(names){active=names;},getAllTools(){
    if(!initialized)throw new Error('Extension runtime not initialized. Action methods cannot be called during extension loading.');
    return [...tools.values()];
  }});
  initialized=true;
  return {tools,hooks,requests,registrations,active:()=>active};
}

test('Go opt-in defers occasional tools behind native tool_search; everyday tools stay declared',async()=>{
  const f=await fixture({env:{BOTSTEAM_DEFER_TOOLS:'1'},dispatch:()=>{throw new Error('no bridge call expected');}});
  for(const hook of f.hooks.session_start)hook({},{});
  const active=f.active();
  for(const name of ['read','edit','write','bash','grep','find','ask_user','todo_write','memory_list','memory_search','skill_read','tool_search'])assert(active.includes(name),name);
  for(const name of ['memory_save','skill_save','GenerateImages','plugin_call','plugin_list','task_result','context_compact']){
    assert.equal(f.tools.get(name).exposure,'deferred',name);assert(!active.includes(name),name);
  }
  // Without MCP the loader needs no Go round trip; each loaded call is still authorized.
  for(const hook of f.hooks.tool_call)assert.equal(await hook({toolName:'tool_search',toolCallId:'s',input:{query:'memory'}},{}),undefined);
  const plain=await fixture({dispatch:()=>[200,{}]});
  for(const hook of plain.hooks.session_start)hook({},{});
  assert(plain.active().includes('memory_save')&&!plain.tools.has('tool_search')&&!plain.tools.get('memory_save').exposure);
});

test('tool_search uses MCP authorization only when MCP tools are deferred',async()=>{
  for(const mcpDefersTools of [false,true]){
    const f=await fixture({mcpDefersTools,env:{BOTSTEAM_MCP_CONFIG:'/fixture/mcp.json',BOTSTEAM_DEFER_TOOLS:'1'},dispatch:()=>[200,{}]});
    for(const hook of f.hooks.session_start)await hook({},{});
    assert(f.active().includes('tool_search'));
    const event={toolName:'tool_search',toolCallId:'search',input:{query:'memory'}};
    for(const hook of f.hooks.tool_call)assert.equal(await hook(event,{}),undefined);
    for(const hook of f.hooks.tool_result)await hook(event,{});
    assert.deepEqual(f.requests,mcpDefersTools?[
      {route:'authorize',body:{call_id:'search',tool:'tool_search',input:event.input}},
      {route:'release',body:{call_id:'search',failed:false}},
    ]:[]);
  }
});

test('deferred MCP and managed tools share one loader; discovered tools still use bridge authorization',async()=>{
  for(const defer of ['0','1']){
    const f=await fixture({mcpDefersTools:true,env:{BOTSTEAM_MCP_CONFIG:'/fixture/mcp.json',BOTSTEAM_DEFER_TOOLS:defer},dispatch:()=>[403,{error:'permission_denied'}]});
    for(const hook of f.hooks.session_start)await hook({},{});
    assert.equal(f.registrations.filter(name=>name==='tool_search').length,1);
    assert(f.active().includes('tool_search'));
    if(defer==='1')assert(!f.active().includes('memory_save'));
    const args={title:'fixture',content:'fixture'};
    await assert.rejects(f.tools.get('memory_save').execute('deny',args),/permission_denied/);
    assert.deepEqual(f.requests,[{route:'tool',body:{name:'memory_save',call_id:'deny',args}}]);
  }
});

test('Pi file wrappers send preserved raw aliases to Go before SSH read, edit snapshot or write',async()=>{
  for(const [name,ssh,raw] of [
    ['read',true,{path:'.npmrc',file_path:'other',offset:'1'}],
    ['write',false,{path:'project.txt',filePath:'victim.txt',content:'fixed fixture'}],
    ['edit',false,{path:'.netrc',edits:[{oldText:'left',old_text:'right',newText:'fixture'}]}],
  ]){
    const {tools,requests}=await fixture({ssh,dispatch:()=>[400,{error:'invalid_arguments',code:'alias_conflict'}]});
    const tool=tools.get(name),parsed=tool.prepareArguments(raw);
    if(name==='read')parsed.offset=1; // simulate Pi's coerce:true validator
    await assert.rejects(tool.execute('conflict',parsed),/alias_conflict/);
    assert.deepEqual(requests,[{route:'validate-tool-arguments',body:{name,args:raw}}]);
  }
});

test('file wrappers use canonical Go parameters, including SSH offsets',async()=>{
  const f=await fixture({ssh:true,dispatch(route){
    if(route==='validate-tool-arguments')return [200,{args:{path:'canonical.txt',offset:2,limit:1}}];
    return [200,{path:'canonical.txt',version:'digest',content:'first\nsecond\nthird'}];
  }});
  const read=f.tools.get('read');
  const result=await read.execute('allowed',read.prepareArguments({file_path:'canonical.txt',offset:2,limit:1}));
  assert.deepEqual(f.requests[1],{route:'ssh-tool',body:{name:'read',call_id:'allowed',args:{path:'canonical.txt',offset:2,limit:1}}});
  assert.equal(JSON.parse(result.content[0].text).content,'2: second');
});

test('managed Bash, wait and stop use only the job bridge and running receipts have no exit code',async()=>{
  const f=await fixture({managed:true,dispatch:(route,body)=>{
    assert.equal(route,'command-job');
    return [200,body.name==='task_stop'?{job_id:'fixture',state:'stopped'}:{job_id:'fixture',state:'running',background:true,notifyOnExit:false}];
  }});
  for(const name of ['bash','task_wait','task_stop']){
    const args=name==='bash'?{command:'printf fixture'}:{job_id:'fixture'};
    for(const hook of f.hooks.tool_call)assert.equal(await hook({toolName:name,toolCallId:name,input:args},{}),undefined);
    const result=await f.tools.get(name).execute(name,args);
    assert.equal(result.isError,false);
    assert(!Object.hasOwn(result.structuredContent,'exit_code'));
    for(const hook of f.hooks.tool_result)await hook({toolName:name,toolCallId:name});
  }
  assert.deepEqual(f.requests.map(r=>r.body.name),['bash','task_wait','task_stop']);
  const ssh=await fixture({managed:true,ssh:true,dispatch:()=>[200,{}]});
  assert(!ssh.tools.has('task_wait')&&!ssh.tools.has('task_stop'));
});

test('Pi memory catalog matches ACP and keeps capability flags private',async()=>{
  const f=await fixture({dispatch:()=>[200,{}]});
  const catalog=JSON.parse(fs.readFileSync(path.join(directory,'../../internal/sshmcp/coordinator_tools.json'),'utf8'));
  for(const name of ['memory_list','memory_search','memory_save','memory_forget']){
    const entry=catalog.find(x=>x.tool.name===name), tool=f.tools.get(name);
    assert.equal(entry.role,'shared');assert.equal(entry.tool.description,tool.description);
    assert.deepEqual(entry.tool.inputSchema,JSON.parse(JSON.stringify(tool.parameters)));
    assert.equal(tool.parameters.additionalProperties,false);
  }
  const list=f.tools.get('memory_list'), search=f.tools.get('memory_search'), save=f.tools.get('memory_save');
  assert.deepEqual(Object.keys(list.parameters.properties).sort(),['include_archived','limit','offset','scope']);
  assert(!Object.hasOwn(search.parameters.properties,'allow_deferred'));
  assert.equal(save.parameters.properties.summary.maxLength,120);
  const tier=save.parameters.properties.pin_tier;
  assert.equal(tier.enum,undefined);
  assert.equal(tier.type,'string');
  const valid=new RegExp(tier.pattern);
  for(const value of ['','title','summary']) assert(valid.test(value));
  for(const value of ['TITLE','private','titlesummary','summary ']) assert(!valid.test(value));
  assert.equal(save.parameters.properties.summary_confirmed.type,'boolean');
  await list.execute('list',{limit:2});await search.execute('find',{query:'abc'});
  assert.deepEqual(f.requests.map(x=>x.body.args),[{limit:2},{query:'abc',allow_deferred:true}]);
});

test('review allows directory lookup without loading write, shell or external tools',async()=>{
  const f=await fixture({env:{BOTSTEAM_REVIEW_ONLY:'1',BOTSTEAM_MCP_CONFIG:'/fixture/mcp.json'},dispatch:()=>[200,{}]});
  for(const hook of f.hooks.session_start)await hook({},{});
  assert(f.active().includes('memory_list'));
  for(const name of ['memory_save','memory_forget','skill_save','bash','write','edit','plugin_call','tool_search','mcp__demo__tool'])assert(!f.active().includes(name),name);
});

test('memory failures expose only fixed codes and reasons, not host text',async()=>{
  for(const [status,code,reason,want] of [[409,'conflict','employee_core_limit','employee_core_limit'],[400,'invalid_input','summary_sync_required','summary_sync_required'],[400,'invalid_input','summary_invalid','without semicolons'],[400,'invalid_input','possible_credential','possible_credential'],[400,'invalid_input','private reason','unavailable'],[503,'private code','unknown','unavailable']]){
    const f=await fixture({dispatch:()=>[status,{code,reason,error:'private SQL text'}]});
    await assert.rejects(f.tools.get('memory_save').execute('save',{title:'a',content:'b'}),err=>err.message.includes(want)&&!err.message.includes('private'));
    await assert.rejects(f.tools.get('memory_search').execute('find',{query:'abc'}),/Memory search unavailable/);
  }
});

test('post-edit syntax diagnostics are model text only, never file details',async()=>{
  for(const name of ['write','edit']) for(const status of ['checked','clean','skipped']){
    const changes={added:2,removed:1};
    const f=await fixture({env:name==='edit'?{BOTSTEAM_SSH_TOOLS:'["read","edit"]'}:{},dispatch(route,body){
      if(route==='validate-tool-arguments')return [200,{args:body.args}];
      assert.equal(route,'file');
      if(body.name==='read')return [200,{content:'old',version:'v1'}];
      assert.equal(body.name,name);
      if(name==='edit')assert.equal(body.args.expected_version,'v1');
      return [200,{ok:true,changes,diagnostics:{status:status==='clean'?'checked':status,source:'go/parser',new_errors:status==='clean'?[]:[{line:18,column:7,code:'syntax',message:'expected operand'}],truncated:true}}];
    }});
    const tool=f.tools.get(name);
    const args={path:'src/main.go',...(name==='edit'?{edits:[{oldText:'old',newText:'new'}]}:{content:'new'})};
    const result=await tool.execute('id',tool.prepareArguments(args));
    assert.deepEqual(JSON.parse(JSON.stringify(result.details)),{changes});
    assert.equal(result.content[0].text,'ok');
    assert.equal(result.content.length,status==='checked'?2:1);
    if(status==='checked')assert.match(result.content[1].text,/快速静态诊断（go\/parser，仅新增错误；不等同于完整测试通过）：\nsrc\/main.go:18:7 expected operand\n（已截断）/);
  }
});

test('normal writes embed bounded test suggestions once; failures and cancellation never replay writes',async()=>{
  const nested=[], writes=[];
  const f=await fixture({env:{BOTSTEAM_DEFER_TOOLS:'1'},dispatch(route,body){
    if(route==='validate-tool-arguments')return [200,{args:body.args}];
    assert.equal(route,'file');
    writes.push(body.args.path);
    return [200,{ok:true,impact_path:body.args.path,changes:{added:1,removed:0}}];
  }});
  const ctx={async executeTool(name,args,options){
    nested.push([name,args.files[0],args.scope,!!options.signal]);
    if(args.files[0]==='b.go')throw new Error('offline');
    if(args.files[0]==='c.go')return {isError:true};
    const argv=args.files[0]==='d.go'?['x'.repeat(1800)]:['go','test','./pkg'];
    return {result:{content:[{type:'text',text:JSON.stringify({incomplete:false,suggested_checks:[{cwd:'.',argv}]})}]}};
  }};
  const write=f.tools.get('write');
  for(const [i,path] of ['a.go','a.go','b.go','c.go','skip.md','cancel.go','d.go','e.go'].entries()){
    const result=await write.execute(String(i),write.prepareArguments({path,content:'ok'}),path==='cancel.go'?AbortSignal.abort():undefined,undefined,ctx);
    assert.equal(result.content[0].text,'ok');
    assert.equal(result.content.length,i===0?2:1);
    if(i===0)assert.match(result.content[1].text,/suggested_not_run/);
  }
  assert.equal(writes.length,8);
  assert.deepEqual(nested,['a.go','b.go','c.go','d.go'].map(p=>['test_impact',p,'direct',true]));
});

test('pairing is offered once on managed Bash only, never at the cost of the check itself',async()=>{
  for(const managed of [false,true]) {
    const f=await fixture({managed,restored:['read','bash','write'],dispatch(route,body){
      if(route==='validate-tool-arguments')return [200,{args:body.args}];
      assert.equal(route,'file');
      return [200,{ok:true,impact_path:body.args.path,changes:{added:1,removed:0}}];
    }});
    const ctx={async executeTool(name,{files}){
      assert.equal(name,'test_impact');
      const argv=['go','test',files[0]==='wide.go'?'x'.repeat(1340):'./pkg'];
      return {result:{content:[{type:'text',text:JSON.stringify({incomplete:false,suggested_checks:[{cwd:'.',argv}]})}]}};
    }};
    const write=f.tools.get('write');
    for(const path of ['wide.go','a.go','b.go']) {
      const r=await write.execute(path,write.prepareArguments({path,content:'ok'}),undefined,undefined,ctx);
      const hint=JSON.parse(r.content[1].text).test_impact;
      assert.equal(hint.status,'suggested_not_run');
      assert.equal(!!hint.same_turn,managed&&path==='a.go');
      assert.ok(Buffer.byteLength(JSON.stringify(hint))<=1536);
    }
  }
});

test('delegate_tasks declares optional changes or content review scope',async()=>{
  const f=await fixture({env:{BOTSTEAM_TOOLSET:'leader',BOTSTEAM_TOOL_CAPABILITIES:'["planning"]'},dispatch:()=>[200,{}]});
  const schema=f.tools.get('delegate_tasks').parameters;
  assert.deepEqual(Array.from(schema.properties.review_scope.enum),['changes','content']);
  assert(!schema.required.includes('review_scope'));
});

test('SSH discovery, restored tools and codemode stay inside the registered role catalog',async()=>{
  const catalog=['read','grep','write','edit','bash','code_query','task_history','task_result','skill_list','ask_user','web_search','web_fetch'];
  const denied=['plugin_list','plugin_call','mcp__a__t','powershell','computer_action','repo_map','context_compact','delegate_tasks','memory_save'];
  const env={BOTSTEAM_SSH_TOOLS:JSON.stringify(catalog),BOTSTEAM_DEFER_TOOLS:'1',BOTSTEAM_CODEMODE:'1',BOTSTEAM_MCP_CONFIG:'/never',BOTSTEAM_REPO_MAP_ENABLED:'1'};
  const f=await fixture({env,restored:[...denied,'task_history'],mcpDefersTools:true,dispatch:()=>[403,{error:'denied'}]});
  for(const hook of f.hooks.session_start)await hook({},{});
  for(const name of ['code_query','task_result','task_history','skill_list'])assert.equal(f.tools.get(name).exposure,'deferred');
  assert.deepEqual([...f.active()].sort(),['read','grep','write','edit','bash','ask_user','web_search','web_fetch','task_history','tool_search','codemode'].sort());
  for(const toolName of denied){
    assert(!f.tools.has(toolName),toolName);
    for(const parentToolCallId of [undefined,'nested'])assert((await f.hooks.tool_call.at(-1)({toolName,parentToolCallId},{}))?.block,toolName);
  }
  for(const toolName of ['tool_search','code_query','bash'])assert.equal(await f.hooks.tool_call.at(-1)({toolName,parentToolCallId:'nested'},{}),undefined);
  assert.equal(f.requests.length,0);
  await assert.rejects(f.tools.get('code_query').execute('query',{}),/denied/);
  assert.equal(f.requests[0].route,'tool');
  const leader=await fixture({env:{...env,BOTSTEAM_TOOLSET:'leader'}});
  for(const hook of leader.hooks.session_start)await hook({},{});
  assert(leader.active().includes('task_result'));
  const noLoader=await fixture({env,loader:false,restored:denied});
  for(const hook of noLoader.hooks.session_start)await hook({},{});
  assert.deepEqual([...noLoader.active()].sort(),[...catalog,'codemode'].sort());
});

test('SSH read-only, review and empty intersection never enable a loader',async()=>{
  for(const extra of [{BOTSTEAM_READ_ONLY:'1'},{BOTSTEAM_REVIEW_ONLY:'1'},{BOTSTEAM_TOOL_CAPABILITIES:'[]'}]){
    const f=await fixture({env:{BOTSTEAM_SSH_TOOLS:'["read","code_query","bash"]',BOTSTEAM_DEFER_TOOLS:'1',...extra},restored:['tool_search','plugin_list','code_query']});
    for(const hook of f.hooks.session_start)await hook({},{});
    assert(!f.tools.has('tool_search')&&!f.active().includes('tool_search')&&!f.active().includes('bash'));
    if(extra.BOTSTEAM_TOOL_CAPABILITIES)assert.equal(f.active().length,0);
  }
});

test('SSH read_lines pages retain one numbering pass, empty ranges and receipt-only status',async()=>{
  const f=await fixture({ssh:true,dispatch(route,{name,args}){
    if(route==='validate-tool-arguments')return [200,{args}];
    if(name==='bash')return [200,{done:true,cleanup:'confirmed',exit_code:1,output:'duplicate',summary:{output:'PASS',complete:false}}];
    const empty=args.offset>4;
    return [200,{path:'a',version:'full',total_lines:4,offset:args.offset,returned_lines:empty?0:2,end_line:4,content:empty?'':'三\r\n',truncated:false}];
  }});
  for(const [offset,want] of [[3,'3: 三\r\n4: '],[5,'']]){
    const result=await f.tools.get('read').execute('p',{path:'a',offset,limit:2});
    const data=JSON.parse(result.content[0].text);assert.equal(data.content,want);assert.equal(data.total_lines,4);
  }
  const shell=await f.tools.get('bash').execute('s',{command:'test'});
  assert(shell.isError);assert.equal(shell.details.exitCode,1);assert(!shell.content[0].text.includes('duplicate'));
});

test('btlog references use only authenticated log reads and never native file operations',async()=>{
  const ref='btlog://'+'a'.repeat(48);
  for(const ssh of [false,true]){
    const f=await fixture({managed:!ssh,env:ssh?{BOTSTEAM_SSH_TOOLS:'["read","grep","ls","find","write","edit"]'}:{},dispatch(route,{args}){
      if(route==='validate-tool-arguments')return [200,{args}];
      assert.equal(route,'run-log');return [200,{lines:[{line:3000,text:'failure'}],total_lines:5000}];
    }});
    for(const name of ['read','grep']){
      const result=await f.tools.get(name).execute('call',{path:ref,offset:3000,...(name==='grep'?{pattern:'failure'}:{})});
      assert.equal(JSON.parse(result.content[0].text).lines[0].line,3000);
    }
    for(const name of ['ls','find','write','edit'])await assert.rejects(f.tools.get(name).execute('bad',{path:ref,edits:[{}]}),/Run log/i);
    assert.equal(f.requests.filter(r=>r.route==='run-log').length,2);
    if(!ssh)assert.equal((await f.tools.get('read').execute('native',{path:'x'})).content[0].text,'native');
  }
});

test('repo_map requires a frozen Go opt-in, files and ordinary deferred local Pi',async()=>{
  const enabled={BOTSTEAM_DEFER_TOOLS:'1',BOTSTEAM_REPO_MAP_ENABLED:'1'};
  for(const extra of [{},{BOTSTEAM_REPO_MAP_ENABLED:'0'},{BOTSTEAM_TOOL_CAPABILITIES:'[]'},{BOTSTEAM_READ_ONLY:'1'},{BOTSTEAM_REVIEW_ONLY:'1'},{BOTSTEAM_SSH_TOOLS:'["read","repo_map"]'}]){
    const f=await fixture({env:{...enabled,...extra},restored:Object.keys(extra).length?['repo_map']:[],dispatch:()=>[200,{entries:['a.go:1']} ]});
    for(const hook of f.hooks.session_start)await hook({},{});
    assert(!f.active().includes('repo_map'));
    if(Object.keys(extra).length){assert(!f.tools.has('repo_map'));assert((await f.hooks.tool_call.at(-1)({toolName:'repo_map',parentToolCallId:'nested'},{})).block);continue;}
    const tool=f.tools.get('repo_map');assert.equal(tool.exposure,'deferred');
    assert.equal((await tool.execute('map',{path:'src'})).content[0].text,'{"entries":["a.go:1"]}');
    assert.equal(f.requests[0].route,'tool');
  }
});

test('side chat exposes only proven bridge text reads, never native or deferred tools',async()=>{
  for(const read of [true,false]){
    const env={BOTSTEAM_SIDE_CHAT:'run',BOTSTEAM_SIDE_CHAT_CHALLENGE:'once',BOTSTEAM_SIDE_CHAT_READ:read?'1':'0',BOTSTEAM_MCP_CONFIG:'untrusted',BOTSTEAM_CODEMODE:'1',BOTSTEAM_DEFER_TOOLS:'1',BOTSTEAM_TOOLSET:'leader'};
    const f=await fixture({env,restored:['bash','native','tool_search'],dispatch:route=>route==='side-chat-ready'?[200,{ready:true}]:[200,{text:'bridge only'}]});
    const expected=read?['read']:[];
    assert.deepEqual(f.registrations,expected);
    if(read)await assert.rejects(f.tools.get('read').execute('id',{path:'src/a.go'}),/unavailable/);
    for(const hook of f.hooks.session_start)await hook({},{});
    assert.deepEqual([...f.active()],expected);
    assert.deepEqual(f.requests,[{route:'side-chat-ready',body:{run_id:'run',challenge:'once',tools:expected}}]);
    for(const name of ['write','bash','tool_search','codemode','delegate_tasks','ask_user','memory_search','web_search','web_fetch','mcp__x','unknown',...(!read?['read']:[])]){
      assert(f.hooks.tool_call[0]({toolName:name}).block,name);
    }
    if(read){
      const result=await f.tools.get('read').execute('id',{path:'src/a.go'});
      assert.equal(result.content[0].text,'bridge only');
      assert.deepEqual(f.requests[1],{route:'side-chat-read',body:{path:'src/a.go'}});
      f.active().push('bash');
      await assert.rejects(f.tools.get('read').execute('id',{path:'src/a.go'}),/unavailable/);
    }
  }
});

test('task_result advertises the same compact paging contract to Pi and ACP',async()=>{
  const f=await fixture({env:{BOTSTEAM_TOOLSET:'leader'}});
  const pi=f.tools.get('task_result');
  const acp=JSON.parse(fs.readFileSync(path.join(__dirname,'../internal/sshmcp/coordinator_tools.json'),'utf8')).find(row=>row.tool.name==='task_result');
  assert.equal(acp.role,'shared');
  assert.equal(pi.description,acp.tool.description);
  assert.deepEqual(JSON.parse(JSON.stringify(pi.parameters)),acp.tool.inputSchema);
  for(const phrase of ['reply_only=true','partial_output','6000','8000','next_reply_offset > 0','completed upstream siblings'])assert(pi.description.includes(phrase),phrase);
  assert.equal(pi.parameters.properties.reply_limit.maximum,8000);
  assert.equal(pi.parameters.properties.reply_offset.minimum,0);
  assert(!('dependency_only' in pi.parameters.properties));
});

test('Pi explains incompatible file and log filters, preserving raw argument checks',async()=>{
  const f=await fixture({dispatch:(route)=>route==='run-log' ? [400,{error:'invalid_arguments',code:'filters_only_for_files',fields:['glob','context']}] : [400,{error:'invalid_arguments',code:'offset_only_for_logs',fields:['offset']}]});
  const grep=f.tools.get('grep');
  await assert.rejects(grep.execute('file',{path:'src',pattern:'x',offset:2}),/Omit offset for files/);
  await assert.rejects(grep.execute('log',{path:'btlog://'+'a'.repeat(48),pattern:'x',glob:'*.go'}),/Omit glob and context/);
});

test('new memories can omit revisions or use zero, mismatches receive fixed non-secret guidance',async()=>{
  const f=await fixture({dispatch:()=>[400,{code:'invalid_input',reason:'revision_pair_required',error:'PRIVATE'}]});
  const save=f.tools.get('memory_save');
  assert.equal(save.parameters.properties.expected_revision.minimum,0);
  await assert.rejects(save.execute('bad',{title:'x',content:'x',expected_revision:1}),err=>/omit replaces_id and expected_revision/.test(err.message)&&!err.message.includes('PRIVATE'));
});


test('public page fetch stays on the permissioned host bridge for local and SSH Pi',async()=>{
  for (const env of [{},{BOTSTEAM_SSH_TOOLS:'["web_fetch"]'}]) {
    const args={url:'https://go.dev/doc/',max_chars:512,max_age_hours:0};
    const f=await fixture({env,dispatch:()=>[200,{provider:'Keenable',content:'# Documentation',truncated:true,untrusted:true}]});
    const tool=f.tools.get('web_fetch');
    assert.equal(tool.parameters.additionalProperties,false);
    assert.equal(tool.parameters.properties.max_chars.maximum,20000);
    const result=await tool.execute('fetch1',args);
    assert.deepEqual(f.requests,[{route:'tool',body:{name:'web_fetch',call_id:'fetch1',args}}]);
    assert.equal(JSON.parse(result.content[0].text).content,'# Documentation');
  }
});
