'use strict';
const { test } = require('node:test'), assert = require('node:assert/strict'), vm = require('node:vm'), fs = require('node:fs'), path = require('node:path');
function context(extra = {}) { const c = { window: {}, TextEncoder, URL, ...extra }; vm.createContext(c); for (const name of ['dom.js','mcp-interop.js','mcp.js']) vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',name),'utf8'),c); return c; }
const clean = value => JSON.parse(JSON.stringify(value));

test('export/import retains deferred tool restrictions and rejects malformed lists', () => {
  const io = context().window.BotsTeamMCPInterop;
  const server = {id:'nav', type:'stdio', command:'gopls', args:['mcp'], exposure:'deferred', allowed_tools:['go_search']};
  for (const format of ['servers','mcpServers']) {
    const result = io.parse(io.exportConfig([server], format));
    assert.deepEqual(clean(result.servers[0].allowed_tools), ['go_search']);
    assert.equal(result.servers[0].exposure, 'deferred'); assert.equal(result.servers[0].enabled, false);
  }
  for (const bad of ['search', ['*'], ['x','x'], ['']]) assert.equal(io.parse(JSON.stringify({servers:{nav:{command:'gopls',allowed_tools:bad}}})).servers.length, 0);
});

test('imports common Claude/Cursor, VS Code and OpenCode JSON as disabled without mutating input', () => {
  const p = context().window.BotsTeamMCPInterop;
  const formats = [
    {mcpServers:{'My-tool':{command:'npx',args:['-y','example-mcp'],env:{TOKEN:'private'}}}},
    {servers:{'My-tool':{type:'stdio',command:'npx',args:['-y','example-mcp'],env:{TOKEN:'private'}}}},
    {mcp:{servers:{'My-tool':{command:'npx',args:['-y','example-mcp'],env:{TOKEN:'private'}}}}},
    {mcp:{'My-tool':{type:'local',command:['npx','-y','example-mcp'],environment:{TOKEN:'private'},enabled:true}}}
  ];
  for(const config of formats) {
    const raw=JSON.stringify(config),out=p.parse(raw);
    assert.equal(out.servers.length,1); assert.equal(out.servers[0].id,'my_tool'); assert.equal(out.servers[0].enabled,false);
    assert.equal(out.servers[0].env.TOKEN,'private'); assert.deepEqual(clean(out.servers[0].args),['-y','example-mcp']); assert.equal(JSON.stringify(config),raw);
  }
  for(const type of ['http','streamable-http','remote']) {
    const out=p.parse(JSON.stringify({mcpServers:{api:{type,url:'https://example.com/mcp',headers:{Authorization:'Bearer private'}}}}));
    assert.equal(out.servers[0].type,'http');assert.equal(out.servers[0].enabled,false);assert.equal(out.servers[0].headers.Authorization,'Bearer private');
  }
});

test('conflicts, unsupported transports and invalid shapes are explicitly skipped', () => {
  const p=context().window.BotsTeamMCPInterop;
  const bad=[{type:'sse',url:'https://example.com/sse'}, {command:'node',args:['${input:token}']}, {command:'!download'}, {command:'node',env:{PI_SECRET:'private'}}, {command:'node',args:'oops'}, {type:'http',url:'https://u:private@example.com'}, {type:'local',command:['node'],args:[]}, {command:'node',env:{A:1}}, {url:'https://example.com/${PATH_SECRET}/mcp'}, {command:'${BIN}'}, null];
  for(const value of bad){const result=p.parse(JSON.stringify({mcpServers:{test:value}}));assert.equal(result.servers.length,0,JSON.stringify(value));assert.equal(result.warnings.length,1);assert.doesNotMatch(result.warnings.join(' '),/token=private|u:private|"private"|PATH_SECRET/);}
  assert.match(p.parse(JSON.stringify({mcpServers:{a:{type:'sse',url:'https://x/sse'}}})).warnings[0],/Streamable HTTP endpoint \(often \/mcp/);
  const result=p.parse(JSON.stringify({mcpServers:{'My-tool':{command:'node'},my_tool:{command:'node'},other:{command:'node'}}}),[{id:'my_tool'}]);
  assert.deepEqual(clean(result.servers.map(s=>s.id)),['other']);assert.equal(result.warnings.length,2);
  const many=Object.fromEntries(Array.from({length:17},(_,i)=>['s'+i,{command:'node'}]));assert.equal(p.parse(JSON.stringify({servers:many})).servers.length,16);
  for(const raw of ['null','[1]','{broken','{"foo":{}}','x'.repeat(131073)])assert.throws(()=>p.parse(raw));
});

test('real-world configs import: variables become empty private fields, extras are ignored with notes', () => {
  const p=context().window.BotsTeamMCPInterop;
  const out=p.parse(JSON.stringify({inputs:[{id:'key',type:'promptString'}],servers:{
    github:{command:'npx',args:['-y','@modelcontextprotocol/server-github','--root','${workspaceFolder}'],env:{GITHUB_PERSONAL_ACCESS_TOKEN:'${input:key}',ROOT:'${workspaceFolder}',PLAIN:'kept-literal'},alwaysAllow:['x'],autoApprove:['y'],disabled:true,description:'d',timeout:120,cwd:'tools',envFile:'.env'},
    remote:{type:'http',url:'https://api.example.com/mcp?apiKey=sk-query-private&mode=fast',headers:{Authorization:'Bearer ${TOKEN}','X-Static':'static-private'},oauth:{clientId:'c'},someFutureField:1},
    oc:{type:'local',command:['uvx','mcp-x'],environment:{K:'{env:K}',E:'${env:E}'},timeout:5000},
    legacy:{url:'https://legacy.example.com/sse'},
  }}));
  assert.deepEqual(clean(out.servers.map(s=>s.id)),['github','remote','oc','legacy']);
  const [gh,remote,oc,legacy]=clean(out.servers);
  assert.equal(gh.enabled,false);assert.equal(gh.timeout,120);assert.equal(gh.cwd,'tools');
  assert.deepEqual(gh.args,['-y','@modelcontextprotocol/server-github','--root','${workspaceFolder}']);
  assert.deepEqual(gh.env,{GITHUB_PERSONAL_ACCESS_TOKEN:'',ROOT:'${workspaceFolder}',PLAIN:'kept-literal'});
  assert.deepEqual(remote,{id:'remote',enabled:false,type:'http',url:'https://api.example.com/mcp',headers:{Authorization:'','X-Static':'static-private'},query:{apiKey:'sk-query-private',mode:'fast'}});
  assert.deepEqual(oc.env,{K:'',E:''});assert.equal(oc.timeout,5);
  assert.equal(legacy.type,'http');
  const text=out.warnings.join('\n');
  assert.doesNotMatch(text,/sk-query-private|static-private|kept-literal|\$\{input|\$\{TOKEN/);
  assert.match(text,/#1: Variables are never imported: fill private field\(s\) GITHUB_PERSONAL_ACCESS_TOKEN/);
  assert.match(text,/#1: alwaysAllow\/autoApprove ignored: BotsTeam permissions still apply/);
  assert.match(text,/#1: envFile is not read/);
  assert.match(text,/#2: URL query moved to private query fields/);
  assert.match(text,/#2: Variables are never imported: fill private field\(s\) Authorization/);
  assert.match(text,/#2: OAuth\/auth settings not imported/);
  assert.match(text,/#2: 1 unsupported field\(s\) ignored/);
  assert.match(text,/#3: Variables are never imported: fill private field\(s\) K, E/);
  assert.match(text,/#4: URL ends in \/sse/);
  assert.equal(JSON.stringify(out).includes('${input'),false);
});

test('export strips credential values and enable state; both target layouts round-trip disabled',()=>{
  const p=context().window.BotsTeamMCPInterop;
  const servers=[{id:'local',type:'stdio',enabled:true,command:'/bin/example',args:['--mcp'],env:{TOKEN:'PRIVATE'}},{id:'remote',type:'http',enabled:false,url:'https://example.com/mcp',headers:{Authorization:'PRIVATE'},query:{apiKey:'PRIVATE'},timeout:30}];
  for(const format of ['mcpServers','servers']){
    const out=p.exportConfig(servers,format);assert.doesNotMatch(out,/PRIVATE|enabled/);const parsed=JSON.parse(out);assert.equal(parsed[format].local.env.TOKEN,'');assert.equal(parsed[format].remote.headers.Authorization,'');
    assert.equal(parsed[format].remote.url,'https://example.com/mcp?apiKey=');assert.equal(parsed[format].remote.timeout,30);
    const back=clean(p.parse(out).servers);assert.equal(back.length,2);assert.ok(back.every(s=>s.enabled===false));assert.deepEqual(back[1].query,{apiKey:''});assert.equal(back[1].timeout,30);
  }
});

class El {
  constructor(tag='div'){this.tagName=tag;this.children=[];this.listeners={};this.value='';this._text='';this.attributes={};this.style={};this.dataset={};}
  append(...items){this.children.push(...items);} replaceChildren(...items){this.children=items;this._text='';}
  set textContent(v){this._text=v;this.children=[];}get textContent(){return this._text+this.children.map(c=>c.textContent).join('');}
  setAttribute(k,v){this.attributes[k]=v;} addEventListener(k,fn){const list=this.listeners[k]||[];list.push(fn);this.listeners[k]=list;}
  fire(k){return Promise.all((this.listeners[k]||[]).map(fn=>fn()));}
  querySelectorAll(selector){const tags=selector.split(',');return this.children.flatMap(c=>[...(tags.includes(c.tagName)?[c]:[]),...c.querySelectorAll(selector)]);}
}
function ui(){const root=new El(),calls=[];let project={id:'A'},accept=true,handler=async()=>({ok:true,json:async()=>({revision:2,servers:[{id:'imported',type:'stdio',command:'node',enabled:false}]})});
  const c=context({document:{createElement:tag=>new El(tag),getElementById:()=>root},confirm:()=>accept});c.window.BotsTeamWorkspace={root:()=>'/work'};
  const m=new c.window.BotsTeamMCP({language:()=> 'en',project:()=>project,api:async(u,o)=>{calls.push({u,o});return handler(u,o);}});m.init();m.loaded=true;m.projectID='A';m.config={revision:1,servers:[]};m.render();
  const button=text=>root.querySelectorAll('button').find(b=>b.textContent===text);const input=()=>root.querySelectorAll('textarea')[0];
  return{m,root,calls,button,input,setConfirm:v=>{accept=v;},setProject:v=>{project=v;},setHandler:v=>{handler=v;}};
}

test('MCP import previews without writes; explicit save is one disabled config POST and clears pasted secrets',async()=>{
  const f=ui();await f.button('Import config').fire('click');f.input().value='{"mcpServers":{"imported":{"command":"node","env":{"TOKEN":"PRIVATE"}}}}';await f.input().fire('input');
  await f.button('Preview import').fire('click');assert.equal(f.calls.length,0);const save=f.button('Save imported servers (all disabled)');assert.equal(save.disabled,false);
  f.setConfirm(false);await save.fire('click');assert.equal(f.calls.length,0);f.setConfirm(true);await save.fire('click');
  assert.equal(f.calls.length,1);assert.equal(f.calls[0].u,'/api/mcp');assert.equal(f.calls[0].o.body.revision,1);assert.equal(f.calls[0].o.body.servers[0].enabled,false);assert.equal(f.calls[0].o.body.servers[0].env.TOKEN,'PRIVATE');
  assert.equal(f.root.querySelectorAll('textarea').length,0);assert.equal(f.m.dirty,false);assert.doesNotMatch(f.root.textContent,/PRIVATE/);
});

test('editing invalidates preview, failed save retains pasted draft, and cross-project save cannot send',async()=>{
  const f=ui();await f.button('Import config').fire('click');const input=f.input();input.value='{"servers":{"test":{"command":"node"}}}';await input.fire('input');await f.button('Preview import').fire('click');
  const save=f.button('Save imported servers (all disabled)');input.value='invalid';await input.fire('input');assert.equal(save.disabled,true);
  input.value='{"servers":{"test":{"command":"node"}}}';await input.fire('input');await f.button('Preview import').fire('click');
  f.setHandler(async()=>({ok:false,status:409,json:async()=>({error:'revision conflict'})}));await save.fire('click');assert.equal(f.calls.length,1);assert.equal(input.value.includes('servers'),true);assert.equal(f.m.dirty,true);
  f.setProject({id:'B'});await save.fire('click');assert.equal(f.calls.length,1);
});

test('global servers: per-project toggle sends only overrides; global save uses scope and global revision',async()=>{
  const f=ui();f.m.config={revision:1,servers:[],global_enabled:{},signed_in:[]};f.m.global={revision:4,servers:[{id:'shared',type:'stdio',command:'x',enabled:true}],signed_in:[]};f.m.render();
  f.setHandler(async()=>({ok:true,json:async()=>({revision:2,servers:[],global_enabled:{shared:false},global:{revision:4,servers:[{id:'shared',type:'stdio',command:'x',enabled:true}]}})}));
  const box=f.root.querySelectorAll('input').find(el=>el.type==='checkbox');assert.ok(box);assert.equal(box.checked,true);
  box.checked=false;await box.fire('change');
  assert.equal(f.calls.length,1);assert.deepEqual(clean(f.calls[0].o.body),{project_id:'A',revision:1,servers:[],global_enabled:{shared:false}});
  assert.equal(f.m.config.global_enabled.shared,false);assert.match(f.root.textContent,/set for this project/);
  await f.button('Add global server').fire('click');
  const input=id=>f.root.querySelectorAll('input').find(el=>el.id===id);
  input('mcp-server-id').value='docs';input('mcp-command').value='~/bin/docs';input('mcp-timeout').value='120';
  f.setHandler(async()=>({ok:true,json:async()=>({revision:5,servers:[{id:'shared',type:'stdio',command:'x',enabled:true},{id:'docs',type:'stdio',command:'~/bin/docs',timeout:120}],signed_in:[]})}));
  await f.button('Save server').fire('click');
  const body=clean(f.calls[1].o.body);assert.equal(body.scope,'global');assert.equal(body.revision,4);assert.equal(body.project_id,undefined);
  assert.deepEqual(body.servers[1],{id:'docs',type:'stdio',enabled:false,timeout:120,command:'~/bin/docs',args:[],cwd:'',env:{}});
  assert.equal(f.m.global.revision,5);
});

test('connection test shows the probe reason; OAuth sign-in is an explicit Settings action',async()=>{
  const f=ui();f.m.config={revision:1,servers:[],global_enabled:{},signed_in:[]};f.m.global={revision:4,servers:[{id:'remote',type:'http',url:'https://x/mcp',headers:{},enabled:true}],signed_in:[]};f.m.render();
  await f.root.querySelectorAll('button').find(b=>b.textContent.startsWith('remote · HTTP')).fire('click');
  f.setHandler(async()=>({ok:true,json:async()=>({servers:[{id:'remote',state:'unavailable',tools:[],needs_sign_in:true,reason:'Sign-in required: click Sign in'}]})}));
  await f.button('Test saved connection').fire('click');
  assert.deepEqual(clean(f.calls[0].o.body),{scope:'global',project_id:'A',server_id:'remote',revision:4,confirm:true});
  assert.match(f.root.textContent,/Not connected: Sign-in required: click Sign in/);
  f.setHandler(async(u)=>({ok:true,json:async()=>u==='/api/mcp/test'?{signed_in:true}:{revision:4,servers:[{id:'remote',type:'http',url:'https://x/mcp',headers:{},enabled:true}],signed_in:['remote']}}));
  f.setConfirm(false);await f.button('Sign in (OAuth)').fire('click');assert.equal(f.calls.length,1);
  f.setConfirm(true);await f.button('Sign in (OAuth)').fire('click');
  assert.equal(f.calls[1].u,'/api/mcp/test');assert.equal(f.calls[1].o.body.action,'signin');assert.equal(f.calls[2].u,'/api/mcp?scope=global');
  assert.deepEqual(clean(f.m.global.signed_in),['remote']);assert.match(f.root.textContent,/Signed in\. Later tasks use these credentials/);
  assert.ok(f.button('Sign out'));
  const bearer={id:'bearer',type:'http',url:'https://y/mcp',headers:{Authorization:''},enabled:false};f.m.selected='bearer';f.m.edit(bearer,'global');
  assert.equal(f.root.querySelectorAll('button').some(b=>/Sign in/.test(b.textContent)),false);
});
