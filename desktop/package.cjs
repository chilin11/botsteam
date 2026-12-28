'use strict';
// Stage an explicit allowlist, never the repository or developer node_modules.
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const { execFileSync } = require('node:child_process');
const { validatePEFile, verifyDirectory } = require('../scripts/fetch-pi-windows.cjs');

function resolveTarget(env = process.env, host = process) {
  const platform = env.BOTSTEAM_PACKAGE_PLATFORM || host.platform;
  const arch = env.BOTSTEAM_PACKAGE_ARCH || host.arch;
  if (!((platform === 'darwin' && ['arm64', 'x64'].includes(arch)) || (platform === 'win32' && arch === 'x64'))) {
    throw new Error(`Unsupported desktop target: ${platform}/${arch}; use native macOS or Windows x64.`);
  }
  if (platform !== host.platform || arch !== host.arch) throw new Error(`Native packaging required: target ${platform}/${arch}, host ${host.platform}/${host.arch}. Cross-packaging is not supported.`);
  return { platform, arch };
}

function createPackagerOptions({ root, stage, manifest, target, plist, windowsPiResource }) {
  const windows = target.platform === 'win32';
  return {
    dir: stage, name: 'BotsTeam', executableName: 'BotsTeam',
    platform: target.platform, arch: target.arch, electronVersion: manifest.devDependencies.electron,
    out: path.join(root, 'build/electron'), overwrite: true, asar: false, prune: false,
    appVersion: manifest.version, buildVersion: manifest.version,
    extraResource: [path.join(root, windows ? 'build/BotsTeam-backend.exe' : 'build/BotsTeam-backend'),
      ...(!windows ? [path.join(root, 'build/BotsTeam-computer-use')] : []),
      windows ? windowsPiResource : path.join(root, 'resources/pi-engine'), path.join(root, 'build/remote'), path.join(root, 'build/plugins')],
    ...(windows ? { win32metadata: { CompanyName: 'BotsTeam' } } : {
      appBundleId: 'com.chi.botsteam', icon: path.join(root, 'build/AppIcon.icns'),
      appCategoryType: 'public.app-category.developer-tools', extendInfo: plist,
    }),
  };
}

async function validateWindowsInputs(root) {
  await validatePEFile(path.join(root, 'build/BotsTeam-backend.exe'));
  await verifyDirectory(path.join(root, 'build/pi-engine-windows-x64'));
  if (!(await fs.stat(path.join(root, 'build/remote/manifest.json'))).isFile()) throw new Error('Missing remote helper manifest.');
}

async function validatePluginInputs(root, target) {
  const base = path.join(root, 'build/plugins');
  if (!(await fs.lstat(base)).isDirectory()) throw new Error('Invalid bundled plugin root');
  const indexPath = path.join(base, 'bundled.json');
  const stat = await fs.lstat(indexPath);
  if (!stat.isFile() || stat.size > 65536) throw new Error('Invalid bundled plugin index');
  const index = JSON.parse(await fs.readFile(indexPath, 'utf8'));
  if (index.version !== 1 || !Array.isArray(index.packages) || !index.packages.length || index.packages.length > 64) throw new Error('Invalid bundled plugin index');
  const seen = new Set();
  for (const {id, command, kind} of index.packages) {
    if (!/^[a-z][a-z0-9-]{0,63}$/.test(id) || seen.has(id) || !['official', 'example'].includes(kind) || !/^[a-z][a-z0-9-]{0,63}(?:\.exe)?$/.test(command) || (target.platform === 'win32') !== command.endsWith('.exe')) throw new Error(`Invalid bundled plugin index entry: ${id}`);
    seen.add(id);
    const dir = path.join(base, id);
    if (!(await fs.lstat(dir)).isDirectory()) throw new Error(`Invalid bundled plugin directory: ${id}`);
    for (const file of ['plugin.json', command]) {
      if (!(await fs.lstat(path.join(dir, file))).isFile()) throw new Error(`Missing regular bundled plugin file: ${id}/${file}`);
    }
    const manifest = JSON.parse(await fs.readFile(path.join(dir, 'plugin.json'), 'utf8'));
    if (manifest.id !== id || manifest.protocol !== 1 || manifest.command !== command) throw new Error(`Invalid bundled plugin manifest: ${id}`);
    if (target.platform === 'win32') await validatePEFile(path.join(dir, command));
    else {
      const executable = await fs.readFile(path.join(dir, command));
      if (executable.length < 4 || !['cffaedfe', 'cefaedfe', 'feedfacf', 'feedface', 'cafebabe', 'bebafeca'].includes(executable.subarray(0, 4).toString('hex')) || !((await fs.stat(path.join(dir, command))).mode & 0o111)) throw new Error(`Missing native Mach-O executable: ${id}`);
    }
  }
}

async function packageDesktop() {
  const target = resolveTarget();
  const root = path.resolve(__dirname, '..');
  const manifest = require('../package.json');
  if (target.platform === 'win32') await validateWindowsInputs(root);
  await validatePluginInputs(root, target);
  const { packager } = await import('@electron/packager');
  const temporary = await fs.mkdtemp(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-electron-'));
  const stage = path.join(temporary, 'app');
  try {
    await fs.mkdir(path.join(stage, 'desktop'), { recursive: true });
    for (const name of ['main.cjs', 'preload.cjs', 'ui-permissions.cjs', 'browser-host.cjs', 'browser-picker.cjs', 'native-dialog.cjs', 'bridge.cjs', 'ssh-vault.cjs', 'credential-bridge.cjs', 'external-links.cjs', 'file-actions.cjs', 'text-menu.cjs', 'legacy-ui.cjs', 'lifecycle.cjs', 'unresponsive.cjs', 'shell-path.cjs', 'remote-access.cjs', 'conversation-export.cjs', 'notifications.cjs', 'quick-entry.cjs', 'tray.cjs', 'transpile-vendor.cjs', 'vendor']) {
      await fs.cp(path.join(__dirname, name), path.join(stage, 'desktop', name), { recursive: true });
    }
    await fs.writeFile(path.join(stage, 'package.json'), JSON.stringify({ name: manifest.name, productName: 'BotsTeam', version: manifest.version, main: manifest.main }));
    let plist;
    let windowsPiResource;
    if (target.platform === 'darwin') {
      plist = JSON.parse(execFileSync('/usr/bin/plutil', ['-convert', 'json', '-o', '-', path.join(root, 'resources/packaging/Info.plist')], { encoding: 'utf8' }));
    } else {
      // Keep native resources outside app staging; packager retains the basename.
      windowsPiResource = path.join(temporary, 'pi-engine');
      await fs.cp(path.join(root, 'build/pi-engine-windows-x64'), windowsPiResource, { recursive: true });
      await verifyDirectory(windowsPiResource);
    }
    const output = await packager(createPackagerOptions({ root, stage, manifest, target, plist, windowsPiResource }));
    let resources;
    if (target.platform === 'darwin') {
      const app = path.join(root, 'BotsTeam.app');
      await fs.rm(app, { recursive: true, force: true });
      await fs.rename(path.join(output[0], 'BotsTeam.app'), app);
      resources = path.join(app, 'Contents/Resources');
      // extendInfo intentionally preserves the historical CFBundleIconFile=AppIcon.
      await fs.copyFile(path.join(root, 'build/AppIcon.icns'), path.join(resources, 'AppIcon.icns'));
      await fs.copyFile(path.join(root, 'resources/packaging/PkgInfo'), path.join(app, 'Contents/PkgInfo'));
      for (const name of ['trayTemplate.png', 'trayTemplate@2x.png']) await fs.copyFile(path.join(root, 'resources/packaging', name), path.join(resources, name));
      // Only the .app is distributed, so Electron's notices beside it must move inside. On Windows the whole directory ships.
      for (const [from, to] of [['LICENSE', 'electron-LICENSE.txt'], ['LICENSES.chromium.html', 'LICENSES.chromium.html']]) await fs.copyFile(path.join(output[0], from), path.join(resources, to));
    } else {
      resources = path.join(output[0], 'resources');
      await validatePEFile(path.join(output[0], 'BotsTeam.exe'));
      await validatePEFile(path.join(resources, 'BotsTeam-backend.exe'));
      await verifyDirectory(path.join(resources, 'pi-engine'));
    }
    await writeBuildSource(root, resources);
    await writeLicenses(root, resources);
    console.log(`Packaged ${target.platform === 'darwin' ? 'BotsTeam.app' : output[0]} (unarchived LGPL source/module included; no developer node_modules).`);
  } finally { await fs.rm(temporary, { recursive: true, force: true }); }
}

// NOTICE promises these manifests for rebuilding the LGPL module. They are written into
// the packaged app because @electron/packager always drops a staged package-lock.json.
async function writeBuildSource(root, resources) {
  const directory = path.join(resources, 'app/build-source');
  await fs.mkdir(directory, { recursive: true });
  for (const name of ['package.json', 'package-lock.json']) await fs.copyFile(path.join(root, name), path.join(directory, name));
}

async function writeLicenses(root, resources) {
  for (const [from, to] of [['LICENSE', 'LICENSE'], ['THIRD_PARTY_NOTICES.md', 'THIRD_PARTY_NOTICES.md'], ['resources/packaging/PI-ENGINE-LICENSE.txt', 'PI-ENGINE-LICENSE.txt'],
    ['internal/modelcatalog/LICENSE', 'models.dev-LICENSE.txt'], ['internal/modelcatalog/README.md', 'models.dev-NOTICE.md']]) await fs.copyFile(path.join(root, from), path.join(resources, to));
}

module.exports = { resolveTarget, createPackagerOptions, validateWindowsInputs, validatePluginInputs, writeBuildSource, writeLicenses };
if (require.main === module) packageDesktop().catch(error => { console.error(error.message); process.exitCode = 1; });
