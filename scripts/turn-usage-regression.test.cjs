const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
class Element {
  constructor(tag){this.tagName=tag;this.className='';this.children=[];this.dataset={};this.listeners={};this._text='';this.hidden=false;}
  set textContent(v){this._text=String(v);this.children=[];} get textContent(){return this._text+this.children.map(el=>el.textContent).join('');}
  append(...items){this.children.push(...items);} appendChild(el){this.children.push(el);return el;} replaceChildren(...items){this._text='';this.children=items;} addEventListener(k,fn){this.listeners[k]=fn;}
}
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const totals={input:30,output:5,cache_read:200,cache_write:2,total:237};
const data=(id='root',extra={})=>({task_id:id,project_id:'A',ready:true,complete:true,tokens:totals,bots:[{employee_id:'fe',models:['actual-model'],tasks:1,runs:2,known_runs:2,missing_runs:0,partial_runs:0,tokens:totals}],...extra});
const group=(status='completed',children=[])=>({id:'root',root:{id:'root',status,updated_at:'done'},children,entries:[{id:'user:root'},{id:'reply:root'}]});
function fixture(){
  let scope='A:bot:fe',project={id:'A'},lang='en',api=async()=>({ok:true,json:async()=>data()});const calls=[],timers=[];
  const c={window:{},document:{createElement:tag=>new Element(tag)},setTimeout:fn=>{timers.push(fn);return timers.length;},clearTimeout:()=>{}};vm.createContext(c);vm.runInContext(fs.readFileSync(path.join(__dirname,'../web/turn-usage.js'),'utf8'),c);
  const ui=new c.window.BotsTeamTurnUsage({api:url=>{calls.push(url);return api(url);},project:()=>project,scope:()=>scope,language:()=>lang,name:()=>'<b>Frontend</b>'});
  return {ui,calls,timers,setScope:s=>{scope=s;project={id:s.split(':')[0]};ui.reset();},setAPI:fn=>{api=fn;},setLang:l=>{lang=l;}};
}
test('usage is absent until entire turn completed, collapsed, cached and single-chat appended once',async()=>{
  const f=fixture();for(const status of ['running','pending','failed','cancelled'])assert.equal(f.ui.card(group(status)),null);
  assert.equal(f.ui.card(group('completed',[{id:'child',status:'running'}])),null);assert.equal(f.calls.length,0);
  const g=group(),card=f.ui.card(g);assert.equal(card.hidden,true);assert.equal(card.open,false);assert.doesNotMatch(card.textContent,/237/);await tick();
  assert.equal(card.hidden,false);assert.match(card.textContent,/237 Tokens · 1 Bot/);assert.match(card.textContent,/<b>Frontend<\/b>/);assert.match(card.textContent,/Cache read/);assert.match(card.textContent,/not context occupancy/);assert.equal(card.children[1].children.some(el=>el.tagName==='b'),false);
  f.ui.card(g);await tick();assert.equal(f.calls.length,1);
  f.setLang('zh');f.ui.card(g);assert.match(card.textContent,/本轮用量/);
  const nodes=[new Element('user'),new Element('reply')],layout=f.ui.layout([g],g.entries,nodes);assert.equal(layout.length,3);assert.equal(layout[2],card);assert.equal(layout[0],nodes[0]);
});
test('ready=false stays hidden through cleanup and retries without summing snapshots',async()=>{
  const f=fixture();let settled=false;f.setAPI(async()=>({ok:true,json:async()=>settled?data():{task_id:'root',project_id:'A',ready:false}}));
  const card=f.ui.card(group());await tick();assert.equal(card.hidden,true);assert.equal(f.timers.length,1);settled=true;f.timers[0]();await tick();assert.equal(card.hidden,false);assert.match(card.textContent,/237 Tokens/);assert.equal(f.calls.length,2);
});
test('unknown and partial usage are explicit, never presented as exact zero totals',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{complete:false,tokens:null,bots:[{employee_id:'old',models:['legacy'],runs:1,known_runs:0,missing_runs:1,partial_runs:0,tokens:{input:0,output:0,cache_read:0,cache_write:0,total:0}}]})}));
  const card=f.ui.card(group());await tick();assert.match(card.textContent,/Usage unknown/);assert.match(card.textContent,/incomplete/);assert.match(card.textContent,/1 unknown \/ 0 partial/);assert.doesNotMatch(card.textContent,/0 Tokens/);assert.match(card.textContent,/—/);
  const table=card.children[1].children[0].children[0],row=table.children[1].children[0];assert.match(row.children[0].children[2].title,/Unknown\/legacy runs excluded/);
});
test('late responses cannot cross scope and wrong identities can be retried',async()=>{
  const f=fixture();let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const old=f.ui.card(group());f.setScope('B:project:new');finish({ok:true,json:async()=>data()});await tick();assert.equal(old.hidden,true);assert.doesNotMatch(old.textContent,/237/);
  f.setScope('A:project:next');f.setAPI(async()=>({ok:true,json:async()=>data('wrong')}));const card=f.ui.card(group());await tick();assert.match(card.textContent,/different task or project/);assert.doesNotMatch(card.textContent,/237/);
  f.setAPI(async()=>({ok:true,json:async()=>data()}));card.children[1].children.find(el=>el.tagName==='button').listeners.click();await tick();assert.match(card.textContent,/237/);
});

test('final task timestamp replaces a cleanup retry timer and starts a fresh usage request',async()=>{
  const f=fixture();let ready=false;f.setAPI(async()=>({ok:true,json:async()=>ready?data():{task_id:'root',project_id:'A',ready:false}}));
  const g=group(),card=f.ui.card(g);await tick();assert.equal(f.calls.length,1);assert.ok(f.ui.cards.get('root').timer);
  ready=true;g.root.updated_at='final-task-list-timestamp';f.ui.card(g);await tick();assert.equal(f.calls.length,2);assert.equal(card.hidden,false);assert.match(card.textContent,/237 Tokens/);
});

test('compact table has one row per Bot, five token columns and no duplicate single-Bot totals',async()=>{
  const f=fixture(),card=f.ui.card(group());await tick();
  const table=card.children[1].children[0].children[0];assert.equal(table.tagName,'table');
  assert.equal(table.children[0].children[0].children.length,6);assert.equal(table.children[1].children.length,1);
  assert.deepEqual(table.children[1].children[0].children.slice(1).map(cell=>cell.textContent),['30','5','200','2','237']);
  assert.equal(table.children.some(el=>el.tagName==='tfoot'),false);assert.match(table.textContent,/actual-model · 2 Runs/);
});
test('multi-Bot partial totals stay a known subtotal with per-row uncertainty',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{complete:false,bots:[...data().bots,{employee_id:'qa',models:['model-b'],runs:2,known_runs:1,missing_runs:0,partial_runs:1,tokens:totals}]})}));
  const card=f.ui.card(group());await tick();const table=card.children[1].children[0].children[0];
  assert.equal(table.children[1].children.length,2);assert.equal(table.children[2].tagName,'tfoot');
  assert.match(table.textContent,/Known subtotal · incomplete/);assert.match(table.textContent,/Subtotal · 0 unknown \/ 1 partial/);
});
