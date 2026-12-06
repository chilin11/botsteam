const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const {test} = require('node:test');
class Element {
  constructor() { this.children=[];this.dataset={};this.listeners={};this.attributes={};this.hidden=false;this._text='';this.width=500;const classes=new Set();this.classList={add:x=>classes.add(x),remove:x=>classes.delete(x),contains:x=>classes.has(x),toggle:(x,on)=>on?classes.add(x):classes.delete(x)};this.style={setProperty:(key,value)=>{this.width=parseFloat(value);}}; }
  set textContent(value) {this._text=String(value);this.children=[];}
  get textContent() {return this._text+this.children.map(c=>c.textContent).join('');}
  appendChild(child) {this.children.push(child);return child;}
  append(...children) {children.forEach(c=>this.appendChild(c));}
  replaceChildren(...children) {this._text='';this.children=[];this.append(...children);}
  addEventListener(key,fn) {this.listeners[key]=fn;}
  setAttribute(key,value) {this.attributes[key]=value;}
  removeAttribute(key) {delete this.attributes[key];}
  contains(child) {return this.children.includes(child);}
  focus() {this.focused=true;}
  getBoundingClientRect() {return {width:this.width};}
  setPointerCapture(id) {this.pointer=id;}
  hasPointerCapture(id) {return this.pointer===id;}
  releasePointerCapture() {this.pointer=null;}
}
function fixture(saved) {
  const elements=new Map(), storage=new Map(), requests=[], opens=[];let project={id:'A',root_path:'/work/A'},language='en',api=async()=>({ok:true,json:async()=>({id:'task',project_id:'A',handoff:{revision:2,changed_files:['src/a.js','../secret','/other/x','src/a.js'],test_evidence:'Engine observed writes. Shell commands ran; any file effects from shell are not tracked.',api_spec:'<script>literal</script>'}})});
  if(saved)storage.set('botsteam_workbench_layout',JSON.stringify(saved));
  const el=id=>{if(!elements.has(id))elements.set(id,new Element());return elements.get(id);};
  el('viewport').width=1800;el('app-sidebar').width=200;
  const document={getElementById:el,querySelector:selector=>selector==='.app-viewport'?el('viewport'):null,querySelectorAll:()=>[],addEventListener(){},documentElement:new Element(),createElement:tag=>{const node=new Element();node.tagName=tag;return node;}};
  const frames=new Map();let frameID=0;
  const context={window:{innerWidth:1800,addEventListener(){}},document,localStorage:{getItem:key=>storage.get(key),setItem:(key,value)=>storage.set(key,value)},requestAnimationFrame:fn=>{frames.set(++frameID,fn);return frameID;},cancelAnimationFrame:id=>frames.delete(id)};
  vm.createContext(context);for(const file of ['dom.js','remote.js','activity.js','messages.js','file-actions.js','workbench.js','layout.js','delivery.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),context);
  const layout=new context.window.BotsTeamLayout();layout.init();
  const delivery=new context.window.BotsTeamDelivery({project:()=>project,language:()=>language,api:url=>{requests.push(url);return api(url);},open:p=>opens.push(p)});
  return {layout,delivery,el,context,document,requests,opens,storage,setProject:p=>{project=p;},setLanguage:l=>{language=l;},setAPI:fn=>{api=fn;},flush:()=>{const batch=[...frames.values()];frames.clear();batch.forEach(fn=>fn());}};
}
const descendants=el=>el.children.flatMap(c=>[c,...descendants(c)]);
const terminal={id:'task',status:'completed',updated_at:'now'};
const pointer=(x,extra={})=>({button:0,pointerId:1,clientX:x,preventDefault(){},...extra});
test('workbench starts closed without a preference and restores explicit user choices',()=>{
  assert.equal(fixture().layout.opened,false);assert.equal(fixture({open:false}).layout.opened,false);assert.equal(fixture({open:true}).layout.opened,true);
});
test('layout keeps preferred width across viewport clamp and temporary empty projects',()=>{
  const f=fixture({open:true,tab:'files',width:700});f.layout.setOpen(true,false);
  assert.equal(f.el('files-drawer').width,700);f.context.window.innerWidth=900;f.el('viewport').width=900;f.layout.apply();assert.equal(f.el('files-drawer').width,900-200-320,'a 320px chat remains reserved; no member rail column exists');assert.equal(f.layout.preferred,700);
  f.layout.setOpen(false,false);assert.equal(f.layout.opened,true);assert.equal(f.layout.tab,'files');
  f.context.window.innerWidth=1800;f.el('viewport').width=1800;f.layout.setOpen(true,false);assert.equal(f.el('files-drawer').width,700);
});
test('drag cancel and Escape restore preference; release, keyboard and reset persist',()=>{
  const f=fixture({width:500}),h=f.el('workbench-resizer');h.listeners.pointerdown(pointer(1000));h.listeners.pointermove(pointer(900));f.flush();assert.equal(f.layout.preferred,600);h.listeners.pointercancel(pointer(900));assert.equal(f.layout.preferred,500);
  h.listeners.pointerdown(pointer(1000));h.listeners.pointermove(pointer(800));f.flush();let stopped=false;h.listeners.keydown({key:'Escape',preventDefault(){},stopPropagation(){stopped=true;}});assert.equal(stopped,true);assert.equal(f.layout.preferred,500);assert.equal(f.document.documentElement.classList.contains('is-resizing-workbench'),false);
  assert.equal(h.focused,true,'pointer drag must receive keyboard cancellation even after composer focus');
  h.listeners.pointerdown(pointer(1000));h.listeners.pointerup(pointer(880));assert.equal(JSON.parse(f.storage.get('botsteam_workbench_layout')).width,620);
  h.listeners.keydown({key:'ArrowLeft',preventDefault(){}});assert.equal(f.layout.preferred,644);h.listeners.dblclick();assert.equal(JSON.parse(f.storage.get('botsteam_workbench_layout')).width,null);
});
test('delivery is lazy, shares requests across language renders and opens safe files',async()=>{
  const f=fixture(),container=new Element();await f.delivery.show(container,{...terminal,status:'running'});await f.delivery.show(container,terminal,false);assert.equal(f.requests.length,0);
  await f.delivery.show(container,terminal);await f.delivery.show(container,terminal);assert.equal(f.requests.length,1);assert.match(container.textContent,/member-reported|write tools/);assert.match(container.textContent,/Shell commands ran or were attempted/);assert.match(container.textContent,/<script>literal/);
  const buttons=descendants(container).filter(el=>el.tagName==='button');assert.equal(buttons.length,1);buttons[0].listeners.click();assert.deepEqual(f.opens,['src/a.js']);
  f.setLanguage('zh');await f.delivery.show(container,terminal);assert.equal(f.requests.length,1);assert.match(container.textContent,/交付/);
  // SSE and the task snapshot report different updated_at for the same settled task: still one request.
  assert.equal(f.delivery.peek({...terminal,updated_at:'snapshot-later'}),f.delivery.peek(terminal));await f.delivery.show(new Element(),{...terminal,updated_at:'snapshot-later'});assert.equal(f.requests.length,1);
});
test('delivery failure allows retry and late responses cannot populate another project',async()=>{
  const f=fixture(),container=new Element();f.setAPI(async()=>({ok:false,json:async()=>({error:'try again'})}));await f.delivery.show(container,terminal);assert.match(container.textContent,/Retry delivery/);
  await f.delivery.show(container,terminal);assert.equal(f.requests.length,1,'failed stamp remains stable until explicit retry');
  f.setAPI(async()=>({ok:true,json:async()=>({id:'task',project_id:'A',handoff:null})}));
  descendants(container).find(el=>el.tagName==='button').listeners.click();await new Promise(resolve=>setImmediate(resolve));assert.equal(f.requests.length,2);assert.match(container.textContent,/No persisted delivery/);
  let finish;const late=new Element();f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const pending=f.delivery.show(late,{...terminal,status:'cancelled'});
  f.setProject({id:'B',root_path:'/work/B'});f.delivery.reset();finish({ok:true,json:async()=>({id:'task',project_id:'A',handoff:{api_spec:'PRIVATE A'}})});await pending;assert.doesNotMatch(late.textContent,/PRIVATE A/);
  f.setAPI(async()=>({ok:true,json:async()=>({id:'task',project_id:'A',handoff:{api_spec:'PRIVATE A'}})}));await f.delivery.show(new Element(),terminal);assert.equal(f.delivery.cache.size,0,'wrong-project response must not be cached');
});
