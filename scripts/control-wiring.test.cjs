'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const ts=require('typescript');
const directory=path.join(__dirname,'../resources/extensions');
const code=ts.transpileModule(fs.readFileSync(path.join(directory,'control.ts'),'utf8'),{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText;

async function fixture({ssh=false,managed=false,dispatch}){
  const tools=new Map(),hooks={},exports={},requests=[];
  const definition=(_cwd,opts)=>({label:'file',description:'file',parameters:{type:'object',properties:{path:{type:'string'}}},
    async execute(_id,args){
      if(args.edits)await opts.operations.readFile(args.path);
      await opts.operations.writeFile(args.path,args.content??'fixture');
      return {content:[{type:'text',text:'ok'}]};
    }});
  const env={BOTSTEAM_BRIDGE_URL:'http://127.0.0.1:9/api/runtime',BOTSTEAM_RUN_TOKEN:'fixture',BOTSTEAM_TOOL_CAPABILITIES:'["files","shell"]',
    ...(ssh?{BOTSTEAM_SSH_TOOLS:'["read","bash"]'}:{}),...(managed?{BOTSTEAM_MANAGED_BASH:'1'}:{})};
  const context={exports,process:{env,platform:'darwin',cwd:()=>'/fixture'},Set,Map,AbortSignal,Buffer,TextEncoder,
    require(name){if(name.startsWith('./'))return require(path.join(directory,name));assert.equal(name,'@earendil-works/pi-coding-agent');return{createWriteTool:definition,createEditTool:definition};},
    async fetch(url, options){const route=new URL(url).pathname.split('/').at(-1),body=JSON.parse(options.body);requests.push({route,body});const [status,data]=dispatch(route,body);return {ok:status===200,status,json:async()=>data};}};
  vm.runInNewContext(code,context);
  await exports.default({registerTool(tool){tools.set(tool.name,tool);},on(name,fn){(hooks[name]??=[]).push(fn)},getActiveTools:()=>[],setActiveTools(){}});
  return {tools,hooks,requests};
}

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
