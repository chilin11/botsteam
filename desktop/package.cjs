'use strict';
// Stage an explicit allowlist, never the repository or developer node_modules.
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const { execFileSync } = require('node:child_process');
(async () => {
  const { packager } = await import('@electron/packager');
  const root = path.resolve(__dirname, '..');
  const manifest = require('../package.json');
  const stage = await fs.mkdtemp(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-electron-'));
  try {
    await fs.mkdir(path.join(stage, 'desktop'), { recursive: true });
    for (const name of ['main.cjs', 'preload.cjs', 'browser-host.cjs', 'bridge.cjs', 'ssh-vault.cjs', 'credential-bridge.cjs', 'external-links.cjs', 'legacy-ui.cjs', 'lifecycle.cjs', 'shell-path.cjs', 'remote-access.cjs', 'transpile-vendor.cjs', 'vendor']) {
      await fs.cp(path.join(__dirname, name), path.join(stage, 'desktop', name), { recursive: true });
    }
    await fs.writeFile(path.join(stage, 'package.json'), JSON.stringify({ name: manifest.name, productName: 'BotsTeam', version: manifest.version, main: manifest.main }));
    await fs.mkdir(path.join(stage, 'build-source'));
    for (const name of ['package.json', 'package-lock.json']) await fs.copyFile(path.join(root, name), path.join(stage, 'build-source', name));
    const plist = JSON.parse(execFileSync('/usr/bin/plutil', ['-convert', 'json', '-o', '-', path.join(root, 'resources/packaging/Info.plist')], { encoding: 'utf8' }));
    const output = await packager({
      dir: stage, name: 'BotsTeam', executableName: 'BotsTeam', appBundleId: 'com.chi.botsteam',
      platform: 'darwin', arch: process.arch, electronVersion: manifest.devDependencies.electron,
      out: path.join(root, 'build/electron'), overwrite: true, asar: false, prune: false,
      icon: path.join(root, 'build/AppIcon.icns'), appVersion: manifest.version, buildVersion: manifest.version,
      appCategoryType: 'public.app-category.developer-tools', extendInfo: plist,
      extraResource: [path.join(root, 'build/BotsTeam-backend'), path.join(root, 'resources/pi-engine'), path.join(root, 'build/remote')],
    });
    const target = path.join(root, 'BotsTeam.app');
    await fs.rm(target, { recursive: true, force: true });
    await fs.rename(path.join(output[0], 'BotsTeam.app'), target);
    const resources = path.join(target, 'Contents/Resources');
    // extendInfo intentionally preserves the historical CFBundleIconFile=AppIcon.
    await fs.copyFile(path.join(root, 'build/AppIcon.icns'), path.join(resources, 'AppIcon.icns'));
    await fs.copyFile(path.join(root, 'internal/modelcatalog/LICENSE'), path.join(resources, 'models.dev-LICENSE.txt'));
    await fs.copyFile(path.join(root, 'internal/modelcatalog/README.md'), path.join(resources, 'models.dev-NOTICE.md'));
    await fs.copyFile(path.join(root, 'resources/packaging/PkgInfo'), path.join(target, 'Contents/PkgInfo'));
    console.log('Packaged BotsTeam.app (unarchived LGPL source/module included; no developer node_modules).');
  } finally { await fs.rm(stage, { recursive: true, force: true }); }
})().catch(error => { console.error(error.message); process.exitCode = 1; });
