'use strict';
const path = require('node:path');
const fs = require('node:fs/promises');
const MAX_BYTES = 32 * 1024 * 1024;
const safeName = /^botsteam-[\p{L}\p{M}\p{N} -]{1,48}-\d{4}-\d{2}-\d{2}\.md$/u;

// Renderer may suggest a portable base name and supply the user-visible text.
// Only the OS dialog is allowed to supply the actual filesystem path.
function conversationExport({ dialog, window: owner, downloads, write = fs.writeFile }) {
  let busy = false;
  return async value => {
    if (!value || typeof value.name !== 'string' || !safeName.test(value.name) ||
      typeof value.text !== 'string' || !value.text.trim() || Buffer.byteLength(value.text, 'utf8') > MAX_BYTES)
      throw new Error('Invalid conversation export');
    if (busy) throw new Error('A conversation export is already open');
    busy = true;
    try {
      const english = value.language === 'en';
      const result = await dialog.showSaveDialog(owner(), {
        title: english ? 'Save conversation locally' : '将对话保存到本机',
        defaultPath: path.join(downloads(), value.name),
        buttonLabel: english ? 'Save Markdown' : '保存 Markdown',
        filters: [{name:'Markdown', extensions:['md']}],
        properties:['dontAddToRecent', 'showOverwriteConfirmation'],
      });
      if (result.canceled) return {cancelled:true};
      if (typeof result.filePath !== 'string' || !path.isAbsolute(result.filePath) || path.extname(result.filePath).toLowerCase() !== '.md')
        throw new Error('Choose a Markdown filename');
      // The OS Save dialog already asked before replacing an existing file
      // (macOS/Windows natively, Linux via showOverwriteConfirmation).
      try { await write(result.filePath, value.text, {encoding:'utf8', flag:'w', mode:0o600}); }
      catch { throw new Error('Unable to write the selected Markdown file'); }
      return {ok:true};
    } finally { busy = false; }
  };
}
module.exports = {conversationExport};
