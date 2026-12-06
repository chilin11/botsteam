'use strict';
const {test}=require('node:test'), assert=require('node:assert/strict');
const fs=require('node:fs'), vm=require('node:vm'), path=require('node:path');
const copy=v=>JSON.parse(JSON.stringify(v));
class Element {
  constructor(tag){this.tag=tag;this.children=[];this.text='';this.dataset={};this.handlers={};this.value='';}
  append(...items){this.children.push(...items);} replaceChildren(...items){this.children=items;this.text='';}
  set textContent(v){this.text=v;this.children=[];} get textContent(){return this.text+this.children.map(c=>c.textContent).join('');}
  querySelectorAll(selector){return this.children.flatMap(c=>[...(selector.split(',').includes(c.tag)?[c]:[]),...c.querySelectorAll(selector)]);}
  setAttribute(k,v){this[k]=v;} addEventListener(k,fn){(this.handlers[k]??=[]).push(fn);}
  async fire(k){if(!this.disabled)for(const fn of this.handlers[k]||[])await fn();}
}
function ui(project={id:'A',root_path:'/src'},language='en'){
  const f={project,accept:true,calls:[],prompts:[],root:new Element('div')};
  const ctx=vm.createContext({window:{},document:{createElement:tag=>new Element(tag),getElementById:()=>f.root},confirm:q=>{f.prompts.push(q);return f.accept;}});
  for(const file of ['dom.js','remote.js','mcp.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),ctx);
  f.m=new ctx.window.BotsTeamMCP({language:()=>language,project:()=>f.project,api:async(url,{body})=>{
    f.calls.push({url,body:copy(body)});return {ok:!f.fail,status:f.fail?409:200,json:async()=>f.fail?{error:'revision conflict'}:{revision:body.revision+1,servers:body.servers}};
  }});
  f.m.init();f.m.loaded=true;f.m.projectID=project?.id||'';f.m.config.revision=3;f.m.render();
  f.button=label=>f.root.querySelectorAll('button').find(b=>b.textContent===label);
  f.field=id=>f.root.querySelectorAll('input,textarea').find(el=>el.id==='mcp-'+id);
  f.click=label=>f.button(label).fire('click');return f;
}

test('local and SSH projects need no preset, save or process startup',()=>{
  for(const project of [{id:'A',root_path:'/src'},{id:'A',workspace:{kind:'ssh',canonical_root:'/remote'}}]){
    const f=ui(project);assert.match(f.root.textContent,/No MCP setup is needed/);assert.deepEqual(f.calls,[]);
    assert.ok(!f.root.querySelectorAll('button').some(b=>/Serena|gopls|ast-grep/.test(b.textContent)));
  }
});

test('allowlist survives project saves, enable changes and transport switches; clearing is explicit',async()=>{
  const f=ui();const server={type:'stdio',id:'custom',command:'custom',allowed_tools:['find_code','find_code_by_rule']};f.m.edit(server,'project');await f.click('Save server');
  assert.match(f.root.textContent,/blank allows all tools/);assert.equal(f.field('allowed-tools').value,'find_code\nfind_code_by_rule');
  f.field('enabled').checked=true;await f.field('enabled').fire('change');f.accept=false;await f.click('Save server');
  assert.match(f.prompts.at(-1),/Enable this MCP/);assert.equal(f.calls.length,1);
  f.accept=true;await f.click('Save server');assert.deepEqual(f.calls.at(-1).body.servers[0].allowed_tools,server.allowed_tools);
  await f.click('HTTP');f.field('url').value='https://example.test/mcp';f.field('allowed-tools').value='find_code';await f.field('allowed-tools').fire('input');
  await f.click('Save server');assert.equal(f.calls.at(-1).body.servers[0].type,'http');assert.deepEqual(f.calls.at(-1).body.servers[0].allowed_tools,['find_code']);
  f.field('allowed-tools').value='';await f.field('allowed-tools').fire('input');await f.click('Save server');assert.deepEqual(f.calls.at(-1).body.servers[0].allowed_tools,[]);
});
