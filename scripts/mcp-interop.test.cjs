'use strict';
const { test } = require('node:test'), assert = require('node:assert/strict'), vm = require('node:vm'), fs = require('node:fs'), path = require('node:path');
function context(extra = {}) { const c = { window: {}, TextEncoder, URL, ...extra }; vm.createContext(c); for (const name of ['mcp-interop.js','mcp.js']) vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',name),'utf8'),c); return c; }
const clean = value => JSON.parse(JSON.stringify(value));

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

test('conflicts, unsupported transport/auth/dynamic fields and invalid shapes are explicitly skipped', () => {
  const p=context().window.BotsTeamMCPInterop;
  const bad=[{type:'sse',url:'https://example.com/sse'}, {type:'http',url:'https://example.com/mcp?token=private'}, {command:'node',args:['${input:token}']}, {command:'!download'}, {command:'node',env:{PI_SECRET:'private'}}, {command:'node',oauth:{token:'private'}}, {command:'node',cwd:'relative'}, {command:'node',args:'oops'}, {type:'http',url:'https://u:private@example.com'}, {type:'local',command:['node'],args:[]}, {command:'node',env:{A:1}}, null];
  for(const value of bad){const result=p.parse(JSON.stringify({mcpServers:{test:value}}));assert.equal(result.servers.length,0,JSON.stringify(value));assert.equal(result.warnings.length,1);assert.doesNotMatch(result.warnings.join(' '),/token=private|u:private|"private"/);}
  const result=p.parse(JSON.stringify({mcpServers:{'My-tool':{command:'node'},my_tool:{command:'node'},other:{command:'node'}}}),[{id:'my_tool'}]);
  assert.deepEqual(clean(result.servers.map(s=>s.id)),['other']);assert.equal(result.warnings.length,2);
  const many=Object.fromEntries(Array.from({length:17},(_,i)=>['s'+i,{command:'node'}]));assert.equal(p.parse(JSON.stringify({servers:many})).servers.length,16);
  for(const raw of ['null','[1]','{broken','{"foo":{}}','x'.repeat(131073)])assert.throws(()=>p.parse(raw));
});

test('export strips credential values and enable state; both target layouts round-trip disabled',()=>{
  const p=context().window.BotsTeamMCPInterop;
  const servers=[{id:'local',type:'stdio',enabled:true,command:'/bin/example',args:['--mcp'],env:{TOKEN:'PRIVATE'}},{id:'remote',type:'http',enabled:false,url:'https://example.com/mcp',headers:{Authorization:'PRIVATE'}}];
  for(const format of ['mcpServers','servers']){
    const out=p.exportConfig(servers,format);assert.doesNotMatch(out,/PRIVATE|enabled/);const parsed=JSON.parse(out);assert.equal(parsed[format].local.env.TOKEN,'');assert.equal(parsed[format].remote.headers.Authorization,'');
    assert.equal(p.parse(out).servers.length,2);assert.ok(p.parse(out).servers.every(s=>s.enabled===false));
  }
});

class El {
  constructor(tag='div'){this.tagName=tag;this.children=[];this.listeners={};this.value='';this._text='';this.attributes={};this.style={};}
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
