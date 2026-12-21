'use strict';
// Only the ChildProcess object returned by our spawn is signalled. Never find a
// process by port/name, reuse a PID, create a second backend or kill a process group.
function stopOwnedBackend(child, { graceMs = 25000, forceMs = 5000, requestStop = owned => owned.kill('SIGTERM') } = {}) {
  if (!child?.pid) return Promise.resolve({ status: 'not-started', cleanupTimedOut: false });
  if (child.exitCode !== null || child.signalCode !== null) return Promise.resolve({
    status: 'already-exited', code: child.exitCode, signal: child.signalCode, cleanupTimedOut: false,
  });
  return new Promise(resolve => {
    let timer, forced = false, settled = false;
    const done = result => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      child.off('exit', exited);
      child.off('error', errored);
      resolve(result);
    };
    const exited = (code, signal) => done({ status: forced ? 'forced-exit' : 'exited', code, signal, cleanupTimedOut: forced });
    // A kill error is not evidence of exit; still wait for the bounded exit check.
    const errored = () => {};
    child.once('exit', exited);
    child.on('error', errored);
    const force = () => {
      if (child.exitCode !== null || child.signalCode !== null) { exited(child.exitCode, child.signalCode); return; }
      forced = true;
      timer = setTimeout(() => {
        if (child.exitCode !== null || child.signalCode !== null) exited(child.exitCode, child.signalCode);
        else done({ status: 'exit-unconfirmed', cleanupTimedOut: true });
      }, forceMs);
      try { child.kill('SIGKILL'); } catch { /* Report unconfirmed if no exit follows. */ }
    };
    timer = setTimeout(force, graceMs);
    try { requestStop(child); } catch { /* The force deadline remains bounded. */ }
    if (child.exitCode !== null || child.signalCode !== null) exited(child.exitCode, child.signalCode);
  });
}
function gracefulQuit({ app, getBackend, prepare, canQuit = async () => true, onOutcome = () => {}, graceMs, forceMs, requestStop }) {
  let started = false, ready = false, pending, skipConfirm = false, relaunchAfterStop = false, relaunched = false;
  const begin = () => {
    started = true;
    pending = (async () => {
      let allowed = false;
      // A crashed renderer cannot answer (and may never answer) the unsaved-edits probe.
      if (skipConfirm) allowed = true;
      else try { allowed = await canQuit(); } catch { /* Unknown UI state must not discard edits. */ }
      if (!allowed) { started = false; return { status: 'cancelled', cleanupTimedOut: false }; }
      try { await prepare(); } catch { /* UI teardown cannot bypass backend cleanup. */ }
      const outcome = await stopOwnedBackend(getBackend(), { graceMs, forceMs, requestStop });
      try { onOutcome(outcome); } catch { /* Still complete the bounded shutdown. */ }
      ready = true;
      // Successful/forced exit has been observed, not merely requested.
      // A failure to observe exit is explicitly reported with a nonzero status.
      if (outcome.status === 'exit-unconfirmed') app.exit(1);
      else {
        // Relaunch only after our backend exit was observed, so the new instance
        // never races a surviving backend for the port or database.
        if (relaunchAfterStop && !relaunched) {
          relaunched = true;
          try { app.relaunch(); } catch { /* Quitting still completes. */ }
        }
        app.quit();
      }
      return outcome;
    })();
  };
  return {
    get started() { return started; },
    get ready() { return ready; },
    get pending() { return pending; },
    get relaunched() { return relaunched; },
    beforeQuit(event) {
      if (ready) return;
      event.preventDefault();
      if (started) return;
      begin();
    },
    // Ordered quit after a renderer crash loop: same teardown and backend stop as a
    // user quit, without the renderer confirmation; optionally relaunch once afterwards.
    // Returns false when a quit is already in flight (it is never replaced).
    quitAfterCrash({ relaunch = false } = {}) {
      if (ready || started) return false;
      skipConfirm = true;
      relaunchAfterStop = relaunch;
      begin();
      return true;
    },
  };
}
// Whether quitting could discard renderer edits. A page that never reached the
// app origin (startup failed before load) has none, and executeJavaScript on it
// never settles, which would hang the quit while holding the single-instance
// lock. An unreadable or slow probe still answers "maybe" so the user is asked.
async function rendererHasUnsavedChanges({ webContents, baseURL, timeoutMs = 3000, setTimer = setTimeout, clearTimer = clearTimeout, unknown = true }) {
  let loaded = false;
  try { loaded = new URL(webContents.getURL()).origin === new URL(baseURL).origin; } catch { /* Never navigated. */ }
  if (!loaded) return false;
  let timer;
  try {
    const result = await Promise.race([
      webContents.executeJavaScript('typeof window.BotsTeamHasUnsavedChanges === "function" ? Boolean(window.BotsTeamHasUnsavedChanges()) : null'),
      new Promise((_, reject) => { timer = setTimer(() => reject(new Error('unsaved-changes probe timed out')), timeoutMs); }),
    ]);
    return typeof result === 'boolean' ? result : unknown;
  } catch { return unknown; } finally { clearTimer(timer); }
}
// isHardwareAccelerationEnabled() is only valid after gpu-info-update, too late
// for Chromium startup features. Use our fallback decision and startup flags.
function enableDisplayLink(commandLine) {
  if (['disable-gpu', 'disable-gpu-compositing', 'disable-hardware-acceleration'].some(flag => commandLine.hasSwitch(flag))) return;
  if (/swiftshader|software/.test(commandLine.getSwitchValue('use-angle') + commandLine.getSwitchValue('use-gl'))) return;
  const features = new Set(commandLine.getSwitchValue('enable-features').split(',').map(s => s.trim()).filter(Boolean));
  // Keep parameterized trials and explicit opt-outs intact.
  const configured = new Set([...features, ...commandLine.getSwitchValue('disable-features').split(',')]
    .map(s => s.trim().split(/[<:]/)[0]));
  for (const flag of ['CADisplayLinkInBrowser', 'CADisplayLinkInGpu']) if (!configured.has(flag)) features.add(flag);
  const value = [...features].join(',');
  if (value === commandLine.getSwitchValue('enable-features')) return;
  commandLine.removeSwitch('enable-features');
  commandLine.appendSwitch('enable-features', value);
}
// Presence of this userData file means: start with hardware acceleration disabled.
const GPU_FALLBACK_MARKER = 'gpu-fallback.json';
function gpuFallbackActive({ fs, file }) {
  try { return fs.statSync(file).isFile(); } catch { return false; }
}
// Main-window renderer crash-loop breaker. `threshold` consecutive render-process-gone
// events without a did-finish-load in between trip it: the first trip (GPU enabled)
// writes the fallback marker and relaunches; a trip while already in fallback, or a
// marker write failure, shows the loop dialog instead. A finished load followed by
// `stableMs` without a crash clears the marker for the next launch.
function renderCrashBreaker({ threshold = 5, stableMs = 10 * 60 * 1000, fallbackActive = false, writeMarker, clearMarker, reload, relaunch, showLoopDialog,
  setTimer = setTimeout, clearTimer = clearTimeout }) {
  let crashes = 0, tripped = false, armed = true, markerPresent = fallbackActive, stableTimer = null;
  const cancelStable = () => { if (stableTimer !== null) { clearTimer(stableTimer); stableTimer = null; } };
  const dialog = cause => {
    try { showLoopDialog({ cause, crashes }); } catch { /* The window stays; the user can still quit. */ }
    return { action: 'dialog', cause, crashes };
  };
  return {
    get crashes() { return crashes; },
    get tripped() { return tripped; },
    get markerPresent() { return markerPresent; },
    get stableTimerActive() { return stableTimer !== null; },
    disarm() { armed = false; cancelStable(); },
    finishedLoad() {
      if (!armed || tripped) return;
      crashes = 0;
      cancelStable();
      if (!markerPresent) return;
      stableTimer = setTimer(() => {
        stableTimer = null;
        if (!armed || tripped) return;
        try { clearMarker(); markerPresent = false; } catch { /* Retried after the next stable load. */ }
      }, stableMs);
      stableTimer?.unref?.();
    },
    crashed(details = {}) {
      if (!armed || tripped) return { action: 'ignored', crashes };
      cancelStable();
      crashes++;
      if (crashes < threshold) {
        try { reload(crashes, details); } catch { /* The next crash or load decides. */ }
        return { action: 'reload', crashes };
      }
      tripped = true;
      if (fallbackActive) return dialog('fallback-crashed');
      let wrote = false;
      try { wrote = writeMarker({ crashes, reason: details.reason || 'unknown' }) !== false; } catch { /* Report below. */ }
      if (!wrote) return dialog('marker-failed');
      markerPresent = true;
      try { relaunch(); } catch { return dialog('relaunch-failed'); }
      return { action: 'relaunch', crashes };
    },
  };
}
module.exports = { enableDisplayLink, stopOwnedBackend, gracefulQuit, rendererHasUnsavedChanges, GPU_FALLBACK_MARKER, gpuFallbackActive, renderCrashBreaker };
