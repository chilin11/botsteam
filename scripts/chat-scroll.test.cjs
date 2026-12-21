const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs'), path = require('node:path'), vm = require('node:vm');
class Target {
  constructor() { this.listeners = new Map(); this.nodeType = 1; this.children = []; this.isConnected = true; }
  addEventListener(name, fn) { const list = this.listeners.get(name) || []; list.push(fn); this.listeners.set(name, list); }
  removeEventListener(name, fn) { this.listeners.set(name, (this.listeners.get(name) || []).filter(item => item !== fn)); }
  fire(type, data = {}) { for (const fn of this.listeners.get(type) || []) fn({type, target:this, ...data}); }
  closest() { return null; }
}
function fixture() {
  let time = 1000, top = 0;
  const win = new Target(), doc = new Target(); win.getComputedStyle = node => ({overflowY:node.overflow || 'visible'});
  const context = {window:win, Date}; vm.createContext(context);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/chat-scroll.js'), 'utf8'), context);
  const el = new Target(), child = new Target(), jump = new Target(), writes = [], watched = new Set();
  let observations = 0, disconnects = 0, observer;
  el.scrollHeight = 1100; el.clientHeight = 100; el.children = [child]; child.parentElement = el;
  el.ownerDocument = doc;
  el.contains = node => {for (let p = node; p; p = p.parentElement) if (p === el) return true; return false;};
  el.getBoundingClientRect = () => ({top:0,bottom:el.clientHeight,height:el.clientHeight});
  Object.defineProperty(el, 'scrollTop', {get:()=>top,set:value=>{top=Math.max(0,Math.min(value,el.scrollHeight-el.clientHeight));}});
  el.scrollTo = ({top:value}) => {writes.push(value);el.scrollTop=value;};
  const c = new win.BotsTeamChatScroll.FollowController(el, {jump, window:win, now:()=>time, ResizeObserver:class {
    constructor(fn) {observer=fn;} observe(node) {watched.add(node);observations++;} unobserve(node) {watched.delete(node);} disconnect() {disconnects++;watched.clear();}
  }});
  const render = (scope='A') => {c.begin(scope);c.end(true);};
  const move = (to, delta) => {el.fire('wheel',{deltaY:delta,deltaX:0});el.scrollTop=to;el.fire('scroll');};
  return {c,el,child,jump,win,doc,writes,render,move,resize:()=>observer(),tick:ms=>{time+=ms;},counts:()=>({observations,disconnects,watched:watched.size})};
}
test('stable renders and resize callbacks do not write scroll or re-register unchanged targets', () => {
  const f=fixture();f.render();assert.deepEqual(f.writes,[1000]);
  const before=f.counts();f.writes.length=0;
  for(let i=0;i<12;i++){f.render();f.resize();}
  assert.equal(f.writes.length,0);assert.deepEqual(f.counts(),before);
  const extra=new Target();extra.parentElement=f.el;f.el.children.push(extra);f.render();
  assert.equal(f.counts().observations,before.observations+1);
  f.c.destroy();assert.equal(f.counts().disconnects,1);
});
test('an upward gesture releases immediately; only a downward movement near bottom re-enters follow', () => {
  const f=fixture();f.render();f.move(999,-1);assert.equal(f.c.state.bottom,false);assert.equal(f.jump.hidden,false);
  f.el.scrollHeight+=50;f.resize();assert.equal(f.el.scrollTop,999);
  // Staying near the bottom is not itself a request to follow.
  f.tick(300);f.el.scrollHeight=1100;f.resize();assert.equal(f.c.state.bottom,false);
  f.move(980,-19);assert.equal(f.c.state.bottom,false);
  f.move(990,10);assert.equal(f.c.state.bottom,true);
  f.el.scrollHeight+=100;f.resize();assert.equal(f.el.scrollTop,1100);assert.equal(f.jump.hidden,true);
});
test('nested scrolling, editable keys, horizontal wheel and zoom do not cancel outer following', () => {
  const f=fixture();f.render();
  const nested=new Target();nested.parentElement=f.el;nested.overflow='auto';nested.scrollHeight=600;nested.clientHeight=100;nested.scrollTop=80;
  f.el.fire('wheel',{target:nested,deltaY:-20,deltaX:0});assert.equal(f.c.state.bottom,true);
  f.el.fire('wheel',{deltaY:-2,deltaX:40});f.el.fire('wheel',{deltaY:-30,ctrlKey:true});assert.equal(f.c.state.bottom,true);
  const input=new Target();input.closest=selector=>selector.includes('textarea')?input:null;
  f.el.fire('keydown',{target:input,key:'Home'});assert.equal(f.c.state.bottom,true);
  nested.scrollTop=0;f.el.fire('wheel',{target:nested,deltaY:-20,deltaX:0});assert.equal(f.c.state.bottom,false,'at a nested boundary, outer scrolling owns the gesture');
});
test('disclosure holds the clicked title instead of following; a later real gesture cancels the hold', () => {
  const f=fixture();f.render();let titleY=1050;
  const title=new Target();title.parentElement=f.child;title.getBoundingClientRect=()=>({top:titleY-f.el.scrollTop});title.closest=selector=>selector.includes('aria-expanded')?title:null;
  f.el.fire('click',{target:title});assert.equal(f.c.state.bottom,false);
  f.el.scrollHeight+=300;titleY+=120;f.resize();assert.equal(f.el.scrollTop,1120);assert.equal(title.getBoundingClientRect().top,50);
  f.move(900,-220);titleY+=100;f.resize();assert.equal(f.el.scrollTop,900);
  f.jump.fire('click');assert.equal(f.c.state.bottom,true);assert.equal(f.el.scrollTop,1300);
});
test('input before the first loaded render wins over initial positioning; a new scope resets it', () => {
  const f=fixture();f.el.scrollTop=200;f.c.leave();f.el.fire('wheel',{deltaY:-30});f.render();assert.equal(f.el.scrollTop,200);assert.equal(f.c.state.bottom,false);
  f.c.leave();f.render('B');assert.equal(f.el.scrollTop,1000);assert.equal(f.c.state.bottom,true);
});
test('DOM clamping while rendering and old callbacks do not manufacture user intent', () => {
  const f=fixture();f.render();f.c.begin('A');f.el.scrollTop=120;f.el.fire('scroll');f.resize();assert.equal(f.el.scrollTop,120);
  f.c.end(true);assert.equal(f.el.scrollTop,1000);assert.equal(f.c.state.bottom,true);
  f.c.leave();f.el.scrollTop=400;f.resize();assert.equal(f.el.scrollTop,400);
});
test('a visible disclosure becomes a reading anchor after 1500ms; input and removal stop chasing it', () => {
  const f=fixture();f.render();let y=1050;
  const title=new Target();title.parentElement=f.child;title.getBoundingClientRect=()=>({top:y-f.el.scrollTop,bottom:y-f.el.scrollTop+20,height:20});
  f.c.hold(title);f.tick(1700);y+=300;f.el.scrollHeight+=400;f.resize();
  assert.equal(title.getBoundingClientRect().top,50);assert.equal(f.c.state.bottom,false);
  f.resize();const writes=f.writes.length;f.resize();assert.equal(f.writes.length,writes,'no recurring old scrollTop write');
  f.el.fire('pointerdown');f.el.scrollTop=600;f.el.fire('scroll');y+=200;f.resize();assert.equal(f.el.scrollTop,600,'a real scrollbar gesture wins');
  f.win.fire('pointerup');f.tick(300);f.c.hold(title);title.isConnected=false;y+=200;f.resize();
  assert.equal(f.el.scrollTop,600);assert.equal(f.c.anchor,null,'deleted anchors are not pursued');
});
test('selecting historical Markdown pauses follow without treating copy or an editable selection as reading', () => {
  const f=fixture();f.render();const p=new Target();p.parentElement=f.child;p.closest=selector=>selector==='.message-markdown'?p:null;
  const text={parentElement:p};f.win.getSelection=()=>({isCollapsed:false,rangeCount:1,anchorNode:text,focusNode:text});
  f.doc.fire('selectionchange');assert.equal(f.c.state.bottom,false);assert.equal(f.jump.hidden,false);
  f.el.scrollHeight+=400;f.resize();assert.equal(f.el.scrollTop,1000);
  f.c.resume();p.closest=selector=>selector.includes('input')?p:null;f.doc.fire('selectionchange');assert.equal(f.c.state.bottom,true);
});
test('retargeting an accepted send preserves the newer reading intent across its server-assigned ID', () => {
  const f=fixture();f.render('draft');f.c.resume();f.move(600,-400);f.c.retarget('assigned');f.el.scrollHeight+=200;f.render('assigned');
  assert.equal(f.c.state.bottom,false);assert.equal(f.el.scrollTop,600);
  f.render('other');assert.equal(f.c.state.bottom,true);assert.equal(f.el.scrollTop,1200);
});
test('older turns inserted above the reader keep the first visible message in place, even mid-gesture', () => {
  const f=fixture();f.render();let y=500;
  const message=new Target();message.parentElement=f.child;message.getBoundingClientRect=()=>({top:y-f.el.scrollTop,bottom:y-f.el.scrollTop+40,height:40});
  f.el.querySelectorAll=()=>[message];
  f.move(480,-520);assert.equal(f.c.state.bottom,false);assert.equal(f.c.userScrolling(),true,'the wheel gesture is still running');
  const jump=f.jump.hidden,before=message.getBoundingClientRect().top,restore=f.c.pin();
  f.c.begin('A');f.el.scrollHeight+=600;y+=600;f.c.end(true);
  assert.equal(message.getBoundingClientRect().top,before+600,'without the pin the gesture would let the content jump');
  restore();
  assert.ok(Math.abs(message.getBoundingClientRect().top-before)<=1);assert.equal(f.c.state.bottom,false);assert.equal(f.jump.hidden,jump,'no "new messages" state change');
  f.tick(300);assert.equal(f.c.userScrolling(),false);f.resize();assert.ok(Math.abs(message.getBoundingClientRect().top-before)<=1,'later layout keeps the pinned anchor');
  // A follower is held by the bottom: pinning is a no-op and following continues.
  f.c.resume();const top=f.el.scrollTop,noop=f.c.pin();noop();assert.equal(f.el.scrollTop,top);assert.equal(f.c.state.bottom,true);
  f.c.leave();assert.equal(f.c.userScrolling(),false);
});
