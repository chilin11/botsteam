'use strict';
// Offline fixtures only: no downloads, executable launches, models or real app data.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const { createHash } = require('node:crypto');
const { resolveTarget, createPackagerOptions, validateWindowsInputs, writeBuildSource, writeLicenses } = require('../desktop/package.cjs');
const { selectAsset, verifyArchive, assertPE, validatePEFile, removeExcluded, validatePiDirectory, inventory, provenanceHeader, verifyDirectory, prepareDirectory, main } = require('./fetch-pi-windows.cjs');
const manifest = require('../resources/pi-engine/windows.json');
const project = path.resolve(__dirname, '..');

function pe(machine = 0x8664) {
  const bytes = Buffer.alloc(160);
  bytes.write('MZ');
  bytes.writeUInt32LE(128, 0x3c);
  bytes.write('PE\0\0', 128, 'binary');
  bytes.writeUInt16LE(machine, 132);
  bytes.writeUInt16LE(0x0002, 150);
  bytes.writeUInt16LE(0x020b, 152);
  return bytes;
}

async function temporary(t) {
  const directory = await fs.mkdtemp(path.join(process.env.PI_SCRATCH_DIR || os.tmpdir(), 'botsteam-win-fixture-'));
  t.after(() => fs.rm(directory, { recursive: true, force: true }));
  return directory;
}

async function piFixture(directory) {
  await fs.mkdir(directory, { recursive: true });
  for (const name of manifest.requiredFiles) await fs.writeFile(path.join(directory, name), name === 'pi.exe' ? pe() : name === 'package.json' ? JSON.stringify({ version: manifest.version }) : 'fixture');
  for (const name of manifest.requiredDirectories) {
    await fs.mkdir(path.join(directory, name), { recursive: true });
    await fs.writeFile(path.join(directory, name, name.startsWith('native/') ? 'fixture.node' : 'fixture.txt'), name.startsWith('native/') ? pe() : 'fixture');
  }
  await fs.writeFile(path.join(directory, manifest.provenanceFile), JSON.stringify({ ...provenanceHeader(), files: await inventory(directory) }));
}

test('target selection is native-only; Windows ARM64, 32-bit and Linux are not enabled', () => {
  for (const host of [{ platform: 'win32', arch: 'x64' }, { platform: 'darwin', arch: 'arm64' }, { platform: 'darwin', arch: 'x64' }]) {
    assert.deepEqual(resolveTarget({}, host), host);
    assert.deepEqual(resolveTarget({ BOTSTEAM_PACKAGE_PLATFORM: host.platform, BOTSTEAM_PACKAGE_ARCH: host.arch }, host), host);
  }
  for (const host of [{ platform: 'linux', arch: 'x64' }, { platform: 'win32', arch: 'arm64' }, { platform: 'win32', arch: 'ia32' }]) assert.throws(() => resolveTarget({}, host), /Unsupported desktop target/);
  assert.throws(() => resolveTarget({ BOTSTEAM_PACKAGE_PLATFORM: 'win32', BOTSTEAM_PACKAGE_ARCH: 'x64' }, { platform: 'darwin', arch: 'arm64' }), /Native packaging required/);
  assert.throws(() => resolveTarget({ BOTSTEAM_PACKAGE_ARCH: 'x64' }, { platform: 'darwin', arch: 'arm64' }), /Native packaging required/);
});

test('Windows options use only Windows native resources and omit all Mac icon/plist options', () => {
  const root = path.join(os.tmpdir(), 'project');
  const stage = path.join(os.tmpdir(), 'staging', 'app');
  const pi = path.join(os.tmpdir(), 'staging', 'pi-engine');
  const pkg = require('../package.json');
  const options = createPackagerOptions({ root, stage, manifest: pkg, target: { platform: 'win32', arch: 'x64' }, windowsPiResource: pi });
  assert.equal(options.platform, 'win32');
  assert.equal(options.arch, 'x64');
  assert.equal(options.electronVersion, '43.4.1');
  assert.deepEqual(options.extraResource, [path.join(root, 'build/BotsTeam-backend.exe'), pi, path.join(root, 'build/remote'), path.join(root, 'build/plugins')]);
  for (const key of ['icon', 'extendInfo', 'appBundleId', 'appCategoryType']) assert.equal(Object.hasOwn(options, key), false);
  assert.equal(options.asar, false);
  assert.equal(options.prune, false);
  assert.equal(options.win32metadata.CompanyName, 'BotsTeam');
});

test('Mac packager options preserve the existing plist, icon, version and resource contract', () => {
  const root = path.join(os.tmpdir(), 'project');
  const stage = path.join(os.tmpdir(), 'stage');
  const pkg = require('../package.json');
  const plist = { CFBundleIconFile: 'AppIcon', NSCameraUsageDescription: 'fixture' };
  for (const arch of ['arm64', 'x64']) {
    assert.deepEqual(createPackagerOptions({ root, stage, manifest: pkg, target: { platform: 'darwin', arch }, plist }), {
      dir: stage, name: 'BotsTeam', executableName: 'BotsTeam', platform: 'darwin', arch,
      electronVersion: pkg.devDependencies.electron, out: path.join(root, 'build/electron'), overwrite: true,
      asar: false, prune: false, appVersion: pkg.version, buildVersion: pkg.version,
      extraResource: [path.join(root, 'build/BotsTeam-backend'), path.join(root, 'build/BotsTeam-computer-use'), path.join(root, 'resources/pi-engine'), path.join(root, 'build/remote'), path.join(root, 'build/plugins')],
      appBundleId: 'com.chi.botsteam', icon: path.join(root, 'build/AppIcon.icns'), appCategoryType: 'public.app-category.developer-tools', extendInfo: plist,
    });
  }
});

test('desktop staging allowlist and Mac PkgInfo/icon operations are retained', async () => {
  const source = await fs.readFile(path.join(project, 'desktop/package.cjs'), 'utf8');
  const names = source.match(/for \(const name of \[(.*?)\]\) \{/)[1].match(/'([^']+)'/g).map(name => name.slice(1, -1));
  assert.deepEqual(names, ['main.cjs', 'preload.cjs', 'ui-permissions.cjs', 'browser-host.cjs', 'browser-picker.cjs', 'native-dialog.cjs', 'bridge.cjs', 'ssh-vault.cjs', 'credential-bridge.cjs', 'external-links.cjs', 'file-actions.cjs', 'text-menu.cjs', 'legacy-ui.cjs', 'lifecycle.cjs', 'unresponsive.cjs', 'shell-path.cjs', 'remote-access.cjs', 'conversation-export.cjs', 'notifications.cjs', 'quick-entry.cjs', 'tray.cjs', 'transpile-vendor.cjs', 'vendor']);
  assert.match(source, /resources\/packaging\/PkgInfo/);
  assert.match(source, /Contents\/PkgInfo/);
  assert.match(source, /models\.dev-LICENSE\.txt/);
  assert.match(source, /models\.dev-NOTICE\.md/);
});

test('packaged Mac and Windows apps carry the exact npm manifests the LGPL NOTICE promises', async t => {
  const directory = await temporary(t);
  for (const resources of ['BotsTeam.app/Contents/Resources', 'BotsTeam-win32-x64/resources'].map(name => path.join(directory, name))) {
    await fs.mkdir(path.join(resources, 'app'), { recursive: true });
    await writeBuildSource(project, resources);
    const output = path.join(resources, 'app/build-source');
    assert.deepEqual((await fs.readdir(output)).sort(), ['package-lock.json', 'package.json']);
    for (const name of ['package.json', 'package-lock.json']) assert.deepEqual(await fs.readFile(path.join(output, name)), await fs.readFile(path.join(project, name)), name);
  }
  assert.match(await fs.readFile(path.join(project, 'desktop/vendor/pi-browser-cdp/NOTICE'), 'utf8'), /app\/build-source\/\{package\.json,package-lock\.json\}/);
  // After packager (its default ignores drop package-lock.json) and after both platform branches set resources.
  const source = await fs.readFile(path.join(project, 'desktop/package.cjs'), 'utf8');
  const packaged = source.indexOf('await packager('), windows = source.indexOf("resources = path.join(output[0], 'resources');"), written = source.indexOf('\n    await writeBuildSource(root, resources);');
  assert.ok(packaged > 0 && packaged < windows && windows < written);
});

test('packaged Mac and Windows apps carry the project license and third-party notices', async t => {
  const directory = await temporary(t);
  const files = { LICENSE: 'LICENSE', 'THIRD_PARTY_NOTICES.md': 'THIRD_PARTY_NOTICES.md', 'PI-ENGINE-LICENSE.txt': 'resources/packaging/PI-ENGINE-LICENSE.txt',
    'models.dev-LICENSE.txt': 'internal/modelcatalog/LICENSE', 'models.dev-NOTICE.md': 'internal/modelcatalog/README.md' };
  for (const resources of ['BotsTeam.app/Contents/Resources', 'BotsTeam-win32-x64/resources'].map(name => path.join(directory, name))) {
    await fs.mkdir(resources, { recursive: true });
    await writeLicenses(project, resources);
    assert.deepEqual((await fs.readdir(resources)).sort(), Object.keys(files).sort());
    for (const [name, from] of Object.entries(files)) assert.deepEqual(await fs.readFile(path.join(resources, name)), await fs.readFile(path.join(project, from)), name);
  }
  const read = name => fs.readFile(path.join(project, name), 'utf8');
  assert.match(await read('LICENSE'), /Apache License\s+Version 2\.0, January 2004[\s\S]*END OF TERMS AND CONDITIONS[\s\S]*Copyright 2026 BotsTeam Contributors/);
  assert.match(await read('resources/packaging/PI-ENGINE-LICENSE.txt'), /^MIT License\n\nCopyright \(c\) 2026 Earendil Inc\.\n[\s\S]*THE SOFTWARE IS PROVIDED "AS IS"/);
  const source = await read('desktop/package.cjs');
  const windows = source.indexOf("resources = path.join(output[0], 'resources');"), written = source.indexOf('\n    await writeLicenses(root, resources);');
  assert.ok(windows > 0 && windows < written);
  // Electron's own notices sit beside BotsTeam.app in the packager output and would otherwise be left behind.
  assert.match(source, /\['LICENSE', 'electron-LICENSE\.txt'\], \['LICENSES\.chromium\.html', 'LICENSES\.chromium\.html'\]/);
});

test('release version and license agree across package.json, the lock file, Info.plist and the notices', async () => {
  const pkg = require('../package.json'), lock = require('../package-lock.json'), read = name => fs.readFile(path.join(project, name), 'utf8');
  assert.equal(pkg.license, 'Apache-2.0');
  assert.deepEqual([lock.version, lock.packages[''].version, lock.packages[''].license], [pkg.version, pkg.version, pkg.license]);
  const plist = await read('resources/packaging/Info.plist');
  for (const key of ['CFBundleVersion', 'CFBundleShortVersionString']) assert.equal(plist.match(new RegExp(`<key>${key}</key>\\s*<string>([^<]+)</string>`))?.[1], pkg.version, key);
  // Pinned versions named in the notices must follow upgrades.
  const notices = await read('THIRD_PARTY_NOTICES.md'), goMod = await read('go.mod');
  assert.ok(notices.includes(`BotsTeam ${pkg.version}`));
  assert.ok(notices.includes(`| ${pkg.devDependencies.electron} |`), 'electron'); assert.ok(notices.includes(`| ${manifest.version} |`), 'pi');
  for (const [, name, version] of goMod.matchAll(/^\t(\S+) v(\S+)/gm)) assert.ok(notices.split('\n').some(line => line.includes(name.replace(/^github\.com\/(?:mattn\/)?/, '')) && line.includes(version)), `${name} ${version}`);
});

test('Windows release pins are self-consistent; ARM64 is metadata only', async () => {
  assert.equal(manifest.tag, `v${manifest.version}`);
  assert.equal(manifest.assets.x64.url, `https://github.com/earendil-works/pi/releases/download/v${manifest.version}/pi-windows-x64.zip`);
  for (const asset of Object.values(manifest.assets)) {
    assert.equal(asset.sha256.length, 64);
  }
  assert.equal(selectAsset(), manifest.assets.x64);
  for (const arch of ['arm64', 'ia32', 'all', 'unknown']) assert.throws(() => selectAsset(arch), /only x64 is enabled/);
});

test('archive verification fails on size mismatch or same-size checksum corruption', async t => {
  const directory = await temporary(t);
  const archive = path.join(directory, 'fixture.zip');
  const bytes = Buffer.from('offline archive fixture');
  const asset = { bytes: bytes.length, sha256: createHash('sha256').update(bytes).digest('hex') };
  await fs.writeFile(archive, bytes);
  assert.deepEqual(await verifyArchive(archive, asset), asset);
  await assert.rejects(verifyArchive(archive, { ...asset, bytes: bytes.length + 1 }), /size mismatch/);
  const corrupt = Buffer.from(bytes); corrupt[0] ^= 1;
  await fs.writeFile(archive, corrupt);
  await assert.rejects(verifyArchive(archive, asset), /SHA-256 mismatch/);
});

test('PE validation rejects Mach-O/ELF/shims, ia32/ARM64 and invalid optional headers', () => {
  assert.doesNotThrow(() => assertPE(pe()));
  for (const input of [Buffer.from('#!/bin/sh\n'), Buffer.from([0xcf, 0xfa, 0xed, 0xfe]), Buffer.from('\x7fELF')]) assert.throws(() => assertPE(input), /expected Windows PE/);
  for (const machine of [0x014c, 0xaa64]) assert.throws(() => assertPE(pe(machine)), /architecture mismatch/);
  assert.throws(() => assertPE(pe(), 'arm64'), /Unsupported PE target/);
  const malformed = pe(); malformed.writeUInt32LE(0xffffffff, 0x3c);
  assert.throws(() => assertPE(malformed), /invalid PE header/);
  const pe32 = pe(); pe32.writeUInt16LE(0x010b, 152);
  assert.throws(() => assertPE(pe32), /PE32\+/);
  const notExecutable = pe(); notExecutable.writeUInt16LE(0, 150);
  assert.throws(() => assertPE(notExecutable), /PE32\+/);
});

test('bounded PE file reader handles actual PE offsets and rejects truncated images', async t => {
  const file = path.join(await temporary(t), 'backend.exe');
  await fs.writeFile(file, pe());
  await validatePEFile(file);
  await fs.writeFile(file, pe(0xaa64));
  await assert.rejects(validatePEFile(file), /architecture mismatch/);
  await fs.writeFile(file, pe().subarray(0, 130));
  await assert.rejects(validatePEFile(file), /invalid PE header offset/);
});

test('complete Pi companion directory and provenance verify offline', async t => {
  const directory = await temporary(t);
  await piFixture(directory);
  assert.ok((await validatePiDirectory(directory)).length > manifest.requiredFiles.length);
  assert.equal((await verifyDirectory(directory)).asset.sha256, manifest.assets.x64.sha256);
});

test('Pi executable alone, missing WASM or foreign native companion cannot be packaged', async t => {
  const directory = await temporary(t);
  await fs.writeFile(path.join(directory, 'pi.exe'), pe());
  await assert.rejects(validatePiDirectory(directory), /Incomplete Pi directory/);
  await piFixture(directory);
  await fs.rm(path.join(directory, 'photon_rs_bg.wasm'));
  await assert.rejects(validatePiDirectory(directory), /photon_rs_bg.wasm/);
  await piFixture(directory);
  await fs.writeFile(path.join(directory, 'native/win32/prebuilds/win32-x64/fixture.node'), pe(0xaa64));
  await assert.rejects(validatePiDirectory(directory), /architecture mismatch/);
});

test('Pi provenance rejects changed/extra/missing files and foreign release metadata', async t => {
  const directory = await temporary(t);
  await piFixture(directory);
  await fs.writeFile(path.join(directory, 'README.md'), 'tampered');
  await assert.rejects(verifyDirectory(directory), /differ from the verified archive/);
  await piFixture(directory);
  await fs.writeFile(path.join(directory, 'extra.txt'), 'extra');
  await assert.rejects(verifyDirectory(directory), /differ from the verified archive/);
  await fs.rm(path.join(directory, 'extra.txt'));
  await fs.rm(path.join(directory, 'docs/fixture.txt'));
  await assert.rejects(verifyDirectory(directory), /missing or empty docs/);
  await piFixture(directory);
  const provenanceFile = path.join(directory, manifest.provenanceFile);
  const provenance = JSON.parse(await fs.readFile(provenanceFile, 'utf8'));
  provenance.version = '0.0.0';
  await fs.writeFile(provenanceFile, JSON.stringify(provenance));
  await assert.rejects(verifyDirectory(directory), /does not match the pinned/);
});

test('the GPL DOOM example is removed before provenance and refused in any Pi directory', async t => {
  const directory = await temporary(t), excluded = path.join(directory, 'examples/extensions/doom-overlay');
  assert.deepEqual(manifest.excluded, ['examples/extensions/doom-overlay']);
  assert.deepEqual(provenanceHeader().excluded, manifest.excluded);
  await fs.mkdir(path.join(excluded, 'doom/build'), { recursive: true });
  await fs.writeFile(path.join(excluded, 'doom/build/doom.wasm'), 'gpl');
  await piFixture(directory); // the inventory lists the example, so only the exclusion can refuse it
  await assert.rejects(validatePiDirectory(directory), /Excluded path present in Pi directory: examples\/extensions\/doom-overlay/);
  await assert.rejects(verifyDirectory(directory), /Excluded path present/);
  await removeExcluded(directory);
  await piFixture(directory);
  assert.ok(!(await verifyDirectory(directory)).files.some(file => file.path.includes('doom')));
  await assert.rejects(removeExcluded(directory), { code: 'ENOENT' }, 'a release without the expected path needs review');
  const source = await fs.readFile(path.join(project, 'scripts/fetch-pi-windows.cjs'), 'utf8');
  assert.match(source, /await verifyArchive\(archive\);\n  await removeExcluded\(directory\);\n  const files = await validatePiDirectory\(directory\);/);
});

test('unverified archive cannot produce provenance', async t => {
  const directory = await temporary(t);
  const archive = path.join(directory, 'bad.zip');
  await fs.writeFile(archive, 'not the official archive');
  await assert.rejects(prepareDirectory(directory, archive), /size mismatch/);
  await assert.rejects(fs.stat(path.join(directory, manifest.provenanceFile)), { code: 'ENOENT' });
  await assert.rejects(main(['download', '--latest']), /Usage:/);
});

test('Windows packaging refuses a foreign backend before starting packager', async t => {
  const root = await temporary(t);
  await fs.mkdir(path.join(root, 'build'));
  await fs.writeFile(path.join(root, 'build/BotsTeam-backend.exe'), Buffer.from('#!/bin/sh\n'));
  await assert.rejects(validateWindowsInputs(root), /expected Windows PE/);
});

test('native build and CI retain real CGO tests and smoke before artifact upload', async () => {
  const ps = await fs.readFile(path.join(project, 'scripts/build-windows.ps1'), 'utf8');
  assert.match(ps, /CGO_ENABLED = '1'/);
  // Same version stamp as build-app.sh (Settings/phone); the stamp is link-time only.
  assert.match(ps, /'build', '-trimpath', '-buildvcs=false', '-ldflags', "-X 'main\.appVersion=\$appVersion' -X 'main\.appBuild=\$appBuild'", '-o', 'build\/BotsTeam-backend\.exe'/);
  assert.doesNotMatch(ps, /[^\x00-\x7f]/, 'build-windows.ps1 stays pure ASCII (no code-page dependent bytes)');
  assert.match(ps, /Expand-Archive -LiteralPath/);
  assert.match(ps, /CreateFromDirectory/);
  assert.doesNotMatch(ps, /Invoke-Checked 'npm\.cmd' @\('ci'/);
  const workflow = await fs.readFile(path.join(project, '.github/workflows/build.yml'), 'utf8');
  const windows = workflow.slice(workflow.indexOf('  build-windows:'));
  assert.match(windows, /CGO_ENABLED: '1'/);
  const goTests = windows.match(/^\s+run: (go test -count=1 -v [^\r\n]+)/m)?.[1];
  assert.ok(goTests, 'native Go tests must remain an explicit failing CI step');
  const packages = new Set(goTests.split(/\s+/));
  for (const pkg of ['store', 'plugins', 'officialplugins/...', 'pluginkit', 'process', 'safefile', 'remotessh']) {
    assert.ok(packages.has(`./internal/${pkg}`), `native Windows tests must cover ${pkg}`);
  }
  assert.ok(windows.indexOf('node scripts/windows-smoke.cjs build/electron/BotsTeam-win32-x64') < windows.indexOf('uses: actions/upload-artifact@v4'));
});

test('both Windows workflows run the same native Go packages and desktop regressions', async () => {
  const lists = {};
  for (const name of ['build.yml', 'build-windows.yml']) {
    const workflow = await fs.readFile(path.join(project, '.github/workflows', name), 'utf8');
    const job = workflow.slice(workflow.indexOf('  build-windows:'));
    const goTests = job.match(/^\s+run: go test -count=1 -v ([^\r\n]+)/m)?.[1];
    const nodeTests = job.match(/^\s+run: node --test ([^\r\n]+)/m)?.[1];
    assert.ok(goTests && nodeTests, name);
    lists[name] = { go: goTests.trim().split(/\s+/).sort(), node: nodeTests.trim().split(/\s+/).sort() };
    for (const pkg of ['sshmcp', 'gitref', 'worktree', 'runlog', 'mcpconfig', 'remoteaccess']) assert.ok(lists[name].go.includes(`./internal/${pkg}`), `${name} must cover ${pkg}`);
    for (const file of ['scripts/windows-runtime.test.cjs', 'scripts/quick-entry.test.cjs', 'desktop/lifecycle.test.cjs', 'desktop/browser-host-mute.test.cjs',
      'desktop/unresponsive.test.cjs', 'desktop/browser-picker.test.cjs', 'desktop/browser-host-idle.test.cjs']) {
      assert.ok(lists[name].node.includes(file), `${name} must run ${file}`);
    }
  }
  assert.deepEqual(lists['build-windows.yml'], lists['build.yml'], 'the manual Windows workflow mirrors build.yml');
});

test('both Windows workflows run the same parity tests before building', async () => {
  for (const name of ['build.yml', 'build-windows.yml']) {
    const workflow = await fs.readFile(path.join(project, '.github/workflows', name), 'utf8');
    const job = workflow.slice(workflow.indexOf('  build-windows:'));
    const gate = job.indexOf('run: node scripts/test-platform-parity.cjs');
    assert.ok(gate >= 0 && gate < job.indexOf('run: npm run desktop:build:windows'), name);
  }
});
