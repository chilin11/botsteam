const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const {test} = require('node:test');
const read = file => fs.readFileSync(path.join(__dirname, '../web', file), 'utf8');
const css = read('style.css'), app = read('app.js'), conversations = read('conversations.js');

test('every class the conversation rail renders has a style (no raw unstyled list)', () => {
  const classes = new Set([...conversations.matchAll(/node\("[a-z]+", "([a-z-]+(?: [a-z-]+)*)/g)].flatMap(m => m[1].split(' ')).filter(c => c.startsWith('conversation') || c === 'sidebar-conversations'));
  classes.add('sidebar-conversations');
  for (const cls of classes) assert.match(css, new RegExp(`\\.${cls}[\\s{.:,\\[]`), `missing CSS for .${cls}`);
  assert.match(css, /\.conversation-title \{[^}]*white-space: nowrap;[^}]*text-overflow: ellipsis;/);
  assert.match(css, /\.conversation-row:hover \.conversation-action\.icon, \.conversation-row:focus-within \.conversation-action\.icon \{ display: inline-flex; \}/);
});

test('project header shows a stable project name, with explicit conversation names preserved', () => {
  const body = app.slice(app.indexOf('function updateContextBarUI'), app.indexOf('function syncTargetPickerWithView'));
  const projectBranch = body.slice(body.indexOf('} else {'));
  assert.doesNotMatch(projectBranch, /root_path|mountIcon\(avatar, "folder"/);
  assert.match(projectBranch, /avatar\.hidden = true/);
  assert.match(projectBranch, /conversationsUI\.title\(conversation\)/);
  assert.match(projectBranch, /conversation\.title_source === "manual" \|\| conversation\.loop_id/);
  assert.match(projectBranch, /: projectDisplayName\(currentProject\)/);
  assert.match(projectBranch, /pill\.hidden = true/);
  assert.match(css, /\.context-title \{[^}]*text-overflow: ellipsis;/);
});

test('no separate team stop bar; rail rerenders after reload', () => {
  assert.doesNotMatch(app, /team-control-bar|btn-stop-team/, 'the whole-turn stop is the composer button; each Bot stops from its row');
  assert.match(conversations, /else this\.o\.rerender\?\.\(\);/);
  assert.match(app, /conversationsUI\.render\(conversationRail, live, cleanup\);\n\s+updateContextBarUI\(\);/);
  const rail = app.slice(app.indexOf('function renderConversationRail'), app.indexOf('function rememberConversationTarget'));
  assert.match(rail, /!cleanupPendingTask\(task\)/);
  assert.match(rail, /const cleanup = new Set\(lastLoadedTasks\.filter\(task => cleanupPendingTask\(task\)/);
});

test('project rows preserve recent order and only disambiguate visible duplicates in linear work', () => {
  const node = () => ({children: [], dataset: {}, replaceChildren(){this.children=[];}, appendChild(n){this.children.push(n);}, append(...ns){this.children.push(...ns);}, addEventListener(){}, setAttribute(){}});
  const list = node(), projects = Array.from({length:200}, (_,i)=>({id:`p${i}`, name:i<2?'same':`Project ${i}`, root:`/work/${i}/`}));
  let lookups = 0;
  const ctx = {projects, document:{getElementById:()=>list, createElement:node}, currentView:{type:'bot'}, currentLang:'en', projectManager:null,
    sidebarSearchQuery:'', projectDisplayName:p=>{lookups++;return p.name;}, mountIcon(){}, window:{BotsTeamWorkspace:{root:p=>p.root,isRemote:()=>false}}};
  vm.createContext(ctx); vm.runInContext(app.slice(app.indexOf('  function renderSidebarProjects()'), app.indexOf('  function renderSidebarBots()')),ctx);
  ctx.renderSidebarProjects();
  const buttons = () => list.children.map(row=>row.children[0]);
  assert.deepEqual(buttons().map(b=>b.dataset.projectId),projects.map(p=>p.id));
  const paths = () => buttons().flatMap(b=>b.children[1].children.filter(n=>n.className==='sidebar-project-path').map(n=>n.textContent));
  assert.deepEqual(paths(), ['/work/0/','/work/1/']);
  assert.equal(lookups, projects.length, 'compute each project name once per render');
  ctx.sidebarSearchQuery = '/work/1/'; ctx.renderSidebarProjects();
  assert.deepEqual(buttons().map(b=>b.dataset.projectId), ['p1']); assert.deepEqual(paths(), []);
});

test('workspace and Bot lists scroll independently under fixed section headers', () => {
  const html = read('index.html');
  assert.match(html, /class="sidebar-sections"/);
  assert.match(html, /<section class="sidebar-section sidebar-project-section">[\s\S]*?id="sidebar-project-list"[\s\S]*?<\/section>\s*<section class="sidebar-section sidebar-team-section">/);
  assert.doesNotMatch(html, /class="sidebar-scroll"/, 'the two sections must not share a scrolling ancestor');
  assert.match(css, /\.sidebar-sections \{[^}]*display: flex;[^}]*min-height: 0;[^}]*overflow: hidden;/);
  assert.match(css, /\.sidebar-project-section \{[^}]*flex: 1 1 0;/);
  assert.match(css, /\.sidebar-team-section \{[^}]*flex: 0 1 auto;[^}]*max-height: 65%;/);
  assert.match(css, /\.sidebar-section-header \{[^}]*flex: 0 0 auto;/);
  assert.match(css, /\.sidebar-section > \.sidebar-list \{[^}]*min-height: 0;[^}]*overflow-y: auto;[^}]*overscroll-behavior-y: contain;/);
});

test('actual Chromium keeps Bots and sidebar tools stationary while workspaces scroll', {skip: !process.env.BOTSTEAM_SIDEBAR_SCROLL_TEST}, () => {
  const {spawnSync} = require('node:child_process');
  const result = spawnSync(process.execPath, [path.join(__dirname, 'sidebar-scroll-browser.cjs')], {env: process.env, encoding: 'utf8', timeout: 60000});
  assert.equal(result.status, 0, result.stdout + result.stderr);
});

test('header never promotes automatic prompt excerpts or leaves native title tooltips', () => {
  const source = app.slice(app.indexOf('  function updateContextBarUI()'), app.indexOf('  function syncTargetPickerWithView()'));
  const elements = new Map(['context-view-title', 'context-view-avatar', 'context-view-subtitle', 'context-mode-pill'].map(id => [id, {textContent:'', title:'Old prompt tooltip', replaceChildren(){}, removeAttribute(key){delete this[key];}}]));
  const context = {document:{getElementById:id=>elements.get(id)}, currentView:{type:'project'}, currentProject:{name:'BotsTeam'},
    conversation:null, conversationsUI:{current:()=>context.conversation,title:item=>item.title}, projectDisplayName:item=>item?.name||'Workspace',
    employees:[{id:'architect',name:'Architect'}], employeeDisplayName:bot=>bot.name, mountBotAvatar(){}, t:()=> 'Direct chat'};
  vm.createContext(context); vm.runInContext(source, context);
  const title = elements.get('context-view-title');
  for (const conversation of [null, {title:'<script> code /private/path and a long prompt',title_source:'default'}, {title:'Legacy prompt excerpt'}]) {
    context.conversation = conversation; vm.runInContext('updateContextBarUI()', context);
    assert.equal(title.textContent, 'BotsTeam'); assert.equal(title.title, undefined);
  }
  for (const conversation of [{title:'Release chat',title_source:'manual'}, {title:'Nightly build',loop_id:'loop-1'}]) {
    context.conversation = conversation; vm.runInContext('updateContextBarUI()', context); assert.equal(title.textContent, conversation.title);
  }
  context.currentView = {type:'bot',id:'architect'}; vm.runInContext('updateContextBarUI()', context); assert.equal(title.textContent, 'Architect');
  context.currentView = {type:'project'}; context.currentProject = null; context.conversation = null;
  vm.runInContext('updateContextBarUI()', context); assert.equal(title.textContent, 'Workspace');
});

test('native header drag regions cannot select text or swallow resize controls', () => {
  assert.match(css, /\[role="separator"\][^{]*\{ -webkit-app-region: no-drag;/);
  assert.match(css, /\.grok-modal-header \{ -webkit-app-region: drag; -webkit-user-select: none; user-select: none;/);
  assert.match(css, /\.workspace-context-bar \{[^}]*flex-wrap: nowrap;/);
  assert.match(css, /\[data-desktop-platform="darwin"\] \.sidebar-resizer \{ top: 48px; \}/);
});

test('top bar is an empty drag strip; its controls live outside it and stay clickable', () => {
  const html = read('index.html');
  const bar = html.slice(html.indexOf('<header class="workspace-context-bar"'), html.indexOf('</header>'));
  assert.doesNotMatch(bar, /<button|status-indicator/, 'the top bar holds no controls or status');
  assert.match(bar, /class="context-titles sr-only"/, 'view title stays for screen readers only');
  // Electron resolves app regions in DOM order: the no-drag toggle must follow every drag strip.
  const toggle = html.indexOf('id="btn-sidebar-toggle"');
  for (const strip of ['<aside class="app-sidebar"', '<header class="workspace-context-bar"', '<aside class="files-drawer"']) assert.ok(toggle > html.indexOf(strip), `toggle must come after ${strip}`);
  assert.match(html, /class="composer-workspace-footer"[\s\S]*?id="btn-context-files"/, 'workbench toggle sits in the composer workspace row');
  assert.match(html, /class="sidebar-bottom-bar"[\s\S]*?class="status-indicator sidebar-status"[\s\S]*?<\/nav>/, 'run status sits at the sidebar bottom');
});

test('workspace notices live above the composer and never displace the empty title bar', () => {
  const html = read('index.html');
  const composer = html.slice(html.indexOf('<div class="dispatcher-island-wrapper">'), html.indexOf('<div class="dispatcher-island"'));
  assert.match(composer, /id="workspace-notice"[^>]*hidden[\s\S]*?id="btn-dismiss-notice"/);
  assert.equal(html.split('id="workspace-notice"').length, 2);
  assert.doesNotMatch(css, /\[data-desktop-platform="darwin"\][^{]*\.workspace-notice\s*\{/);
});
