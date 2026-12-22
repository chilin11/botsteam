'use strict';
// The page scripts are plain globals without a bundler, so a leftover name after moving
// code only throws once that line runs in a browser. Resolve every identifier statically.
const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict'), { test } = require('node:test');
const root = path.join(__dirname, '../web');
let ts = null; try { ts = require('typescript'); } catch { /* devDependency not installed */ }

function undefinedNames(sources) {
  const options = { allowJs: true, checkJs: true, noEmit: true, noLib: false, target: ts.ScriptTarget.ESNext, lib: ['lib.esnext.d.ts', 'lib.dom.d.ts', 'lib.dom.iterable.d.ts'], types: [] };
  const host = ts.createCompilerHost(options), read = host.getSourceFile.bind(host);
  host.getSourceFile = (name, ...rest) => name in sources ? ts.createSourceFile(name, sources[name], options.target, true, ts.ScriptKind.JS) : read(name, ...rest);
  host.fileExists = name => name in sources || ts.sys.fileExists(name); host.readFile = name => sources[name] ?? ts.sys.readFile(name);
  const program = ts.createProgram(Object.keys(sources), options, host), issues = [];
  for (const name of Object.keys(sources)) for (const d of program.getSemanticDiagnostics(program.getSourceFile(name))) {
    // 2304/2552 "Cannot find name", 18004 "No value exists in scope for the shorthand property".
    if (![2304, 2552, 18004].includes(d.code)) continue;
    issues.push(`${name}:${d.file.getLineAndCharacterOfPosition(d.start).line + 1}: ${ts.flattenDiagnosticMessageText(d.messageText, ' ')}`);
  }
  return issues;
}

test('page scripts reference no undefined names', { skip: !ts && 'typescript is not installed (npm ci)' }, () => {
  assert.match(undefinedNames({ 'a.js': '(function () { "use strict"; let kept = 1; console.log(kept, removedName); })();' }).join(), /a\.js:1: .*removedName/);
  const files = fs.readdirSync(root).filter(name => name.endsWith('.js'));
  assert.deepEqual(undefinedNames(Object.fromEntries(files.map(name => [name, fs.readFileSync(path.join(root, name), 'utf8')]))), []);
});
