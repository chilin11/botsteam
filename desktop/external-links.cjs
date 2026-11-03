'use strict';

// The desktop exposes only HTTP(S), never shell commands or arbitrary protocols.
function externalURL(value) {
  if (typeof value !== 'string' || value.length > 8192 || /[\s\u0000-\u001f\u007f]/.test(value)) throw new Error('Invalid web link');
  let url;
  try { url = new URL(value); } catch { throw new Error('Invalid web link'); }
  if (!['http:', 'https:'].includes(url.protocol) || !url.hostname || url.username || url.password) throw new Error('Only HTTP(S) web links without embedded credentials are allowed');
  return url.href;
}

function webLinkMenu({ Menu, window, url, language }) {
  externalURL(url);
  return new Promise(resolve => {
    let settled = false;
    const finish = action => { if (!settled) { settled = true; resolve({ action }); } };
    const menu = Menu.buildFromTemplate([{ label: language === 'en' ? 'Open in default browser' : '用默认浏览器打开', click: () => finish('open') }]);
    menu.popup({ window, callback: () => finish('cancel') });
  });
}

async function openWebExternal(shell, value) {
  const url = externalURL(value);
  try { await shell.openExternal(url); } catch { throw new Error('Could not open the default browser'); }
  return { ok: true };
}

module.exports = { externalURL, webLinkMenu, openWebExternal };
