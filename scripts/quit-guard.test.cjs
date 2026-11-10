'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { gracefulQuit } = require('../desktop/lifecycle.cjs');

test('quit confirmation precedes teardown, is single-flight, and cancellation leaves backend and UI intact', async () => {
  let allow, prompts = 0, prepared = 0, backendReads = 0, quits = 0;
  const shutdown = gracefulQuit({ app: { quit() { quits++; }, exit() { throw Error('unexpected exit'); } },
    canQuit: () => { prompts++; return new Promise(resolve => { allow = resolve; }); },
    prepare() { prepared++; }, getBackend() { backendReads++; return null; } });
  const event = () => ({ preventDefault() {} });
  shutdown.beforeQuit(event()); shutdown.beforeQuit(event());
  assert.equal(prompts, 1); assert.equal(prepared, 0); assert.equal(backendReads, 0);
  allow(false); assert.equal((await shutdown.pending).status, 'cancelled');
  assert.equal(shutdown.started, false); assert.equal(shutdown.ready, false); assert.equal(prepared, 0); assert.equal(quits, 0);
  shutdown.beforeQuit(event()); assert.equal(prompts, 2); allow(true); await shutdown.pending;
  assert.equal(prepared, 1); assert.equal(backendReads, 1); assert.equal(quits, 1); assert.equal(shutdown.ready, true);
  shutdown.beforeQuit({ preventDefault() { throw Error('ready quit must proceed'); } });
});

test('an unreadable quit decision fails closed and can be retried', async () => {
  let prepared = 0;
  const shutdown = gracefulQuit({ app: {}, canQuit: async () => { throw Error('renderer unavailable'); },
    prepare() { prepared++; }, getBackend() { throw Error('must not stop backend'); } });
  shutdown.beforeQuit({ preventDefault() {} });
  assert.equal((await shutdown.pending).status, 'cancelled'); assert.equal(prepared, 0); assert.equal(shutdown.started, false);
});
