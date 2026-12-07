const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

function load() {
  const c = { window: { BotsTeamWorkspace: { root: p => p?.root_path || '' } } };
  vm.createContext(c);
  vm.runInContext(fs.readFileSync(path.join(__dirname, '../web/workspace-missing.js'), 'utf8'), c);
  return c.window.BotsTeamWorkspaceMissing;
}

function setup(project, english = false) {
  const notices = [], refreshes = [];
  const state = { project, directoryless: false };
  const ui = load().create({ project: () => state.project, directoryless: () => state.directoryless, english: () => english, notice: text => notices.push(text), refresh: missing => refreshes.push(missing) });
  return { ui, notices, refreshes, state };
}

test('missing folder shows a chat-usable notice, and clears when another project opens', () => {
  const gone = { id: 'p1', root_path: '/tmp/gone', root_missing: true };
  const { ui, notices, state } = setup(gone);
  ui.sync();
  assert.match(notices.at(-1), /工作目录不存在：\/tmp\/gone/);
  assert.match(notices.at(-1), /仍可继续对话/);
  state.project = { id: 'p2', root_path: '/tmp/ok' };
  ui.sync();
  assert.strictEqual(notices.at(-1), '', 'leaving the project clears only our notice');
  ui.sync();
  assert.strictEqual(notices.length, 2, 'never clears a notice it did not show');
});

test('files API drives the state: 409 workspace_missing marks it, success after restore clears it, other errors change nothing', () => {
  const project = { id: 'p1', root_path: '/tmp/x' };
  const { ui, notices, refreshes } = setup(project, true);
  assert.strictEqual(ui.files(false, 500, { error: 'boom' }), false);
  assert.strictEqual(project.root_missing, undefined, 'unrelated failures are not a missing folder');
  assert.strictEqual(ui.files(false, 409, { code: 'workspace_missing' }), true);
  assert.strictEqual(project.root_missing, true);
  assert.match(notices.at(-1), /^Working folder not found: \/tmp\/x/);
  assert.deepStrictEqual(refreshes, [true]);
  assert.strictEqual(ui.files(false, 500, {}), false);
  assert.strictEqual(project.root_missing, true, 'a transient error must not hide the missing state');
  assert.strictEqual(ui.files(true, 200, []), false);
  assert.strictEqual(project.root_missing, false);
  assert.strictEqual(notices.at(-2), '', 'the missing-folder banner is cleared');
  assert.strictEqual(notices.at(-1), 'Working folder is back');
  assert.deepStrictEqual(refreshes, [true, false]);
});

test('directoryless chats never show the missing-folder notice', () => {
  const { ui, notices, state } = setup({ id: 'direct_x', root_missing: true });
  state.directoryless = true;
  ui.sync();
  assert.strictEqual(notices.length, 0);
});

test('app wires the module and composer labels a missing folder without blocking chat', () => {
  const app = fs.readFileSync(path.join(__dirname, '../web/app.js'), 'utf8');
  const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
  const composer = fs.readFileSync(path.join(__dirname, '../web/composer.js'), 'utf8');
  assert.ok(html.indexOf('workspace-missing.js') > 0 && html.indexOf('workspace-missing.js') < html.indexOf('src="app.js"'));
  assert.match(app, /workspaceMissing\?\.files\(res\.ok, res\.status, files\)/);
  assert.match(app, /updateWorkspaceUI\(\);\n\s+workspaceMissing\?\.sync\(\);/);
  assert.match(composer, /missing\?this\.text\("目录不存在","Folder missing"\)/);
  assert.match(composer, /disabled=!hasWorkspace\|\|workspaceBusy\|\|missing/);
});
