'use strict';
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
class Element {
  constructor(tag='div'){this.tagName=tag;this.children=[];this.listeners={};this.value='';this.disabled=false;this._text='';}
  append(...nodes){this.children.push(...nodes);} appendChild(node){this.children.push(node);return node;}
  replaceChildren(...nodes){this.children=nodes;this._text='';}
  set textContent(value){this._text=String(value);this.children=[];} get textContent(){return this._text+this.children.map(n=>n.textContent).join('');}
  addEventListener(event,fn){this.listeners[event]=fn;}
  querySelectorAll(selector){const all=this.children.flatMap(n=>[n,...n.querySelectorAll('*')]);return all.filter(n=>selector==='*'||selector==='input:checked'&&n.tagName==='input'&&n.checked);}
}
const response=(data,ok=true)=>({ok,json:async()=>data});
function fixture(){
  const elements=new Map(),requests=[];let confirm=true,project={id:'A',root_path:'/workspace/A'},handler=async url=>response(url.startsWith('/api/permission-policy')?{capabilities:[],inherits_default:true}:{mode:'ask',capabilities:[]});
  const document={createElement:tag=>new Element(tag),getElementById:id=>{if(!elements.has(id))elements.set(id,new Element());return elements.get(id);}};
  const context={window:{BotsTeamWorkspace:{root:p=>p?.root_path||''}},document,confirm:()=>confirm};vm.createContext(context);
  for(const name of ['permission-defaults.js','permissions.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',name),'utf8'),context);
  const options={api:(url,options)=>{requests.push({url,options});return handler(url,options);},language:()=> 'en',project:()=>project};
  const defaults=new context.window.BotsTeamPermissionDefaults(options);defaults.mount();
  const policy=new context.window.BotsTeamPermissions(options);policy.init();
  return {defaults,policy,requests,el:id=>document.getElementById(id),setHandler:value=>handler=value,setConfirm:value=>confirm=value,setProject:value=>project=value};
}
test('global default can load without a project, stays disabled until authoritative load',async()=>{
  const f=fixture();f.setProject(null);let finish;f.setHandler(()=>new Promise(resolve=>finish=resolve));const load=f.defaults.load();
  assert.equal(f.el('permission-default-mode').disabled,true);assert.equal(await f.defaults.save(),false);assert.equal(f.requests.length,1);
  finish(response({mode:'files'}));await load;assert.equal(f.defaults.loaded,true);assert.equal(f.el('permission-default-mode').value,'files');assert.equal(f.requests[0].url,'/api/permission-default');
});
test('failed/invalid default load cannot accidentally grant or write browser-local policy',async()=>{
  const f=fixture();f.setHandler(async()=>response({error:'load failed'},false));await f.defaults.load();assert.equal(f.defaults.loaded,false);assert.match(f.el('permission-default-feedback').textContent,/load failed/);
  await f.defaults.save();assert.equal(f.requests.length,1);f.setHandler(async()=>response({mode:'all'}));await f.defaults.load();assert.equal(f.defaults.loaded,false);
  const source=fs.readFileSync(path.join(__dirname,'../web/permission-defaults.js'),'utf8');assert.doesNotMatch(source,/localStorage|sessionStorage/);
});
test('cancelled global escalation issues no POST; default does not rewrite project overrides',async()=>{
  const f=fixture();await f.defaults.load();f.el('permission-default-mode').value='trusted';f.el('permission-default-mode').listeners.change();f.setConfirm(false);
  assert.equal(await f.defaults.save(),false);assert.equal(f.requests.length,1);assert.equal(f.defaults.mode,'ask');
  f.setConfirm(true);f.setHandler(async()=>response({mode:'trusted'}));assert.equal(await f.defaults.save(),true);
  assert.equal(f.requests[1].url,'/api/permission-default');assert.deepEqual(Object.keys(f.requests[1].options.body),['mode']);assert.equal(f.defaults.dirty,false);
});
test('saving is single-flight and updates saved state only after success; failures retain the draft',async()=>{
  const f=fixture();await f.defaults.load();f.el('permission-default-mode').value='files';f.el('permission-default-mode').listeners.change();let finish;
  f.setHandler(()=>new Promise(resolve=>finish=resolve));const save=f.defaults.save();assert.equal(f.defaults.mode,'ask');assert.equal(await f.defaults.save(),false);assert.equal(f.requests.length,2);
  finish(response({error:'disk failure'},false));assert.equal(await save,false);assert.equal(f.defaults.mode,'ask');assert.equal(f.defaults.dirty,true);assert.equal(f.el('permission-default-mode').value,'files');assert.match(f.el('permission-default-feedback').textContent,/disk failure/);
  f.setHandler(async()=>response({mode:'files'}));assert.equal(await f.defaults.save(),true);assert.equal(f.defaults.mode,'files');
});
test('reload preserves drafts unless explicit discard is confirmed',async()=>{
  const f=fixture();await f.defaults.load();f.el('permission-default-mode').value='files';f.el('permission-default-mode').listeners.change();await f.defaults.load();assert.equal(f.requests.length,1);
  f.setConfirm(false);await f.defaults.load(true);assert.equal(f.requests.length,1);f.setConfirm(true);await f.defaults.load(true);assert.equal(f.el('permission-default-mode').value,'ask');assert.equal(f.defaults.dirty,false);
});
test('explicit revoke remains an override; restoring inheritance sends no capabilities array',async()=>{
  const f=fixture();await f.policy.load();assert.equal(f.policy.inherited,true);assert.match(f.el('permission-policy-source').textContent,/Inheriting/);
  f.setHandler(async()=>response({capabilities:[],inherits_default:false}));await f.policy.save([]);assert.equal(f.policy.inherited,false);assert.deepEqual([...f.requests.at(-1).options.body.capabilities],[]);
  f.setConfirm(false);const before=f.requests.length;await f.policy.save(undefined,true);assert.equal(f.requests.length,before);
  f.setConfirm(true);f.setHandler(async()=>response({capabilities:['file_write'],inherits_default:true}));await f.policy.save(undefined,true);
  assert.equal(f.policy.inherited,true);assert.equal(f.requests.at(-1).options.body.inherit_default,true);assert.equal(Object.hasOwn(f.requests.at(-1).options.body,'capabilities'),false);
});
test('late inheritance save cannot update another workspace',async()=>{
  const f=fixture();await f.policy.load();let finish;f.setHandler(()=>new Promise(resolve=>finish=resolve));const save=f.policy.save(undefined,true);
  f.setProject({id:'B',root_path:'/workspace/B'});f.setHandler(async()=>response({capabilities:[],inherits_default:false}));await f.policy.load();
  finish(response({capabilities:['file_write'],inherits_default:true}));await save;assert.equal(f.policy.projectID,'B');assert.equal(f.policy.inherited,false);assert.deepEqual([...f.policy.saved],[]);
});
test('permission defaults hooks exist and load before the application entry point',()=>{
  const html=fs.readFileSync(path.join(__dirname,'../web/index.html'),'utf8'),source=fs.readFileSync(path.join(__dirname,'../web/permission-defaults.js'),'utf8');
  for(const [,id]of source.matchAll(/this\.el\("([^"]+)"\)/g))assert.ok(html.includes(`id="${id}"`),id);
  assert.ok(html.indexOf('src="permission-defaults.js"')<html.indexOf('src="app.js"'));
});

test('changing a saved default clears stale success and explicitly marks the new choice unsaved',async()=>{
  const f=fixture();await f.defaults.load();f.el('permission-default-feedback').textContent='Default permissions saved.';
  f.el('permission-default-mode').value='files';f.el('permission-default-mode').listeners.change();
  assert.equal(f.defaults.dirty,true);assert.match(f.el('permission-default-feedback').textContent,/Not saved/);assert.equal(f.defaults.mode,'ask');assert.equal(f.requests.length,1);
});
