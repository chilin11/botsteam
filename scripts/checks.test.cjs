// Runs scripts/checks.cjs inside the existing `node --test scripts/*.test.cjs` CI step.
const assert = require("node:assert/strict"), { test } = require("node:test");
const { run, webEntryIssues, iconIssues, phoneKeyIssues, streamingStyleIssues, cssColorLiterals, cssColorUses } = require("./checks.cjs");

test("mechanical project checks hold", () => {
  const { failures } = run();
  assert.deepEqual(failures, [], `\n${failures.join("\n")}\nFix the code, or run \`node scripts/checks.cjs --update\` for an intentional baseline change.`);
});

test("web entry checks reject missing, invalid, duplicate and late constructor providers", () => {
  const sources = { "editor.js": "window.BotsTeamFileEditor = class {};", "app.js": "new window.BotsTeamFileEditor();", "broken.js": "const = ;" };
  const inspect = names => webEntryIssues(names.map(name => `<script src="${name}"></script>`).join("\n"), name => {
    if (!(name in sources)) throw Error("missing file");
    return sources[name];
  });
  assert.deepEqual(inspect(["editor.js", "app.js"]), []);
  assert.match(inspect(["app.js", "editor.js"]).join("\n"), /BotsTeamFileEditor must be provided/);
  assert.match(inspect(["app.js"]).join("\n"), /BotsTeamFileEditor must be provided/);
  assert.match(inspect(["missing.js", "editor.js", "app.js"]).join("\n"), /missing file/);
  assert.match(inspect(["broken.js", "editor.js", "app.js"]).join("\n"), /broken.js/);
  assert.match(inspect(["editor.js", "editor.js", "app.js"]).join("\n"), /duplicate script/);
  assert.match(inspect(["../editor.js", "app.js"]).join("\n"), /invalid local script/);
});

test("icon check rejects names that would silently fall back to the Bot glyph", () => {
  const appearance = 'const icons = {\n    plus: ["M12 5v14"],\n    "chevron-left": ["m15 6-6 6 6 6"]\n  };\n  const aliases = { square: "stop", "arrow-up": "arrowUp" };';
  assert.deepEqual(iconIssues(appearance, { "index.html": '<span data-icon="plus"></span><span data-icon="chevron-left"></span>', "a.js": 'mountIcon(el, "square", 12); this.o.icon(button, live ? "plus" : "arrow-up", 13);' }), []);
  assert.match(iconIssues(appearance, { "index.html": '<span data-icon="copy"></span>' }).join("\n"), /index\.html:1: unknown icon "copy"/);
  assert.match(iconIssues(appearance, { "a.js": 'mountIcon(button, ok ? "plus" : "layers", 14);' }).join("\n"), /a\.js:1: unknown icon "layers"/);
  assert.match(iconIssues("", { "a.js": "" }).join("\n"), /icon table not found/);
});

test("phone check rejects a JSON key the backend no longer writes", () => {
  const java = 'String v = s(status, "app_version"); boolean ok = value.optBoolean("ready"); list.optJSONObject(i).optString("chat");';
  const go = 'map[string]any{"app_version": v}\ntype T struct { Ready bool `json:"ready,omitempty"` }';
  assert.deepEqual(phoneKeyIssues({ "A.java": java }, go), []);
  const renamed = phoneKeyIssues({ "A.java": java }, go.replace("app_version", "version"));
  assert.equal(renamed.length, 1); assert.match(renamed[0], /A\.java: reads JSON key "app_version"/);
  assert.match(phoneKeyIssues({ "A.java": "" }, go).join(), /no JSON reads found/);
});

const colors = (css, file = "web/a.css") => cssColorLiterals(file, css).map(item => item.color);

test("color check accepts theme variables and ignores text that is not a declaration value", () => {
  assert.deepEqual(colors(`
    /* color: red; #fff */
    #fff, #add .red > a[data-c="#000"]:not(.tan):hover { color: var(--text-red); background: transparent; border-color: currentColor; }
    .a\\{red\\:x { content: "red; } #fff \\" rgb(0 0 0)"; background: url(#fff) , URL( "data:image/svg+xml;utf8,<svg fill='red'>" ); }
    .b { background: color-mix(in lab, var(--accent-cyan) 20%, transparent); color: rgb(from var(--text-main) r g b / 50%); }
    @media (color) { .c { animation: tan 1s; font-family: Snow, sans-serif; grid-area: linen; -webkit-transition: --red 1s; } }
    @import url(red.css); @supports (color: red) { .d { width: calc(1px + (2px * 3)) } }`), []);
});

test("color check finds every bare color form, including var() fallbacks and color-mix() arguments", () => {
  assert.deepEqual(colors(".a{color:#FFF;fill:#abcd;stroke:#A1B2C3;outline-color:#a1b2c3ff;background:#a1b2c380}"), ["#ffffff", "#aabbccdd", "#a1b2c3", "#a1b2c3", "#a1b2c380"]);
  for (const name of ["rgb", "hsl", "hwb", "lab", "lch", "oklab", "oklch", "color"]) assert.deepEqual(colors(`.a { color: ${name}(1 2 calc(3 * 4) / 50%); }`), [`${name}(1 2 calc(3 * 4)/50%)`]);
  assert.deepEqual(colors(".a { color: RGBA( 0 , 0, 0, .5 ); background: hsla(1, 2%, 3%, .4) }"), ["rgb(0,0,0,.5)", "hsl(1,2%,3%,.4)"]);
  assert.deepEqual(colors(".a { border: 1px solid Tomato !important; --x: rebeccapurple; }"), ["tomato", "rebeccapurple"]);
  assert.deepEqual(colors(".a { color: var(--x, #fff); background: var(--y, var(--z, white)); }"), ["#ffffff", "white"]);
  assert.deepEqual(colors(".a { background: color-mix(in srgb, red 20%, var(--x)); color: color-mix(in oklab, var(--x), rgb(0 0 0 / 5%)); }"), ["red", "rgb(0 0 0/5%)"]);
  assert.deepEqual(colors(".a { color: rgb(from navy r g b); &:hover { color: teal } }"), ["navy", "teal"]);
  assert.deepEqual(colors(".a { content: \"x\"; color: red/* note */; box-shadow: 0 0 1px #000, 0 0 2px #000 }"), ["red", "#000000", "#000000"]);
});

test("color check exempts only custom properties in the theme file's root blocks", () => {
  const theme = css => colors(css, "web/style.css");
  assert.deepEqual(theme(`:root { --bg: #111; --shadow: 0 0 1px rgb(0 0 0 / 5%); }
    :root[data-theme='light'] { --bg: white }
    @media (prefers-color-scheme: light) { :root[data-theme="system"], /* or unset */ :root:not([data-theme="dark"]) { --bg: #eee; } }`), []);
  assert.deepEqual(colors(":root { --bg: #111111; }"), ["#111111"], "another file");
  assert.deepEqual(theme(":root { background: #111111; }"), ["#111111"], "a normal property");
  assert.deepEqual(theme(':root[data-theme="light"] .card { --bg: #111111; }'), ["#111111"], "a component below the root");
  assert.deepEqual(theme(":root, .card { --bg: #111111; }"), ["#111111"], "a mixed selector list");
  assert.deepEqual(theme("@media (max-width: 1px) { :root { --bg: #111111; } }"), ["#111111"], "another at-rule");
  assert.deepEqual(theme(":root { --ok: #222222; .card { --bg: #111111; } }"), ["#111111"], "a nested component");
});

test("color uses are counted per file and color with their positions", () => {
  assert.deepEqual(cssColorUses({ "web/a.css": "/* one\n two */ .a { color: #FFF;\n  background: #ffffff; }", "web/b.css": ".b { color: white; fill: #fff }" }),
    { "web/a.css #ffffff": ["2:21", "3:15"], "web/b.css white": ["1:13"], "web/b.css #ffffff": ["1:26"] });
});

test("streaming style check rejects selectors that restyle the whole transcript", () => {
  const issues = css => streamingStyleIssues({ "a.css": css });
  assert.deepEqual(issues('.a:has(.b) .c { width: calc(1px + 2px); }\n.chat-card .x + .y { content: "a + b"; }\n.list > :not(:first-child) { margin: 0; }'), []);
  assert.match(issues(".chat-scroll-container:has(.chat-card) .hero { display: none; }").join(), /a\.css:1: :has\(\) on a transcript/);
  assert.match(issues(".link > span + span::before { top: 0; }").join(), /a\.css:1: sibling combinator/);
});
