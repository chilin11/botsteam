'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { allowUIClipboardWrite, installUIPermissions } = require('../desktop/ui-permissions.cjs');

function fixture() {
  const baseURL = 'http://127.0.0.1:8099', handlers = {};
  const contents = { getURL: () => baseURL + '/', session: {
    setPermissionCheckHandler: fn => { handlers.check = fn; },
    setPermissionRequestHandler: fn => { handlers.request = fn; },
  } };
  const win = { isDestroyed: () => false, webContents: contents };
  installUIPermissions(win, baseURL);
  return { baseURL, contents, win, handlers };
}
test('only trusted main-frame text clipboard writes pass both Electron permission handlers', () => {
  const { baseURL, contents, win, handlers } = fixture();
  for (const [wc, permission, origin, details, expected] of [
    [contents, 'clipboard-sanitized-write', baseURL, { isMainFrame: true }, true],
    ...['clipboard-read', 'deprecated-sync-clipboard-read', 'clipboard-write', 'media', 'notifications', 'unknown'].map(p => [contents, p, baseURL, { isMainFrame: true }, false]),
    [contents, 'clipboard-sanitized-write', baseURL, { isMainFrame: false }, false],
    [contents, 'clipboard-sanitized-write', baseURL, {}, false],
    [contents, 'clipboard-sanitized-write', 'http://localhost:8099', { isMainFrame: true }, false],
    [contents, 'clipboard-sanitized-write', 'https://example.com', { isMainFrame: true }, false],
    [contents, 'clipboard-sanitized-write', 'invalid', { isMainFrame: true }, false],
    [null, 'clipboard-sanitized-write', baseURL, { isMainFrame: true }, false],
    [{ getURL: () => baseURL }, 'clipboard-sanitized-write', baseURL, { isMainFrame: true }, false],
  ]) {
    assert.equal(handlers.check(wc, permission, origin, details), expected);
    let result;
    handlers.request(wc, permission, allowed => { result = allowed; }, { ...details, requestingUrl: origin });
    assert.equal(result, expected);
  }
  contents.getURL = () => 'https://example.com';
  assert.equal(handlers.check(contents, 'clipboard-sanitized-write', baseURL, { isMainFrame: true }), false);
  win.isDestroyed = () => true;
  assert.equal(allowUIClipboardWrite(win, baseURL, contents, 'clipboard-sanitized-write', baseURL, { isMainFrame: true }), false);
});
test('production window installs the shared policy and packaging includes it; guests remain denied', () => {
  const read = name => fs.readFileSync(path.join(__dirname, '../desktop', name), 'utf8');
  assert.match(read('main.cjs'), /installUIPermissions\(win, baseURL\)/);
  assert.match(read('package.cjs'), /'ui-permissions\.cjs'/);
  assert.match(read('browser-host.cjs'), /this\.session\.setPermissionRequestHandler\(\(_wc, _permission, callback\) => callback\(false\)\)/);
  assert.match(read('browser-host.cjs'), /this\.session\.setPermissionCheckHandler\(\(\) => false\)/);
});
