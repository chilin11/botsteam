const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const assert=require('node:assert/strict');
const {test}=require('node:test');
function fixture(initial){
  const employees=initial||[
    {id:'a',name:'Coder',provider_id:'p',model_id:'cpa/gpt-custom',thinking_level:'high',service_tier:'default',auto_compact:true,instructions:'keep'},
    {id:'b',name:'Other',provider_id:'p',model_id:'gpt-4o',service_tier:'default'},
    {id:'c',name:'Non GPT',provider_id:'p',model_id:'claude-sonnet',service_tier:'default'}
  ];
  const stored=new Map(employees.map(employee=>[employee.id,{...employee}])),requests=[],notices=[];
  let current=employees.map(employee=>({...employee})),api,language='en';
  class Element{
    constructor(tag){this.tagName=tag.toUpperCase();this.children=[];this.dataset={};this.attributes={};this.listeners={};this.disabled=false;this.hidden=false;}
    appendChild(child){child.parentElement=this;this.children.push(child);return child;}
    append(...children){children.forEach(child=>this.appendChild(child));}
    setAttribute(key,value){this.attributes[key]=String(value);}
    addEventListener(key,callback){this.listeners[key]=callback;}
    focus(){document.activeElement=this;}
  }
  const document={body:new Element('body'),activeElement:null,createElement:tag=>new Element(tag),createElementNS:(_ns,tag)=>new Element(tag)};
  const context={window:{},document,URL};vm.createContext(context);
  for(const file of ['settings.js','bot-fast.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),context);
  const options={language:()=>language,employees:()=>current,providers:()=>[{id:'p',api:'openai-responses'}],model:()=>undefined,name:employee=>employee.name||employee.id,
    api:async(url,request)=>{requests.push({url,...request});if(api)return api(url,request);const id=decodeURIComponent(url.split('/').at(-1)),saved={...stored.get(id),service_tier:request.body.service_tier};stored.set(id,saved);return {ok:true,json:async()=>({...saved})};},
    onSaved:saved=>{current=current.map(employee=>employee.id===saved.id?{...employee,service_tier:saved.service_tier}:employee);},notice:(message,error)=>notices.push({message,error})};
  const controller=new context.window.BotsTeamBotFast(options),click=button=>button.listeners.click({preventDefault(){},stopPropagation(){}});
  return {controller,options,context,document,Element,requests,notices,stored,click,employee:id=>current.find(employee=>employee.id===id),setAPI:fn=>{api=fn;},setLanguage:value=>{language=value;},setEmployee:(id,patch)=>{current=current.map(employee=>employee.id===id?{...employee,...patch}:employee);}};
}

test('GPT Bot gets a permanent separate lightning button; other models do not',()=>{
  const f=fixture(),item=new f.Element('button'),row=f.controller.wrap(item,f.employee('a'));
  assert.equal(row.tagName,'DIV');assert.equal(row.children[0],item);assert.equal(row.children[1].tagName,'BUTTON');assert.equal(item.children.length,0,'never nest the Fast button inside the chat button');
  const fast=row.children[1];assert.equal(fast.children[0].tagName,'SVG');assert.equal(fast.attributes['aria-pressed'],'false');assert.match(fast.title,/Fast mode: Off.*click to turn on.*provider/);assert.equal(fast.disabled,false);
  assert.equal(f.controller.create(f.employee('c')),null);
});

test('saving Fast persists only the chosen Bot and survives fresh view/controller creation',async()=>{
  const f=fixture(),before={...f.employee('a')},fast=f.controller.create(f.employee('a'));
  await f.click(fast);
  assert.equal(f.requests.length,1);assert.equal(f.requests[0].url,'/api/employees/a');assert.deepEqual(JSON.parse(JSON.stringify(f.requests[0].body)),{service_tier:'fast'});
  assert.deepEqual(f.employee('a'),{...before,service_tier:'fast'});assert.equal(f.employee('b').service_tier,'default');assert.equal(fast.attributes['aria-pressed'],'true');assert.match(fast.title,/Fast mode: On.*click to turn off/);
  const reloaded=fixture([...f.stored.values()]),again=reloaded.controller.create(reloaded.employee('a'));
  assert.equal(again.attributes['aria-pressed'],'true');assert.equal(reloaded.requests.length,0,'reading saved state does not make inference or write requests');
  await f.click(fast);assert.equal(f.employee('a').service_tier,'default');assert.equal(fast.attributes['aria-pressed'],'false');
  assert.deepEqual(f.notices,[],'successful toggles need only the icon state and hover explanation');
});

test('concurrent sidebar/composer saves coalesce and do not optimistically show enabled',async()=>{
  const f=fixture(),button=f.controller.create(f.employee('a'));let release;
  f.setAPI(()=>new Promise(resolve=>{release=resolve;}));
  const one=f.controller.save(f.employee('a'),'fast'),two=f.controller.save(f.employee('a'),'fast');
  assert.equal(one,two);assert.equal(button.disabled,true);assert.equal(button.attributes['aria-pressed'],'false');assert.equal(f.controller.isBusy('a'),true);
  await Promise.resolve();assert.equal(f.requests.length,1);
  await assert.rejects(f.controller.save(f.employee('a'),'default'),/being saved/);
  release({ok:true,json:async()=>({...f.employee('a'),service_tier:'fast'})});await one;
  assert.equal(button.disabled,false);assert.equal(f.controller.isBusy('a'),false);assert.equal(button.attributes['aria-pressed'],'true');
});

test('unconfirmed or failed writes do not retry or mutate preference and recover busy state',async()=>{
  for(const kind of ['http','json','wrong-bot']){
    const f=fixture(),button=f.controller.create(f.employee('a'));
    f.setAPI(async()=>kind==='http'?{ok:false,status:409,json:async()=>({error:'save failed'})}:kind==='json'?{ok:true,json:async()=>{throw new Error('lost response');}}:{ok:true,json:async()=>({id:'other',service_tier:'fast'})});
    await f.click(button);assert.equal(f.requests.length,1,kind);assert.equal(f.employee('a').service_tier,'default',kind);assert.equal(button.attributes['aria-pressed'],'false',kind);assert.equal(button.disabled,false,kind);assert.equal(f.notices.at(-1).error,true,kind);
  }
});

test('standard-only GPT cannot enable Fast but can clear a saved unavailable preference',async()=>{
  const f=fixture();f.options.model=employee=>({id:employee.model_id,botsteam:{serviceTier:{mode:'standard'}}});
  const button=f.controller.create(f.employee('a'));assert.equal(button.disabled,true);
  await assert.rejects(f.controller.save(f.employee('a'),'fast'),/cannot request Fast/);assert.equal(f.requests.length,0);
  f.setEmployee('a',{service_tier:'fast'});f.controller.refresh();assert.equal(button.disabled,false);assert.equal(button.dataset.available,'false');assert.match(button.title,/Fast disabled for this model.*turn off the saved Fast/);
  await f.click(button);assert.equal(f.employee('a').service_tier,'default');assert.equal(button.disabled,true);
});

test('Fast target stays independent of the current chat and non-GPT model changes hide the toggle',async()=>{
  const f=fixture(),button=f.controller.create(f.employee('a'));f.setLanguage('zh');
  await f.controller.save(f.employee('b'),'fast');assert.equal(f.employee('a').service_tier,'default');assert.equal(button.attributes['aria-pressed'],'false');assert.equal(f.employee('b').service_tier,'fast');
  f.setEmployee('a',{model_id:'claude-sonnet'});f.controller.refresh();assert.equal(button.hidden,true);
});
