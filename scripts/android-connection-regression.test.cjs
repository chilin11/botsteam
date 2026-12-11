'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const root = path.resolve(__dirname, '..');
const java = 'android/app/src/main/java/com/chi/botsteam/android/';
const read = file => fs.readFileSync(path.join(root, file), 'utf8');
const activity = read(java + 'MainActivity.java');
const between = (start, end) => activity.slice(activity.indexOf(start), activity.indexOf(end, activity.indexOf(start)));

test('native connection text is bounded pure Java, not a credential URI', () => {
  const parser = read(java + 'ConnectionDetails.java');
  assert.match(parser, /BOTSTEAM-CONNECT-1/);
  assert.match(parser, /lines\.length != 3/);
  assert.match(parser, /bt_\[0-9a-f\]\{64\}/);
  assert.match(parser, /input\.length\(\) > MAX_TEXT_LENGTH/);
  assert.match(parser, /SecurityRules\.origin\(lines\[1\]\)/);
  assert.match(parser, /Character\.isISOControl/);
  assert.doesNotMatch(parser, /import android\.|https?:\/\/.+token|java\.net\./);
  const manifest = read('android/app/src/main/AndroidManifest.xml');
  assert.match(manifest, /android.intent.action.SEND/);
  assert.match(manifest, /android:mimeType="text\/plain"/);
  // The only deep link is the one-time pairing scheme; no long-lived credential or web link is registered.
  assert.equal((manifest.match(/android:scheme=/g) || []).length, 1);
  assert.match(manifest, /<data android:scheme="botsteam" android:host="pair" \/>/);
  assert.doesNotMatch(manifest, /android:scheme="https?"|android:autoVerify/);
  const pairing = between('private void receivePairingLink(', 'private void pairingError(');
  assert.match(pairing, /setIntent\(new Intent\(this, MainActivity\.class\)\)/);
  assert.ok(pairing.indexOf('setPositiveButton') >= 0 && pairing.indexOf('pairAndConnect') > pairing.indexOf('setPositiveButton'), 'pairing redeems only after confirmation');
  assert.doesNotMatch(read('android/app/src/main/java/com/chi/botsteam/android/ConnectionDetails.java'), /LAN.*allowed/);
  assert.match(read('android/app/src/main/java/com/chi/botsteam/android/ConnectionDetails.java'), /isLan\(origin\)\) throw invalid\(\)/);
});

test('clipboard is read once only from explicit Paste gesture; manual and share imports only fill', () => {
  assert.equal((activity.match(/getPrimaryClip\(/g) || []).length, 2);
  const composerPaste = between('private boolean receiveLongPaste()', 'private static final class PickScope');
  assert.equal((composerPaste.match(/getPrimaryClip\(/g) || []).length, 1);
  assert.doesNotMatch(composerPaste, /client\.upload|client\.send/);
  assert.match(activity, /onTextContextMenuItem\(int item\)[\s\S]{0,250}receiveLongPaste\(\)/);
  assert.match(between('private void pasteConnectionDetails()', 'private void enterConnectionDetails()'), /getPrimaryClip\(/);
  assert.doesNotMatch(between('@Override public void onCreate(', 'private String t('), /getPrimaryClip|pasteConnectionDetails\(\)/);
  assert.match(activity, /onNewIntent\(Intent intent\)/);
  assert.match(activity, /intent\.removeExtra\(Intent.EXTRA_TEXT\)/);
  const imports = between('private void receiveConnectionShare(', 'private void closePendingLogin()');
  assert.match(imports, /TYPE_TEXT_FLAG_MULTI_LINE/);
  assert.match(imports, /setMessage\(getString\(R\.string\.confirm_server_details, details\.origin\)\)/);
  assert.match(imports, /fillConnectionForm\(details.origin, details.token\)/);
  assert.doesNotMatch(imports, /ApiClient\.connect|credentials\.save|\bconnect\(\)/);
});

test('cold restore is foreground-only and stale form loads/saves are fenced', () => {
  assert.match(activity, /!shared && !pairing && \(state == null \|\| state.getBoolean\("connected"\)\)/);
  assert.match(activity, /generation != formGeneration \|\| clearing/);
  assert.match(between('private void maybeAutoRestore()', 'private static boolean isConnectionShare('), /!foreground/);
  assert.match(activity, /saveIfCurrent\(origin, token, credentialGate, \(\) -> !destroyed && epoch == sessionEpoch\)/);
  assert.match(activity, /synchronized \(credentialGate\) \{ destroyed = true; sessionEpoch\+\+; \}/);
  const store = read(java + 'CredentialStore.java');
  assert.match(store, /synchronized \(gate\) \{\s*if \(!current.getAsBoolean\(\)\) return false;/);
});

test('pause removes poll/reconnect and resume cannot duplicate a stream or late-open it', () => {
  const paused = between('@Override protected void onPause()', '@Override protected void onSaveInstanceState(');
  for (const expected of [/foreground = false/, /main.removeCallbacks\(poll\)/, /main.removeCallbacks\(listSync\)/, /stopStream\(\)/, /closeFolderPicker\(\)/]) assert.match(paused, expected);
  assert.match(between('private void stopStream()', 'private void updateStreamStatus()'), /main.removeCallbacks\(streamReconnect\)/);
  assert.match(between('private void startStream()', 'private void reconnectStream('), /streamRunning \|\| streamReconnect != null/);
  assert.match(activity, /connectionPolicy.ready\(\)/);
  assert.match(activity, /connectionPolicy.disconnected\(\)/);
  const api = read(java + 'ApiClient.java');
  assert.match(api, /synchronized \(lock\) \{\s*checkOpenLocked\(\);[\s\S]*?if \(cancelled.getAsBoolean\(\)\)/);
});

test('retry and foreground snapshot policy is capped without runtime dependencies', () => {
  const policy = read(java + 'ConnectionPolicy.java');
  assert.match(policy, /1000, 2000, 4000, 8000, 15000, 30000/);
  assert.match(policy, /running \? 15000 : 60000/);
  assert.match(policy, /: 6000/);
  assert.match(policy, /void ready\(\) \{ failures = 0;/);
  assert.doesNotMatch(read('android/app/build.gradle'), /^\s*implementation\b/m);
  // The only component besides the Activity is the non-exported dataSync keep-alive
  // for user-started downloads. No other service, and no receiver or provider.
  const manifest = read('android/app/src/main/AndroidManifest.xml');
  const services = manifest.match(/<service\b[\s\S]*?\/>/g) || [];
  assert.equal(services.length, 1, 'exactly one <service>');
  assert.match(services[0], /android:name="\.TransferService"/);
  assert.match(services[0], /android:exported="false"/);
  assert.match(services[0], /android:foregroundServiceType="dataSync"/);
  assert.equal((manifest.match(/<service\b/g) || []).length, 1, 'no other (or non-self-closing) <service>');
  assert.doesNotMatch(manifest, /<receiver|<provider/);
});
