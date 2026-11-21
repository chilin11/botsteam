'use strict';
// Native right-click menu for the app's own UI: copy selected text, and the
// usual edit actions in text fields. Links and files keep their own menus
// (the page prevents the default there), and guest browser views are separate.
function textMenuTemplate(params, language) {
  const en = language === 'en', flags = params?.editFlags || {};
  const selected = String(params?.selectionText || '').length > 0;
  if (params?.isEditable) {
    return [
      { role: 'cut', label: en ? 'Cut' : '剪切', enabled: !!flags.canCut },
      { role: 'copy', label: en ? 'Copy' : '复制', enabled: !!flags.canCopy },
      { role: 'paste', label: en ? 'Paste' : '粘贴', enabled: !!flags.canPaste },
      { type: 'separator' },
      { role: 'selectAll', label: en ? 'Select All' : '全选', enabled: flags.canSelectAll !== false },
    ];
  }
  if (selected) return [{ role: 'copy', label: en ? 'Copy' : '复制', enabled: flags.canCopy !== false }];
  return [];
}

function attachTextMenu({ Menu, window, language }) {
  window.webContents.on('context-menu', (_event, params) => {
    const template = textMenuTemplate(params, language());
    if (template.length) Menu.buildFromTemplate(template).popup({ window });
  });
}

module.exports = { textMenuTemplate, attachTextMenu };
