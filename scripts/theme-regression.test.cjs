'use strict';
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict'),{test}=require('node:test');
const source=name=>fs.readFileSync(path.join(__dirname,'../web',name),'utf8');
function fixture(saved='dark',dark=false,blocked=false){
  const classes=new Set(['app-starting']),frames=new Map(),storage=new Map([['botsteam_theme',saved]]),host=[],listeners={};let sequence=0;
  const root={dataset:{theme:'dark'},classList:{add:x=>classes.add(x),remove:x=>classes.delete(x),contains:x=>classes.has(x)}};
  const system={matches:dark,addEventListener:(_event,fn)=>{listeners.system=fn;}};
  const window={addEventListener:(event,fn)=>{listeners[event]=fn;},webkit:{messageHandlers:{setAppTheme:{postMessage:v=>host.push(v)},appUIReady:{postMessage:()=>host.push('ready')}}}};
  const c={window,document:{documentElement:root},matchMedia:()=>system,getComputedStyle:()=>({backgroundColor:'resolved'}),requestAnimationFrame:fn=>{frames.set(++sequence,fn);return sequence;},cancelAnimationFrame:id=>frames.delete(id),localStorage:{getItem:key=>{if(blocked)throw Error('blocked');return storage.get(key);},setItem:(key,value)=>{if(blocked)throw Error('blocked');storage.set(key,value);}}};
  vm.createContext(c);vm.runInContext(source('theme.js'),c);
  return {theme:window.BotsTeamTheme,root,classes,storage,system,host,listeners,frame(){const batch=[...frames.values()];frames.clear();batch.forEach(fn=>fn());},frames};
}
test('saved light is applied synchronously before styles and is not rewritten on boot',()=>{
  const f=fixture('light');assert.equal(f.root.dataset.theme,'light');assert.equal(f.theme.preference(),'light');assert.equal(f.storage.get('botsteam_theme'),'light');assert.equal(f.classes.has('theme-switching'),true);
  const html=source('index.html');assert.ok(html.indexOf('src="theme.js"')<html.indexOf('rel="stylesheet"'));assert.match(html,/class="app-starting"/);
});
test('rapid dark/light switches commit atomically and retire their final frame',()=>{
  const f=fixture('light');f.theme.apply('dark');f.theme.apply('light');assert.equal(f.root.dataset.theme,'light');assert.equal(f.frames.size,1);
  f.frame();assert.equal(f.classes.has('theme-switching'),true);f.frame();assert.equal(f.classes.has('theme-switching'),false);
  assert.equal(f.host.at(-1).resolved,'light');assert.doesNotMatch(source('motion.js'),/themeTransition/);assert.match(source('style.css'),/transition: none !important; animation: none !important/);
});
test('system follows OS only when selected, explicit theme always wins',()=>{
  const f=fixture('system',true);assert.equal(f.root.dataset.theme,'dark');f.system.matches=false;f.listeners.system();assert.equal(f.root.dataset.theme,'light');
  f.theme.apply('dark');f.listeners.system();assert.equal(f.root.dataset.theme,'dark');assert.equal(f.storage.get('botsteam_theme'),'dark');
});
test('unavailable storage and invalid saved preferences safely retain a usable theme',()=>{
  const f=fixture('light',false,true);assert.equal(f.root.dataset.theme,'dark');f.theme.apply('light');assert.equal(f.root.dataset.theme,'light');
  assert.equal(fixture('invalid').root.dataset.theme,'dark');
});
test('startup entrances stay disabled through content load and two frames',()=>{
  const f=fixture();f.theme.ready();assert.ok(f.classes.has('app-starting'));assert.ok(!f.host.includes('ready'));f.frame();assert.ok(f.classes.has('app-starting'));f.frame();assert.ok(!f.classes.has('app-starting'));assert.equal(f.root.dataset.uiReady,'true');assert.ok(f.host.includes('ready'));
});
test('native background and ready IPC are narrow and precede window show',()=>{
  const main=fs.readFileSync(path.join(__dirname,'../desktop/main.cjs'),'utf8'),preload=fs.readFileSync(path.join(__dirname,'../desktop/preload.cjs'),'utf8');
  assert.match(main,/ipc\('botsteam:set-theme'/);assert.match(main,/win\.setBackgroundColor/);assert.ok(main.indexOf('await Promise.race([interfaceReady')<main.indexOf('win.show();'));
  assert.match(preload,/setAppTheme/);assert.match(main,/trustedAppSender\(event, win, baseURL\)/);assert.match(main,/\.\.\.prefs, bounds:/);
});
