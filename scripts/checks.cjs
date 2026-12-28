#!/usr/bin/env node
// Mechanical project checks (idea from OpenDCAI/gugu scripts/checks):
// conventions that used to live only in memory notes become failures. File
// size and tool-catalog size are deliberately not limited, except that the
// two oversized entry files may not grow further. Ratchets (those line counts,
// exec.CommandContext uses and bare CSS colors) may only go down; `--update` rewrites the baseline
// so any increase is visible in review. Zero dependencies, ~300 ms.
"use strict";
const fs = require("node:fs"), path = require("node:path"), { stripTypeScriptTypes } = require("node:module");
const emitWarning = process.emitWarning;
process.emitWarning = (warning, ...rest) => { if (!String(warning).includes("stripTypeScriptTypes")) emitWarning.call(process, warning, ...rest); };

const ROOT = path.resolve(__dirname, "..");
const BASELINE = path.join(__dirname, "checks-baseline.json");
const read = file => fs.readFileSync(path.join(ROOT, file), "utf8");
const exists = file => fs.existsSync(path.join(ROOT, file));
function walk(dir, keep, out = []) {
  for (const entry of fs.readdirSync(path.join(ROOT, dir), { withFileTypes: true })) {
    const rel = path.posix.join(dir, entry.name);
    if (entry.isDirectory()) { if (!["vendor", "node_modules", "build", "builtin_skills"].includes(entry.name)) walk(rel, keep, out); }
    else if (keep(rel)) out.push(rel);
  }
  return out;
}
const goSource = f => f.endsWith(".go") && !f.endsWith("_test.go");
const goSources = () => walk("internal", goSource).concat(fs.readdirSync(ROOT).filter(goSource), walk("cmd", goSource));
const webSources = () => walk("web", f => f.endsWith(".js"));

// Claude Code truncates a tool's top-level description at 2048 characters and
// MCP descriptions are sliced to the same value in control.ts. A silently cut
// description is worse than a failing check.
const TOOL_DESCRIPTION_LIMIT = 2048;
function toolCatalog(file) {
  const source = read(file);
  const start = source.indexOf("const object ="), end = source.indexOf("\n};", source.indexOf("const tools"));
  if (start < 0 || end < 0) throw new Error(`${file}: tool catalog not found`);
  return { tools: new Function(`${stripTypeScriptTypes(source.slice(start, end + 3))}; return tools;`)() };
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

// Shrink-only (see the "oversized-files" ratchet).
const OVERSIZED_FILES = ["web/app.js", "android/app/src/main/java/com/chi/botsteam/android/MainActivity.java"];

// Every JSON key the Android client reads must be written by the Go backend (or be the
// phone's own local record). Java reads keys as string literals, so a renamed Go field
// compiles on both sides and only shows up as an empty value on the phone. Typed fields
// and routes are pinned more strictly by internal/api/testdata/phone_contract.json.
const PHONE_LOCAL_KEYS = new Set(["chat", "connected", "conversation", "deleted", "drafts", "employee", "explicit_targets", "live", "profiles", "saved", "send_receipts", "target_anchors", "team"]);
function phoneKeyIssues(javaSources, goSource) {
  const args = String.raw`\((?:[^()"]|\([^()]*\))*`;
  const reads = new RegExp(String.raw`\b(?:s${args},\s*|(?:opt|get)(?:String|Int|Long|Boolean|Double|JSONArray|JSONObject)?${args}|(?:has|isNull|string)${args})"([a-zA-Z_]\w*)"`, "g");
  const written = new Set([...goSource.matchAll(/json:"([\w-]+)|"([a-zA-Z_]\w*)":|\["(\w+)"\]\s*=/g)].map(match => match[1] || match[2] || match[3]));
  const issues = [], used = new Set();
  for (const [file, text] of Object.entries(javaSources)) for (const [, key] of text.matchAll(reads)) {
    used.add(key);
    if (!written.has(key) && !PHONE_LOCAL_KEYS.has(key)) issues.push(`${file}: reads JSON key "${key}" that no Go source writes; keep the released name or add it to PHONE_LOCAL_KEYS if it is the phone's own record`);
  }
  if (!used.size) issues.push("no JSON reads found in the Android sources");
  return [...new Set(issues)];
}

// A streaming reply changes the transcript up to 60 times a second. Two selector
// shapes make the browser restyle all of it each time: :has() on an element that
// contains the transcript, and a sibling combinator after a bare tag (Chromium
// then rechecks the right-hand side below every insertion).
function streamingStyleIssues(sheets) {
  const issues = [];
  for (const [file, text] of Object.entries(sheets)) text.replace(/\/\*[\s\S]*?\*\//g, comment => comment.replace(/[^\n]/g, "")).split("\n").forEach((line, i) => {
    const css = line.replace(/"[^"]*"/g, "");
    if (/(?:\.chat-column|\.chat-body|\.chat-scroll-container|#chat-timeline)(?:\[[^\]]*\])*:has\(/.test(css)) issues.push(`${file}:${i + 1}: :has() on a transcript container; use a sibling selector or set a class`);
    if (/(?:^|[\s>+~,(}])[a-z][a-z0-9]*\s*[+~]\s*[.#:\[a-z]/.test(css.replace(/\{[^}]*\}?/g, "{}"))) issues.push(`${file}:${i + 1}: sibling combinator after a bare tag; give the left side a class or use :not(:first-child)`);
  });
  return issues;
}

// Components take colors from the theme variables, otherwise one theme silently keeps
// the other's color. Only the token blocks of the theme file may spell colors out.
const THEME_TOKEN_FILES = new Set(["web/style.css"]);
const THEME_ROOTS = new Set([":root", ':root[data-theme="light"]', ':root[data-theme="dark"]', ':root[data-theme="system"]', ':root:not([data-theme="dark"])']);
const CSS_COLOR_NAMES = `aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet brown burlywood
  cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan darkblue darkcyan darkgoldenrod darkgray darkgreen darkgrey
  darkkhaki darkmagenta darkolivegreen darkorange darkorchid darkred darksalmon darkseagreen darkslateblue darkslategray darkslategrey
  darkturquoise darkviolet deeppink deepskyblue dimgray dimgrey dodgerblue firebrick floralwhite forestgreen fuchsia gainsboro ghostwhite
  gold goldenrod gray green greenyellow grey honeydew hotpink indianred indigo ivory khaki lavender lavenderblush lawngreen lemonchiffon
  lightblue lightcoral lightcyan lightgoldenrodyellow lightgray lightgreen lightgrey lightpink lightsalmon lightseagreen lightskyblue
  lightslategray lightslategrey lightsteelblue lightyellow lime limegreen linen magenta maroon mediumaquamarine mediumblue mediumorchid
  mediumpurple mediumseagreen mediumslateblue mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream mistyrose moccasin
  navajowhite navy oldlace olive olivedrab orange orangered orchid palegoldenrod palegreen paleturquoise palevioletred papayawhip peachpuff
  peru pink plum powderblue purple rebeccapurple red rosybrown royalblue saddlebrown salmon sandybrown seagreen seashell sienna silver
  skyblue slateblue slategray slategrey snow springgreen steelblue tan teal thistle tomato turquoise violet wheat white whitesmoke yellow
  yellowgreen`.split(/\s+/);
const CSS_COLOR = new RegExp(String.raw`(?<![\w-])(?:#(?:[\da-f]{8}|[\da-f]{6}|[\da-f]{3,4})(?![\w-])|(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(|(?:${CSS_COLOR_NAMES.join("|")})(?![\w(-]))`, "gi");
// These values hold author-chosen names (keyframes, fonts, grid areas), where "tan" is not a color.
const CSS_NAME_PROPERTIES = /^(?:-webkit-)?(?:animation|container|counter|font|grid|transition|view-transition|will-change)(?:-|$)/i;
function normalizeColor(value) {
  let color = value.toLowerCase().replace(/\s+/g, " ").replace(/ ?([(),/]) ?/g, "$1").replace(/^(rgb|hsl)a\(/, "$1(");
  if (/^#.{3,4}$/.test(color)) color = color.replace(/[\da-f]/g, "$&$&");
  return color.replace(/^(#.{6})ff$/, "$1");
}
function cssColorLiterals(file, source) {
  // Blank out comments, strings, urls and escapes but keep every offset and newline.
  const text = source.replace(/\/\*[\s\S]*?(?:\*\/|$)|(?<![\w-])url\(\s*(?:"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|(?:\\[\s\S]|[^)\\"'])*)\s*\)|"(?:\\[\s\S]|[^"\\\n])*"?|'(?:\\[\s\S]|[^'\\\n])*'?|\\[\s\S]/gi,
    match => match.replace(/[^\n]/g, match[0] === "\\" ? "_" : " "));
  const found = [], blocks = [];
  const themeTokens = () => THEME_TOKEN_FILES.has(file) && blocks.length > 0 && blocks.every((block, i) => i < blocks.length - 1
    ? /^@media \(prefers-color-scheme: ?(?:light|dark)\)$/.test(block) : block.split(",").every(selector => THEME_ROOTS.has(selector.trim())));
  const declaration = (start, end) => {
    const colon = text.indexOf(":", start), property = text.slice(start, colon).trim();
    if (colon < 0 || colon >= end || property.startsWith("@") || (property.startsWith("--") && themeTokens())) return;
    const value = text.slice(colon + 1, end), named = !CSS_NAME_PROPERTIES.test(property);
    CSS_COLOR.lastIndex = 0;
    for (let match; (match = CSS_COLOR.exec(value));) {
      let color = match[0];
      if (color.endsWith("(")) {
        // Relative colors derive from their origin, which is scanned like any other argument.
        if (/^\s*from\s/i.test(value.slice(CSS_COLOR.lastIndex))) continue;
        let depth = 1, at = CSS_COLOR.lastIndex;
        for (; at < value.length && depth; at++) depth += value[at] === "(" ? 1 : value[at] === ")" ? -1 : 0;
        color = value.slice(match.index, CSS_COLOR.lastIndex = at);
      } else if (color[0] !== "#" && !named) continue;
      const before = text.slice(0, colon + 1 + match.index).split("\n");
      found.push({ color: normalizeColor(color), line: before.length, column: before.at(-1).length + 1 });
    }
  };
  let start = 0, depth = 0;
  for (let i = 0; i < text.length; i++) {
    const char = text[i];
    if (char === "(" || char === "[") depth++;
    else if (char === ")" || char === "]") depth = Math.max(0, depth - 1);
    else if (!depth && char === "{") {
      blocks.push(source.slice(start, i).replace(/\/\*[\s\S]*?\*\//g, " ").replace(/'/g, '"').replace(/\s+/g, " ").trim());
      start = i + 1;
    } else if (!depth && (char === ";" || char === "}")) {
      declaration(start, i);
      if (char === "}") blocks.pop();
      start = i + 1;
    }
  }
  declaration(start, text.length);
  return found;
}
// { "file color": ["line:column", …] }: a per-project total would let a new color hide behind a removed one.
function cssColorUses(sheets) {
  const uses = {};
  for (const [file, source] of Object.entries(sheets)) for (const { color, line, column } of cssColorLiterals(file, source)) (uses[`${file} ${color}`] ||= []).push(`${line}:${column}`);
  return uses;
}
const webStyles = () => Object.fromEntries(walk("web", f => f.endsWith(".css")).sort().map(file => [file, read(file)]));

const rules = {
  "streaming-style-cost"() {
    return { issues: streamingStyleIssues(webStyles()) };
  },
  "tool-description-limit"() {
    const issues = [];
    for (const file of ["resources/extensions/control.ts"]) {
      for (const text of descriptionLiterals(read(file))) if (text.length > TOOL_DESCRIPTION_LIMIT) issues.push(`${file}: ${text.length}-char description "${text.slice(0, 60)}…" exceeds ${TOOL_DESCRIPTION_LIMIT}; move usage detail into field descriptions`);
      const { tools } = toolCatalog(file);
      for (const [name, t] of Object.entries(tools)) if (t.description.length > TOOL_DESCRIPTION_LIMIT) issues.push(`${file}: tool ${name} description is ${t.description.length} chars`);
    }
    return { issues };
  },
  "control-extension-generated"() {
    return { issues: require("./build-control-extension.cjs").stale() ? ["resources/extensions/control.cjs is out of date; run node scripts/build-control-extension.cjs"] : [] };
  },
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
  "shell-effect-marker"() {
    // Detection must use the shared tail marker; "Shell commands ran" misses
    // failed/attempted Shell notes.
    const issues = [];
    for (const file of [...goSources(), ...webSources()]) read(file).split("\n").forEach((line, i) => {
      if (/(includes|Contains|indexOf|match|test)\s*\([^)]*Shell commands ran/.test(line)) issues.push(`${file}:${i + 1}: detect Shell effects with "any file effects from shell are not tracked"`);
    });
    return { issues };
  },
  "phone-json-keys"() {
    const java = walk("android/app/src/main/java", f => f.endsWith(".java"));
    return { issues: phoneKeyIssues(Object.fromEntries(java.map(file => [file, read(file)])), goSources().map(read).join("\n")) };
  },
  "oversized-files": { ratchet: true, measure() {
    // New features go into their own module; these two only wire them together.
    return Object.fromEntries(OVERSIZED_FILES.map(file => [file, read(file).split("\n").length - 1]));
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
  "css-color-literals": { ratchet: true, advice: "use a theme variable", measure() {
    return Object.fromEntries(Object.entries(cssColorUses(webStyles())).map(([key, at]) => [key, at.length]));
  }, locate(key) {
    const [first, ...rest] = cssColorUses(webStyles())[key];
    return ` (${key.split(" ")[0]}:${first}${rest.length ? `, also ${rest.join(", ")}` : ""})`;
  } },
};

function run({ update = false } = {}) {
  const baseline = fs.existsSync(BASELINE) ? JSON.parse(fs.readFileSync(BASELINE, "utf8")) : {};
  const next = {}, failures = [], improvements = [];
  for (const [name, rule] of Object.entries(rules)) {
    if (typeof rule === "function") { for (const issue of rule().issues) failures.push(`[${name}] ${issue}`); continue; }
    const current = rule.measure(), base = baseline[name] || {}, where = key => rule.locate ? rule.locate(key) : "";
    next[name] = current;
    for (const [key, value] of Object.entries(current)) {
      if (!(key in base)) { if (!update) failures.push(`[${name}] ${key}: ${value} is new${where(key)}; ${rule.advice || "split it"} or run \`node scripts/checks.cjs --update\` and justify the baseline change`); }
      else if (value > base[key]) { if (!update) failures.push(`[${name}] ${key}: ${value} > baseline ${base[key]}${where(key)}`); }
      else if (value < base[key]) improvements.push(`[${name}] ${key}: ${base[key]} → ${value}`);
    }
    for (const key of Object.keys(base)) if (!(key in current)) improvements.push(`[${name}] ${key}: gone`);
  }
  if (update) fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + "\n");
  return { failures, improvements };
}

module.exports = { run, rules, TOOL_DESCRIPTION_LIMIT, webEntryIssues, iconIssues, phoneKeyIssues, streamingStyleIssues, cssColorLiterals, cssColorUses };
if (require.main === module) {
  const update = process.argv.includes("--update");
  const { failures, improvements } = run({ update });
  for (const line of improvements) console.log(`improved ${line}${update ? "" : " (run --update to lock it in)"}`);
  for (const line of failures) console.error(line);
  if (failures.length) process.exit(1);
  console.log(update ? "checks baseline updated" : "checks passed");
}
