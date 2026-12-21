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
  const c={window:{},document:{createElement:tag=>new Element(tag)},setTimeout:fn=>{timers.push(fn);return timers.length;},clearTimeout:()=>{}};vm.createContext(c);for(const file of ['dom.js','turn-usage.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),c);
  const ui=new c.window.BotsTeamTurnUsage({api:url=>{calls.push(url);return api(url);},project:()=>project,scope:()=>scope,language:()=>lang,name:()=>'<b>Frontend</b>'});
  return {ui,calls,timers,setScope:s=>{scope=s;project={id:s.split(':')[0]};ui.reset();},setAPI:fn=>{api=fn;},setLang:l=>{lang=l;}};
}
test('usage is absent until the entire turn settles, holds its line while reading, collapsed, cached and single-chat appended once',async()=>{
  const f=fixture();for(const status of ['running','pending'])assert.equal(f.ui.card(group(status)),null);
  assert.equal(f.ui.card(group('completed',[{id:'child',status:'running'}])),null);assert.equal(f.calls.length,0);
  const g=group(),card=f.ui.card(g);assert.equal(card.hidden,false,'the line is reserved while the read is in flight');assert.equal(card.open,false);assert.doesNotMatch(card.textContent,/237/);await tick();
  assert.equal(card.hidden,false);assert.match(card.children[0].textContent,/^Usage this turn237 Tokens · Cache 86%$/);assert.match(card.textContent,/<b>Frontend<\/b>/);assert.doesNotMatch(card.textContent,/Running total|Conversation total|Context at turn end|Runs/);assert.equal(card.children[1].children.length,1);
  f.ui.card(g);await tick();assert.equal(f.calls.length,1);
  f.setLang('zh');f.ui.card(g);assert.match(card.children[0].textContent,/^本轮用量237 Tokens · 缓存 86%$/);
  const nodes=[new Element('user'),new Element('reply')],layout=f.ui.layout([g],g.entries,nodes);assert.equal(layout.length,3);assert.equal(layout[2],card);assert.equal(layout[0],nodes[0]);
});
test('ready=false keeps the reserved line without numbers through cleanup and retries without summing snapshots',async()=>{
  const f=fixture();let settled=false;f.setAPI(async()=>({ok:true,json:async()=>settled?data():{task_id:'root',project_id:'A',ready:false}}));
  const card=f.ui.card(group());await tick();assert.equal(card.hidden,false);assert.doesNotMatch(card.textContent,/Tokens/);assert.equal(f.timers.length,1);settled=true;f.timers[0]();await tick();assert.equal(card.hidden,false);assert.match(card.textContent,/237 Tokens/);assert.equal(f.calls.length,2);
});
test('unknown usage is not shown at all, never as a zero total or an "unknown" label',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{complete:false,tokens:null,bots:[{employee_id:'old',models:['legacy'],runs:1,known_runs:0,missing_runs:1,partial_runs:0,tokens:{input:0,output:0,cache_read:0,cache_write:0,total:0}}]})}));
  const card=f.ui.card(group());await tick();assert.equal(card.hidden,true);assert.doesNotMatch(card.textContent,/0 Tokens|unknown|Unknown|—/);
});
test('late responses cannot cross scope and wrong identities can be retried',async()=>{
  const f=fixture();let finish;f.setAPI(()=>new Promise(resolve=>{finish=resolve;}));const old=f.ui.card(group());f.setScope('B:project:new');finish({ok:true,json:async()=>data()});await tick();assert.doesNotMatch(old.textContent,/237/);
  f.setScope('A:project:next');f.setAPI(async()=>({ok:true,json:async()=>data('wrong')}));const card=f.ui.card(group());await tick();assert.match(card.textContent,/different task or project/);assert.doesNotMatch(card.textContent,/237/);
  f.setAPI(async()=>({ok:true,json:async()=>data()}));card.children[1].children.find(el=>el.tagName==='button').listeners.click();await tick();assert.match(card.textContent,/237/);
});

test('final task timestamp replaces a cleanup retry timer and starts a fresh usage request',async()=>{
  const f=fixture();let ready=false;f.setAPI(async()=>({ok:true,json:async()=>ready?data():{task_id:'root',project_id:'A',ready:false}}));
  const g=group(),card=f.ui.card(g);await tick();assert.equal(f.calls.length,1);assert.ok(f.ui.cards.get('root').timer);
  ready=true;g.root.updated_at='final-task-list-timestamp';f.ui.card(g);await tick();assert.equal(f.calls.length,2);assert.equal(card.hidden,false);assert.match(card.textContent,/237 Tokens/);
});

test('compact table has one row per Bot with only total tokens and cache rate, and no duplicate single-Bot total',async()=>{
  const f=fixture(),card=f.ui.card(group());await tick();
  const table=card.children[1].children[0].children[0];assert.equal(table.tagName,'table');
  assert.deepEqual(table.children[0].children[0].children.map(cell=>cell.textContent),['Bot / model','Tokens','Cache']);assert.equal(table.children[1].children.length,1);
  const cells=table.children[1].children[0].children;assert.deepEqual(cells.slice(1).map(cell=>cell.textContent),['237','86%']);
  assert.equal(cells[1].title,'Total 237 · Input 30 · Output 5 · Cache read 200 · Cache write 2','the exact split stays one hover away');
  assert.equal(table.children.some(el=>el.tagName==='tfoot'),false);assert.match(table.textContent,/actual-model/);
});
test('multi-Bot partial totals stay a known subtotal with per-row uncertainty',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{complete:false,bots:[...data().bots,{employee_id:'qa',models:['model-b'],runs:2,known_runs:1,missing_runs:0,partial_runs:1,tokens:totals}]})}));
  const card=f.ui.card(group());await tick();const table=card.children[1].children[0].children[0];
  assert.equal(table.children[1].children.length,2);assert.equal(table.children[2].tagName,'tfoot');
  assert.match(table.textContent,/Known subtotal · incomplete/);assert.match(table.textContent,/1 partial/);assert.doesNotMatch(table.textContent,/unknown|—/);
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
  assert.match(card.children[0].textContent,/2\.72M Tokens · Cache 93%$/);assert.equal(card.children[0].children[1].title,'Total 2,723,128 · Input 181,376 · Output 25,528 · Cache read 2,516,224 · Cache write 0');
  const table=card.children[1].children[0].children[0],rows=table.children[1].children;
  assert.deepEqual(rows[0].children.slice(1).map(cell=>cell.textContent),['514.1K','97%']);
  assert.match(rows[0].children[1].title,/Input 13,203 · Output 3,102 · Cache read 497,792/);assert.equal(rows[2].children[1].textContent,'1.5M');
  assert.deepEqual(table.children[2].children[0].children.slice(1).map(cell=>cell.textContent),['2.72M','93%']);assert.equal(JSON.stringify(payload),original);
});

test('a team turn lists every Bot the same way: name, model, total tokens and cache rate',async()=>{
  const f=fixture();f.setAPI(async()=>({ok:true,json:async()=>data('root',{main_employee_id:'fe',main_context:{tokens:23839,contextWindow:700000},bots:[...data().bots,{employee_id:'worker',models:['worker-model'],runs:1,known_runs:1,tokens:totals}]})}));
  const card=f.ui.card(group());await tick();
  assert.match(card.children[0].textContent,/237 Tokens · Cache 86%$/);
  const table=card.children[1].children[0].children[0],rows=table.children[1].children;assert.equal(rows.length,2);
  for(const row of rows)assert.deepEqual(row.children.slice(1).map(cell=>cell.textContent),['237','86%']);
  assert.match(rows[1].textContent,/worker-model/);assert.equal(table.children[2].children[0].children[0].textContent,'Total');
  assert.doesNotMatch(card.textContent,/Main chat|sub-Bot|execution phase|Context at turn end|700K/);
});
test('cache rate is cache read over prompt tokens, unknown without prompt tokens and never rounded to 0% or 100% on a partial hit',()=>{
  const f=fixture(),rate=(input,read,write)=>f.ui.cache({input,output:9,cache_read:read,cache_write:write});
  assert.equal(rate(258140,10530000,252190),'95%');assert.equal(rate(30,200,2),'86%');assert.equal(rate(100,0,0),'0%');assert.equal(rate(0,500,0),'100%');
  assert.equal(rate(1,99999,0),'99%');assert.equal(rate(99999,1,0),'1%');assert.equal(rate(0,0,0),'—');
  for(const tokens of [null,undefined,{},{input:1,cache_read:-1,cache_write:0},{input:1.5,cache_read:1,cache_write:0}])assert.equal(f.ui.cache(tokens),'—');
  assert.equal(f.ui.figure({input:0,output:12,cache_read:0,cache_write:0,total:12}),'12 Tokens','no prompt tokens: the cache part is left out');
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
  for(const file of ['dom.js','turn-usage.js','turn-changes.js'])vm.runInContext(fs.readFileSync(path.join(__dirname,'../web',file),'utf8'),c);
  const ui=new c.window.BotsTeamTurnUsage({api:async()=>({ok:true,json:async()=>data()}),project:()=>({id:'A'}),scope:()=>'A:project',language:()=>'en',name:()=>'Frontend'});
  const g=group(),card=ui.card(g);await tick();const summary=card.children[0];
  assert.match(summary.textContent,/237 Tokens/);
  const footer=c.window.BotsTeamTurnChanges.footer(g,[card]),link=footer.children[0].children[0];
  assert.equal(summary.children.length,0);assert.match(link.textContent,/237 Tokens/,'the footer link shows the live usage line');
  const layout=ui.layout([g],g.entries,[new Node('user'),new Node('reply')]);
  assert.equal(layout[2],card);assert.match(card.children[0].textContent,/237 Tokens/,'back in a single-chat view the card has its summary again');
  c.window.BotsTeamTurnChanges.footer(g,[card]);assert.match(link.textContent,/237 Tokens/);assert.equal(summary.children.length,0);
});

const round=(id,status='completed')=>({id,root:{id,status,updated_at:'done'},children:[],entries:[{id:'user:'+id},{id:'reply:'+id}]});
const tableOf=card=>card.children[1].children[0].children[0],footOf=card=>tableOf(card).children.find(el=>el.tagName==='tfoot');
test('a stopped or failed round shows the tokens it spent; a round that never ran shows no usage line',async()=>{
  const f=fixture();
  for(const [status,en,zh] of [['cancelled','stopped','已停止'],['failed','failed','失败'],['interrupted','interrupted','已中断']]){
    f.setLang('en');f.setScope('A:project:'+status);f.setAPI(async()=>({ok:true,json:async()=>data('root',{status})}));
    const g=group(status),card=f.ui.card(g);assert.ok(card,status);await tick();
    assert.equal(card.hidden,false);assert.match(card.children[0].textContent,new RegExp('237 Tokens · Cache 86% · '+en+'$'));
    f.setLang('zh');f.ui.card(g);assert.match(card.children[0].textContent,new RegExp('237 Tokens · 缓存 86% · '+zh+'$'));
  }
  f.setLang('en');f.setScope('A:project:partial');f.setAPI(async()=>({ok:true,json:async()=>data('root',{status:'cancelled',complete:false})}));
  let card=f.ui.card(group('cancelled'));await tick();assert.match(card.children[0].textContent,/237 Tokens · Cache 86% · stopped · incomplete$/);assert.equal(card.dataset.complete,'false');
  f.setScope('A:project:completed');f.setAPI(async()=>({ok:true,json:async()=>data('root',{status:'completed'})}));
  card=f.ui.card(group());await tick();assert.match(card.children[0].textContent,/237 Tokens · Cache 86%$/);
  // Failed before any Run started: zero is real, but there is nothing to report.
  f.setScope('A:project:idle');f.setAPI(async()=>({ok:true,json:async()=>data('root',{status:'failed',tokens:{input:0,output:0,cache_read:0,cache_write:0,total:0},bots:[{employee_id:'fe',models:[],tasks:1,runs:0,known_runs:0,missing_runs:0,partial_runs:0,tokens:{input:0,output:0,cache_read:0,cache_write:0,total:0}}]})}));
  card=f.ui.card(group('failed'));await tick();assert.equal(card.hidden,true);
  assert.equal(f.ui.card(group('cancelled',[{id:'child',status:'running'}])),null,'a member still running keeps the round unsettled');
});
test('an opened card shows this turn only: no conversation read, no running or conversation total rows',async()=>{
  const f=fixture();f.setAPI(async url=>({ok:true,json:async()=>data(url.split('/')[3])}));
  const g1=round('r1'),g2=round('r2','cancelled'),c1=f.ui.card(g1),c2=f.ui.card(g2);await tick();
  for(const [g,card] of [[g1,c1],[g2,c2]]){card.open=true;f.ui.card(g);await tick();}
  assert.deepEqual(f.calls,['/api/tasks/r1/usage','/api/tasks/r2/usage']);
  for(const card of [c1,c2]){assert.equal(footOf(card),undefined);assert.doesNotMatch(card.textContent,/Running total|Conversation total|截至本轮累计|本会话累计|round \d+ of/);}
  f.setLang('zh');f.ui.card(g2);assert.doesNotMatch(c2.textContent,/累计/);
});
test('revisiting a chat shows settled usage at once without another read',async()=>{
  const f=fixture(),card=f.ui.card(group());await tick();assert.equal(f.calls.length,1);
  f.setScope('A:project:other');f.setScope('A:bot:fe');const again=f.ui.card(group());
  assert.equal(again.hidden,false);assert.match(again.textContent,/237 Tokens/);assert.equal(f.calls.length,1);
  f.setScope('B:bot:fe');f.ui.card(group());assert.equal(f.calls.length,2,'another project never reuses the result');
  f.setScope('A:bot:fe');f.ui.card({...group(),root:{id:'root',status:'completed',updated_at:'later'}});assert.equal(f.calls.length,3,'a changed round reads again');
});
test('expanded usage keeps only the table, even when main Run diagnostics are available',async()=>{
  const f=fixture(),payload=data('root',{complete:false,main_runs:[
    {run_id:'yield',model:'m1',first_request:{input:10,cache_write:0,cache_read:40},main_handover:true},
    {run_id:'resume',model:'m2',first_request:{input:0},main_handover:false},
    {run_id:'legacy'},
  ]});
  f.setAPI(async()=>({ok:true,json:async()=>payload}));const g=group(),card=f.ui.card(g);await tick();
  assert.match(card.children[0].textContent,/237 Tokens · Cache 86% · incomplete$/);
  assert.deepEqual(card.children[1].children.map(el=>el.className),['turn-usage-table-scroll']);
  assert.doesNotMatch(card.textContent,/Uncached input|Main Run|First-request input|Main history handover|Cache =/);
  f.setLang('zh');f.ui.card(g);
  assert.match(card.children[0].textContent,/237 Tokens · 缓存 86% · 不完整$/);
  assert.deepEqual(card.children[1].children.map(el=>el.className),['turn-usage-table-scroll']);
  assert.doesNotMatch(card.textContent,/未缓存输入|主 Run|首次请求总输入|主会话历史交接|缓存率 =/);
});

test('collapsed turn and per-Bot rows show only measured response speed, independent of token/cache completeness',async()=>{
  const f=fixture(),sample={output_tokens:100,duration_ms:4000,measured_calls:2,partial:true};
  f.setAPI(async()=>({ok:true,json:async()=>data('root',{speed:sample,bots:[{...data().bots[0],speed:{...sample,partial:false}},data().bots[0]]})}));
  const g=group(),card=f.ui.card(g);await tick();
  assert.match(card.children[0].textContent,/237 Tokens · Cache 86% · 25 tok\/s \(partial\)$/);
  const table=tableOf(card),rows=table.children[1].children;
  const metrics=card.children[0].children[1].children;
  assert.deepEqual(metrics.map(cell=>cell.className),['usage-metric is-tokens','usage-metric is-cache','usage-metric is-speed']);
  assert.match(metrics[2].title,/Measured 2 requests/);
  f.ui.card(g);assert.equal(tableOf(card),table,'a streaming sibling does not rebuild the settled table');
  f.ui.o.name=()=> 'Updated Bot'; f.ui.card(g); assert.match(card.textContent,/Updated Bot/);
  assert.equal(rows[0].children.at(-1).textContent,'25 tok/s');assert.equal(rows[1].children.at(-1).textContent,'');assert.equal(rows[1].children.at(-1).title||'','');
  assert.doesNotMatch(card.textContent,/Measured .* requests/);
  assert.match(rows[0].children.at(-1).title,/Measured 2 requests: 100 output tokens \/ 4,000 ms/);
  for(const invalid of [null,{...sample,duration_ms:0},{...sample,output_tokens:-1},{...sample,measured_calls:null}])assert.equal(f.ui.speed(invalid),'');
  f.setLang('zh');f.ui.card(g);assert.match(card.children[0].textContent,/25 tok\/s（部分）/);
});
