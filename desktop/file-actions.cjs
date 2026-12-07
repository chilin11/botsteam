'use strict';
const fs = require('node:fs');
const nodePath = require('node:path');

// Project-file OS actions. The renderer names only a project and a relative
// path; the backend (via the host-only token) resolves and confines it and, for
// SSH projects, first copies the file into this computer's private cache.
const ACTIONS = new Set(['reveal', 'open']);
const MENU_ACTIONS = ['preview', 'reveal', 'open', 'copy-full', 'copy-relative'];

function fileTarget(value) {
  const projectID = value?.project_id, relative = value?.path;
  if (typeof projectID !== 'string' || !/^[A-Za-z0-9_.:-]{1,256}$/.test(projectID)) throw new Error('Invalid project');
  if (typeof relative !== 'string' || !relative || relative.length > 4096 || /[\\\u0000-\u001f\u007f]/.test(relative) || relative.startsWith('/') || relative.split('/').some(part => part === '..' || part === '')) throw new Error('Invalid project file path');
  if (!ACTIONS.has(value?.action)) throw new Error('Invalid file action');
  return { project_id: projectID, path: relative, action: value.action };
}

function managerName(platform, en) {
  if (platform === 'darwin') return 'Finder';
  if (platform === 'win32') return en ? 'File Explorer' : '资源管理器';
  return en ? 'file manager' : '文件管理器';
}

function fileMenuTemplate({ language, remote, platform = process.platform }, choose) {
  const en = language === 'en', manager = managerName(platform, en);
  const reveal = en ? `Show in ${manager}` : `在 ${manager} 中显示`, open = en ? 'Open with default app' : '用默认应用打开';
  return [
    { label: en ? 'Preview in side panel' : '在侧边面板预览', click: () => choose('preview') },
    { type: 'separator' },
    { label: remote ? (en ? `Download to this computer and ${reveal.toLowerCase()}` : `下载到本机并${reveal}`) : reveal, click: () => choose('reveal') },
    { label: remote ? (en ? 'Download to this computer and open with default app' : `下载到本机并${open}`) : open, click: () => choose('open') },
    { type: 'separator' },
    { label: en ? 'Copy full path' : '复制完整路径', click: () => choose('copy-full') },
    { label: en ? 'Copy relative path' : '复制相对路径', click: () => choose('copy-relative') },
  ];
}

// Returns one explicit choice; the menu itself never touches the file system.
function fileLinkMenu({ Menu, window, language, remote, platform }) {
  return new Promise(resolve => {
    let settled = false;
    const finish = action => { if (!settled) { settled = true; resolve({ action: MENU_ACTIONS.includes(action) ? action : 'cancel' }); } };
    const menu = Menu.buildFromTemplate(fileMenuTemplate({ language, remote: !!remote, platform }, finish));
    menu.popup({ window, callback: () => finish('cancel') });
  });
}

async function fileAction({ bridge, shell, value, timeout }) {
  const target = fileTarget(value);
  let response, data = null;
  try { response = await bridge.request('/api/browser-host/file-target', target, timeout ?? (value?.remote ? 30 * 60 * 1000 : 15000)); }
  catch { throw new Error(value?.remote ? 'Could not download the file from the SSH host' : 'Could not reach the BotsTeam backend'); }
  try { data = await response.json(); } catch { data = null; }
  if (!response.ok) throw new Error(String(data?.error || `HTTP ${response.status}`).slice(0, 512));
  const local = data?.path;
  if (typeof local !== 'string' || !nodePath.isAbsolute(local) || /[\u0000]/.test(local)) throw new Error('Invalid file target');
  let stat;
  try { stat = fs.statSync(local); } catch { stat = null; }
  if (!stat?.isFile()) throw new Error('File not found on this computer');
  if (target.action === 'reveal') shell.showItemInFolder(local);
  else {
    const failure = await shell.openPath(local);
    if (failure) throw new Error('No default app could open this file');
  }
  return { ok: true, remote: !!data.remote, bytes: Number(data.bytes) || 0, name: nodePath.basename(local) };
}

module.exports = { fileTarget, fileMenuTemplate, fileLinkMenu, fileAction, managerName };
