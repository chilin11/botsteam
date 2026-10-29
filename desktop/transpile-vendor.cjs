'use strict';
// Rebuild the independently replaceable LGPL module, without bundling it.
const fs = require('node:fs');
const path = require('node:path');
const ts = require('typescript');
const dir = path.join(__dirname, 'vendor/pi-browser-cdp');
const source = fs.readFileSync(path.join(dir, 'browser-cdp.ts'), 'utf8');
const result = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, removeComments: false },
  reportDiagnostics: true,
});
if (result.diagnostics?.length) throw new Error(ts.formatDiagnosticsWithColorAndContext(result.diagnostics, {
  getCanonicalFileName: f => f, getCurrentDirectory: () => process.cwd(), getNewLine: () => '\n',
}));
fs.writeFileSync(path.join(dir, 'browser-cdp.cjs'),
  '// PI-Desktop browser-cdp: LGPL-3.0; copyright PI-Desktop contributors. See LICENSE and NOTICE.\n' + result.outputText);
