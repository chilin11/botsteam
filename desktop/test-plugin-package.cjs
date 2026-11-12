'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const { validatePluginInputs, createPackagerOptions } = require('./package.cjs');

test('bundled plugin resources are explicit', () => {
  const options = createPackagerOptions({ root: '/project', stage: '/stage', manifest: { version: '1', devDependencies: { electron: '1' } }, target: { platform: 'darwin', arch: 'arm64' } });
  assert.ok(options.extraResource.includes('/project/build/plugins'));
});
test('bundled plugin packaging rejects missing, symlink and non-native files', async t => {
  const root = await fs.mkdtemp(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'plugin-package-test-'));
  t.after(() => fs.rm(root, { recursive: true, force: true }));
  await assert.rejects(validatePluginInputs(root, { platform: 'darwin' }));
  for (const id of ['example-text', 'example-json']) {
    const dir = path.join(root, 'build/plugins', id);
    await fs.mkdir(dir, { recursive: true });
    await fs.writeFile(path.join(dir, 'plugin.json'), JSON.stringify({ protocol: 1, id, command: 'sample-plugin' }));
    await fs.writeFile(path.join(dir, 'sample-plugin'), Buffer.from('cffaedfe00000000', 'hex'), { mode: 0o755 });
  }
  const indexPath = path.join(root, 'build/plugins/bundled.json');
  const index = { version: 1, packages: ['example-text', 'example-json'].map(id => ({ id, command: 'sample-plugin', kind: 'example' })) };
  await fs.writeFile(indexPath, JSON.stringify(index));
  await validatePluginInputs(root, { platform: 'darwin' });
  await fs.writeFile(indexPath, JSON.stringify({ ...index, packages: [...index.packages, index.packages[0]] }));
  await assert.rejects(validatePluginInputs(root, { platform: 'darwin' }), /index entry/);
  await fs.writeFile(indexPath, JSON.stringify({ ...index, packages: [{ id: '../escape', command: 'run', kind: 'official' }] }));
  await assert.rejects(validatePluginInputs(root, { platform: 'darwin' }), /index entry/);
  await fs.writeFile(indexPath, JSON.stringify({ ...index, packages: [...index.packages, { id: 'new-tool', command: 'plugin-new-tool', kind: 'official' }] }));
  await assert.rejects(validatePluginInputs(root, { platform: 'darwin' }), /ENOENT/);
  await fs.writeFile(indexPath, JSON.stringify(index));
  await validatePluginInputs(root, { platform: 'darwin' });
  const executable = path.join(root, 'build/plugins/example-text/sample-plugin');
  await fs.writeFile(executable, 'not a native executable');
  await assert.rejects(validatePluginInputs(root, { platform: 'darwin' }), /Mach-O/);
  if (process.platform !== 'win32') {
    await fs.unlink(executable);
    await fs.symlink('../example-json/sample-plugin', executable);
    await assert.rejects(validatePluginInputs(root, { platform: 'darwin' }), /regular/);
  }
});
