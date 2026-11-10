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

test('token counts use K/M/B with at most two decimals, preserve zero/unknown and promote rounded units',()=>{
  const f=fixture();
  for(const [value,display] of [[0,'0'],[999,'999'],[1000,'1K'],[1250,'1.25K'],[13203,'13.2K'],[999999,'1M'],[1000000,'1M'],[2723128,'2.72M'],[999999999,'1B'],[1234567890,'1.23B'],[1000000000000,'1000B']])assert.equal(f.ui.number(value),display);
  for(const value of [null,undefined,NaN,Infinity,-1,1.5,Number.MAX_SAFE_INTEGER+1])assert.equal(f.ui.number(value),'—');
  f.setLang('zh');assert.equal(f.ui.number(2723128),'2.72M');assert.equal(f.ui.exact(2723128),'2,723,128');
});

test('million-token turn normalizes the heading, each Bot and totals while retaining exact hover values',async()=>{
  const f=fixture(),sum={input:181376,output:25528,cache_read:2516224,cache_write:0,total:2723128};
  const samples=[[13203,3102,497792,0,514097],[33271,4410,387072,0,424753],[96604,14500,1385472,0,1496576],[38298,3516,245888,0,287702]];
  const payload=data('root',{tokens:sum,bots:samples.map((values,index)=>({employee_id:`bot-${index}`,models:['actual-model'],runs:index===0?2:1,known_runs:1,tokens:Object.fromEntries(['input','output','cache_read','cache_write','total'].map((key,column)=>[key,values[column]]))}))}),original=JSON.stringify(payload);
  f.setAPI(async()=>({ok:true,json:async()=>payload}));const card=f.ui.card(group());await tick();
  assert.match(card.children[0].textContent,/2\.72M Tokens · 4 Bots/);assert.equal(card.children[0].children[1].title,'2,723,128 Tokens');
  const table=card.children[1].children[0].children[0],rows=table.children[1].children;
  assert.deepEqual(rows[0].children.slice(1).map(cell=>cell.textContent),['13.2K','3.1K','497.79K','0','514.1K']);
  assert.equal(rows[0].children[1].title,'13,203');assert.equal(rows[2].children[3].textContent,'1.39M');
  assert.equal(table.children[2].children[0].children.at(-1).textContent,'2.72M');assert.equal(JSON.stringify(payload),original);
});

test('main chat is not a sub-Bot: phase count, root context and cumulative usage remain distinct',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{main_employee_id:'fe',main_context:{tokens:23839,contextWindow:700000},bots:[...data().bots,{employee_id:'worker',models:['worker-model'],runs:1,known_runs:1,tokens:totals}]})}));
  const card=f.ui.card(group());await tick();
  assert.match(card.textContent,/Main chat \+ 1 sub-Bot/);assert.match(card.textContent,/Main chat · <b>Frontend<\/b>/);
  assert.match(card.textContent,/2 execution phases/);assert.match(card.textContent,/Context at turn end · 23.84K \/ 700K/);
  const rows=card.children[1].children[0].children[0].children[1].children;
  assert.equal(rows[0].children.at(-1).textContent,'237');assert.doesNotMatch(rows[1].textContent,/Context at turn end|Main chat/);
  f.setLang('zh');f.ui.card(group());assert.match(card.textContent,/主会话 \+ 1 子 Bot/);assert.match(card.textContent,/2 个执行阶段/);
});
test('missing main context stays unknown instead of reusing cumulative token counts',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{main_employee_id:'fe',main_context:{tokens:null,contextWindow:700000}})}));
  const card=f.ui.card(group());await tick();assert.match(card.textContent,/Context at turn end · — \/ 700K/);
});
test('a usage card shown as a group-chat footer link gets its summary back in a single-chat layout',async()=>{
  // Real parent semantics: footer links move the card's live title/meta nodes.
  class Node {
    constructor(tag){this.tagName=tag;this.className='';this.children=[];this.dataset={};this.listeners={};this.attributes={};this._text='';this.hidden=false;this.parent=null;}
    set textContent(v){this._text=String(v);for(const c of this.children)c.parent=null;this.children=[];} get textContent(){return this._text+this.children.map(el=>el.textContent).join('');}
    appendChild(el){el.remove();this.children.push(el);el.parent=this;return el;} append(...items){items.forEach(el=>this.appendChild(el));}
    insertBefore(el,before){el.remove();const i=this.children.indexOf(before);this.children.splice(i<0?this.children.length:i,0,el);el.parent=this;return el;}
    remove(){if(this.parent)this.parent.children=this.parent.children.filter(c=>c!==this);this.parent=null;}
    replaceChildren(...items){this._text='';for(const c of this.children)c.parent=null;this.children=[];this.append(...items);}
    setAttribute(k,v){this.attributes[k]=String(v);} addEventListener(k,fn){this.listeners[k]=fn;}
  }
  const c={window:{},document:{createElement:tag=>new Node(tag)},setTimeout:()=>0,clearTimeout:()=>{}};vm.createContext(c);
  for(const file of ['turn-usage.js','turn-changes.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),c);
  const ui=new c.window.BotsTeamTurnUsage({api:async()=>({ok:true,json:async()=>data()}),project:()=>({id:'A'}),scope:()=>'A:project',language:()=>'en',name:()=>'Frontend'});
  const g=group(),card=ui.card(g);await tick();const summary=card.children[0];
  assert.match(summary.textContent,/237 Tokens/);
  const footer=c.window.BotsTeamTurnChanges.footer(g,[card]),link=footer.children[0].children[0];
  assert.equal(summary.children.length,0);assert.match(link.textContent,/237 Tokens/,'the footer link shows the live usage line');
  const layout=ui.layout([g],g.entries,[new Node('user'),new Node('reply')]);
  assert.equal(layout[2],card);assert.match(card.children[0].textContent,/237 Tokens/,'back in a single-chat view the card has its summary again');
  c.window.BotsTeamTurnChanges.footer(g,[card]);assert.match(link.textContent,/237 Tokens/);assert.equal(summary.children.length,0);
});
