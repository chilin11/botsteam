// Runs scripts/checks.cjs inside the existing `node --test scripts/*.test.cjs` CI step.
const assert = require("node:assert/strict"), { test } = require("node:test");
const { run, webEntryIssues, iconIssues, phoneKeyIssues, streamingStyleIssues } = require("./checks.cjs");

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

test("streaming style check rejects selectors that restyle the whole transcript", () => {
  const issues = css => streamingStyleIssues({ "a.css": css });
  assert.deepEqual(issues('.a:has(.b) .c { width: calc(1px + 2px); }\n.chat-card .x + .y { content: "a + b"; }\n.list > :not(:first-child) { margin: 0; }'), []);
  assert.match(issues(".chat-scroll-container:has(.chat-card) .hero { display: none; }").join(), /a\.css:1: :has\(\) on a transcript/);
  assert.match(issues(".link > span + span::before { top: 0; }").join(), /a\.css:1: sibling combinator/);
});
