'use strict';

// Text copy is needed by code blocks and reply/file copy buttons. Never grant
// clipboard reads, subframe access, guest access or unrelated permissions.
function allowUIClipboardWrite(win, baseURL, contents, permission, origin, details) {
  if (permission !== 'clipboard-sanitized-write' || !win || win.isDestroyed() ||
      contents !== win.webContents || details?.isMainFrame !== true) return false;
  try {
    const expected = new URL(baseURL).origin;
    return new URL(origin).origin === expected && new URL(contents.getURL()).origin === expected;
  } catch { return false; }
}
function installUIPermissions(win, baseURL) {
  const session = win.webContents.session;
  session.setPermissionCheckHandler((contents, permission, origin, details) =>
    allowUIClipboardWrite(win, baseURL, contents, permission, origin, details));
  session.setPermissionRequestHandler((contents, permission, callback, details) =>
    callback(allowUIClipboardWrite(win, baseURL, contents, permission, details?.requestingUrl, details)));
}
module.exports = { allowUIClipboardWrite, installUIPermissions };
