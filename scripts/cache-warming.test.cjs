'use strict';
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
class Element {
  constructor(tag){this.tagName=tag;this.children=[];this.attrs={};this.listeners={};}
  set textContent(text){this.text=text;this.children=[];}
  get textContent(){return (this.text||'')+this.children.map(e=>e.textContent).join('');}
  append(...elements){this.children.push(...elements);}
  appendChild(element){this.children.push(element);}
  replaceChildren(...elements){this.children=elements;}
  setAttribute(key,value){this.attrs[key]=value;}
  addEventListener(event,fn){this.listeners[event]=fn;}
}
function fixture(){
  const window={},container=new Element('div'),requests=[];
  let handler=async()=>({ok:true,json:async()=>({cache_warming:'off',revision:'one'})}),language='en';
  const context=vm.createContext({window,document:{createElement:tag=>new Element(tag)}});for(const file of ['dom.js','cache-warming.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),context);
  const controller=new window.BotsTeamCacheWarming({api:(url,options)=>{requests.push({url,options});return handler(url,options);},language:()=>language});
  controller.mount(container);
  const buttons=()=>container.children[0].children[1].children;
  return {controller,container,requests,buttons,setHandler:fn=>handler=fn,setLanguage:value=>language=value};
}
const response=(mode,revision='two')=>({ok:true,json:async()=>({cache_warming:mode,revision})});
test('cache warming saves one explicit choice only after acknowledgement and blocks duplicate writes',async()=>{
  const f=fixture();await f.controller.load();
  assert.equal(f.buttons()[0].attrs['aria-pressed'],'true');
  assert.match(f.container.textContent,/extra paid requests/);
  let resolve;f.setHandler(()=>new Promise(done=>resolve=done));
  const saving=f.controller.save('idle');
  assert.equal(f.buttons()[0].attrs['aria-pressed'],'true','no optimistic enable');
  assert.ok(f.buttons().every(b=>b.disabled));
  await f.controller.save('streaming');
  assert.equal(f.requests.length,2);
  assert.deepEqual(JSON.parse(JSON.stringify(f.requests[1])),{url:'/api/pi/cache-warming',options:{method:'POST',body:{cache_warming:'idle',revision:'one'}}});
  resolve(response('idle'));await saving;
  assert.equal(f.buttons()[2].attrs['aria-pressed'],'true');
  assert.match(f.container.textContent,/newly started Runs/);
  f.setLanguage('zh');f.controller.render();
  assert.match(f.container.textContent,/已保存，下次启动 Run 时生效/);
  assert.doesNotMatch(f.container.textContent,/Saved\./);
});
test('failed or mismatched saves never enable warming or replay a POST; reload is explicit',async()=>{
  for(const result of ['network','conflict','mismatched']){
    const f=fixture();await f.controller.load();
    f.setHandler(async()=>{if(result==='network')throw new Error('offline');return result==='conflict'?{ok:false,status:409,json:async()=>({error:'conflict'})}:response('streaming');});
    await f.controller.save('idle');await f.controller.save('idle');
    assert.equal(f.controller.config,null);
    assert.equal(f.requests.filter(r=>r.options?.method==='POST').length,1);
    assert.ok(f.buttons().every(b=>b.disabled));
    assert.ok(f.buttons().every(b=>b.attrs['aria-pressed']==='false'));
    f.setHandler(async()=>response('off'));await f.controller.load();
    assert.equal(f.buttons()[0].attrs['aria-pressed'],'true');
  }
});
test('hidden or older reads cannot replace a new settings state, with bilingual labels',async()=>{
  const f=fixture();let resolve;
  f.setHandler(()=>new Promise(done=>resolve=done));const old=f.controller.load();
  f.controller.hide();f.setLanguage('zh');f.setHandler(async()=>response('off','new'));await f.controller.load();
  resolve(response('idle','old'));await old;
  assert.equal(f.controller.config.revision,'new');
  assert.match(f.container.textContent,/关闭（默认）/);
  assert.match(f.container.textContent,/额外付费请求/);
});
