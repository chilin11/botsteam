const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function fixture(platform, failWake = false) {
  const context = { exports: {}, process: { platform } };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../desktop/vendor/pi-browser-cdp/browser-cdp.cjs'), 'utf8'), context);
  const cdp = new context.exports.BrowserCdp();
  const calls = []; let resolveCapture;
  const wc = { id: 7, isDestroyed: () => false, debugger: { isAttached: () => true,
    sendCommand(method, params) {
      calls.push({ method, params });
      if (method === 'Page.getLayoutMetrics') return Promise.resolve({ cssContentSize: { width: 1280, height: 4000 } });
      if (platform !== 'win32') return Promise.resolve({ data: 'bounded-cdp-image' });
      return new Promise(resolve => { resolveCapture = resolve; });
    } },
    capturePage(rect, opts) {
      calls.push({ method: 'capturePage', rect, opts });
      resolveCapture({ data: 'bounded-cdp-image' });
      return failWake ? Promise.reject(new Error('native capture failed')) : Promise.resolve('native-viewport-image');
    },
  };
  cdp.attachedId = wc.id;
  return { cdp, wc, calls };
}

for (const fullPage of [false, true]) {
  test(`Windows hidden screenshot wakes compositor and retains CDP image (fullPage=${fullPage})`, async () => {
    const { cdp, wc, calls } = fixture('win32');
    const result = await cdp.screenshot(wc, { fullPage });
    assert.equal(result.data, 'bounded-cdp-image');
    const capture = calls.find(call => call.method === 'Page.captureScreenshot');
    assert.equal(capture.params.format, 'jpeg');
    assert.equal(capture.params.quality, 70);
    assert.equal(!!capture.params.clip, fullPage);
    if (fullPage) assert(capture.params.clip.height * capture.params.clip.scale <= 2048);
    assert.equal(calls.at(-1).method, 'capturePage');
    assert.equal(calls.at(-1).opts.stayAwake, true);
  });
}

test('native capture errors remain a failed screenshot, not a retry or fallback', async () => {
  const { cdp, wc } = fixture('win32', true);
  await assert.rejects(cdp.screenshot(wc), /native capture failed/);
});

test('non-Windows screenshot retains its original CDP-only path', async () => {
  const { cdp, wc, calls } = fixture('darwin');
  assert.equal((await cdp.screenshot(wc)).data, 'bounded-cdp-image');
  assert.equal(calls.some(call => call.method === 'capturePage'), false);
});
