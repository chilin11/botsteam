// Runs scripts/checks.cjs inside the existing `node --test scripts/*.test.cjs` CI step.
const assert = require("node:assert/strict"), { test } = require("node:test");
const { run } = require("./checks.cjs");

test("mechanical project checks and ratchet baselines hold", () => {
  const { failures } = run();
  assert.deepEqual(failures, [], `\n${failures.join("\n")}\nFix the code, or run \`node scripts/checks.cjs --update\` for an intentional baseline change.`);
});
