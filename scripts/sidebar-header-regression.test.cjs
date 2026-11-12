const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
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

test('project header shows the thread title, not the working directory the composer already shows', () => {
  const body = app.slice(app.indexOf('function updateContextBarUI'), app.indexOf('function syncTargetPickerWithView'));
  const projectBranch = body.slice(body.indexOf('} else {'));
  assert.doesNotMatch(projectBranch, /root_path|mountIcon\(avatar, "folder"/);
  assert.match(projectBranch, /avatar\.hidden = true/);
  assert.match(projectBranch, /conversationsUI\.title\(conversation\)/);
  assert.match(projectBranch, /pill\.hidden = true/);
  assert.match(css, /\.context-title \{[^}]*text-overflow: ellipsis;/);
});

test('no separate team stop bar; sidebar paths only disambiguate duplicate names; rail rerenders after reload', () => {
  assert.doesNotMatch(app, /team-control-bar|btn-stop-team/, 'the whole-turn stop is the composer button; each Bot stops from its row');
  assert.match(app, /filtered\.some\(other => other !== p && projectDisplayName\(other\) === projectDisplayName\(p\)\)/);
  assert.match(conversations, /else this\.o\.rerender\?\.\(\);/);
  assert.match(app, /conversationsUI\.render\(conversationRail, live, cleanup\);\n\s+updateContextBarUI\(\);/);
  const rail = app.slice(app.indexOf('function renderConversationRail'), app.indexOf('function rememberConversationTarget'));
  assert.match(rail, /!cleanupPendingTask\(task\)/);
  assert.match(rail, /const cleanup = new Set\(lastLoadedTasks\.filter\(task => cleanupPendingTask\(task\)/);
});
