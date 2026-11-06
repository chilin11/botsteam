// Runs scripts/checks.cjs inside the existing `node --test scripts/*.test.cjs` CI step.
const assert = require("node:assert/strict"), { test } = require("node:test");
const { run, webEntryIssues } = require("./checks.cjs");

test("mechanical project checks and ratchet baselines hold", () => {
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
