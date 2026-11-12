#!/usr/bin/env node
// Mechanical project checks with ratchet baselines (idea from OpenDCAI/gugu
// scripts/checks): conventions that used to live only in memory notes become
// failures. Ratcheted numbers may only go down; `--update` rewrites the
// baseline so any increase is visible in review. Zero dependencies, ~100 ms.
"use strict";
const fs = require("node:fs"), path = require("node:path"), { stripTypeScriptTypes } = require("node:module");
const emitWarning = process.emitWarning;
process.emitWarning = (warning, ...rest) => { if (!String(warning).includes("stripTypeScriptTypes")) emitWarning.call(process, warning, ...rest); };

const ROOT = path.resolve(__dirname, "..");
const BASELINE = path.join(__dirname, "checks-baseline.json");
const read = file => fs.readFileSync(path.join(ROOT, file), "utf8");
const exists = file => fs.existsSync(path.join(ROOT, file));
const lines = text => text.split("\n").length - (text.endsWith("\n") ? 1 : 0);
function walk(dir, keep, out = []) {
  for (const entry of fs.readdirSync(path.join(ROOT, dir), { withFileTypes: true })) {
    const rel = path.posix.join(dir, entry.name);
    if (entry.isDirectory()) { if (!["vendor", "node_modules", "build", "builtin_skills"].includes(entry.name)) walk(rel, keep, out); }
    else if (keep(rel)) out.push(rel);
  }
  return out;
}
const goSources = () => walk("internal", f => f.endsWith(".go") && !f.endsWith("_test.go")).concat(["main.go"], walk("cmd", f => f.endsWith(".go") && !f.endsWith("_test.go")));
const webSources = () => walk("web", f => f.endsWith(".js"));

// Claude Code truncates a tool's top-level description at 2048 characters and
// MCP descriptions are sliced to the same value in control.ts. A silently cut
// description is worse than a failing check.
const TOOL_DESCRIPTION_LIMIT = 2048;
// Every Run pays the fixed tool catalog before the first cached token; the
// ratchet keeps it from creeping up one sentence at a time.
function toolCatalog(file) {
  const source = read(file);
  const start = source.indexOf("const object ="), end = source.indexOf("\n};", source.indexOf("const tools"));
  if (start < 0 || end < 0) throw new Error(`${file}: tool catalog not found`);
  const tools = new Function(`${stripTypeScriptTypes(source.slice(start, end + 3))}; return tools;`)();
  const chars = Object.entries(tools).reduce((sum, [name, t]) => sum + JSON.stringify({ name, description: t.description, parameters: t.parameters }).length, 0);
  return { tools, chars };
}
function descriptionLiterals(source) {
  return [...source.matchAll(/description:\s*"((?:\\.|[^"\\])*)"/g)].map(m => JSON.parse(`"${m[1]}"`));
}

// Validate the ordered classic-script composition root without executing UI code.
// Constructor providers must be loaded before app.js, including lazy features.
function webEntryIssues(html, readSource) {
  const { Script } = require("node:vm");
  const names = [...html.matchAll(/<script\b[^>]*\bsrc=["']([^"']+)["']/g)].map(match => match[1]);
  const issues = [], loaded = [];
  for (const name of names) {
    if (!/^[\w./-]+\.js$/.test(name) || name.split("/").includes("..") || name.startsWith("/")) { issues.push(`invalid local script: ${name}`); continue; }
    if (loaded.some(script => script.name === name)) issues.push(`duplicate script: ${name}`);
    try {
      const source = readSource(name);
      new Script(source, { filename: name });
      loaded.push({ name, source });
    } catch (error) { issues.push(`${name}: ${error.message}`); }
  }
  const entry = loaded.findIndex(script => script.name === "app.js");
  if (entry < 0) return [...issues, "app.js entry script is missing or invalid"];
  const constructors = new Set([...loaded[entry].source.matchAll(/\bnew window\.(BotsTeam\w+)/g)].map(match => match[1]));
  for (const name of constructors) {
    if (!loaded.slice(0, entry).some(script => new RegExp(`window\\.${name}\\s*=`).test(script.source))) issues.push(`${name} must be provided by a script before app.js`);
  }
  return issues;
}

// An unknown icon name silently renders the Bot glyph (copy buttons once shipped as robots).
// Checks static data-icon attributes and literal names passed to mountIcon()/icon().
function iconIssues(appearance, sources) {
  const block = name => { const start = appearance.indexOf(`const ${name} = {`); return start < 0 ? "" : appearance.slice(start, appearance.indexOf("};", start)); };
  const known = new Set([...block("icons").matchAll(/^\s*(?:"([\w-]+)"|([\w$]+)):\s*\[/gm)].map(match => match[1] || match[2]));
  for (const match of block("aliases").matchAll(/(?:"([\w-]+)"|([\w$]+)):\s*"/g)) known.add(match[1] || match[2]);
  if (!known.size) return ["web/appearance.js: icon table not found"];
  const issues = [];
  for (const [file, text] of Object.entries(sources)) text.split("\n").forEach((line, index) => {
    const names = file.endsWith(".html") ? [...line.matchAll(/data-icon="([\w-]+)"/g)].map(match => match[1])
      : [...line.matchAll(/\b(?:mountIcon|icon)\(\s*[^,()]+,\s*([^,()]+)/g)].flatMap(match => [...match[1].matchAll(/"([\w-]+)"/g)].map(name => name[1]));
    for (const name of names) if (!known.has(name)) issues.push(`${file}:${index + 1}: unknown icon "${name}"; add it to web/appearance.js`);
  });
  return issues;
}

const rules = {
  "tool-description-limit"() {
    const issues = [];
    for (const file of ["resources/extensions/control.ts", "internal/remotessh/control.ts"]) {
      for (const text of descriptionLiterals(read(file))) if (text.length > TOOL_DESCRIPTION_LIMIT) issues.push(`${file}: ${text.length}-char description "${text.slice(0, 60)}…" exceeds ${TOOL_DESCRIPTION_LIMIT}; move usage detail into field descriptions`);
      const { tools } = toolCatalog(file);
      for (const [name, t] of Object.entries(tools)) if (t.description.length > TOOL_DESCRIPTION_LIMIT) issues.push(`${file}: tool ${name} description is ${t.description.length} chars`);
    }
    return { issues };
  },
  "tool-catalog-chars": { ratchet: true, measure() {
    return Object.fromEntries(["resources/extensions/control.ts", "internal/remotessh/control.ts"].map(f => [f, toolCatalog(f).chars]));
  } },
  "web-entry-scripts"() {
    return { issues: webEntryIssues(read("web/index.html"), name => read(`web/${name}`)) };
  },
  "web-icons-defined"() {
    const files = [...walk("web", f => f.endsWith(".html")), ...webSources().filter(f => f !== "web/appearance.js")];
    return { issues: iconIssues(read("web/appearance.js"), Object.fromEntries(files.map(file => [file, read(file)]))) };
  },
  "no-html-sinks"() {
    // Untrusted model/memory text is rendered with createElement/textContent only.
    const issues = [];
    for (const file of webSources()) read(file).split("\n").forEach((line, i) => {
      if (/\.(innerHTML|outerHTML)\s*[+]?=|insertAdjacentHTML\s*\(|document\.write\s*\(/.test(line)) issues.push(`${file}:${i + 1}: HTML sink; build DOM with createElement/textContent`);
    });
    return { issues };
  },
  "desktop-package-whitelist"() {
    // desktop/package.cjs copies only whitelisted files; a module required at
    // runtime but missing from the list ships a broken App.
    const pack = read("desktop/package.cjs"), m = pack.match(/for \(const name of \[([^\]]+)\]\)/);
    if (!m) return { issues: ["desktop/package.cjs: whitelist array not found"] };
    const listed = new Set([...m[1].matchAll(/'([^']+)'/g)].map(x => x[1]));
    const issues = [], seen = new Set(), queue = ["main.cjs"];
    while (queue.length) {
      const name = queue.shift();
      if (seen.has(name)) continue;
      seen.add(name);
      if (!listed.has(name.split("/")[0])) issues.push(`desktop/${name} is required at runtime but missing from desktop/package.cjs`);
      if (!name.endsWith(".cjs") || name.includes("/") || !exists(`desktop/${name}`)) continue;
      for (const r of read(`desktop/${name}`).matchAll(/require\(['"]\.\/([^'"]+)['"]\)/g)) queue.push(r[1]);
    }
    for (const name of listed) if (!exists(`desktop/${name}`)) issues.push(`desktop/package.cjs lists missing desktop/${name}`);
    return { issues };
  },
  "control-ts-parity"() {
    // Local and SSH extensions share barrier/observer code verbatim. Functions
    // in ALLOWED_DIFFERENCES may intentionally differ (none at present).
    const ALLOWED_DIFFERENCES = new Set([]);
    const fns = source => Object.fromEntries([...source.matchAll(/^(?:async )?function (\w+)\([^]*?^\}/gm)].map(x => [x[1], x[0]]));
    const local = fns(read("resources/extensions/control.ts")), remote = fns(read("internal/remotessh/control.ts"));
    const issues = [];
    for (const name of Object.keys(local)) if (remote[name] && local[name] !== remote[name] && !ALLOWED_DIFFERENCES.has(name)) issues.push(`function ${name} differs between resources/extensions/control.ts and internal/remotessh/control.ts`);
    return { issues };
  },
  "shell-effect-marker"() {
    // Detection must use the shared tail marker; "Shell commands ran" misses
    // failed/attempted Shell notes.
    const issues = [];
    for (const file of [...goSources(), ...webSources()]) read(file).split("\n").forEach((line, i) => {
      if (/(includes|Contains|indexOf|match|test)\s*\([^)]*Shell commands ran/.test(line)) issues.push(`${file}:${i + 1}: detect Shell effects with "any file effects from shell are not tracked"`);
    });
    return { issues };
  },
  "large-files": { ratchet: true, measure() {
    // Files above 800 lines may not grow; split new features into modules.
    const out = {};
    for (const file of [...goSources(), ...webSources(), ...walk("desktop", f => f.endsWith(".cjs")), "resources/extensions/control.ts", "internal/remotessh/control.ts"]) {
      const n = lines(read(file));
      if (n > 800) out[file] = n;
    }
    return out;
  } },
  "exec-command-context": { ratchet: true, measure() {
    // Long-lived children belong to process.Supervisor; CommandContext would
    // kill only the leader and reap it behind the supervisor's back.
    const out = {};
    for (const file of goSources()) {
      const n = (read(file).match(/exec\.CommandContext\(/g) || []).length;
      if (n) out[file] = n;
    }
    return out;
  } },
};

function run({ update = false } = {}) {
  const baseline = fs.existsSync(BASELINE) ? JSON.parse(fs.readFileSync(BASELINE, "utf8")) : {};
  const next = {}, failures = [], improvements = [];
  for (const [name, rule] of Object.entries(rules)) {
    if (typeof rule === "function") { for (const issue of rule().issues) failures.push(`[${name}] ${issue}`); continue; }
    const current = rule.measure(), base = baseline[name] || {};
    next[name] = current;
    for (const [key, value] of Object.entries(current)) {
      if (!(key in base)) { if (!update) failures.push(`[${name}] ${key}: ${value} is new; split it or run \`node scripts/checks.cjs --update\` and justify the baseline change`); }
      else if (value > base[key]) { if (!update) failures.push(`[${name}] ${key}: ${value} > baseline ${base[key]}`); }
      else if (value < base[key]) improvements.push(`[${name}] ${key}: ${base[key]} → ${value}`);
    }
    for (const key of Object.keys(base)) if (!(key in current)) improvements.push(`[${name}] ${key}: gone`);
  }
  if (update) fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + "\n");
  return { failures, improvements };
}

module.exports = { run, rules, TOOL_DESCRIPTION_LIMIT, webEntryIssues, iconIssues };
if (require.main === module) {
  const update = process.argv.includes("--update");
  const { failures, improvements } = run({ update });
  for (const line of improvements) console.log(`improved ${line}${update ? "" : " (run --update to lock it in)"}`);
  for (const line of failures) console.error(line);
  if (failures.length) process.exit(1);
  console.log(update ? "checks baseline updated" : "checks passed");
}
