// Opt-in renderer memory measurement on the actual web/index.html + app.js, synthetic HTTP/SSE only.
// Visits several long conversations of one project and reports retained message
// nodes and the GC'd JS heap. PI_SCRATCH_DIR=/absolute/temp node scripts/timeline-memory-browser.cjs
const fs = require('node:fs'), path = require('node:path'), http = require('node:http'), assert = require('node:assert/strict');
const scratch = process.env.PI_SCRATCH_DIR;
if (!scratch || !path.isAbsolute(scratch)) throw new Error('Set PI_SCRATCH_DIR');
if (!process.versions.electron) { const p = require('node:child_process').spawnSync(require('electron'), [__filename], {stdio:'inherit',env:{...process.env,ELECTRON_RUN_AS_NODE:''}}); process.exit(p.status ?? 1); }
const {app, BrowserWindow, session} = require('electron');
const output = path.join(scratch, 'timeline-memory'); fs.mkdirSync(output, {recursive:true});
app.setPath('userData', path.join(output, 'user-data')); app.setPath('sessionData', path.join(output, 'session'));
app.commandLine.appendSwitch('disable-background-networking');

const CONVERSATIONS = 8, TURNS = 40, REPLY_LINES = 60;
const at = n => new Date(Date.UTC(2026, 0, 1, 0, 0, n)).toISOString();
const project = {id:'mem-project', name:'内存测量', root_path:'/fixture/mem', leader_employee_id:'bot'};
const employees = [{id:'bot', name:'Bot', role:'leader', model_id:'fixture-model'}];
const tasks = [], events = [], conversations = [];
let seq = 0, clock = 0;
for (let c = 0; c < CONVERSATIONS; c++) {
  const conversation = `conv-${c}`;
  conversations.push({id:conversation, project_id:project.id, title:`会话 ${c}`, title_source:'manual', turn_count:TURNS, active_count:0, created_at:at(clock), updated_at:at(clock)});
  for (let n = 0; n < TURNS; n++) {
    const id = `${conversation}-t${n}`, run = `${id}-run`, time = clock++;
    tasks.push({id, project_id:project.id, conversation_id:conversation, channel:'project', mode:'direct', parent_id:'', assigned_employee_id:'bot', title:`问题 ${n}`, description:`第 ${n} 个问题：请解释实现细节。`, status:'completed', created_at:at(time), updated_at:at(time + 1), run_id:run});
    const reply = `## 第 ${n} 轮回答\n\n` + Array.from({length:REPLY_LINES}, (_, i) => `- 第 ${i} 条要点：\`code_${i}\` 的行为、边界与检查结果。`).join('\n') + '\n\n```js\n' + 'const value = compute(input);\n'.repeat(20) + '```\n';
    for (const [type, payload] of [['run_starting', {}], ['text_delta', reply], ['task_completed', {status:'completed', result_summary:reply.slice(0, 200), reply}]])
      events.push({id:++seq, project_id:project.id, task_id:id, run_id:run, type, payload:typeof payload === 'string' ? payload : JSON.stringify(payload), created_at:at(time)});
  }
}

const root = path.resolve(__dirname, '../web');
const json = (res, value, status = 200) => { res.writeHead(status, {'Content-Type':'application/json'}); res.end(JSON.stringify(value)); };
const server = http.createServer((req, res) => {
  const url = new URL(req.url, 'http://fixture'), route = url.pathname;
  if (route === '/api/events') {
    res.writeHead(200, {'Content-Type':'text/event-stream', 'Cache-Control':'no-cache'}); res.flushHeaders();
    setTimeout(() => { if (res.destroyed) return; for (const event of events) res.write(`data: ${JSON.stringify(event)}\n\n`); res.write('event: stream_ready\ndata: {}\n\n'); }, 50);
    return;
  }
  if (req.method === 'POST') { if (route === '/api/session') return json(res, {csrf:'fixture', remote:false}); return json(res, {error:'read-only fixture'}, 405); }
  if (route.startsWith('/api/')) {
    if (route === '/api/session') return json(res, {csrf:'fixture'});
    if (route === '/api/projects') return json(res, [project]);
    if (route === '/api/employees') return json(res, employees);
    if (route === '/api/tasks') return json(res, tasks);
    if (route.endsWith('/conversations')) return json(res, conversations);
    return json(res, []);
  }
  const file = path.resolve(root, route === '/' ? 'index.html' : '.' + route);
  if (!file.startsWith(root + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) { res.writeHead(404); res.end(); return; }
  let content = fs.readFileSync(file);
  if (route === '/app.js') {
    const source = content.toString(), marker = '  initSession();'; assert.equal(source.split(marker).length, 2);
    content = source.replace(marker, `  window.__mem={go:id=>{currentConversationId=id;filterAndRenderTimeline();},nodes:()=>messageNodes.size,cards:()=>Object.keys(taskCards).length,loaded:()=>lastLoadedTasks.length};\n${marker}`);
  }
  res.writeHead(200, {'Content-Type':file.endsWith('.js') ? 'text/javascript' : file.endsWith('.css') ? 'text/css' : file.endsWith('.html') ? 'text/html' : 'application/octet-stream'}); res.end(content);
});
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
app.whenReady().then(async () => {
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve)); const origin = `http://127.0.0.1:${server.address().port}`;
  const isolated = session.fromPartition('timeline-memory');
  isolated.webRequest.onBeforeRequest((details, done) => done({cancel:!(details.url.startsWith(origin + '/') || details.url.startsWith('data:'))}));
  const win = new BrowserWindow({show:false, width:1200, height:688, webPreferences:{session:isolated, contextIsolation:true, nodeIntegration:false, sandbox:true, backgroundThrottling:false}});
  const js = code => win.webContents.executeJavaScript(code, true);
  win.webContents.debugger.attach('1.3');
  const cdp = (method, params) => win.webContents.debugger.sendCommand(method, params);
  const sample = async label => {
    await delay(300); await cdp('HeapProfiler.collectGarbage'); await delay(100); await cdp('HeapProfiler.collectGarbage');
    const heap = await cdp('Runtime.getHeapUsage'), counters = await cdp('Memory.getDOMCounters');
    const renderer = app.getAppMetrics().find(metric => metric.pid === win.webContents.getOSProcessId());
    const dom = await js(`({nodes:__mem.nodes(),cards:__mem.cards(),timelineElements:document.getElementById('chat-timeline').getElementsByTagName('*').length,documentElements:document.getElementsByTagName('*').length})`);
    return {label, heapMiB:+(heap.usedSize / 1048576).toFixed(2), domNodes:counters.nodes, listeners:counters.jsEventListeners, rendererMiB:renderer ? Math.round(renderer.memory.workingSetSize / 1024) : null, ...dom};
  };
  try {
    await win.loadURL(origin);
    for (let i = 0; i < 100 && !(await js(`window.__mem?.loaded?.()===${tasks.length}`)); i++) await delay(100);
    await delay(800);
    const results = [];
    await js(`__mem.go('conv-0')`); results.push(await sample('first conversation'));
    for (let c = 1; c < CONVERSATIONS; c++) await js(`__mem.go('conv-${c}')`);
    results.push(await sample(`after visiting ${CONVERSATIONS}`));
    await js(`__mem.go('conv-0')`); results.push(await sample('back to first'));
    console.table(results);
    const perConversation = results[0].nodes;
    assert.ok(results[1].nodes <= 3 * perConversation, 'visited conversations beyond the last three keep their message nodes');
    assert.equal(results[2].timelineElements, results[0].timelineElements, 'an evicted conversation rebuilds completely');
    console.log('PASS: retention bounded and evicted conversation rebuilt');
    fs.writeFileSync(path.join(output, 'results.json'), JSON.stringify(results, null, 1));
  } finally { server.close(); app.quit(); }
});
